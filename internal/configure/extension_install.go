package configure

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/feenlace/mcp-1c/extension"
	"github.com/feenlace/mcp-1c/installer"
	"github.com/feenlace/mcp-1c/internal/profile"
)

type extensionPreview struct {
	Address, PlatformVersion, PlatformPath, BundledVersion, InstalledVersion   string
	Summary, Confirmation, ConfirmLabel, InstalledRole, TargetRole, RoleImpact string
	NextIntent, NextLabel                                                      string
	NextStripRole, CheckFailed                                                 bool
	FieldErrors                                                                map[string]string `json:",omitempty"`
	DiagnosticCode                                                             string            `json:",omitempty"`
}

type extensionPlatformView struct{ Path, Version string }

type extensionOperation struct {
	Revision, StartRevision     uint64
	Address, Action, Summary    string
	Running, Applied, Unchanged bool
	DiagnosticCode              string `json:",omitempty"`
}

func (view *extensionOperation) forViewer(ownerDiagnostics bool) *extensionOperation {
	if view == nil || ownerDiagnostics {
		return view
	}
	public := *view
	public.DiagnosticCode = ""
	return &public
}

type extensionConfirmation struct {
	token  string
	input  [sha256.Size]byte
	target *installer.FirstInstallTarget
}

type extensionInstall struct {
	confirmations map[string]extensionConfirmation
	operation     extensionOperation
	done          chan struct{}
}

const extensionBusy = "Дождитесь результата установки расширения."

const extensionInstallObservationTimeout = 2*installer.FirstInstallPreviewTimeout + 30*time.Second

var extensionConfirmationKey = []byte(rand.Text())

func extensionInputBinding(input installer.FirstInstallInput) [sha256.Size]byte {
	encoded, _ := json.Marshal(input)
	mac := hmac.New(sha256.New, extensionConfirmationKey)
	mac.Write(encoded)
	var binding [sha256.Size]byte
	mac.Sum(binding[:0])
	return binding
}

func (e *editor) extensionAction(w http.ResponseWriter, r *http.Request, action, contextTab string, ownerDiagnostics bool) {
	for name, values := range r.PostForm {
		switch name {
		case "tab", "base-type", "folder", "server", "ref", "db-user", "db-password", "platform", "platform-version", "intent", "strip-default-roles", "confirmation", "invalidate":
			if len(values) == 1 {
				continue
			}
		}
		reply(w, http.StatusBadRequest, response{Error: "Проверьте выбранную базу заново."})
		return
	}
	tab := r.PostForm.Get("tab")
	if len(tab) < 16 || len(tab) > 64 {
		reply(w, http.StatusBadRequest, response{Error: "Снова откройте настройки."})
		return
	}
	key := contextTab + "\x00" + tab
	if action == "extension-check" {
		if token := r.PostForm.Get("invalidate"); token != "" {
			e.invalidateExtensionCheck(key, token)
			reply(w, http.StatusOK, response{})
			return
		}
	}
	input, err := extensionInstallInput(r)
	if err != nil {
		e.invalidateExtensionCheck(key, r.PostForm.Get("confirmation"))
		reply(w, http.StatusBadRequest, response{Error: err.Message, FieldErrors: map[string]string{err.Field: err.Message}})
		return
	}
	if action == "extension-check" {
		// The preview can require four read-only Designer commands before replying.
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(installer.FirstInstallPreviewTimeout + 10*time.Second)); err != nil {
			reply(w, http.StatusServiceUnavailable, response{Error: "Не удалось начать проверку базы. Откройте настройки заново."})
			return
		}
		e.checkExtensionTarget(w, r, key, input, ownerDiagnostics)
		return
	}
	e.confirmExtensionTarget(w, key, r.PostForm.Get("confirmation"), input, ownerDiagnostics)
}

func extensionInstallInput(r *http.Request) (installer.FirstInstallInput, *installer.InvalidFirstInstallInput) {
	form := r.PostForm
	input := installer.FirstInstallInput{
		Folder: form.Get("folder"), Server: form.Get("server"), Ref: form.Get("ref"),
		User: form.Get("db-user"), Password: form.Get("db-password"), Platform: form.Get("platform"), PlatformVersion: form.Get("platform-version"),
	}
	switch form.Get("base-type") {
	case "file":
		if form.Has("server") || form.Has("ref") {
			return input, &installer.InvalidFirstInstallInput{Field: "base-type", Message: "Проверьте тип выбранной базы."}
		}
	case "server":
		if form.Has("folder") {
			return input, &installer.InvalidFirstInstallInput{Field: "base-type", Message: "Проверьте тип выбранной базы."}
		}
		if input.Server == "" {
			return input, &installer.InvalidFirstInstallInput{Field: "server", Message: "Укажите сервер 1С."}
		}
	default:
		return input, &installer.InvalidFirstInstallInput{Field: "base-type", Message: "Выберите тип базы."}
	}
	switch form.Get("intent") {
	case "first":
		input.Intent = installer.InstallFirstIntent
	case "update":
		input.Intent = installer.InstallUpdateIntent
	case "role":
		input.Intent = installer.InstallRoleIntent
	default:
		return input, &installer.InvalidFirstInstallInput{Field: "intent", Message: "Проверьте выбранное действие заново."}
	}
	switch form.Get("strip-default-roles") {
	case "on":
		input.StripDefaultRoles = true
	case "":
	default:
		return input, &installer.InvalidFirstInstallInput{Field: "intent", Message: "Проверьте выбранное объявление основной роли."}
	}
	return input, input.Validate()
}

func (e *editor) invalidateExtensionCheck(key, token string) {
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	if token == "" || e.install.confirmations[key].token == token {
		delete(e.install.confirmations, key)
	}
}

func (e *editor) checkExtensionTarget(w http.ResponseWriter, r *http.Request, key string, input installer.FirstInstallInput, ownerDiagnostics bool) {
	token := rand.Text()
	e.shortcutMu.Lock()
	if e.install.confirmations == nil {
		e.install.confirmations = make(map[string]extensionConfirmation)
	}
	e.install.confirmations[key] = extensionConfirmation{token: token, input: extensionInputBinding(input)}
	e.shortcutMu.Unlock()

	prepared, err := installer.PrepareInstall(r.Context(), input)
	view := extensionInstallPreview(prepared, input.Intent, err)
	e.shortcutMu.Lock()
	current := e.install.confirmations[key]
	if current.token == token {
		if prepared.Target == nil {
			delete(e.install.confirmations, key)
		} else if err == nil {
			current.target = prepared.Target
			e.install.confirmations[key] = current
			view.Confirmation = token
		}
	}
	e.shortcutMu.Unlock()
	writeExtensionPreview(w, view, ownerDiagnostics)
}

func writeExtensionPreview(w http.ResponseWriter, view extensionPreview, ownerDiagnostics bool) {
	if !ownerDiagnostics {
		view.DiagnosticCode = ""
	}
	reply(w, http.StatusOK, response{ExtensionPreview: &view})
}

func extensionInstallPreview(prepared installer.FirstInstallPreview, intent installer.InstallIntent, err error) extensionPreview {
	view := extensionPreview{Address: prepared.DatabaseAddress, PlatformPath: prepared.PlatformPath, PlatformVersion: prepared.PlatformVersion,
		BundledVersion: prepared.BundledVersion, InstalledVersion: prepared.InstalledVersion}
	if err != nil {
		view.CheckFailed = true
		view.Summary = err.Error()
		view.DiagnosticCode = profile.InstallLockDiagnostic(err)
		switch e := err.(type) {
		case installer.InvalidInstallFolder:
			view.FieldErrors = map[string]string{"folder": e.Error()}
		case installer.InvalidFirstInstallInput:
			view.FieldErrors = map[string]string{e.Field: e.Message}
		case *installer.InvalidFirstInstallInput:
			view.FieldErrors = map[string]string{e.Field: e.Message}
		}
		return view
	}
	if prepared.InstalledVersion != "" {
		view.InstalledRole = extensionRoleStatus(prepared.InstalledRoleDeclared)
	}
	if prepared.Unchanged {
		view.Summary = "Расширение уже соответствует выбранному действию. Запись не требуется."
		return view
	}
	if prepared.Target == nil {
		view.Summary = "В базе уже есть распознанное расширение " + prepared.InstalledVersion + ". Если сервис опубликован, воспользуйтесь кнопкой «Проверить без сохранения»."
		if prepared.FirstOnly {
			return view
		}
		switch {
		case prepared.UpdateAvailable:
			view.NextIntent, view.NextLabel = "update", "Проверить обновление до "+prepared.BundledVersion
		case prepared.InstalledVersion != "" && prepared.InstalledVersion == prepared.BundledVersion:
			view.NextIntent, view.NextStripRole = "role", prepared.InstalledRoleDeclared
			view.NextLabel = "Проверить восстановление объявления основной роли"
			if view.NextStripRole {
				view.NextLabel = "Проверить снятие объявления основной роли"
			}
		}
		return view
	}
	view.TargetRole = extensionRoleStatus(prepared.TargetRoleDeclared)
	switch intent {
	case installer.InstallFirstIntent:
		view.ConfirmLabel = "Установить в эту базу"
		view.Summary = "Имя расширения свободно. Установка изменит выбранную базу. Убедитесь, что другие администраторы сейчас не меняют это расширение."
		view.RoleImpact = "При активном расширении основная роль даст доступ к опубликованному сервису обычным пользователям с ролями конфигурации."
		if !prepared.TargetRoleDeclared {
			view.RoleImpact = "Для доступа обычных пользователей к опубликованному сервису выдайте им права в 1С. Если используются профили групп доступа, настройте права через профиль."
		}
	case installer.InstallUpdateIntent:
		view.ConfirmLabel = "Обновить в этой базе"
		view.Summary = "Расширение будет обновлено с " + prepared.InstalledVersion + " до " + prepared.BundledVersion + " с сохранением объявления основной роли."
	case installer.InstallRoleIntent:
		view.ConfirmLabel = "Восстановить объявление основной роли"
		view.Summary = "Будет восстановлено объявление основной роли версии " + prepared.InstalledVersion + "."
		view.RoleImpact = "При активном расширении обычные пользователи с ролями конфигурации снова получат доступ к опубликованному сервису через основную роль."
		if !prepared.TargetRoleDeclared {
			view.ConfirmLabel = "Снять объявление основной роли"
			view.Summary = "Будет снято объявление основной роли версии " + prepared.InstalledVersion + "."
			view.RoleImpact = "Обычные пользователи, получавшие доступ к опубликованному сервису только через основную роль, потеряют этот доступ. Выдайте им права в 1С. Если используются профили групп доступа, настройте права через профиль."
		}
	}
	return view
}

func extensionActionLabel(input installer.FirstInstallInput) string {
	switch input.Intent {
	case installer.InstallUpdateIntent:
		return "Обновление расширения"
	case installer.InstallRoleIntent:
		if input.StripDefaultRoles {
			return "Снятие объявления основной роли"
		}
		return "Восстановление объявления основной роли"
	default:
		return "Первая установка"
	}
}

func extensionRoleStatus(declared bool) string {
	if declared {
		return "Объявлена"
	}
	return "Не объявлена"
}

func (e *editor) confirmExtensionTarget(w http.ResponseWriter, key, token string, input installer.FirstInstallInput, ownerDiagnostics bool) {
	target, view, err := e.claimExtensionInstall(key, token, input)
	if err != nil {
		reply(w, http.StatusConflict, response{Error: err.Error()})
		return
	}
	if target != nil {
		go e.installExtension(target, input)
	}
	reply(w, http.StatusAccepted, response{ExtensionOperation: view.forViewer(ownerDiagnostics), Started: target != nil})
}

func (e *editor) claimExtensionInstall(key, token string, input installer.FirstInstallInput) (*installer.FirstInstallTarget, extensionOperation, error) {
	binding := extensionInputBinding(input)
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	if e.install.done != nil {
		delete(e.install.confirmations, key)
		return nil, e.install.operation, nil
	}
	confirmation := e.install.confirmations[key]
	if confirmation.token == token {
		delete(e.install.confirmations, key)
	}
	switch {
	case e.lifetime.Err() != nil || e.service.closing.Load() || e.shortcutUpdating:
		return nil, extensionOperation{}, errors.New("Дождитесь завершения текущего действия или снова откройте настройки.")
	case confirmation.target == nil || confirmation.token != token || !hmac.Equal(confirmation.input[:], binding[:]):
		return nil, extensionOperation{}, errors.New("Подтверждение устарело. Проверьте выбранную базу заново.")
	}
	clear(e.install.confirmations)
	revision := e.install.operation.Revision + 1
	view := extensionOperation{
		Revision: revision, StartRevision: revision,
		Address: confirmation.target.DatabaseAddress(),
		Action:  extensionActionLabel(input),
		Summary: "Проверяем базу перед установкой.",
		Running: true,
	}
	e.install.operation = view
	e.install.done = make(chan struct{})
	return confirmation.target, view, nil
}

func (e *editor) installExtension(target *installer.FirstInstallTarget, input installer.FirstInstallInput) {
	ctx, cancel := context.WithTimeout(e.lifetime, extensionInstallObservationTimeout)
	defer cancel()
	e.observeExtensionInstall(ctx, input.Intent, func(progress func(installer.InstallStage)) (bool, error) {
		return installer.InstallConfirmed(ctx, extension.Source, target, input, progress)
	})
}

func (e *editor) observeExtensionInstall(ctx context.Context, intent installer.InstallIntent, install func(func(installer.InstallStage)) (bool, error)) {
	e.shortcutMu.Lock()
	owner := e.install.done
	stageSummary := e.install.operation.Summary
	e.shortcutMu.Unlock()
	publish := func(summary string) {
		e.shortcutMu.Lock()
		defer e.shortcutMu.Unlock()
		if e.install.done != owner {
			return
		}
		if summary != "" {
			stageSummary = summary
		}
		e.install.operation.Revision++
		e.install.operation.Summary = stageSummary
		if context.Cause(ctx) == context.DeadlineExceeded {
			e.install.operation.Summary += " Время ожидания истекло. Ждём завершения этого шага. До тех пор новые команды записи не отправляем."
		}
	}
	stopObserver := context.AfterFunc(ctx, func() {
		if context.Cause(ctx) == context.DeadlineExceeded {
			publish("")
		}
	})
	defer stopObserver()
	applied, err := install(func(stage installer.InstallStage) {
		var summary string
		switch stage {
		case installer.InstallLoading:
			summary = "Загружаем расширение в Конфигуратор."
		case installer.InstallApplying:
			summary = "Применяем расширение в базе 1С."
		case installer.InstallRetrying:
			summary = "Конфигуратор отказал из-за режима запуска. Повторяем загрузку без этого свойства."
		default:
			return
		}
		publish(summary)
	})

	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	e.install.operation.Revision++
	e.install.operation.Running = false
	e.install.operation.Applied = applied && err == nil
	e.install.operation.Unchanged = !applied && err == nil
	switch {
	case err != nil:
		e.install.operation.Summary = err.Error()
		e.install.operation.DiagnosticCode = profile.InstallLockDiagnostic(err)
	case !applied:
		e.install.operation.Summary = "Расширение уже соответствует выбору. Запись не выполнялась."
	case intent == installer.InstallUpdateIntent:
		e.install.operation.Summary = "Расширение обновлено. Проверьте связь с опубликованным сервисом 1С."
	case intent == installer.InstallRoleIntent:
		e.install.operation.Summary = "Объявление основной роли изменено. Проверьте доступ пользователей к сервису."
	default:
		e.install.operation.Summary = "Расширение применено. Опубликуйте HTTP-сервис в 1С или попросите об этом администратора 1С. Вставьте адрес сервиса выше и нажмите «Сохранить и проверить»."
	}
	close(e.install.done)
	e.install.done = nil
}

func (e *editor) extensionStatus() *extensionOperation {
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	if e.install.operation.Revision == 0 {
		return nil
	}
	view := e.install.operation
	return &view
}

func (e *editor) waitForExtensionInstall() {
	e.shortcutMu.Lock()
	done := e.install.done
	e.shortcutMu.Unlock()
	if done != nil {
		<-done
	}
}
