package configure

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/feenlace/mcp-1c/configureui"
	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/installer"
	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed page.html settings.css settings.js first_chat.js dump.js diagnostics.js project.js stdio_export.js folder_picker.js chat_entry.html chat_entry.js
var assets embed.FS

var settingsPage = template.Must(configureui.Parse(assets, "page.html"))
var chatEntryPage = template.Must(template.ParseFS(assets, "chat_entry.html"))

type editor struct {
	store              *profile.Store
	service            *service
	entry              entry
	role, version      string
	instance           *os.File
	generation         string
	lifetime           context.Context
	stop               context.CancelFunc
	saveMu             sync.Mutex
	shortcutMu         sync.Mutex
	folderPicker       sync.Mutex
	shortcutUpdating   bool
	install            extensionInstall
	registrations      [2]clientRegistrationState
	host, prefix, csrf string
}

func Run(ctx context.Context, output io.Writer, version string) error {
	return run(ctx, ctx, version, standaloneRole, "", false, false, chatEntry{}, func(path string, err error) {
		showBrowser(output, path, err)
	})
}

const ServiceArg = "--service"
const TrialServiceArg = "--shortcut-trial"

// RunService owns the local service without opening a browser on its own.
func RunService(ctx context.Context, version, generation string, preserveSchema bool) error {
	if err := discardInheritedDescriptors(); err != nil {
		return fmt.Errorf("Не удалось отделить локальную службу от клиента: %w", err)
	}
	return run(ctx, ctx, version, standaloneRole, generation, false, preserveSchema, chatEntry{}, nil)
}

func marketplaceEntry(id string, source MarketplaceSource, params *mcp.InitializeParams) chatEntry {
	client := [...]string{"Codex", "Claude Code", "MCP"}[observedClient(params)]
	chat := chatEntry{ID: id, Client: client, Source: source, Package: currentShortcutPackage()}
	if client == "Codex" && chat.Package.valid() {
		chat.CodexPackageVersion = currentCodexPackageVersion()
	}
	if client == "Claude Code" && chat.Package.valid() {
		chat.ClaudeScope = currentClaudeScope(chat.Package)
	}
	return chat
}

// RunMarketplaceWithCLIEPF preserves the editor attached to an explicit file-backed CLI bridge.
func RunMarketplaceWithCLIEPF(lifetime, request context.Context, version, id string, source MarketplaceSource, params *mcp.InitializeParams, opened func(error)) {
	var once sync.Once
	finish := func(err error) { once.Do(func() { opened(err) }) }
	err := run(lifetime, request, version, marketplaceRole, "", true, false, marketplaceEntry(id, source, params), func(_ string, err error) {
		finish(err)
	})
	if err != nil {
		finish(err)
	}
	finish(errors.New("Не удалось открыть настройки MCP. Повторите попытку"))
}

var errPrivateSettings = errors.New("Не удалось открыть настройки MCP. Проверьте доступ к папке настроек и откройте их снова")

func run(ctx, request context.Context, version, role, generation string, cliEPF, preserveSchema bool, chat chatEntry, opened func(string, error)) error {
	dir, err := profile.Directory(true)
	if err != nil {
		if role == marketplaceRole {
			return errPrivateSettings
		}
		return err
	}

	var lock *os.File
	var existingLaunch string
	var admission manualAdmission
	var transferred *manualStartup
	switch {
	case opened == nil:
		lock, err = profile.LockInstance(dir)
	case role == standaloneRole:
		admission, err = manualShortcutAdmission(dir)
		if err == nil {
			defer admission.release()
			lock, existingLaunch, transferred, err = takeManualInstance(request, dir, version)
		}
	default:
		lock, existingLaunch, err = takeInstance(request, dir, role, chat)
	}
	if err != nil {
		return err
	}
	if lock == nil {
		if opened != nil {
			opened(existingLaunch, launchBrowser(request, existingLaunch))
		}
		return nil
	}
	defer lock.Close()
	if transferred != nil {
		defer transferred.close()
		preserveSchema = true
	}
	if opened == nil {
		current, err := instanceGeneration(lock)
		if err != nil {
			return errPrivateSettings
		}
		if current != generation {
			return nil
		}
	}
	// Consume the ownership generation before a losing child can reach a later vacancy.
	generation = rand.Text()
	if err := writeInstanceGeneration(lock, generation); err != nil {
		return errPrivateSettings
	}
	var store *profile.Store
	if preserveSchema {
		store, err = profile.OpenUnchangedEditor(request)
	} else {
		store, err = profile.Open(request, true)
	}
	if err != nil {
		if transferred != nil {
			return errManualRead
		}
		if role == marketplaceRole {
			return errPrivateSettings
		}
		return err
	}
	defer store.Close()
	if transferred != nil {
		port, err := readManualProfile(request, store, dir)
		if err != nil {
			return errManualRead
		}
		if port != transferred.port {
			return errManualPort
		}
	}
	locatorPath := filepath.Join(store.Directory, locatorName)
	if err := os.Remove(locatorPath); err != nil && !os.IsNotExist(err) {
		return errors.New("Не удалось обновить личный вход в настройки")
	}
	published := false
	defer func() {
		if published {
			os.Remove(locatorPath)
		}
	}()

	runCtx, cancel := context.WithCancel(ctx)
	var project profile.ProjectSettings
	if role == standaloneRole && !cliEPF {
		project, err = store.ReadProject(request)
		if err != nil {
			cancel()
			return err
		}
	}
	svc := newService(runCtx, version, cliEPF, project)
	if role == standaloneRole && !cliEPF {
		settings, err := store.ReadDiagnostics(request)
		if err != nil {
			cancel()
			return err
		}
		svc.diagnosticsDir = store.Directory
		svc.diagnostics.setOptions(settings)
	}
	defer func() {
		cancel()
		svc.close()
	}()
	p, err := store.Read(request)
	switch {
	case err == nil:
		svc.live.Store(makeLive(p))
	case errors.Is(err, profile.ErrMissing), errors.Is(err, onec.ErrPublicationURL):
	default:
		return err
	}
	var listener net.Listener
	var loc locator
	if transferred == nil {
		svc.start(store, role == standaloneRole)
		listener, err = listenEditor(svc.port)
		if err != nil {
			return err
		}
		defer listener.Close()
	} else {
		svc.startingHandoff = true
		svc.startOnPort(store, true, transferred.port)
		svc.mu.Lock()
		bound := svc.serve != nil && svc.port == transferred.port
		svc.mu.Unlock()
		if !bound {
			return errManualPort
		}
		listener, loc = transferred.listener, transferred.locator
	}

	e := &editor{store: store, service: svc, host: listener.Addr().String(), csrf: rand.Text(),
		role: role, version: version, instance: lock, generation: generation, lifetime: runCtx, stop: cancel,
		entry: entry{tabs: make(map[string]chatEntry), nonces: make(map[string]int64)}}
	var address string
	if transferred == nil {
		e.prefix, e.entry.key = "/"+rand.Text()+"/", rand.Text()
		if opened != nil {
			path, err := e.issueAddress(chat)
			if err != nil {
				return err
			}
			address = "http://" + e.host + e.instanceLocator().browserPath(path, chat)
		}
		if err := e.publishLocator(); err != nil {
			return errors.New("Не удалось сохранить личный вход в настройки")
		}
		published = true
	} else {
		_, e.prefix, _ = localLocator(loc)
		e.entry.key = loc.Key
	}

	s := &http.Server{Handler: e, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return runCtx }}
	stopped := make(chan struct{})
	context.AfterFunc(runCtx, func() {
		defer close(stopped)
		e.service.closing.Store(true)
		shutdownCtx, finish := context.WithTimeout(context.Background(), 2*time.Second)
		defer finish()
		if s.Shutdown(shutdownCtx) != nil {
			s.Close()
		}
	})
	defer func() {
		cancel()
		<-stopped
		e.waitForExtensionInstall()
		// Close can return before a save using WithoutCancel leaves SQLite.
		e.saveMu.Lock()
		e.saveMu.Unlock()
	}()
	var served <-chan error
	if transferred != nil {
		result := make(chan error, 1)
		go func() { result <- s.Serve(listener) }()
		served = result
		if err := transferred.publish(request, e); err != nil {
			return err
		}
		published = true
		address = "http://" + e.host + "/"
	}
	admission.release()

	if opened != nil {
		go func() { opened(address, launchBrowser(request, address)) }()
	}
	if served == nil {
		err = s.Serve(listener)
	} else {
		err = <-served
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return errors.New("Локальное окно настроек недоступно")
	}
	return nil
}

func listenEditor(mcpPort int) (net.Listener, error) {
	for {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, errors.New("Не удалось открыть локальное окно настроек")
		}
		if listener.Addr().(*net.TCPAddr).Port != mcpPort {
			return listener, nil
		}
		// An external owner might have released the saved port after our first bind.
		listener.Close()
	}
}

const settingsTabHeader = "X-MCP-Settings-Tab"

func settingsSection(name string) bool {
	switch name {
	case "start", "connection", "dump", "epf", "clients", "service":
		return true
	}
	return false
}

func (e *editor) serveChatEntry(w http.ResponseWriter, legacySection string) {
	configureui.WriteHTML(w, func(out io.Writer) error { return chatEntryPage.Execute(out, legacySection) })
}

func (e *editor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")

	if r.Host != e.host || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.NotFound(w, r)
		return
	}
	ownerRoot := e.prefix != "" && r.URL.Path == e.prefix
	if e.prefix != "" && r.URL.Path == e.prefix+"resume" && r.Method == http.MethodPost {
		e.resume(w, r)
		return
	}
	e.service.mu.Lock()
	starting := e.service.startingHandoff
	e.service.mu.Unlock()
	if starting && (!ownerRoot || r.Method != http.MethodGet) {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if r.Method == http.MethodGet {
		// Native module loads cannot carry a tab header. These assets contain no profile data.
		switch name {
		case "ui.css", "layout.css", "settings.css":
			serveAsset(w, name, "text/css; charset=utf-8")
			return
		case "chat_entry.js", "ui.js", "form-inputs.js", "select-choices.js", "service-facts.js", "service-journal.js", "folder-picker.js", "settings.js", "first_chat.js", "inputs.js", "dump.js", "diagnostics.js", "folder_picker.js":
			serveAsset(w, name, "text/javascript; charset=utf-8")
			return
		}
	}

	csrf := e.csrf
	var tab string
	var chat chatEntry
	if route, isChat := strings.CutPrefix(name, "chat/"); isChat {
		headers := r.Header.Values(settingsTabHeader)
		if r.Method == http.MethodGet && len(headers) == 0 {
			if settingsSection(route) {
				e.serveChatEntry(w, "")
				return
			}
			if oldTab, oldPath := strings.CutSuffix(route, "/"); oldPath && entryToken(oldTab) {
				if oldChat, known := e.chatTab(oldTab); known {
					section := "connection"
					if oldChat.ShortcutOpened {
						section = "start"
					}
					e.serveChatEntry(w, section)
					return
				}
			}
		}
		if len(headers) != 1 || !entryToken(headers[0]) {
			http.NotFound(w, r)
			return
		}
		var known bool
		tab, name = headers[0], route
		chat, known = e.chatTab(tab)
		if !known {
			http.NotFound(w, r)
			return
		}
		csrf = tabCSRF(e.csrf, tab)
	} else if e.role != standaloneRole || len(r.Header.Values(settingsTabHeader)) != 0 {
		http.NotFound(w, r)
		return
	} else if ownerRoot {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		name = ""
	}
	ownerDiagnostics := e.ownerDiagnostics(chat)
	switch r.Method {
	case http.MethodGet:
		if name == "" && tab == "" || settingsSection(name) {
			e.page(w, r, chat, csrf, name, tab != "")
			return
		}
		switch name {
		case "overview":
			e.showOverview(w, r, chat)
		case "diagnostics", "service-log", "service-log-previous":
			if !ownerDiagnostics {
				http.NotFound(w, r)
				return
			}
			if name == "diagnostics" {
				e.showDiagnostics(w, http.StatusOK, nil)
			} else {
				e.readServiceLog(w, name == "service-log-previous")
			}
		case "dump-state":
			writeDumpView(w, http.StatusOK, e.service.dumpView(ownerDiagnostics), false, nil)
		case "project", "project.js":
			if !ownerDiagnostics {
				http.NotFound(w, r)
				return
			}
			if name == "project" {
				e.readProject(w, r)
			} else {
				serveAsset(w, name, "text/javascript; charset=utf-8")
			}
		case "stdio-export", "stdio_export.js":
			if !ownerDiagnostics {
				http.NotFound(w, r)
				return
			}
			if name == "stdio-export" {
				e.showStdioExportOptions(w, r)
			} else {
				serveAsset(w, name, "text/javascript; charset=utf-8")
			}
		default:
			http.NotFound(w, r)
		}
	case http.MethodPost:
		origins := r.Header.Values("Origin")
		if len(origins) != 1 || origins[0] != "http://"+e.host ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf)) != 1 {
			http.Error(w, "Действие отклонено", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 20<<10)
		if r.ParseForm() != nil {
			reply(w, http.StatusBadRequest, response{Error: "Не удалось прочитать форму"})
			return
		}
		switch name {
		case "diagnostics-options", "diagnostics-cache", "project-options", "project-inspect", "stdio-export", "choose-folder", "epf-options":
			if !ownerDiagnostics {
				http.NotFound(w, r)
				return
			}
		}
		if handoffGUIWork(name) {
			if err := e.service.beginHandoffWork(); err != nil {
				reply(w, http.StatusServiceUnavailable, response{Error: err.Error()})
				return
			}
			defer e.service.endHandoffWork()
		}
		switch name {
		case "probe", "save":
			e.connection(w, r, name, chat)
		case "diagnostics-options", "diagnostics-cache":
			e.saveDiagnostics(w, r, name)
		case "dump-action":
			e.dumpAction(w, r, ownerDiagnostics)
		case "project-options", "project-inspect":
			e.projectAction(w, r, name)
		case "stdio-export":
			e.exportStdio(w, r)
		case "extension-check", "extension-install":
			e.extensionAction(w, r, name, tab, ownerDiagnostics)
		case "choose-folder":
			e.chooseFolder(w, r, nativePicker)
		case "theme":
			e.theme(w, r)
		case "client":
			e.configureClient(w, r, chat)
		case "shortcut":
			e.createShortcut(w, chat)
		case "shortcut-opened":
			e.confirmShortcut(w, r, tab)
		case "shortcut-update":
			e.updateShortcut(w, r, chat)
		case "codex-switch":
			e.configureCodexDefault(w, r, chat)
		case "claude-cutover":
			e.configureClaudeCutover(w, r, chat)
		case "epf-options":
			e.saveEPFOptions(w, r)
		case "epf", "epf-code":
			e.configureEPF(w, r, name, ownerDiagnostics)
		case "retry":
			e.saveMu.Lock()
			e.service.start(e.store, ownerDiagnostics)
			e.saveMu.Unlock()
			e.showOverview(w, r, chat)
		case "stop":
			e.shortcutMu.Lock()
			if e.install.done != nil {
				e.shortcutMu.Unlock()
				reply(w, http.StatusConflict, response{Error: extensionBusy})
				return
			}
			e.service.dumpEdit.Lock()
			e.service.mu.Lock()
			e.service.closing.Store(true)
			e.service.mu.Unlock()
			e.service.dumpEdit.Unlock()
			e.shortcutMu.Unlock()
			// An admitted Designer build can outlast the editor's normal write deadline.
			if e.service.project.SharedWrite {
				_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
			}
			e.service.close()
			result := response{Stopped: true}
			if ownerDiagnostics {
				result.DiagnosticsWarning = e.service.diagnosticsCloseIssue
			}
			reply(w, http.StatusOK, result)
			_ = http.NewResponseController(w).Flush()
			e.stop()
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func tabCSRF(key, tab string) string {
	return locator{Key: key}.sign("editor-tab-csrf " + tab)
}

func serveAsset(w http.ResponseWriter, name, mediaType string) {
	data, shared := configureui.Asset(name)
	if !shared {
		data, _ = assets.ReadFile(name)
	}
	w.Header().Set("Content-Type", mediaType)
	w.Write(data)
}

const invalidServiceAddress = "Укажите полный адрес сервиса 1С, включая http:// или https://. Логин и пароль вводятся в отдельные поля."

type statusView struct {
	Summary, Version, Timing, Tone string
}

type pageView struct {
	configureui.Page
	Connection         profile.Connection
	ProductVersion     string
	Windows            bool
	Error              string
	Overview           overview
	ChatClient         string
	ChatSource         MarketplaceSource
	Shortcut           bool
	ShortcutLocation   string
	ShortcutOpening    bool
	ShortcutUpdate     bool
	ShortcutUpdateText string
	ClientChangeNotice string
	CodexSwitch        bool
	ClaudeCutover      bool
	ClaudeRecovery     bool
	ExtensionTab       string
	ExtensionOperation *extensionOperation
	ExtensionPlatform  extensionPlatformView
	CanChooseFolder    bool
	FirstChat          bool
	Section            string
	ChatRoute          bool
	Dump               dumpView
	Diagnostics        *diagnosticsView
	EPFOptions         *profile.EPFOptions
	Project            *projectView
}

func (v pageView) HTTPFields() configureui.HTTPConnectionFields {
	return configureui.HTTPConnectionFields{
		Base:           v.Connection.Base,
		User:           v.Connection.User,
		HasPassword:    v.Connection.Password != "",
		TimeoutSeconds: v.Connection.TimeoutSeconds,
		MaxResponseMiB: v.Connection.MaxResponseMiB,
	}
}

type releaseLinks struct {
	Page, Downloads string
}

func (p pageView) ReleaseLinks() releaseLinks {
	const root = "https://github.com/feenlace/mcp-1c/releases"
	if releaseTag.MatchString(p.ProductVersion) {
		return releaseLinks{root + "/tag/" + p.ProductVersion, root + "/download/" + p.ProductVersion}
	}
	return releaseLinks{root + "/latest", root + "/latest/download"}
}

func firstChatPlatform(goos string) bool {
	return goos == "darwin" || goos == "linux" || goos == "windows"
}

func (e *editor) firstChatAllowed(chat chatEntry) bool {
	return firstChatPlatform(runtime.GOOS) && e.ownerDiagnostics(chat)
}

func (e *editor) page(w http.ResponseWriter, r *http.Request, chat chatEntry, csrf, section string, chatRoute bool) {
	firstChat := e.firstChatAllowed(chat)
	if section == "start" && !firstChat {
		http.NotFound(w, r)
		return
	}
	if section == "" {
		section = "connection"
		if firstChat {
			section = "start"
		}
	}
	p, view, err := e.currentView(r.Context())
	update, updateText := e.shortcutUpdateView(chat)
	ownerDiagnostics := e.ownerDiagnostics(chat)
	platformPath, platformVersion, _ := installer.AvailableInstallPlatform()
	data := pageView{
		Page:               configureui.Page{Edition: "Открытая", CSRF: csrf},
		Connection:         p,
		ProductVersion:     e.version,
		Windows:            runtime.GOOS == "windows",
		Overview:           view,
		ChatClient:         chat.Client,
		ChatSource:         chat.Source,
		Shortcut:           chat.Package.valid(),
		ShortcutLocation:   installedShortcut(e.store.Directory),
		ShortcutOpening:    ownerDiagnostics && chat.ShortcutOpened && chat.ShortcutPin.valid() && !chat.shortcutConfirmed,
		ShortcutUpdate:     update,
		ShortcutUpdateText: updateText,
		CodexSwitch:        chat.CodexPackageVersion != "",
		ClaudeCutover:      e.showClaudeCutover(chat),
		ExtensionTab:       rand.Text(),
		ExtensionOperation: e.extensionStatus().forViewer(ownerDiagnostics),
		ExtensionPlatform:  extensionPlatformView{Path: platformPath, Version: platformVersion},
		CanChooseFolder:    ownerDiagnostics,
		FirstChat:          firstChat,
		Section:            section,
		ChatRoute:          chatRoute,
		Dump:               e.service.dumpView(ownerDiagnostics),
	}
	if ownerDiagnostics {
		diagnostics := e.diagnosticsView()
		data.Diagnostics = &diagnostics
		options := e.service.epfOptionsView()
		data.EPFOptions = &options
		savedProject, err := e.store.ReadProject(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		project := e.service.projectView(savedProject)
		data.Project = &project
	}
	data.ClaudeRecovery = chat.ShortcutPin.valid() && data.ClaudeCutover
	if chat.Package.valid() {
		data.ClientChangeNotice = marketplaceClientChangeNotice
	}
	switch {
	case errors.Is(err, onec.ErrPublicationURL):
		data.Error = invalidServiceAddress
	case err != nil && !errors.Is(err, profile.ErrMissing):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	data.Theme, err = e.store.Theme(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	configureui.WriteHTML(w, func(out io.Writer) error { return settingsPage.Execute(out, data) })
}

func (e *editor) currentView(ctx context.Context) (profile.Connection, overview, error) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	p, err := e.store.ReadEditor(ctx)
	view := e.service.overview(p)
	view.SavedUnavailable = errors.Is(err, onec.ErrPublicationURL)
	return p, view, err
}

func (e *editor) showOverview(w http.ResponseWriter, r *http.Request, chat chatEntry) {
	_, view, err := e.currentView(r.Context())
	if err != nil && !errors.Is(err, profile.ErrMissing) && !errors.Is(err, onec.ErrPublicationURL) {
		storeError(w, err)
		return
	}
	_, status := e.shortcutUpdateView(chat)
	ownerDiagnostics := e.ownerDiagnostics(chat)
	result := response{Overview: &view, ShortcutUpdateText: status, ExtensionOperation: e.extensionStatus().forViewer(ownerDiagnostics)}
	if ownerDiagnostics {
		options := e.service.epfOptionsView()
		result.EPFOptions = &options
	}
	reply(w, http.StatusOK, result)
}

type savedView struct {
	Name, Base  string
	Revision    int64
	HasPassword bool
}

type response struct {
	Stopped               bool                 `json:",omitempty"`
	InvalidBase           bool                 `json:",omitempty"`
	Error                 string               `json:",omitempty"`
	DiagnosticsWarning    string               `json:",omitempty"`
	FieldErrors           map[string]string    `json:",omitempty"`
	Connection            *savedView           `json:",omitempty"`
	Status                *statusView          `json:",omitempty"`
	Theme                 string               `json:",omitempty"`
	Overview              *overview            `json:",omitempty"`
	Registration          *registrationView    `json:",omitempty"`
	ClaudeCutover         string               `json:",omitempty"`
	PairingCode           *codeView            `json:",omitempty"`
	EPFOptions            *profile.EPFOptions  `json:",omitempty"`
	Project               *projectView         `json:",omitempty"`
	ProjectSource         *dump.ExternalSource `json:",omitempty"`
	StdioOptions          *stdioExportOptions  `json:",omitempty"`
	StdioExport           *stdioExportView     `json:",omitempty"`
	ShortcutLocation      string               `json:",omitempty"`
	ShortcutUpdateText    string               `json:",omitempty"`
	ShortcutUpdateAllowed *bool                `json:",omitempty"`
	ExtensionPreview      *extensionPreview    `json:",omitempty"`
	ExtensionOperation    *extensionOperation  `json:",omitempty"`
	FolderChoice          *folderChoice        `json:",omitempty"`
	Started               bool                 `json:",omitempty"`
	SavedCheck            bool                 `json:",omitempty"`
}

func reply(w http.ResponseWriter, code int, v response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (e *editor) theme(w http.ResponseWriter, r *http.Request) {
	theme := r.PostForm.Get("theme")
	if theme != "light" && theme != "dark" {
		reply(w, http.StatusBadRequest, response{Error: "Выберите светлую или тёмную тему"})
		return
	}
	if err := e.store.SetTheme(r.Context(), theme); err != nil {
		storeError(w, err)
		return
	}
	reply(w, http.StatusOK, response{Theme: theme})
}

func storeError(w http.ResponseWriter, err error) {
	code := http.StatusServiceUnavailable
	if errors.Is(err, profile.ErrConflict) {
		code = http.StatusConflict
	}
	reply(w, code, response{Error: err.Error()})
}

func invalidField(w http.ResponseWriter, field, message string) {
	reply(w, http.StatusBadRequest, response{Error: message, FieldErrors: map[string]string{field: message}})
}

func (e *editor) connection(w http.ResponseWriter, r *http.Request, action string, chat chatEntry) {
	raw := r.PostForm.Get("base")
	target, err := onec.PublicationURL(raw)
	if err != nil {
		reply(w, http.StatusBadRequest, response{Error: invalidServiceAddress, InvalidBase: true, FieldErrors: map[string]string{"base": invalidServiceAddress}})
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		reply(w, http.StatusBadRequest, response{Error: "Обновите страницу и повторите действие"})
		return
	}
	timeout, timeoutOK := config.RequestTimeoutSeconds(r.PostForm.Get("timeout"))
	size, sizeOK := config.ResponseSizeMiB(r.PostForm.Get("max-response"))
	if !timeoutOK || !sizeOK {
		fieldErrors := make(map[string]string, 2)
		if !timeoutOK {
			fieldErrors["timeout"] = "Укажите допустимый таймаут в целых секундах"
		}
		if !sizeOK {
			fieldErrors["max-response"] = "Укажите допустимый размер ответа в целых МБ"
		}
		reply(w, http.StatusBadRequest, response{Error: "Укажите допустимые положительные целые значения таймаута и размера ответа", FieldErrors: fieldErrors})
		return
	}
	p := profile.Connection{TimeoutSeconds: int64(timeout / time.Second), MaxResponseMiB: size, Name: strings.TrimSpace(r.PostForm.Get("name")), Base: target.String(),
		User: r.PostForm.Get("user"), Password: r.PostForm.Get("password"), Revision: revision,
		UseInMarketplace: r.PostForm.Get("use-in-marketplace") == "on"}
	if p.Name == "" || len(p.Name) > 480 {
		invalidField(w, "name", "Введите название подключения")
		return
	}
	selectionText := r.PostForm.Get("source-revision")
	var selection uint64
	if action == "probe" && selectionText != "" {
		selection, err = strconv.ParseUint(selectionText, 10, 64)
		if err != nil {
			reply(w, http.StatusBadRequest, response{Error: "Проверьте текущий источник и запустите проверку снова"})
			return
		}
	}
	locked := action == "save" || selectionText != ""
	if locked {
		e.saveMu.Lock()
		defer func() {
			if locked {
				e.saveMu.Unlock()
			}
		}()
	}
	current, err := e.store.Read(r.Context())
	if err != nil && !errors.Is(err, profile.ErrMissing) && !errors.Is(err, onec.ErrPublicationURL) {
		storeError(w, err)
		return
	}
	if current.Revision != revision {
		storeError(w, profile.ErrConflict)
		return
	}
	currentTarget, _ := onec.PublicationURL(current.Base)
	sameAccount := onec.SamePublication(target, currentTarget) && p.User == current.User
	switch {
	case r.PostForm.Get("no-password") == "on":
		if p.Password != "" {
			invalidField(w, "password", "Для подключения без пароля очистите поле пароля")
			return
		}
	case p.Password != "" && p.User == "":
		invalidField(w, "user", "Введите логин или выберите подключение без пароля")
		return
	case p.Password != "":
	case sameAccount:
		p.Password = current.Password
	default:
		invalidField(w, "password", "Введите пароль или выберите подключение без пароля")
		return
	}

	live := makeLive(p)
	if action == "save" {
		// Once the write starts, a closed tab cannot interrupt commit and leave
		// the service on a different revision than the saved profile.
		if e.service.closing.Load() || e.service.ctx.Err() != nil {
			reply(w, http.StatusServiceUnavailable, response{Error: "Настройки закрываются. Откройте их снова и повторите сохранение"})
			return
		}
		p.Revision, err = e.store.SaveFromEditor(context.WithoutCancel(r.Context()), p, chat.ID)
		if err != nil {
			storeError(w, err)
			return
		}
		live.settings = p
		e.service.live.Store(live)
		e.service.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceSourceApply, Outcome: profile.ServiceOK, Transport: "http"})
		view := present(profile.Check{})
		current := e.service.overview(p)
		reply(w, http.StatusOK, response{Connection: &savedView{Name: p.Name, Base: p.Base, Revision: p.Revision, HasPassword: p.Password != ""}, Status: &view, Overview: &current})
		return
	}

	s := e.service
	s.mu.Lock()
	if selectionText != "" && (s.selection != selection || s.serve == nil || s.closing.Load() || s.ctx.Err() != nil) {
		s.mu.Unlock()
		reply(w, http.StatusConflict, response{Error: "Источник данных изменился или служба недоступна. Запустите проверку вручную"})
		return
	}
	if s.source == sourceOffline {
		s.mu.Unlock()
		reply(w, http.StatusConflict, response{Error: "Запросы к базе выключены. Вернитесь к сохранённой базе или выберите выгрузку и HTTP"})
		return
	}
	call := &sourceCall{selection: s.selection}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	s.liveCalls[call] = cancel
	s.mu.Unlock()
	if locked {
		e.saveMu.Unlock()
		locked = false
	}
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.liveCalls, call)
		s.mu.Unlock()
	}()
	start := time.Now()
	passport, _ := tools.ReadEnvironmentPassport(ctx, live.client, tools.PassportContext{Mode: tools.ModeLive, Transport: "http"})
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	s.mu.Lock()
	stale := s.selection != call.selection || s.closing.Load()
	s.mu.Unlock()
	if stale {
		reply(w, http.StatusConflict, response{Error: "Источник данных изменился. Повторите проверку"})
		return
	}
	check := profile.Check{Status: passport.ConfigurationStatus.Status, VersionStatus: passport.VersionStatus.Status,
		Name: passport.ConfigurationName, Version: passport.ExtensionVersion,
		Time: time.Now().Unix(), Millis: time.Since(start).Milliseconds()}
	if check.Status == "available" && (passport.ConfigurationStatus.Source != "live_configuration" || passport.ConfigurationName == "") {
		check.Status = "unavailable"
	}
	recorded := false
	if sameAccount && p.Name == current.Name && p.Password == current.Password &&
		p.TimeoutSeconds == current.TimeoutSeconds && p.MaxResponseMiB == current.MaxResponseMiB && p.UseInMarketplace == current.UseInMarketplace {
		if err := e.store.RecordCheck(r.Context(), p, check); err != nil {
			storeError(w, err)
			return
		}
		recorded = true
	}
	outcome := profile.ServiceOK
	if check.Status != "available" {
		outcome = profile.ServiceFailed
	}
	e.service.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceSourceApply, Outcome: outcome, Transport: "http", Millis: check.Millis})
	view := present(check)
	result := response{Status: &view}
	if recorded {
		current.Check = check
		v := s.overview(current)
		result.Overview = &v
		result.SavedCheck = check.Status == "available" && e.firstChatAllowed(chat) &&
			v.Source == sourceHTTP && v.SourceRevision == call.selection && v.SettingsMatch && v.CheckRevision == p.Revision
	}
	reply(w, http.StatusOK, result)
}

func present(c profile.Check) statusView {
	s := presentCheck(c)
	if s.Tone == "success" && c.Name != "" {
		s.Summary += " (" + c.Name + ")"
	}
	return s
}

func presentCheck(c profile.Check) statusView {
	if c.Status == "" {
		return statusView{Summary: "Не проверено"}
	}
	s := statusView{Summary: probeMessage(c.Status), Tone: "error"}
	if c.Status == "available" {
		s.Summary = "Связь с 1С подтверждена"
		s.Tone = "success"
	}
	if c.VersionStatus == "available" {
		if c.Version != "" {
			s.Version = "Расширение " + c.Version
			if c.Status == "available" {
				switch config.CheckExtensionVersion(c.Version) {
				case config.ExtensionTooOld:
					s.Version += " устарело. Можно продолжить, но часть инструментов может не работать. Минимальная версия — " + config.MinimumExtensionVersion + "."
				case config.ExtensionBeforeReportSchema:
					s.Version += ". Для просмотра деталей схемы отчёта обновите HTTP-обработчик до версии " + config.ReportSchemaExtensionVersion + "."
				}
			}
		}
	} else if c.VersionStatus != "" {
		reason := probeMessage(c.VersionStatus)
		if reason == s.Summary {
			s.Summary = "Конфигурация и версия расширения не проверены. " + reason
		} else {
			s.Version = "Версия расширения не проверена. " + reason
		}
	}
	s.Timing = fmt.Sprintf("%s, %d мс", time.Unix(c.Time, 0).Format("02.01.2006 15:04:05"), c.Millis)
	return s
}

func probeMessage(code string) string {
	switch code {
	case "publication_redirect":
		return onec.ErrPublicationRedirect.Error()
	case "denied":
		return "Доступ отклонён. Проверьте логин, пароль и права на чтение"
	case "timeout", "cancelled":
		return "1С не ответила вовремя. Повторите проверку, когда база доступна"
	case "unsupported":
		return "Метод не найден. Проверьте адрес публикации и установленное расширение"
	default:
		return "Не удалось прочитать 1С. Проверьте адрес публикации и доступность базы"
	}
}
