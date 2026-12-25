package configure

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/installer"
	"github.com/feenlace/mcp-1c/internal/profile"
)

func TestExtensionLockDiagnosticFollowsOwnerRoutes(t *testing.T) {
	const summary = "не удалось получить блокировку установки"
	const code = "install-lock.create-file.native-5"
	chat := chatEntry{ID: "fixture-chat"}
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	t.Cleanup(s.close)
	e := &editor{service: s, store: dumpTestStore(t), host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole,
		csrf:  "fixture-csrf",
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: chat}}}
	e.install.operation = extensionOperation{Revision: 1, Summary: summary, DiagnosticCode: code}
	e.install.done = make(chan struct{})
	defer close(e.install.done)
	failedPreview := extensionPreview{Summary: summary, CheckFailed: true, DiagnosticCode: code}
	form := url.Values{"tab": {"tab-12345678901234"}, "base-type": {"file"}, "intent": {"first"}, "folder": {"relative"}}
	for _, viewer := range []struct {
		name, prefix, csrf string
		chat               chatEntry
		owner              bool
	}{
		{name: "chat", prefix: "/chat/", csrf: tabCSRF(e.csrf, routeFixtureTab), chat: chat},
		{name: "standalone owner", prefix: "/", csrf: e.csrf, owner: true},
	} {
		t.Run(viewer.name, func(t *testing.T) {
			request := func(method, route string) *http.Request {
				r := httptest.NewRequest(method, "http://"+e.host+viewer.prefix+route, strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("Origin", "http://"+e.host)
				r.Header.Set("X-CSRF-Token", viewer.csrf)
				if !viewer.owner {
					r.Header.Set(settingsTabHeader, routeFixtureTab)
				}
				return r
			}
			assertDiagnostic := func(w *httptest.ResponseRecorder, status int) {
				t.Helper()
				body := w.Body.String()
				if w.Code != status || !strings.Contains(body, summary) ||
					strings.Contains(body, `"DiagnosticCode"`) != viewer.owner || strings.Contains(body, code) != viewer.owner {
					t.Fatalf("unexpected diagnostic visibility or public status: HTTP %d", w.Code)
				}
			}
			w := httptest.NewRecorder()
			e.ServeHTTP(w, request(http.MethodGet, "overview"))
			assertDiagnostic(w, http.StatusOK)
			w = httptest.NewRecorder()
			e.ServeHTTP(w, request(http.MethodPost, "extension-install"))
			assertDiagnostic(w, http.StatusAccepted)

			r := request(http.MethodPost, "extension-check")
			preview := &extensionDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			e.ServeHTTP(preview, r)
			var result response
			if err := json.Unmarshal(preview.Body.Bytes(), &result); err != nil || preview.Code != http.StatusOK ||
				result.ExtensionPreview == nil || !result.ExtensionPreview.CheckFailed || result.ExtensionPreview.DiagnosticCode != "" {
				t.Fatalf("extension-check refused the form or exposed an unrelated error: HTTP %d", preview.Code)
			}
			w = httptest.NewRecorder()
			writeExtensionPreview(w, failedPreview, e.ownerDiagnostics(viewer.chat))
			assertDiagnostic(w, http.StatusOK)
		})
	}
}

func TestExtensionReceiptAndConfirmationAreSharedByOwner(t *testing.T) {
	const host, prefix = "127.0.0.1:8000", "/scope/"
	const tabA, tabB = "tab-A-123456789012", "tab-B-123456789012"
	const folderA, folderB = "/tmp/disposable-a", "/tmp/disposable-b"
	e := &editor{host: host, prefix: prefix, role: standaloneRole, csrf: "csrf", lifetime: t.Context(), service: &service{}}
	a, b := &installer.FirstInstallTarget{}, &installer.FirstInstallTarget{}
	inputA := installer.FirstInstallInput{Folder: folderA, User: "FixtureAdmin", Password: "fixture password"}
	inputB := installer.FirstInstallInput{Folder: folderB}
	checkA := extensionConfirmation{token: "check-a", input: extensionInputBinding(inputA), target: a}
	checkB := extensionConfirmation{token: "check-b", input: extensionInputBinding(inputB), target: b}
	e.install.confirmations = map[string]extensionConfirmation{
		"\x00" + tabA: checkA,
		"\x00" + tabB: checkB,
	}

	for _, change := range []struct{ tab, folder, user, password string }{
		{tabB, folderA, inputA.User, inputA.Password},
		{tabA, folderB, inputA.User, inputA.Password},
		{tabA, folderA, "Reader", inputA.Password},
		{tabA, folderA, inputA.User, "different password"},
	} {
		form := url.Values{"tab": {change.tab}, "base-type": {"file"}, "intent": {"first"}, "folder": {change.folder}, "db-user": {change.user}, "db-password": {change.password}, "confirmation": {"check-a"}}
		if got := extensionRequest(e, "extension-install", form, true, "csrf").Code; got != http.StatusConflict || e.extensionStatus() != nil {
			t.Fatalf("changed tab, folder or credentials claimed installation: HTTP %d", got)
		}
		e.install.confirmations["\x00"+tabA] = checkA
	}
	for _, invalidation := range []struct {
		token string
		want  bool
	}{{"an-older-check", true}, {"check-b", false}} {
		form := url.Values{"tab": {tabB}, "invalidate": {invalidation.token}}
		if got := extensionRequest(e, "extension-check", form, true, "csrf").Code; got != http.StatusOK {
			t.Fatalf("confirmation invalidation: HTTP %d", got)
		}
		if _, exists := e.install.confirmations["\x00"+tabB]; exists != invalidation.want {
			t.Fatalf("invalidation %q affected the wrong confirmation", invalidation.token)
		}
	}
	e.install.confirmations["\x00"+tabB] = checkB
	target, running, err := e.claimExtensionInstall("\x00"+tabA, "check-a", inputA)
	if err != nil || target != a || !running.Running || running.StartRevision != running.Revision || running.Action != "Первая установка" {
		t.Fatalf("initial claim: %v, %v", running, err)
	}
	if running.Summary != "Проверяем базу перед установкой." {
		t.Fatalf("initial operation summary: %q", running.Summary)
	}
	e.install.confirmations["\x00"+tabB] = checkB
	form := url.Values{"tab": {tabB}, "base-type": {"file"}, "intent": {"first"}, "folder": {folderB}, "confirmation": {"check-b"}}
	response := extensionRequest(e, "extension-install", form, true, "csrf")
	var data struct {
		ExtensionOperation *extensionOperation
		Started            bool
	}
	if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &data) != nil ||
		data.Started || data.ExtensionOperation == nil || *data.ExtensionOperation != running {
		t.Fatalf("tab B did not receive A's operation: HTTP %d %s", response.Code, response.Body)
	}
	deniedStop := extensionRequest(e, "stop", nil, true, "csrf")
	var deniedReply struct{ Stopped bool }
	if deniedStop.Code != http.StatusConflict || json.Unmarshal(deniedStop.Body.Bytes(), &deniedReply) != nil || deniedReply.Stopped {
		t.Fatalf("Stop while installer owns the action: HTTP %d, confirmed %t", deniedStop.Code, deniedReply.Stopped)
	}
	if got := extensionRequest(e, "extension-install", form, false, "csrf").Code; got != http.StatusNotFound {
		t.Fatalf("install without a session cookie: HTTP %d", got)
	}
	if got := extensionRequest(e, "extension-install", form, true, "wrong").Code; got != http.StatusForbidden {
		t.Fatalf("install without valid CSRF: HTTP %d", got)
	}
	close(e.install.done)
	e.install.done = nil
	e.install.operation.Running = false
	e.install.operation.Applied = true
	if got := extensionRequest(e, "extension-install", form, true, "csrf").Code; got != http.StatusConflict {
		t.Fatalf("tab B replayed a consumed confirmation after A: HTTP %d", got)
	}
	if receipt := e.extensionStatus(); receipt == nil || !receipt.Applied || receipt.Revision != running.Revision {
		t.Fatal("completed A receipt was lost")
	}
}

func TestInstallationRejectsInvalidInputsAtBothActions(t *testing.T) {
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, csrf: "csrf", lifetime: t.Context(), service: &service{}}
	const tab, folder, marker = "tab-12345678901234", "/tmp/synthetic-ib", "synthetic-field-marker"
	for _, action := range []string{"extension-check", "extension-install"} {
		for _, tc := range []struct{ field, value, wantField string }{
			{"folder", folder + "\r" + marker, "folder"},
			{"folder", folder + "\xff" + marker, "folder"},
			{"folder", folder + "\u2028" + marker, "folder"},
			{"db-user", marker + "\nvalue", "db-user"},
			{"db-user", marker + "\x00value", "db-user"},
			{"db-user", marker + "\u2029value", "db-user"},
			{"db-user", marker + `"value`, "db-user"},
			{"db-password", marker + "\u2028value", "db-password"},
			{"db-password", marker + "\u2029value", "db-password"},
			{"db-password", marker + `"value`, "db-password"},
			{"server", marker, "base-type"},
			{"intent", marker, "intent"},
			{"base-type", marker, "base-type"},
		} {
			form := url.Values{"tab": {tab}, "base-type": {"file"}, "intent": {"first"}, "folder": {folder}, "db-user": {"FixtureAdmin"}}
			form.Set(tc.field, tc.value)
			w := extensionRequest(e, action, form, true, "csrf")
			var data response
			if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &data) != nil ||
				strings.Contains(w.Body.String(), marker) || data.ExtensionPreview != nil || data.ExtensionOperation != nil ||
				(tc.wantField != "" && data.FieldErrors[tc.wantField] == "") || len(e.install.confirmations) != 0 {
				t.Fatalf("%s did not safely reject the %s field: HTTP %d", action, tc.field, w.Code)
			}
		}
	}
}

func TestServerConfirmationCannotBeReusedWithChangedTargetOrAction(t *testing.T) {
	const tab, token = "tab-12345678901234", "check-a"
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, csrf: "csrf", lifetime: t.Context(), service: &service{}}
	base := installer.FirstInstallInput{Server: "Test_Server:25441", Ref: "Учебная База", User: "FixtureAdmin", Password: "fixture password"}
	for _, change := range []struct{ field, value string }{
		{"server", "Test_Server:25442"}, {"ref", "Другая база"}, {"db-user", "Reader"}, {"db-password", "different password"},
		{"intent", "role"}, {"strip-default-roles", "on"}, {"platform-version", "8.3.14"}, {"platform", "/tmp/synthetic-platform"},
	} {
		e.install.confirmations = map[string]extensionConfirmation{
			"\x00" + tab: {token: token, input: extensionInputBinding(base), target: &installer.FirstInstallTarget{}},
		}
		form := url.Values{"tab": {tab}, "confirmation": {token}, "base-type": {"server"}, "intent": {"first"},
			"server": {base.Server}, "ref": {base.Ref}, "db-user": {base.User}, "db-password": {base.Password}}
		form.Set(change.field, change.value)
		w := extensionRequest(e, "extension-install", form, true, "csrf")
		if w.Code != http.StatusConflict || e.extensionStatus() != nil || len(e.install.confirmations) != 0 {
			t.Fatalf("changed %s did not discard the confirmation: HTTP %d", change.field, w.Code)
		}
	}
}

func TestExtensionPreviewOffersOnlyTheActionSupportedByTheSnapshot(t *testing.T) {
	p := installer.FirstInstallPreview{DatabaseAddress: "Test_Server:1541/Учебная База", BundledVersion: "0.4.11", InstalledVersion: "0.4.8", InstalledRoleDeclared: true, UpdateAvailable: true}
	if view := extensionInstallPreview(p, installer.InstallFirstIntent, nil); view.NextIntent != "update" || view.ConfirmLabel != "" {
		t.Fatal("an occupied 0.4.8 preview must offer a new update check")
	}
	p.InstalledVersion, p.UpdateAvailable = "0.4.11", false
	if view := extensionInstallPreview(p, installer.InstallFirstIntent, nil); view.NextIntent != "role" || !view.NextStripRole || view.ConfirmLabel != "" {
		t.Fatal("a recognized 0.4.11 preview must offer its opposite declaration")
	}
	p.Target = &installer.FirstInstallTarget{}
	if view := extensionInstallPreview(p, installer.InstallRoleIntent, nil); view.ConfirmLabel != "Снять объявление основной роли" ||
		view.InstalledRole == view.TargetRole || !strings.Contains(view.RoleImpact, "потеряют этот доступ") || !strings.Contains(view.RoleImpact, "профили групп доступа") {
		t.Fatal("the removal must show both declarations and the access consequence")
	}
	p.InstalledRoleDeclared, p.TargetRoleDeclared = false, true
	if view := extensionInstallPreview(p, installer.InstallRoleIntent, nil); view.ConfirmLabel != "Восстановить объявление основной роли" ||
		!strings.Contains(view.RoleImpact, "с ролями конфигурации снова получат доступ") {
		t.Fatal("restoring the role must show who regains access")
	}
	p.InstalledVersion, p.TargetRoleDeclared = "", false
	if view := extensionInstallPreview(p, installer.InstallFirstIntent, nil); !strings.Contains(view.RoleImpact, "выдайте им права в 1С") ||
		!strings.Contains(view.RoleImpact, "профили групп доступа") {
		t.Fatal("the first install without a default role must show how to grant access")
	}
	if view := extensionInstallPreview(p, installer.InstallRoleIntent, errors.New("Список расширений не подтверждён.")); !view.CheckFailed || view.ConfirmLabel != "" || view.NextIntent != "" {
		t.Fatal("an unknown native outcome exposed an operation")
	}
}

func TestExtensionPreviewOffersUpdateForPreviousBundle(t *testing.T) {
	p := installer.FirstInstallPreview{BundledVersion: "0.4.13", InstalledVersion: "0.4.12", UpdateAvailable: true}
	view := extensionInstallPreview(p, installer.InstallFirstIntent, nil)
	if view.NextIntent != "update" || view.NextLabel != "Проверить обновление до 0.4.13" || view.ConfirmLabel != "" {
		t.Fatalf("expected a new update check for the previous bundle, got %+v", view)
	}
	p.Target = &installer.FirstInstallTarget{}
	view = extensionInstallPreview(p, installer.InstallUpdateIntent, nil)
	if view.ConfirmLabel != "Обновить в этой базе" || view.InstalledRole != "Не объявлена" || view.TargetRole != view.InstalledRole ||
		!strings.Contains(view.Summary, "с 0.4.12 до 0.4.13") || !strings.Contains(view.Summary, "не изменится") {
		t.Fatalf("update confirmation must preserve the undeclared role, got %+v", view)
	}
}

func TestFirstOnlyPreviewDoesNotOfferAnotherWrite(t *testing.T) {
	for _, version := range []string{"0.4.8", "0.4.10", "0.4.11", "0.4.12", "0.4.13"} {
		p := installer.FirstInstallPreview{FirstOnly: true, BundledVersion: "0.4.13", InstalledVersion: version, UpdateAvailable: version != "0.4.13"}
		view := extensionInstallPreview(p, installer.InstallFirstIntent, nil)
		if view.InstalledVersion != version || view.NextIntent != "" || view.ConfirmLabel != "" {
			t.Fatal("an occupied first-install target offered an unsupported action")
		}
	}
}

func TestExtensionReceiptGuidesPublicationOnlyAfterFirstInstall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		intent  installer.InstallIntent
		applied bool
		want    string
	}{
		{"first", installer.InstallFirstIntent, true, "Опубликуйте HTTP-сервис в 1С"},
		{"update", installer.InstallUpdateIntent, true, "Расширение обновлено"},
		{"role", installer.InstallRoleIntent, true, "Объявление основной роли изменено"},
		{"unchanged", installer.InstallFirstIntent, false, "Запись не выполнялась"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &editor{}
			e.install.done = make(chan struct{})
			e.install.operation.Running = true
			e.observeExtensionInstall(t.Context(), tc.intent, func(func(installer.InstallStage)) (bool, error) {
				return tc.applied, nil
			})
			got := e.extensionStatus()
			if got.Running || got.Applied != tc.applied || !strings.Contains(got.Summary, tc.want) {
				t.Fatalf("unexpected receipt: %#v", got)
			}
			if tc.name != "first" && strings.Contains(got.Summary, "Опубликуйте HTTP-сервис в 1С") {
				t.Fatalf("publication guidance leaked into %s", tc.name)
			}
		})
	}
}

func TestExtensionObservationSharesExpiredStageUntilOriginalWorkCompletes(t *testing.T) {
	ctx, expire := context.WithCancelCause(t.Context())
	defer expire(context.Canceled)
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, csrf: "csrf", lifetime: t.Context(), service: &service{}}
	owner := make(chan struct{})
	e.install.done = owner
	const action, address = "Снятие объявления основной роли", "Test_Server:1541/Учебная База"
	e.install.operation = extensionOperation{Revision: 1, StartRevision: 1, Running: true, Action: action, Address: address}
	loaded := make(chan struct{})
	release := make(chan struct{})
	go e.observeExtensionInstall(ctx, installer.InstallRoleIntent, func(progress func(installer.InstallStage)) (bool, error) {
		progress(installer.InstallLoading)
		close(loaded)
		select {
		case <-release:
		case <-t.Context().Done():
		}
		return false, errors.New("Редакторская загрузка подтверждена. Применение остановлено до запуска.")
	})
	<-loaded
	expire(context.DeadlineExceeded)
	var pending *extensionOperation
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		pending = e.extensionStatus()
		if pending.Running && strings.Contains(pending.Summary, "Время ожидания истекло") {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if pending == nil || !pending.Running || pending.Revision <= pending.StartRevision || pending.StartRevision != 1 ||
		!strings.Contains(pending.Summary, "Загружаем расширение в Конфигуратор. Время ожидания истекло") {
		t.Fatal("the active Load did not publish its expired observation")
	}
	for _, tab := range []string{"tab-A-123456789012", "tab-B-123456789012"} {
		w := extensionRequest(e, "extension-install", url.Values{"tab": {tab}, "base-type": {"file"}, "intent": {"first"}}, true, "csrf")
		var data response
		if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &data) != nil || data.Started || data.ExtensionOperation == nil || *data.ExtensionOperation != *pending {
			t.Fatalf("a tab did not receive the active expired receipt: HTTP %d", w.Code)
		}
	}
	close(release)
	select {
	case <-owner:
	case <-time.After(time.Second):
		t.Fatal("the completed original operation did not release its owner")
	}
	if final := e.extensionStatus(); final.Running || final.Applied || final.StartRevision != 1 || final.Action != action || final.Address != address || !strings.Contains(final.Summary, "Применение остановлено до запуска") {
		t.Fatal("the finished operation did not replace the expired observation")
	}
}

func TestOwnerStopAndShortcutUpdatePreventInstallationClaim(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, csrf: "csrf",
		lifetime: ctx, stop: cancel, service: &service{}}
	defer cancel()
	input := installer.FirstInstallInput{Folder: "/tmp/example"}
	e.install.confirmations = map[string]extensionConfirmation{"tab": {token: "valid", input: extensionInputBinding(input), target: &installer.FirstInstallTarget{}}}
	e.shortcutUpdating = true
	if target, _, err := e.claimExtensionInstall("tab", "valid", input); target != nil || err == nil {
		t.Fatal("installation claimed the owner during an update")
	}
	e.install.confirmations["tab"] = extensionConfirmation{token: "valid", input: extensionInputBinding(input), target: &installer.FirstInstallTarget{}}
	e.shortcutUpdating = false
	stoppedOwner := extensionRequest(e, "stop", nil, true, "csrf")
	var stoppedReply struct{ Stopped bool }
	if stoppedOwner.Code != http.StatusOK || json.Unmarshal(stoppedOwner.Body.Bytes(), &stoppedReply) != nil || !stoppedReply.Stopped {
		t.Fatalf("Stop did not confirm the idle owner: HTTP %d, confirmed %t", stoppedOwner.Code, stoppedReply.Stopped)
	}
	if target, _, err := e.claimExtensionInstall("tab", "valid", input); target != nil || err == nil {
		t.Fatal("installation claimed a stopping owner")
	}
}

func extensionRequest(e *editor, action string, form url.Values, owner bool, csrf string) *httptest.ResponseRecorder {
	prefix := "/"
	if !owner {
		prefix = "/chat/"
	}
	r := httptest.NewRequest(http.MethodPost, "http://"+e.host+prefix+action, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://"+e.host)
	r.Header.Set("X-CSRF-Token", csrf)
	w := httptest.NewRecorder()
	e.ServeHTTP(w, r)
	return w
}

func TestOwnerHandoverAndExtensionInstallationExcludeEachOther(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: marketplaceRole,
		lifetime: ctx, stop: cancel, service: &service{source: sourceHTTP},
		entry: entry{key: "synthetic locator key", nonces: make(map[string]int64)}}
	e.install.done = make(chan struct{})
	handover := func() int {
		request := resumeRequest{Operation: handoverDirect, Caller: standaloneRole, Owner: marketplaceRole,
			Nonce: rand.Text(), Expires: time.Now().Add(5 * time.Second).Unix()}
		r := httptest.NewRequest(http.MethodPost, "http://"+e.host+e.prefix+"resume", strings.NewReader(request.message()))
		r.Header.Set("X-MCP-Proof", locator{Key: e.entry.key}.sign("request "+request.message()))
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code
	}
	if got := handover(); got != http.StatusConflict || ctx.Err() != nil {
		t.Fatalf("handover while installer owns the action: HTTP %d", got)
	}
	close(e.install.done)
	e.install.done = nil
	if got := handover(); got != http.StatusOK || ctx.Err() == nil {
		t.Fatalf("handover of idle owner: HTTP %d", got)
	}
	if target, _, err := e.claimExtensionInstall("tab", "old", installer.FirstInstallInput{Folder: "/tmp/file-base"}); target != nil || err == nil {
		t.Fatal("installation claimed an owner after handover")
	}
}

type extensionDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *extensionDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func TestExtensionPreviewExtendsOnlyItsResponseDeadline(t *testing.T) {
	e := &editor{host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole, csrf: "csrf", service: &service{}}
	preview := url.Values{"tab": {"tab-12345678901234"}, "base-type": {"file"}, "intent": {"first"}, "folder": {"relative"}}
	send := func(body url.Values) *extensionDeadlineRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://"+e.host+"/extension-check", strings.NewReader(body.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://"+e.host)
		r.Header.Set("X-CSRF-Token", "csrf")
		w := &extensionDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		e.ServeHTTP(w, r)
		return w
	}
	w := send(preview)
	if w.Code != http.StatusOK || time.Until(w.deadline) < installer.FirstInstallPreviewTimeout {
		t.Fatalf("preview is not covered by its response deadline: HTTP %d", w.Code)
	}
	w = send(url.Values{"tab": {"tab-12345678901234"}, "invalidate": {"unused"}})
	if w.Code != http.StatusOK || !w.deadline.IsZero() {
		t.Fatalf("token invalidation extended the response deadline: HTTP %d", w.Code)
	}
}
