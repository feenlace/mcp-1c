package configure

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/feenlace/mcp-1c/server"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type liveProfile struct {
	settings profile.Connection
	client   *onec.Client
}

func makeLive(p profile.Connection) *liveProfile {
	return &liveProfile{settings: p, client: onec.NewClient(p.Base, p.User, p.Password,
		onec.WithPublicationScope(), onec.WithRequestTimeout(time.Duration(p.TimeoutSeconds)*time.Second),
		onec.WithMaxResponseSize(p.MaxResponseMiB))}
}

type service struct {
	ctx     context.Context
	live    atomic.Pointer[liveProfile]
	closing atomic.Bool

	diagnostics           serviceDiagnostics
	diagnosticsDir        string
	diagnosticsCloseIssue string
	closeOnce             sync.Once
	project               profile.ProjectSettings
	projectIssue          string

	mu                sync.Mutex
	port              int
	serve             *http.Server
	issue             string
	handler           *mcp.StreamableHTTPHandler
	source            string
	selection         uint64
	epf               *guiBridge
	epfOptions        profile.EPFOptions
	epfIssue          string
	cliEPF            bool
	sessions          map[string]*activity
	recent            [3]clientActivity
	projectWriteCount int
	projectIdle       chan struct{}
	projectHandoff    bool
	startingHandoff   bool
	manualAccepted    bool
	activeHandoffWork int

	mcp               *mcp.Server
	dumpEdit          sync.Mutex
	dumpChoice        profile.DumpSettings
	dumpActive        *dumpBinding
	dumpRunning       *dumpOperation
	dumpLast          *dumpOperation
	dumpRestoreFailed bool
	dumpToken         string
	liveCalls         map[*sourceCall]context.CancelFunc
}

type activity struct {
	id             string
	session        *mcp.ServerSession
	client         int
	active         int
	claudeMarker   string
	claudeStarted  time.Time
	claudePassport clientActivity
}

const claudeConnectionHeader = "X-Feenlace-Connection"

func claudeRequestMarker(req mcp.Request) string {
	if extra := req.GetExtra(); extra != nil {
		if values := extra.Header.Values(claudeConnectionHeader); len(values) == 1 && len(values[0]) == tokenLength {
			return digest([]byte(values[0]))
		}
	}
	return ""
}

type clientActivity struct {
	protocol           string
	last               time.Time
	passport           time.Time
	revision           int64
	selection, pairing uint64
}

func newService(ctx context.Context, version string, cliEPF bool, project profile.ProjectSettings) *service {
	s := &service{ctx: ctx, sessions: make(map[string]*activity), cliEPF: cliEPF,
		dumpToken: rand.Text(), liveCalls: make(map[*sourceCall]context.CancelFunc)}
	s.project, s.projectIssue = effectiveProject(project)
	logger := slog.New(diagnosticSDK{&s.diagnostics})
	m := server.NewWithOptions(version, nil, nil, server.Options{
		ProjectRoot:     s.project.Root,
		ProjectReadOnly: !s.project.SharedWrite,
		HelpCheck:       projectHelpCheck(s.project),
		Passport:        tools.PassportContext{Mode: tools.ModeLive, ProductVersion: version, Edition: "Community", Transport: "http"},
		LiveConnection:  s.connection,
		AcquireDump:     s.acquireDump,
		Initialized:     s.initialized,
		PassportRead:    s.passportRead,
		Logger:          logger,
		RegisteredTool:  func(name string) { s.diagnostics.tools = append(s.diagnostics.tools, name) },
	})
	s.diagnostics.dumpTools = [2]string{tools.SearchCodeTool().Name, tools.ReloadDumpTool().Name}
	// Let the current viewer decode historical dump operations after the index goes away.
	s.diagnostics.tools = append(s.diagnostics.tools, s.diagnostics.dumpTools[:]...)
	s.mcp = m
	m.AddReceivingMiddleware(s.observeRequest)
	s.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m },
		&mcp.StreamableHTTPOptions{
			Logger: logger, SessionTimeout: 10 * time.Minute, MaxRequestBodyBytes: tools.MaxMCPRequestBytes,
		})
	return s
}

type selectionKey struct{}

func (s *service) offlineLocked() bool {
	return s.source == sourceOffline || s.source == sourceHTTP && s.dumpChoice.Path == "" && s.project.Root != "" && s.live.Load() == nil
}

func (s *service) connection(ctx context.Context) (context.Context, *onec.Client, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.serve == nil || s.closing.Load() || s.ctx.Err() != nil {
		return ctx, nil, "", errServiceUnavailable
	}
	call, _ := ctx.Value(sourceCallKey{}).(*sourceCall)
	if s.offlineLocked() {
		return ctx, nil, "", server.ErrOffline
	}
	if call != nil && call.selection != s.selection {
		return ctx, nil, "", errors.New("Источник данных изменился. Повторите вызов")
	}
	ctx = context.WithValue(ctx, selectionKey{}, s.selection)
	if call != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		s.liveCalls[call] = cancel
	}
	switch s.source {
	case sourceEPF:
		if s.epf == nil {
			return ctx, nil, "", errEPFUnavailable
		}
		pinned, err := s.epf.bridge.PinSession(ctx)
		if err != nil {
			status := s.epf.bridge.PairingStatus()
			if status.Ready && !s.epf.ready(status) {
				return ctx, nil, "", errEPFFilePairing
			}
			if !status.Ready {
				return ctx, nil, "", errEPFUnavailable
			}
			return ctx, nil, "", errors.New("EPF ожидает подключения. Откройте настройки EPF, чтобы сопрячь обработку 1С")
		}
		return pinned, s.epf.client, sourceEPF, nil
	case sourceHTTP:
		if live := s.live.Load(); live != nil {
			return ctx, live.client, sourceHTTP, nil
		}
		return ctx, nil, "", profile.ErrMissing
	default:
		return ctx, nil, "", errServiceUnavailable
	}
}

func (s *service) start(store *profile.Store, owner bool) {
	s.startOnPort(store, owner, 0)
}

func (s *service) startOnPort(store *profile.Store, owner bool, expectedPort int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing.Load() || s.ctx.Err() != nil {
		return
	}
	if s.serve != nil {
		s.restoreBridge(owner)
		return
	}
	settings, err := store.Service(s.ctx)
	if err != nil {
		s.setSource("")
		s.issue = err.Error()
		return
	}
	if expectedPort != 0 && settings.Port != expectedPort {
		s.issue = "Адрес службы изменился. Снова откройте настройки в выбранной версии MCP"
		return
	}
	source := sourceHTTP
	if settings.EPF {
		source = sourceEPF
	}
	choice, err := store.ReadDump(s.ctx)
	if err != nil {
		s.setSource("")
		s.issue = err.Error()
		return
	}
	options, err := store.ReadEPFOptions(s.ctx)
	if err != nil {
		s.setSource("")
		s.issue = err.Error()
		return
	}
	s.epfOptions = options
	s.dumpChoice = choice
	s.updateDiagnosticCache(choice.CacheRoot)
	if choice.Mode != "" {
		source = choice.Mode
	}
	s.setSource(source)
	port := settings.Port
	s.port = port
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)))
	if err != nil {
		s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceFailed})
		s.issue = "Не удалось запустить службу. Нажмите «Повторить запуск»."
		if port != 0 {
			s.issue = "Не удалось открыть сохранённый адрес службы. Проверьте, свободен ли порт. Если его заняла другая копия MCP, нажмите «Завершить службу» в её настройках. Затем нажмите «Повторить запуск» в разделе «Служба MCP»."
		}
		return
	}
	host := listener.Addr().String()
	if port == 0 {
		port = listener.Addr().(*net.TCPAddr).Port
		if err := store.RecordPort(s.ctx, port); err != nil {
			listener.Close()
			s.issue = err.Error()
			s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceFailed})
			return
		}
		s.port = port
	}
	s.issue = ""
	httpServer := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.route(host, w, r) }),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		ErrorLog:          log.New(diagnosticHTTP{&s.diagnostics}, "", 0),
		BaseContext:       func(net.Listener) context.Context { return s.ctx },
	}
	s.serve = httpServer
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStarted, Outcome: profile.ServiceOK})
	s.restoreBridge(owner)
	s.restoreDumpLocked(store)
	go func() {
		if err := httpServer.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			if s.serve == httpServer {
				s.serve = nil
				s.closeBridge()
				s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceStopped, Outcome: profile.ServiceFailed})
				s.issue = "Служба остановилась. Нажмите «Повторить запуск»."
			}
			s.mu.Unlock()
		}
	}()
}

func (s *service) close() {
	s.closeOnce.Do(s.shutdown)
}

func (s *service) shutdown() {
	s.dumpEdit.Lock()
	s.mu.Lock()
	httpServer := s.serve
	s.serve = nil
	s.closing.Store(true)
	s.setSource("")
	var pending <-chan struct{}
	if s.dumpRunning != nil {
		s.dumpRunning.cancel()
		pending = s.dumpRunning.done
	}
	retired := s.replaceDumpLocked(nil)
	projectDone := s.projectIdle
	s.mu.Unlock()
	s.dumpEdit.Unlock()
	if retired != nil {
		retired.Close()
	}
	if projectDone != nil {
		<-projectDone
	}
	if httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if httpServer.Shutdown(ctx) != nil {
			httpServer.Close()
		}
	}
	if pending != nil {
		<-pending
	}
	s.diagnosticsCloseIssue = s.diagnostics.close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.sessions {
		if a.session != nil {
			go a.session.Close()
		}
	}
}

func (s *service) route(host string, w http.ResponseWriter, r *http.Request) {
	origins := r.Header.Values("Origin")
	if r.Host != host || (len(origins) != 0 && (len(origins) != 1 || origins[0] != "http://"+host)) {
		http.Error(w, "Запрос к локальной службе отклонён", http.StatusForbidden)
		return
	}
	if r.URL.EscapedPath() != "/mcp" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		// SDK writes 200 only after accepting the SSE stream for the session.
		var active *activity
		writer := &streamResponse{ResponseWriter: w, onStart: func() {
			active = s.beginStream(r.Header.Get("Mcp-Session-Id"))
		}}
		defer func() { s.endActivity(active) }()
		s.handler.ServeHTTP(writer, r)
		return
	}
	s.handler.ServeHTTP(w, r)
}

type streamResponse struct {
	http.ResponseWriter
	onStart func()
}

func (w *streamResponse) WriteHeader(code int) {
	if code == http.StatusOK {
		w.onStart()
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *streamResponse) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func observedClient(params *mcp.InitializeParams) int {
	if params != nil && params.ClientInfo != nil {
		switch params.ClientInfo.Name {
		case "codex", "codex-cli", "codex-mcp-client", "codex_mcp_client":
			return 0
		case "claude-code":
			return 1
		}
	}
	return 2
}

func (s *service) initialized(_ context.Context, r *mcp.InitializedRequest) {
	client := observedClient(r.Session.InitializeParams())
	id := r.Session.ID()
	s.mu.Lock()
	a := s.activityFor(id)
	a.session, a.client = r.Session, client
	s.recent[client].last = time.Now()
	s.mu.Unlock()
	s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceInitialized, Outcome: profile.ServiceOK,
		Client: diagnosticClient(r.Session.InitializeParams()), Transport: "streamable-http"})
	go func() {
		r.Session.Wait()
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
	}()
}

func (s *service) observeRequest(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method == "tools/call" {
			if err := s.beginHandoffWork(); err != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
			}
			defer s.endHandoffWork()
		}
		a := s.beginActivity(req.GetSession().ID())
		defer s.endActivity(a)
		operation := s.diagnosticTool(req)
		if s.project.SharedWrite {
			switch operation {
			case "register_schema", "image_grid", "help_add":
				if err := s.beginProjectWrite(); err != nil {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
				}
				defer s.endProjectWrite()
			}
		}
		start := time.Now()
		result, err := next(ctx, method, req)
		s.diagnostics.request(method, operation, req, result, err, time.Since(start))
		if method == "notifications/initialized" && err == nil {
			// The SDK's initialized callback is rebuilt without the HTTP metadata.
			// The receiving middleware still has the accepted wire request.
			if marker := claudeRequestMarker(req); marker != "" {
				s.mu.Lock()
				if session := s.sessions[req.GetSession().ID()]; session != nil && session.client == 1 {
					session.claudeMarker = marker
					session.claudeStarted = time.Now()
				}
				s.mu.Unlock()
			}
		}
		if negotiated, ok := result.(*mcp.InitializeResult); ok && err == nil {
			session := req.GetSession().(*mcp.ServerSession)
			client := observedClient(session.InitializeParams())
			s.mu.Lock()
			s.recent[client].protocol = negotiated.ProtocolVersion
			s.mu.Unlock()
		}
		return result, err
	}
}

// SDK clients can open the standalone stream before sending notifications/initialized.
func (s *service) beginStream(id string) *activity {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.activityFor(id)
	a.active++
	if a.session != nil {
		s.recent[a.client].last = time.Now()
	}
	return a
}

func (s *service) activityFor(id string) *activity {
	a := s.sessions[id]
	if a == nil {
		a = &activity{id: id}
		s.sessions[id] = a
	}
	return a
}

func (s *service) beginActivity(id string) *activity {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.sessions[id]
	if a != nil && a.session != nil {
		a.active++
		s.recent[a.client].last = time.Now()
		return a
	}
	return nil
}

func (s *service) endActivity(a *activity) {
	if a == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a.active--
	if a.session != nil {
		s.recent[a.client].last = time.Now()
	} else if a.active == 0 {
		delete(s.sessions, a.id)
	}
}

func (s *service) passportRead(ctx context.Context, req *mcp.CallToolRequest, client *onec.Client, passport tools.EnvironmentPassport) {
	if passport.ConfigurationStatus.Source != "live_configuration" || passport.ConfigurationStatus.Status != "available" ||
		passport.ConfigurationName == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	selection, _ := ctx.Value(selectionKey{}).(uint64)
	session := s.sessions[req.Session.ID()]
	if s.serve == nil || selection != s.selection || session == nil || session.session == nil {
		return
	}
	recent := &s.recent[session.client]
	switch s.source {
	case sourceHTTP:
		active := s.live.Load()
		if active == nil || active.client != client {
			return
		}
		recent.revision = active.settings.Revision
	case sourceEPF:
		if s.epf == nil || s.epf.client != client {
			return
		}
		status := s.epf.bridge.PairingStatus()
		if !status.Paired || s.epf.bridge.PinnedGeneration(ctx) != status.Generation {
			return
		}
		recent.pairing = status.Generation
	default:
		return
	}
	recent.passport = time.Now()
	recent.selection = selection
	if session.claudeMarker != "" && session.claudeMarker == claudeRequestMarker(req) {
		session.claudePassport = *recent
	}
}

type overview struct {
	Endpoint, Issue, Source  string
	SourceLabel              string
	DumpFirstQuery           string `json:",omitempty"`
	EPF                      epfView
	SourceStatus             sourceStatusView
	Ready, SettingsMatch     bool
	CheckCurrent             bool
	SourceRevision           uint64
	DumpActive, DumpSelected bool
	LocalProject             bool   `json:",omitempty"`
	SavedUnavailable         bool   `json:",omitempty"`
	CheckConfiguration       string `json:",omitempty"`
	CheckRevision            int64  `json:",omitempty"`
	Saved, Applied           *settingsView
	Check                    statusView
	Clients                  []clientView
}

type settingsView struct {
	Name, Base               string
	Revision, TimeoutSeconds int64
	MaxResponseMiB           int
}

func showSettings(p profile.Connection) *settingsView {
	if p.Revision == 0 || p.Base == "" {
		return nil
	}
	return &settingsView{p.Name, p.Base, p.Revision, p.TimeoutSeconds, p.MaxResponseMiB}
}

type clientView struct {
	Name, Key, Last, Passport, Protocol string
	Sessions, Active                    int
}

type sourceStatusView struct {
	Label, Tone string
}

func sourceStatus(v overview, checkTime int64, lastRead time.Time) sourceStatusView {
	switch {
	case v.Source == sourceOffline:
		return sourceStatusView{"Только выгрузка", ""}
	case v.Source == sourceEPF && !v.EPF.Ready:
		return sourceStatusView{"EPF не запущен", "error"}
	case v.Source == sourceEPF && !v.EPF.Paired:
		return sourceStatusView{"EPF ожидает подключения", ""}
	case v.Source == sourceEPF:
		return sourceStatusView{"EPF подключён к базе 1С", ""}
	case !v.Ready:
		return sourceStatusView{"Источник 1С недоступен", "error"}
	case v.Applied == nil:
		return sourceStatusView{"Подключение по HTTP не настроено", ""}
	}
	// Saved checks record whole seconds. A read in the same second cannot establish a newer result.
	if v.SettingsMatch && checkTime >= lastRead.Unix() {
		switch v.Check.Tone {
		case "error":
			return sourceStatusView{"Проверка связи с 1С по HTTP не прошла", "error"}
		case "success":
			return sourceStatusView{"Связь с 1С по HTTP проверена", "success"}
		}
	}
	if !lastRead.IsZero() {
		return sourceStatusView{"Чтение из 1С по HTTP подтверждено", "success"}
	}
	return sourceStatusView{"Связь с 1С по HTTP не проверена", ""}
}

func currentSourceLabel(v overview) string {
	if !v.Ready {
		return "Источник 1С недоступен"
	}
	if v.LocalProject {
		return v.SourceStatus.Label
	}
	switch v.Source {
	case sourceOffline:
		return v.SourceStatus.Label
	case sourceEPF:
		if v.DumpActive {
			return "Выгрузка и обработка 1С (EPF)"
		}
		return "Обработка 1С (EPF)"
	case sourceHTTP:
		if v.DumpActive {
			if v.Applied == nil {
				return "Выгрузка"
			}
			return "Выгрузка и 1С по HTTP"
		}
		return "1С по HTTP"
	default:
		return v.SourceStatus.Label
	}
}

func (s *service) overview(p profile.Connection) overview {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pairing epf.PairingStatus
	if s.epf != nil {
		pairing = s.epf.bridge.PairingStatus()
	}
	v := overview{Endpoint: s.localMCPURL(), Ready: s.serve != nil, Issue: s.issue, Source: s.source,
		SourceRevision: s.selection, Saved: showSettings(p), Check: presentCheck(p.Check), EPF: s.epfView(pairing),
		DumpActive: s.dumpActive != nil, DumpSelected: s.dumpChoice.Path != "" || s.dumpActive != nil || s.dumpRunning != nil}
	if s.dumpActive != nil {
		v.DumpFirstQuery = firstDumpQuery(s.dumpActive.source, s.dumpActive.index.ModuleCount())
	}
	if v.Saved != nil && p.Check.Status != "" {
		v.CheckRevision = p.Revision
		if v.Check.Tone == "success" {
			v.CheckConfiguration = p.Check.Name

		}
	}
	if live := s.live.Load(); s.source == sourceHTTP && live != nil {
		v.Applied = showSettings(live.settings)
		v.SettingsMatch = v.Ready && v.Saved != nil && v.Applied != nil && *v.Saved == *v.Applied &&
			p.User == live.settings.User && p.Password == live.settings.Password
	}
	v.CheckCurrent = v.SettingsMatch && v.Applied != nil && v.CheckRevision != 0 && v.CheckRevision == v.Applied.Revision
	var lastRead time.Time
	for i, c := range []clientView{{Name: "Codex", Key: "codex"}, {Name: "Claude Code", Key: "claude"}, {Name: "Другие MCP-клиенты"}} {
		recent := s.recent[i]
		if !recent.last.IsZero() {
			c.Last = recent.last.Format("02.01.2006 15:04:05")
			c.Protocol = recent.protocol
		}
		if recent.selection == s.selection && !recent.passport.IsZero() && (v.Applied != nil && recent.revision == v.Applied.Revision ||
			pairing.Paired && recent.pairing == pairing.Generation) {
			c.Passport = recent.passport.Format("02.01.2006 15:04:05")
			if recent.passport.After(lastRead) {
				lastRead = recent.passport
			}
		}
		for _, session := range s.sessions {
			if session.session != nil && session.client == i {
				c.Sessions++
				c.Active += session.active
			}
		}
		v.Clients = append(v.Clients, c)
	}
	v.SourceStatus = sourceStatus(v, p.Check.Time, lastRead)
	v.LocalProject = v.Ready && s.project.Root != "" && s.dumpChoice.Path == "" && s.offlineLocked()
	if v.LocalProject {
		v.SourceStatus = sourceStatusView{"Локальный проект", ""}
	} else if v.Ready && s.source == sourceOffline && s.dumpChoice.Path != "" && s.dumpActive == nil && s.dumpRunning == nil {
		v.SourceStatus = sourceStatusView{"Выгрузка недоступна", "error"}
	}
	v.SourceLabel = currentSourceLabel(v)
	return v
}

func (s *service) registrationEndpoint() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.localMCPURL(), s.serve != nil && s.ctx.Err() == nil
}

func (s *service) localMCPURL() string {
	if s.port == 0 {
		return ""
	}
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)) + "/mcp"
}
