package configure

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/nativecheck"
	"github.com/feenlace/mcp-1c/tools"
)

var errProjectRoot = errors.New("Выберите существующую папку проекта и укажите её полный путь")
var errProjectNative = errors.New("Укажите исполняемый файл Конфигуратора, отдельную тестовую файловую базу и существующую папку для файла EPF или ERF вне проекта")
var errProjectHandoff = errors.New("Дождитесь окончания обновления ярлыка и повторите запись в проект")
var errProjectWriteActive = errors.New("Дождитесь окончания записи в проект и повторите обновление ярлыка")

type projectView struct {
	Saved, Active    profile.ProjectSettings
	Running, Pending bool
	Issue            string
}

func sharedProjectSettings(saved profile.ProjectSettings) profile.ProjectSettings {
	if !saved.SharedWrite {
		return profile.ProjectSettings{}
	}
	active := profile.ProjectSettings{Root: saved.Root, SharedWrite: true, SharedBuild: saved.SharedBuild}
	if saved.SharedBuild {
		active.Platform, active.FileDB, active.OutputRoot = saved.Platform, saved.FileDB, saved.OutputRoot
	}
	return active
}

func validProjectRoot(path string) bool {
	return filepath.IsAbs(path) && tools.ValidateProjectRoot(path) == nil
}

func effectiveProject(saved profile.ProjectSettings) (profile.ProjectSettings, string) {
	active := sharedProjectSettings(saved)
	if active.SharedWrite && !validProjectRoot(active.Root) {
		return profile.ProjectSettings{}, errProjectRoot.Error()
	}
	if active.SharedBuild && nativecheck.ValidateExternalConfig(active.Root, active.Platform, active.FileDB, active.OutputRoot) != nil {
		active.SharedBuild = false
		return sharedProjectSettings(active), errProjectNative.Error()
	}
	return active, ""
}

func projectHelpCheck(active profile.ProjectSettings) *tools.HelpCheckConfig {
	if !active.SharedBuild {
		return nil
	}
	return &tools.HelpCheckConfig{PlatformExecutable: active.Platform, TargetFileDatabase: active.FileDB, OutputRoot: active.OutputRoot}
}

func readProjectForm(r *http.Request, saved profile.ProjectSettings) (profile.ProjectSettings, error) {
	get := func(name string) string {
		value := r.PostForm.Get(name)
		if filepath.IsAbs(value) {
			value = filepath.Clean(value)
		}
		return value
	}
	settings := profile.ProjectSettings{
		Root: get("root"), Platform: get("platform"), FileDB: get("file-db"), OutputRoot: get("output"), Revision: saved.Revision,
	}
	// An unchanged checkbox may retain consent only for the same target.
	write, build := r.PostForm.Get("shared-write"), r.PostForm.Get("shared-build")
	sameRoot := settings.Root == saved.Root
	sameBuild := sameRoot && settings.Platform == saved.Platform && settings.FileDB == saved.FileDB && settings.OutputRoot == saved.OutputRoot
	settings.SharedWrite = write == "enable" || write == "on" && saved.SharedWrite && sameRoot
	settings.SharedBuild = build == "enable" || build == "on" && saved.SharedBuild && sameBuild && settings.SharedWrite
	hasNativePaths := settings.Platform != "" || settings.FileDB != "" || settings.OutputRoot != ""
	validateNative := build == "enable" || hasNativePaths && !sameBuild
	if (settings.Root != "" || settings.SharedWrite) && (!sameRoot || write == "enable" || validateNative) && !validProjectRoot(settings.Root) {
		return settings, inputError{"root", errProjectRoot}
	}
	if settings.SharedBuild && !settings.SharedWrite {
		return settings, errors.New("Чтобы разрешить сборку через общую службу, сначала разрешите ей запись в проект")
	}
	if validateNative {
		if !filepath.IsAbs(settings.FileDB) || !filepath.IsAbs(settings.OutputRoot) ||
			nativecheck.ValidateExternalConfig(settings.Root, settings.Platform, settings.FileDB, settings.OutputRoot) != nil {
			return settings, inputError{"native", errProjectNative}
		}
	}
	return settings, nil
}

func (s *service) beginProjectWrite() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing.Load() || s.ctx.Err() != nil {
		return errServiceUnavailable
	}
	if s.projectHandoff {
		return errProjectHandoff
	}
	if s.projectWriteCount == 0 {
		s.projectIdle = make(chan struct{})
	}
	s.projectWriteCount++
	return nil
}

func (s *service) endProjectWrite() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projectWriteCount--
	if s.projectWriteCount == 0 {
		close(s.projectIdle)
		s.projectIdle = nil
	}
}

// Shortcut preparation keeps the current owner if any admitted write is still active.
func (s *service) reserveProjectHandoff() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing.Load() || s.ctx.Err() != nil {
		return errServiceUnavailable
	}
	if s.projectWriteCount != 0 {
		return errProjectWriteActive
	}
	s.projectHandoff = true
	return nil
}

func (s *service) releaseProjectHandoff() {
	s.mu.Lock()
	s.projectHandoff = false
	s.mu.Unlock()
}

func (s *service) projectView(saved profile.ProjectSettings) projectView {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := projectView{Saved: saved, Issue: s.projectIssue, Running: s.serve != nil && !s.closing.Load()}
	if view.Running {
		view.Active = s.project
	}
	view.Pending = sharedProjectSettings(saved) != view.Active
	return view
}

func (e *editor) readProject(w http.ResponseWriter, r *http.Request) {
	saved, err := e.store.ReadProject(r.Context())
	if err != nil {
		storeError(w, err)
		return
	}
	view := e.service.projectView(saved)
	reply(w, http.StatusOK, response{Project: &view})
}

func (e *editor) projectAction(w http.ResponseWriter, r *http.Request, action string) {
	if action == "project-options" {
		e.saveMu.Lock()
		defer e.saveMu.Unlock()
	}
	saved, err := e.store.ReadProject(r.Context())
	if err != nil {
		storeError(w, err)
		return
	}
	view := e.service.projectView(saved)
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision != saved.Revision {
		reply(w, http.StatusConflict, response{Project: &view, Error: profile.ErrConflict.Error()})
		return
	}
	if e.service.closing.Load() || e.service.ctx.Err() != nil {
		storeError(w, errServiceUnavailable)
		return
	}
	if action == "project-inspect" {
		source, err := dump.InspectExternalSource(r.Context(), saved.Root, r.PostForm.Get("manifest"))
		if err != nil {
			message := "Проверьте относительный путь к XML-файлу обработки или отчёта и комплект исходников в сохранённой папке проекта"
			reply(w, http.StatusBadRequest, response{Error: message, FieldErrors: map[string]string{"manifest": message}})
			return
		}
		reply(w, http.StatusOK, response{ProjectSource: &source})
		return
	}
	settings, err := readProjectForm(r, saved)
	if err != nil {
		reply(w, http.StatusBadRequest, response{Error: err.Error(), FieldErrors: inputErrors(err)})
		return
	}
	settings.Revision, err = e.store.SaveProject(context.WithoutCancel(r.Context()), settings)
	if err != nil {
		storeError(w, err)
		return
	}
	view = e.service.projectView(settings)
	reply(w, http.StatusOK, response{Project: &view})
}
