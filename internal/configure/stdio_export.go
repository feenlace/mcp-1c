package configure

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/config"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/nativecheck"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/pelletier/go-toml/v2"
)

type stdioEntry struct {
	Command string   `json:"command" toml:"command"`
	Args    []string `json:"args" toml:"args"`
}

type stdioHTTPView struct{ Name, Base string }

type stdioExportView struct {
	Config, Instructions string
	HTTP                 *stdioHTTPView `json:",omitempty"`
}

type stdioExportOptions struct {
	DumpPath, CacheRoot, ProjectRoot              string
	ProjectPlatform, ProjectFileDB, ProjectOutput string
	DumpRevision, ProjectRevision                 int64
	DumpUnavailable, NativeConfigured             bool
	HTTP                                          *stdioHTTPView `json:",omitempty"`
}

type claudeStdioEntry struct {
	Type string `json:"type"`
	stdioEntry
}

func (entry stdioEntry) render(kind, name string) (stdioExportView, error) {
	switch kind {
	case "codex":
		data, err := toml.Marshal(entry)
		return stdioExportView{Config: "[mcp_servers." + name + "]\n" + string(data),
			Instructions: "Добавьте блок в config.toml Codex. Выберите свободное имя, сохраните соседние записи и запустите новый сеанс Codex."}, err
	case "claude":
		// Claude Code expands ${...} after parsing its JSON strings.
		for _, value := range append([]string{entry.Command}, entry.Args...) {
			if strings.Contains(value, "${") {
				return stdioExportView{}, errors.New("Для путей с выражениями ${...} выберите формат Codex. Claude Code подставляет в них переменные")
			}
		}
		data, err := json.MarshalIndent(struct {
			Servers map[string]claudeStdioEntry `json:"mcpServers"`
		}{Servers: map[string]claudeStdioEntry{name: {Type: "stdio", stdioEntry: entry}}}, "", "  ")
		return stdioExportView{Config: string(data),
			Instructions: "Сохраните запись в .mcp.json проекта Claude Code. Если файл уже есть, добавьте только новый элемент в mcpServers. Откройте новый сеанс этого проекта и подтвердите подключение."}, err
	default:
		return stdioExportView{}, errors.New("Выберите формат Codex или Claude Code")
	}
}

func (s *service) stdioDumpChoice() (profile.DumpSettings, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	choice := s.dumpChoice
	if choice.DeepScan == 0 {
		choice.DeepScan = dump.DefaultExtensionDeepScanLimit
	}
	return choice, s.dumpRestoreFailed
}

func stdioCacheRoot(choice string) (string, error) {
	root, err := serviceCacheRoot(choice)
	if err != nil {
		return "", errors.New("Не удалось определить полный путь к общему кешу. Выберите папку кеша в настройках службы")
	}
	return root, nil
}

func stdioDumpUnavailable(path string, restoreFailed bool) bool {
	if restoreFailed || !filepath.IsAbs(path) {
		return true
	}
	info, err := os.Lstat(path)
	return err != nil || !info.IsDir()
}

func (e *editor) stdioOptions(ctx context.Context) (*stdioExportOptions, error) {
	choice, refused := e.service.stdioDumpChoice()
	cache, err := stdioCacheRoot(choice.CacheRoot)
	if err != nil {
		return nil, err
	}
	project, err := e.store.ReadProject(ctx)
	if err != nil {
		return nil, err
	}
	saved, err := e.store.ReadEditor(ctx)
	var httpView *stdioHTTPView
	switch {
	case err == nil:
		httpView = &stdioHTTPView{saved.Name, saved.Base}
	case !errors.Is(err, profile.ErrMissing) && !errors.Is(err, onec.ErrPublicationURL):
		return nil, err
	}
	return &stdioExportOptions{HTTP: httpView, DumpPath: choice.Path, CacheRoot: cache, DumpRevision: choice.Revision,
		ProjectRoot: project.Root, ProjectRevision: project.Revision,
		ProjectPlatform: project.Platform, ProjectFileDB: project.FileDB, ProjectOutput: project.OutputRoot,
		DumpUnavailable:  choice.Path != "" && stdioDumpUnavailable(choice.Path, refused),
		NativeConfigured: project.Platform != "" && project.FileDB != "" && project.OutputRoot != ""}, nil
}

func (e *editor) showStdioExportOptions(w http.ResponseWriter, r *http.Request) {
	options, err := e.stdioOptions(r.Context())
	if err != nil {
		storeError(w, err)
		return
	}
	reply(w, http.StatusOK, response{StdioOptions: options})
}

func exportRevision(fields url.Values, name string, current int64) bool {
	return fields.Get(name) == strconv.FormatInt(current, 10)
}

func (e *editor) stdioEPFArgs(fields url.Values) ([]string, error) {
	port, _ := strconv.Atoi(fields.Get("epf-port"))
	options := profile.EPFOptions{Mode: profile.EPFFile, Port: port, Name: strings.TrimSpace(fields.Get("epf-name")),
		CodeFile: fields.Get("epf-file"), WebOrigin: strings.TrimSpace(fields.Get("epf-origin"))}
	connection, err := expertEPFConnection(options)
	if err != nil {
		var input inputError
		if errors.As(err, &input) {
			switch input.field {
			case "port":
				input.field = "epf-port"
			case "code-file":
				input.field = "epf-file"
			case "name":
				input.field = "epf-name"
			case "web-origin":
				input.field = "epf-origin"
			}
			return nil, input
		}
		return nil, err
	}
	if info, err := os.Stat(filepath.Dir(options.CodeFile)); err != nil || !info.IsDir() {
		return nil, inputError{"epf-file", errEPFCodeFile}
	}
	s := e.service
	s.mu.Lock()
	mcpPort := s.port
	var activePort int
	var activeFile string
	if s.epf != nil {
		activePort = s.epf.port
		if s.epf.fileCode {
			activeFile = s.epfOptions.CodeFile
		}
	}
	s.mu.Unlock()
	_, editorPort, _ := net.SplitHostPort(e.host)
	if port == activePort || port == mcpPort || strconv.Itoa(port) == editorPort {
		return nil, inputError{"epf-port", errors.New("Выберите для отдельного EPF порт, который не использует эта служба")}
	}
	if activeFile != "" {
		current, currentErr := os.Stat(activeFile)
		selected, selectedErr := os.Stat(options.CodeFile)
		if filepath.Clean(activeFile) == filepath.Clean(options.CodeFile) || currentErr == nil && selectedErr == nil && os.SameFile(current, selected) {
			return nil, inputError{"epf-file", errors.New("Выберите для отдельного EPF другой выделенный файл кода")}
		}
	}
	prefix := ""
	if options.Name != "" {
		prefix = options.Name + "="
	}
	args := []string{"--epf-listen", prefix + connection.Listen, "--epf-token-file", prefix + connection.TokenFile}
	if connection.WebOrigin != "" {
		args = append(args, "--epf-web-origin", prefix+connection.WebOrigin)
	}
	if value := strings.TrimSpace(fields.Get("epf-timeout")); value != "" {
		if _, ok := config.RequestTimeoutSeconds(value); !ok {
			return nil, inputError{"epf-timeout", errors.New("Укажите допустимое число целых секунд ожидания EPF")}
		}
		args = append(args, "--request-timeout", value)
	}
	if value := strings.TrimSpace(fields.Get("epf-response")); value != "" {
		if _, ok := config.ResponseSizeMiB(value); !ok {
			return nil, inputError{"epf-response", errors.New("Укажите допустимый целый предел ответа EPF в МБ")}
		}
		args = append(args, "--max-response-size", value)
	}
	return args, nil
}

func (e *editor) makeStdioExport(ctx context.Context, fields url.Values) (stdioExportView, error) {
	kind, name := fields.Get("client"), fields.Get("name")
	if !clientName.MatchString(name) {
		return stdioExportView{}, inputError{"name", errors.New("Выберите клиент и укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания")}
	}
	if kind != "codex" && kind != "claude" {
		return stdioExportView{}, errors.New("Выберите клиент и укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания")
	}
	choice, refused := e.service.stdioDumpChoice()
	if !exportRevision(fields, "dump-revision", choice.Revision) {
		return stdioExportView{}, profile.ErrConflict
	}
	args := []string{"--stdio", "--no-mcp-env"}
	var httpView *stdioHTTPView
	source := fields.Get("source")
	switch source {
	case sourceHTTP:
		saved, err := e.store.ReadEditor(ctx)
		if err != nil {
			if errors.Is(err, profile.ErrMissing) || errors.Is(err, onec.ErrPublicationURL) {
				return stdioExportView{}, errors.New("Сначала сохраните рабочее HTTP-подключение в разделе «Подключение к 1С»")
			}
			return stdioExportView{}, err
		}
		httpView = &stdioHTTPView{saved.Name, saved.Base}
		args = append(args, "--profile", e.store.Directory)
	case sourceEPF:
		epfArgs, err := e.stdioEPFArgs(fields)
		if err != nil {
			return stdioExportView{}, err
		}
		args = append(args, epfArgs...)
	case sourceOffline:
	default:
		return stdioExportView{}, errors.New("Выберите источник для отдельного клиента")
	}
	useDump := fields.Get("use-dump") == "on"
	if useDump {
		if stdioDumpUnavailable(choice.Path, refused) {
			return stdioExportView{}, errors.New("Сначала подключите доступную папку повторно в разделе «Выгрузка»")
		}
		args = append(args, "--dump", choice.Path, "--extension-deep-scan-limit", strconv.Itoa(choice.DeepScan))
	}
	project := fields.Get("project")
	withNative := fields.Get("native") == "on"
	if project != "write" && withNative {
		return stdioExportView{}, errors.New("Для сборки справки сначала разрешите запись в рабочий проект отдельного клиента")
	}
	switch project {
	case "none":
		if source == sourceOffline && !useDump {
			return stdioExportView{}, errors.New("Для автономного подключения выберите выгрузку или рабочий проект")
		}
	case "read", "write":
		saved, err := e.store.ReadProject(ctx)
		if err != nil {
			return stdioExportView{}, err
		}
		if !exportRevision(fields, "project-revision", saved.Revision) {
			return stdioExportView{}, profile.ErrConflict
		}
		if !validProjectRoot(saved.Root) {
			return stdioExportView{}, errProjectRoot
		}
		args = append(args, "--project-root", saved.Root)
		if withNative {
			if err := nativecheck.ValidateExternalConfig(saved.Root, saved.Platform, saved.FileDB, saved.OutputRoot); err != nil {
				return stdioExportView{}, errProjectNative
			}
			args = append(args, "--native-check-platform", saved.Platform, "--native-check-file-db", saved.FileDB, "--native-check-output-root", saved.OutputRoot)
		}
	default:
		return stdioExportView{}, errors.New("Выберите режим доступа к рабочему проекту")
	}
	if project == "read" || useDump && project == "none" {
		args = append(args, "--project-read-only")
	}
	cache, err := stdioCacheRoot(choice.CacheRoot)
	if err != nil {
		return stdioExportView{}, err
	}
	if cache != "" {
		args = append(args, "--cache-dir", cache)
	}
	if fields.Get("debug") == "on" {
		args = append(args, "--debug")
	}
	switch profile.ServiceLogVerbosity(fields.Get("verbosity")) {
	case profile.ServiceVerbose:
		args = append(args, "--verbose")
	case profile.ServiceQuiet:
		args = append(args, "--quiet")
	case profile.ServiceDefault:
	default:
		return stdioExportView{}, errors.New("Выберите подробность сообщений")
	}
	executable, err := os.Executable()
	if err != nil || !filepath.IsAbs(executable) {
		return stdioExportView{}, errors.New("Не удалось определить путь к работающему MCP. Снова откройте настройки из установленного приложения")
	}
	if info, err := os.Stat(executable); err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		return stdioExportView{}, errors.New("Исполняемый файл MCP больше не доступен. Снова откройте настройки из установленного приложения")
	}
	entry := stdioEntry{Command: executable, Args: args}
	view, err := entry.render(kind, name)
	view.HTTP = httpView
	return view, err
}

func (e *editor) exportStdio(w http.ResponseWriter, r *http.Request) {
	if e.service.closing.Load() || e.service.ctx.Err() != nil {
		storeError(w, errServiceUnavailable)
		return
	}
	view, err := e.makeStdioExport(r.Context(), r.PostForm)
	if err != nil {
		if errors.Is(err, profile.ErrConflict) {
			options, readErr := e.stdioOptions(r.Context())
			if readErr != nil {
				storeError(w, readErr)
				return
			}
			reply(w, http.StatusConflict, response{Error: "Сохранённые пути изменились. Проверьте обновлённые поля и подготовьте запись снова", StdioOptions: options})
			return
		}
		reply(w, http.StatusBadRequest, response{Error: err.Error(), FieldErrors: inputErrors(err)})
		return
	}
	reply(w, http.StatusOK, response{StdioExport: &view})
}
