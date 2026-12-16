package configure

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
)

var (
	errEPFExpertOwner = errors.New("Чтобы запустить EPF с кодом в файле, откройте настройки через mcp-1c configure на этом компьютере")
	errEPFCodeFile    = errors.New("Не удалось открыть файл кода EPF. Выберите отдельный файл в папке, доступной только вам. Проверьте, что файл не занят другой службой")
	errEPFPort        = errors.New("Не удалось открыть выбранный порт EPF. Освободите порт или укажите другой")
)

func expertEPFConnection(options profile.EPFOptions) (epf.Connection, error) {
	if options.Port < 1 || options.Port > 65535 {
		return epf.Connection{}, inputError{"port", errors.New("Укажите порт EPF от 1 до 65535")}
	}
	if !filepath.IsAbs(options.CodeFile) {
		return epf.Connection{}, inputError{"code-file", errors.New("Укажите абсолютный путь к выделенному файлу кода")}
	}
	if info, err := os.Lstat(options.CodeFile); (err == nil && !info.Mode().IsRegular()) || (err != nil && !os.IsNotExist(err)) {
		return epf.Connection{}, inputError{"code-file", errEPFCodeFile}
	}
	if options.Name != "" && !epf.ValidName(options.Name) {
		return epf.Connection{}, inputError{"name", errors.New("Проверьте имя EPF, путь к файлу и origin веб-клиента. Origin допускает HTTPS или локальный HTTP")}
	}
	prefix := ""
	if options.Name != "" {
		prefix = options.Name + "="
	}
	var origins epf.ConnectionFlags
	if options.WebOrigin != "" {
		origins = epf.ConnectionFlags{prefix + options.WebOrigin}
	}
	connections, err := epf.Connections(epf.ConnectionFlags{prefix + "127.0.0.1:" + strconv.Itoa(options.Port)},
		epf.ConnectionFlags{prefix + options.CodeFile}, origins)
	if err != nil {
		message := errors.New("Проверьте имя EPF, путь к файлу и origin веб-клиента. Origin допускает HTTPS или локальный HTTP")
		var origin epf.WebOriginError
		if errors.As(err, &origin) {
			return epf.Connection{}, inputError{"web-origin", message}
		}
		var codeFile epf.CodeFileError
		if errors.As(err, &codeFile) {
			return epf.Connection{}, inputError{"code-file", message}
		}
		return epf.Connection{}, message
	}
	return connections[0], nil
}

func parseEPFOptions(r *http.Request) (profile.EPFOptions, error) {
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		return profile.EPFOptions{}, profile.ErrConflict
	}
	options := profile.EPFOptions{Mode: r.PostForm.Get("mode"), Revision: revision}
	if raw := strings.TrimSpace(r.PostForm.Get("timeout")); raw != "" {
		if _, ok := config.RequestTimeoutSeconds(raw); !ok {
			return options, inputError{"timeout", errors.New("Укажите допустимое число целых секунд ожидания EPF")}
		}
		options.TimeoutSeconds, _ = strconv.ParseInt(raw, 10, 64)
	}
	if raw := strings.TrimSpace(r.PostForm.Get("max-response")); raw != "" {
		size, ok := config.ResponseSizeMiB(raw)
		if !ok {
			return options, inputError{"max-response", errors.New("Укажите допустимый целый предел ответа в МБ")}
		}
		options.MaxResponseMiB = size
	}
	switch options.Mode {
	case profile.EPFAutomatic:
	case profile.EPFFile:
		options.Port, _ = strconv.Atoi(r.PostForm.Get("port"))
		options.Name = strings.TrimSpace(r.PostForm.Get("name"))
		options.CodeFile = r.PostForm.Get("code-file")
		options.WebOrigin = strings.TrimSpace(r.PostForm.Get("web-origin"))
		if _, err := expertEPFConnection(options); err != nil {
			return options, err
		}
	default:
		return options, errors.New("Выберите режим подключения EPF")
	}
	return options, nil
}

// Caller holds mu. An attached chat may keep using a file-backed bridge already
// opened by the owner, but it does not authorize opening the code file.
func (s *service) mayStartEPFLocked(owner bool) bool {
	return owner || s.epfOptions.Mode != profile.EPFFile
}

func (s *service) applyEPFOptions(ctx context.Context, store *profile.Store, options profile.EPFOptions, restart bool) error {
	s.dumpEdit.Lock()
	defer s.dumpEdit.Unlock()
	s.mu.Lock()
	active := s.source == sourceEPF
	if s.closing.Load() || s.ctx.Err() != nil || (active && s.serve == nil) || s.cliEPF {
		s.mu.Unlock()
		return errServiceUnavailable
	}
	if options.Revision != s.epfOptions.Revision || active != restart {
		s.mu.Unlock()
		return profile.ErrConflict
	}
	if pending := s.dumpRunning; pending != nil && (pending.action == "apply" || pending.action == "restore" || pending.action == "cache") {
		s.mu.Unlock()
		return errDumpBusy
	}
	if active {
		s.fenceLiveCalls()
		s.closeBridge()
		s.epfIssue = "EPF перезапускается"
	}
	s.mu.Unlock()

	var bridge *guiBridge
	var err error
	if active {
		bridge, err = s.prepareBridge(options)
	}
	if err == nil && s.ctx.Err() != nil {
		err = errServiceUnavailable
	}
	if err == nil {
		options.Revision, err = store.SaveEPFOptions(ctx, options)
	}
	if err != nil {
		if bridge != nil {
			bridge.stop()
		}
		if active {
			s.mu.Lock()
			s.epfIssue = err.Error() + ". Сохранены предыдущие параметры. Нажмите «Повторить запуск» для нового сопряжения с ними."
			s.mu.Unlock()
			s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceSourceApply, Outcome: profile.ServiceFailed, Transport: "epf"})
		}
		return err
	}
	s.mu.Lock()
	s.epfOptions = options
	if active {
		s.epf, s.epfIssue = bridge, ""
		s.diagnostics.record(profile.ServiceLogEvent{Kind: profile.ServiceSourceApply, Outcome: profile.ServiceOK, Transport: "epf"})
	}
	s.mu.Unlock()
	return nil
}

func (s *service) epfOptionsView() profile.EPFOptions {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epfOptions
}

func (e *editor) saveEPFOptions(w http.ResponseWriter, r *http.Request) {
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	options, err := parseEPFOptions(r)
	if err != nil {
		if errors.Is(err, profile.ErrConflict) {
			current := e.service.epfOptionsView()
			reply(w, http.StatusConflict, response{Error: err.Error(), EPFOptions: &current})
			return
		}
		reply(w, http.StatusBadRequest, response{Error: err.Error(), FieldErrors: inputErrors(err)})
		return
	}
	var restart bool
	switch r.PostForm.Get("restart") {
	case "true":
		restart = true
	case "false":
	default:
		reply(w, http.StatusBadRequest, response{Error: "Выберите сохранение или перезапуск EPF"})
		return
	}
	ctx := context.WithoutCancel(r.Context())
	err = e.service.applyEPFOptions(ctx, e.store, options, restart)
	current := e.service.epfOptionsView()
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, profile.ErrConflict) || errors.Is(err, errDumpBusy) || errors.Is(err, errServiceUnavailable) {
			status = http.StatusConflict
		}
		reply(w, status, response{Error: err.Error(), EPFOptions: &current})
		return
	}
	p, err := e.store.ReadEditor(ctx)
	if err != nil && !errors.Is(err, profile.ErrMissing) && !errors.Is(err, onec.ErrPublicationURL) {
		storeError(w, err)
		return
	}
	view := e.service.overview(p)
	view.SavedUnavailable = errors.Is(err, onec.ErrPublicationURL)
	reply(w, http.StatusOK, response{EPFOptions: &current, Overview: &view})
}
