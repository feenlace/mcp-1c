package configure

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const diagnosticsRecent = 12

var errDiagnosticCache = errors.New("Укажите абсолютный путь к папке кеша")

type diagnosticRecord struct {
	Time time.Time
	profile.ServiceLogEvent
}

type serviceDiagnostics struct {
	mu         sync.Mutex
	settings   profile.DiagnosticsSettings
	sink       *profile.ServiceLog
	tools      []string // Constructed from the server's own registrations before it starts.
	dumpTools  [2]string
	root, path string
	issue      string
	closed     bool
	recent     []diagnosticRecord
}

func (s *service) updateDiagnosticCache(choice string) {
	if s.diagnosticsDir != "" {
		s.diagnostics.setCache(s.diagnosticsDir, choice)
	}
}

func (e *editor) ownerDiagnostics(chat chatEntry) bool {
	return chat.ID == "" && e.role == standaloneRole
}

func (d *serviceDiagnostics) setCache(profileDir, choice string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	root, _ := serviceCacheRoot(choice)
	if d.sink != nil && d.root == root && d.sink.CurrentOpen() {
		return
	}
	if d.sink != nil {
		_ = d.sink.Close()
		d.sink = nil
	}
	d.root, d.path, d.issue = root, root, ""
	path, err := profile.ServiceLogPath(root, profileDir)
	if err == nil {
		d.path = path
		d.sink, err = profile.OpenServiceLog(root, profileDir, d.tools)
	}
	if err != nil {
		d.issue = "Не удалось открыть журнал службы в выбранной папке. Проверьте путь, права и поддержку жёстких ссылок, затем примените папку ещё раз или перезапустите службу."
	}
}

func (d *serviceDiagnostics) setOptions(settings profile.DiagnosticsSettings) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.settings = settings
	d.recent = slices.DeleteFunc(d.recent, func(record diagnosticRecord) bool {
		return !record.ServiceLogEvent.Visible(settings.Verbosity)
	})
}

func (d *serviceDiagnostics) record(event profile.ServiceLogEvent) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.recordLocked(event)
	}
}

func (d *serviceDiagnostics) recordLocked(event profile.ServiceLogEvent) {
	if event.Visible(d.settings.Verbosity) {
		if len(d.recent) == diagnosticsRecent {
			copy(d.recent, d.recent[1:])
			d.recent = d.recent[:diagnosticsRecent-1]
		}
		d.recent = append(d.recent, diagnosticRecord{time.Now(), event})
	}
	if d.sink != nil && (d.settings.Debug || event.Kind != profile.ServiceRequest || event.Outcome != profile.ServiceOK) {
		if err := d.sink.Append(event, d.settings.Debug); err != nil {
			d.issue = "Не удалось записать журнал службы. Проверьте доступ и свободное место в выбранной папке."
		} else {
			d.issue = ""
		}
	}
}

func (d *serviceDiagnostics) close() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return d.issue
	}
	d.recordLocked(profile.ServiceLogEvent{Kind: profile.ServiceStopped, Outcome: profile.ServiceOK})
	d.closed = true
	if d.sink != nil {
		if err := d.sink.Close(); err != nil && d.issue == "" {
			d.issue = "Не удалось закрыть журнал службы. Проверьте последние записи после повторного запуска."
		}
		d.sink = nil
	}
	return d.issue
}

func (s *service) diagnosticTool(req mcp.Request) string {
	tool, ok := req.(*mcp.CallToolRequest)
	if !ok || tool.Params == nil {
		return "unknown"
	}
	name := tool.Params.Name
	if !slices.Contains(s.diagnostics.tools, name) {
		return "unknown"
	}
	if slices.Contains(s.diagnostics.dumpTools[:], name) {
		s.mu.Lock()
		active := s.dumpActive != nil
		s.mu.Unlock()
		if !active {
			return "unknown"
		}
	}
	return name
}

func (d *serviceDiagnostics) request(method, operation string, req mcp.Request, result mcp.Result, err error, elapsed time.Duration) {
	event := profile.ServiceLogEvent{Kind: profile.ServiceRequest, Outcome: profile.ServiceOK,
		Operation: "unknown", Transport: "streamable-http", Millis: elapsed.Milliseconds()}
	if session, ok := req.GetSession().(*mcp.ServerSession); ok && session != nil {
		event.Client = diagnosticClient(session.InitializeParams())
	}
	switch method {
	case "initialize", "notifications/initialized", "ping", "tools/list", "prompts/list", "prompts/get", "resources/list", "resources/templates/list", "resources/read":
		event.Operation = method
	}
	if method == "tools/call" {
		event.Operation = operation
	}
	if call, ok := result.(*mcp.CallToolResult); ok && call != nil && call.IsError {
		event.Outcome = profile.ServiceToolError
	}
	if err != nil {
		event.Outcome = profile.ServiceProtocolError
	}
	d.record(event)
}

func diagnosticClient(params *mcp.InitializeParams) string {
	return [...]string{"codex", "claude-code", "other"}[observedClient(params)]
}

// The SDK and net/http may put request data in their messages and attributes.
// Keep only the fact that their own logger reported a failure.
type diagnosticSDK struct{ owner *serviceDiagnostics }

func (d diagnosticSDK) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}
func (d diagnosticSDK) Handle(context.Context, slog.Record) error {
	d.owner.record(profile.ServiceLogEvent{Kind: profile.ServiceSDK, Outcome: profile.ServiceFailed, Transport: "streamable-http"})
	return nil
}
func (d diagnosticSDK) WithAttrs([]slog.Attr) slog.Handler { return d }
func (d diagnosticSDK) WithGroup(string) slog.Handler      { return d }

type diagnosticHTTP struct{ owner *serviceDiagnostics }

func (d diagnosticHTTP) Write(p []byte) (int, error) {
	d.owner.record(profile.ServiceLogEvent{Kind: profile.ServiceHTTP, Outcome: profile.ServiceFailed, Transport: "streamable-http"})
	return len(p), nil
}

type diagnosticsView struct {
	Settings                 profile.DiagnosticsSettings
	Recent                   []diagnosticRecord
	CacheRoot, CacheCommand  string
	CacheRevision            int64
	Path, Issue              string
	CanRead, CanReadPrevious bool
	DumpBusy                 bool
	Applying                 *dumpOperationView
}

func (e *editor) diagnosticsView() diagnosticsView {
	s := e.service
	state := s.dumpView(true)
	d := &s.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	view := diagnosticsView{Settings: d.settings, Recent: append([]diagnosticRecord(nil), d.recent...), CacheRoot: state.Choice.CacheRoot,
		CacheRevision: state.Choice.Revision, CacheCommand: state.Token, DumpBusy: state.Busy, Path: d.path, Issue: d.issue, CanRead: d.sink != nil && d.sink.CurrentOpen(), CanReadPrevious: d.sink != nil}
	if state.Operation != nil && state.Operation.Action == "cache" {
		view.Applying = state.Operation
	}
	return view
}

func (e *editor) showDiagnostics(w http.ResponseWriter, status int, err error) {
	result := struct {
		Diagnostics diagnosticsView
		Error       string            `json:",omitempty"`
		FieldErrors map[string]string `json:",omitempty"`
	}{Diagnostics: e.diagnosticsView()}
	if err != nil {
		result.Error = err.Error()
		if errors.Is(err, errDiagnosticCache) {
			result.FieldErrors = map[string]string{"cache": err.Error()}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(result)
}

func (e *editor) readServiceLog(w http.ResponseWriter, previous bool) {
	d := &e.service.diagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sink == nil || d.closed {
		http.Error(w, "Журнал службы недоступен. Проверьте путь и права на папку журнала", http.StatusServiceUnavailable)
		return
	}
	data, err := d.sink.Read(previous)
	if err != nil {
		if previous && errors.Is(err, os.ErrNotExist) {
			http.Error(w, "Предыдущего журнала пока нет", http.StatusNotFound)
			return
		}
		http.Error(w, "Не удалось прочитать журнал службы. Проверьте файл и его права", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(data))
}

func (e *editor) saveDiagnostics(w http.ResponseWriter, r *http.Request, action string) {
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		e.showDiagnostics(w, http.StatusBadRequest, errDumpCommand)
		return
	}
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	s := e.service
	s.dumpEdit.Lock()
	defer s.dumpEdit.Unlock()
	if s.closing.Load() || s.ctx.Err() != nil {
		e.showDiagnostics(w, http.StatusConflict, errServiceUnavailable)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	status := http.StatusOK
	switch action {
	case "diagnostics-options":
		settings := profile.DiagnosticsSettings{Revision: revision, Debug: r.PostForm.Get("debug") == "on", Verbosity: profile.ServiceLogVerbosity(r.PostForm.Get("verbosity"))}
		switch settings.Verbosity {
		case profile.ServiceDefault, profile.ServiceVerbose, profile.ServiceQuiet:
			settings.Revision, err = e.store.SaveDiagnostics(ctx, settings)
			if err == nil {
				s.diagnostics.setOptions(settings)
			}
		default:
			err = errors.New("Выберите уровень детализации сообщений")
		}
	case "diagnostics-cache":
		err = e.applyDiagnosticsCache(ctx, revision, r.PostForm.Get("cache"))
	}
	if err != nil {
		status = http.StatusBadRequest
		if errors.Is(err, profile.ErrConflict) || errors.Is(err, errDumpBusy) || errors.Is(err, errServiceUnavailable) {
			status = http.StatusConflict
		}
	}
	e.showDiagnostics(w, status, err)
}

// The same persisted root and apply operation serve the index and diagnostics.
// Caller holds dumpEdit, which also fences completion of dump operations and shutdown.
func (e *editor) applyDiagnosticsCache(ctx context.Context, revision int64, path string) error {
	if path != "" {
		if !filepath.IsAbs(path) {
			return errDiagnosticCache
		}
		path = filepath.Clean(path)
	}
	s := e.service
	s.mu.Lock()
	defer s.mu.Unlock()
	choice := s.dumpChoice
	if choice.Revision != revision {
		return profile.ErrConflict
	}
	if s.dumpRunning != nil {
		return errDumpBusy
	}
	if choice.CacheRoot == path {
		s.updateDiagnosticCache(choice.CacheRoot)
		return nil
	}
	choice.CacheRoot = path
	if choice.Path != "" {
		s.beginDumpLocked(e.store, "cache", s.dumpToken, choice, choice)
		return nil
	}
	if choice.DeepScan == 0 {
		choice.DeepScan = dump.DefaultExtensionDeepScanLimit
	}
	if choice.Mode == "" {
		choice.Mode = s.source
		if choice.Mode != sourceHTTP && choice.Mode != sourceEPF {
			return errServiceUnavailable
		}
	}
	var err error
	choice.Revision, err = e.store.SaveDump(ctx, choice)
	if err != nil {
		return err
	}
	s.dumpChoice = choice
	s.updateDiagnosticCache(choice.CacheRoot)
	return nil
}
