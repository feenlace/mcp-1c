package configure

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/server"
)

const sourceOffline = "offline"

var errDumpBusy = errors.New("Подождите завершения текущей работы с выгрузкой")
var errDumpCommand = errors.New("Настройки выгрузки изменились. Обновите страницу и повторите действие")

type dumpBinding struct {
	index   *dump.Index
	source  dump.DumpSource
	checked time.Time
	cached  string
	users   int
	retired bool
}

type dumpOperation struct {
	id, action      string
	fileEPFOwner    bool
	request, choice profile.DumpSettings
	effectiveCache  string
	binding         *dumpBinding
	preview         dump.DumpSource
	progress        dump.IndexProgress
	cancel          context.CancelFunc
	done            chan struct{}
	result, cached  string
	err             error
	reload          dump.ReloadReport
	modules         *int
}

type dumpOperationView struct {
	ID, Action, Path, CachePath, Result, Error string
	DeepScan                                   int
	Progress                                   dump.IndexProgressSnapshot
	Source                                     dump.DumpSource
	Modules                                    *int
	Running                                    bool
}

type dumpView struct {
	Choice        profile.DumpSettings
	Token, Source string
	Active        dump.DumpSource
	CachePath     string
	Checked       time.Time
	Modules       *int
	Busy          bool
	Operation     *dumpOperationView
	FirstQuery    string `json:",omitempty"`
}

func firstDumpQuery(source dump.DumpSource, modules int) string {
	if modules > 0 {
		return "code"
	}
	if strings.HasSuffix(source.Marker, "Configuration.xml") && !source.MetadataAmbiguous {
		return "configuration"
	}
	return ""
}

func effectiveDumpCache(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return os.Getenv("MCP_1C_CACHE_DIR")
}

func serviceCacheRoot(choice string) (string, error) {
	root := effectiveDumpCache(choice)
	if root == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(base, "mcp-1c")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return root, err
	}
	return absolute, nil
}

func (s *service) dumpView(ownerDiagnostics bool) dumpView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := dumpView{Choice: s.dumpChoice, Source: s.source, Token: s.dumpToken, Busy: s.dumpRunning != nil}
	if !ownerDiagnostics {
		out.Choice.CacheRoot = ""
	}
	if out.Choice.DeepScan == 0 {
		out.Choice.DeepScan = dump.DefaultExtensionDeepScanLimit
	}
	if active := s.dumpActive; active != nil {
		n := active.index.ModuleCount()
		out.Active, out.Checked, out.Modules, out.CachePath = active.source, active.checked, &n, active.cached
		out.FirstQuery = firstDumpQuery(active.source, n)
	}
	if op := s.dumpLast; op != nil && (ownerDiagnostics || op.action != "cache") {
		status := &dumpOperationView{ID: op.id, Action: op.action, Path: op.choice.Path, CachePath: op.cached,
			DeepScan: op.choice.DeepScan, Result: op.result, Source: op.preview, Modules: op.modules,
			Progress: op.progress.Snapshot(), Running: s.dumpRunning == op}
		if op.err != nil {
			status.Error = op.err.Error()
			var folder *os.PathError
			if errors.As(op.err, &folder) && errors.Is(folder, os.ErrNotExist) && filepath.Clean(folder.Path) == op.choice.Path {
				status.Error = "Папка выгрузки не найдена. Проверьте путь или выберите существующую папку."
			}
		}
		out.Operation = status
	}
	return out
}

type sourceCall struct{ selection uint64 }
type sourceCallKey struct{}

func (s *service) acquireDump(ctx context.Context) (context.Context, server.DumpSource, func()) {
	s.mu.Lock()
	active := s.dumpActive
	call := &sourceCall{selection: s.selection}
	source := server.DumpSource{Offline: s.offlineLocked()}
	if s.dumpChoice.Path == "" {
		source.Root, source.MetadataRoot = s.project.Root, s.project.Root
	}
	if active != nil {
		active.users++
		source.Root, source.MetadataRoot, source.Index = active.source.Root, active.source.Root, active.index
		source.Reload = func(ctx context.Context) (dump.ReloadReport, error) { return s.reloadDump(ctx, active) }
	} else if pending := s.dumpRunning; pending != nil && s.dumpLast == pending && !s.closing.Load() && (pending.action == "apply" || pending.action == "restore") && pending.preview.XML {
		source.Root, source.MetadataRoot = pending.preview.Root, pending.preview.Root
	}
	s.mu.Unlock()
	return context.WithValue(ctx, sourceCallKey{}, call), source, func() {
		s.mu.Lock()
		if cancel := s.liveCalls[call]; cancel != nil {
			cancel()
			delete(s.liveCalls, call)
		}
		index := s.releaseDumpLocked(active)
		s.mu.Unlock()
		if index != nil {
			index.Close()
		}
	}
}

func (s *service) releaseDumpLocked(binding *dumpBinding) *dump.Index {
	if binding == nil {
		return nil
	}
	binding.users--
	if binding.retired && binding.users == 0 {
		return binding.index
	}
	return nil
}

func (s *service) replaceDumpLocked(next *dumpBinding) *dump.Index {
	old := s.dumpActive
	s.dumpActive = next
	if old != nil {
		old.retired = true
		if old.users == 0 {
			return old.index
		}
	}
	return nil
}

// Prepare a fixed listener before changing the source. Caller holds dumpEdit.
func (s *service) prepareDumpEPFSwitch(target string, owner bool) (*guiBridge, error) {
	s.mu.Lock()
	options := s.epfOptions
	needsBridge := target == sourceEPF && s.source != sourceEPF && options.Mode == profile.EPFFile
	s.mu.Unlock()
	if !needsBridge {
		return nil, nil
	}
	if !owner {
		return nil, errEPFExpertOwner
	}
	return s.prepareBridge(options)
}

// Caller holds mu and has saved the source choice.
func (s *service) setDumpSource(mode string, prepared *guiBridge) {
	s.setSource(mode)
	if prepared != nil {
		s.epf = prepared
	} else if s.epfOptions.Mode != profile.EPFFile {
		s.restoreBridge(false)
	}
}

func (s *service) restoreDumpLocked(store *profile.Store) {
	if s.dumpChoice.Path != "" && s.dumpRunning == nil && s.dumpActive == nil {
		s.beginDumpLocked(store, "restore", rand.Text(), s.dumpChoice, s.dumpChoice)
	}
}

func (s *service) beginDumpLocked(store *profile.Store, action, id string, request, choice profile.DumpSettings) *dumpOperation {
	ctx, cancel := context.WithCancel(s.ctx)
	op := &dumpOperation{id: id, action: action, request: request, choice: choice,
		effectiveCache: effectiveDumpCache(choice.CacheRoot), cancel: cancel, done: make(chan struct{})}
	if action == "reload" {
		op.binding = s.dumpActive
		op.binding.users++
	}
	s.dumpRunning, s.dumpLast = op, op
	if id == s.dumpToken {
		s.dumpToken = rand.Text()
	}
	go s.runDump(ctx, store, op)
	return op
}

func (s *service) reloadDump(ctx context.Context, binding *dumpBinding) (dump.ReloadReport, error) {
	s.dumpEdit.Lock()
	s.mu.Lock()
	if s.dumpActive != binding || s.closing.Load() {
		s.mu.Unlock()
		s.dumpEdit.Unlock()
		return dump.ReloadReport{}, errDumpCommand
	}
	op := s.dumpRunning
	switch {
	case op == nil:
		op = s.beginDumpLocked(nil, "reload", rand.Text(), s.dumpChoice, s.dumpChoice)
	case op.action != "reload" || op.binding != binding:
		s.mu.Unlock()
		s.dumpEdit.Unlock()
		return dump.ReloadReport{}, errDumpBusy
	}
	s.mu.Unlock()
	s.dumpEdit.Unlock()
	select {
	case <-ctx.Done():
		return dump.ReloadReport{}, ctx.Err()
	case <-op.done:
		return op.reload, op.err
	}
}

func (s *service) runDump(ctx context.Context, store *profile.Store, op *dumpOperation) {
	defer func() {
		op.cancel()
		s.mu.Lock()
		s.dumpRunning = nil
		close(op.done)
		s.mu.Unlock()
	}()
	limit := op.choice.DeepScan
	if limit == 0 {
		limit = dump.DefaultExtensionDeepScanLimit
	}
	opts, err := dump.NewIndexOptions(limit)
	var candidate *dumpBinding
	var opened *dump.Index
	var result, cached string
	var source dump.DumpSource
	var modules *int
	if err == nil {
		switch op.action {
		case "prepare", "force":
			var report dump.CachePreparation
			report, err = opts.PrepareDumpCache(ctx, op.choice.Path, op.effectiveCache, op.action == "force", &op.progress)
			if err == nil {
				source, cached, modules, result = report.Source, report.CachePath, &report.Modules, string(report.Disposition)
			}
		case "reload":
			op.reload, err = op.binding.index.ReloadWithProgress(&op.progress)
			if err == nil {
				cached, source = op.binding.cached, op.binding.index.DumpSource()
				modules, result = &op.reload.ModulesAfter, "unchanged"
				if op.reload.Changed {
					result = "reloaded"
				}
			}
		default:
			if preview, readErr := opts.InspectDumpSource(ctx, op.choice.Path); readErr == nil {
				s.mu.Lock()
				op.preview = preview
				s.mu.Unlock()
			}
			opened = opts.OpenSelectedDump(ctx, op.choice.Path, op.effectiveCache, &op.progress)
			<-opened.Done()
			err = opened.BuildError()
			if err == nil && !opened.Ready() {
				err = errors.New("Не удалось открыть индекс")
			}
			if err == nil {
				n := opened.ModuleCount()
				source, modules, result = opened.DumpSource(), &n, "opened"
				path, _ := opts.CacheDir(op.choice.Path, op.effectiveCache)
				if _, statErr := os.Stat(path); statErr == nil {
					cached = path
				}
				candidate = &dumpBinding{index: opened, source: source, checked: time.Now(), cached: cached}
			}
		}
	}

	s.dumpEdit.Lock()
	s.mu.Lock()
	current := s.dumpLast == op && !s.closing.Load() && s.ctx.Err() == nil
	if current && err == nil && candidate != nil && s.dumpActive != nil &&
		candidate.source.Root == s.dumpActive.source.Root && candidate.index.ModuleCount() == 0 && s.dumpActive.index.ModuleCount() > 0 {
		err = errors.New("В используемой папке больше нет модулей BSL. Прежний индекс сохранён. Проверьте полноту выгрузки")
	}
	s.mu.Unlock()
	choice := op.choice
	var prepared *guiBridge
	if current && err == nil && op.action == "apply" {
		prepared, err = s.prepareDumpEPFSwitch(choice.Mode, op.fileEPFOwner)
		if err != nil {
			result = ""
		}
	}
	if current && err == nil && (op.action == "apply" || op.action == "cache") {
		choice.Revision, err = store.SaveDump(ctx, choice)
	}
	s.mu.Lock()
	var retired *dump.Index
	if current && op.action == "restore" {
		s.dumpRestoreFailed = err != nil
	}
	if current && err == nil {
		if candidate != nil {
			s.dumpRestoreFailed = false
			first := s.dumpActive == nil
			retired = s.replaceDumpLocked(candidate)
			opened = nil
			if first {
				server.SetDumpTools(s.mcp, s.acquireDump, true)
			}
			if op.action == "apply" || op.action == "cache" {
				s.dumpChoice = choice
				s.updateDiagnosticCache(choice.CacheRoot)
			}
			if op.action == "apply" {
				s.setDumpSource(choice.Mode, prepared)
				prepared = nil
			}
		} else if op.action == "reload" {
			op.binding.source, op.binding.checked = source, time.Now()
		}
	}
	if retiredReload := s.releaseDumpLocked(op.binding); retiredReload != nil {
		retired = retiredReload
	}
	if source.Root != "" {
		op.preview = source
	}
	op.err, op.result, op.cached, op.modules = err, result, cached, modules
	outcome := profile.ServiceOK
	if !current || errors.Is(err, context.Canceled) {
		outcome = profile.ServiceCancelled
	} else if err != nil {
		outcome = profile.ServiceFailed
	}
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceIndex, Outcome: outcome, Transport: "dump"})
	s.mu.Unlock()
	if prepared != nil {
		prepared.stop()
	}
	s.dumpEdit.Unlock()
	if opened != nil {
		opened.Close()
	}
	if retired != nil {
		retired.Close()
	}
}

func writeDumpView(w http.ResponseWriter, code int, view dumpView, started bool, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	out := struct {
		Dump        dumpView
		Started     bool              `json:",omitempty"`
		Error       string            `json:",omitempty"`
		FieldErrors map[string]string `json:",omitempty"`
	}{Dump: view, Started: started}
	if err != nil {
		out.Error = err.Error()
		out.FieldErrors = inputErrors(err)
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (e *editor) dumpAction(w http.ResponseWriter, r *http.Request, ownerDiagnostics bool) {
	s := e.service
	id, action := r.PostForm.Get("command"), r.PostForm.Get("action")
	rev, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	choice := profile.DumpSettings{Path: r.PostForm.Get("path"),
		Mode: r.PostForm.Get("mode"), Revision: rev}
	choice.DeepScan, _ = strconv.Atoi(r.PostForm.Get("deep-scan"))
	if err != nil || len(id) != tokenLength {
		writeDumpView(w, http.StatusBadRequest, s.dumpView(ownerDiagnostics), false, errDumpCommand)
		return
	}
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	s.dumpEdit.Lock()
	defer s.dumpEdit.Unlock()
	if target := r.PostForm.Get("saved-revision"); action == "use-live" && choice.Mode == sourceHTTP && target != "" {
		saved, err := e.store.Read(r.Context())
		if err != nil || saved.Revision <= 0 || target != strconv.FormatInt(saved.Revision, 10) {
			writeDumpView(w, http.StatusConflict, s.dumpView(ownerDiagnostics), false,
				errors.New("Сохранённое подключение изменилось или недоступно. Сверьте его перед возвратом к базе"))
			return
		}
	}
	started, err := e.applyDumpCommand(r.Context(), id, action, choice, ownerDiagnostics)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errDumpBusy) || errors.Is(err, errDumpCommand) || errors.Is(err, profile.ErrConflict) {
			status = http.StatusConflict
		}
		if errors.Is(err, errEPFExpertOwner) {
			status = http.StatusForbidden
		}
		writeDumpView(w, status, s.dumpView(ownerDiagnostics), false, err)
		return
	}
	writeDumpView(w, http.StatusOK, s.dumpView(ownerDiagnostics), started, nil)
}

func (e *editor) applyDumpCommand(ctx context.Context, id, action string, request profile.DumpSettings, owner bool) (bool, error) {
	s := e.service
	s.mu.Lock()
	last, choice, running, token := s.dumpLast, s.dumpChoice, s.dumpRunning, s.dumpToken
	live := s.source
	available := s.serve != nil && !s.closing.Load() && s.ctx.Err() == nil
	maySelectEPF := s.mayStartEPFLocked(owner) || (s.epf != nil && s.epf.bridge.PairingStatus().Ready)
	s.mu.Unlock()
	if !available {
		return false, errServiceUnavailable
	}
	// The cache form is the only publisher of a new shared root.
	request.CacheRoot = ""
	if last != nil && last.id == id {
		if last.action == action && last.request == request {
			return false, nil
		}
		return false, errDumpCommand
	}
	if id != token || choice.Revision != request.Revision {
		return false, errDumpCommand
	}
	if (action == "apply" || action == "use-live") && request.Mode == sourceEPF && !maySelectEPF {
		return false, errEPFExpertOwner
	}
	stop := action == "disable" || action == "use-live"
	if running != nil && !stop {
		if running.action == action && running.request == request && action != "force" {
			return false, nil
		}
		return false, errDumpBusy
	}
	switch action {
	case "apply", "prepare", "force":
		if !filepath.IsAbs(request.Path) {
			return false, inputError{"path", errors.New("Укажите абсолютный путь к папке выгрузки")}
		}
		if request.DeepScan <= 0 {
			return false, inputError{"deep-scan", errors.New("Укажите положительный целый лимит обхода расширений")}
		}
		if action == "apply" && !validDumpMode(request.Mode) {
			return false, errors.New("Выберите, откуда MCP будет получать данные")
		}
		draft := request
		draft.CacheRoot = choice.CacheRoot
		draft.Path = filepath.Clean(draft.Path)
		if action == "apply" && live != sourceOffline && draft.Mode == sourceOffline {
			if choice.DeepScan == 0 {
				choice.DeepScan = dump.DefaultExtensionDeepScanLimit
			}
			choice.Mode = sourceOffline
			var err error
			choice.Revision, err = e.store.SaveDump(context.WithoutCancel(ctx), choice)
			if err != nil {
				return false, err
			}
			s.mu.Lock()
			s.dumpChoice = choice
			s.setSource(sourceOffline)
			s.mu.Unlock()
			draft.Revision = choice.Revision
		}
		s.mu.Lock()
		op := s.beginDumpLocked(e.store, action, id, request, draft)
		op.fileEPFOwner = owner
		s.mu.Unlock()
	case "reload":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.dumpActive == nil {
			return false, errors.New("Сначала подключите выгрузку")
		}
		if s.dumpRunning != nil {
			return false, errDumpBusy
		}
		s.beginDumpLocked(e.store, "reload", id, request, choice)
	case "disable", "use-live":
		if action == "use-live" {
			if request.Mode != sourceHTTP && request.Mode != sourceEPF {
				return false, errors.New("Выберите HTTP или EPF")
			}
			choice.Mode = request.Mode
		}
		prepared, err := s.prepareDumpEPFSwitch(choice.Mode, owner)
		if err != nil {
			return false, err
		}
		if choice.Mode != "" {
			choice.Path = ""
			if choice.DeepScan == 0 {
				choice.DeepScan = dump.DefaultExtensionDeepScanLimit
			}
			choice.Revision, err = e.store.SaveDump(context.WithoutCancel(ctx), choice)
			if err != nil {
				if prepared != nil {
					prepared.stop()
				}
				return false, err
			}
		}
		s.mu.Lock()
		if s.dumpRunning != nil {
			s.dumpRunning.cancel()
		}
		s.dumpChoice = choice
		if choice.Mode != "" {
			s.setDumpSource(choice.Mode, prepared)
		}
		retired := s.replaceDumpLocked(nil)
		s.dumpRestoreFailed = false
		s.dumpLast = &dumpOperation{id: id, action: action, request: request, choice: choice, result: "disabled"}
		s.dumpToken = rand.Text()
		server.SetDumpTools(s.mcp, s.acquireDump, false)
		s.mu.Unlock()
		if retired != nil {
			retired.Close()
		}
	default:
		return false, errDumpCommand
	}
	return true, nil
}

func validDumpMode(mode string) bool {
	return mode == sourceOffline || mode == sourceHTTP || mode == sourceEPF
}
