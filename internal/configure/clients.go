package configure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var clientName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

type registrationView struct {
	Outcome, Message, Command, Details string
	Notice, Instructions               string `json:",omitempty"`
	ConfigPath                         string `json:",omitempty"`
	ProfileKind                        string `json:",omitempty"`
	Removable, Suitable, NameError     bool
	Matched, Absent                    bool
}

type clientRegistrationState struct {
	mu      sync.Mutex
	revoked map[string]struct{}
}

type registration struct {
	kind, name, endpoint, action string
	receiptDir                   string
	service                      *service
	state                        *clientRegistrationState
}

const marketplaceClientChangeNotice = "В этой вкладке можно проверить записи клиентов. Добавление и удаление записей отключено, чтобы сохранить текущее подключение через Marketplace."

func (e *editor) configureClient(w http.ResponseWriter, r *http.Request, chat chatEntry) {
	kind, name, action := r.PostForm.Get("client"), r.PostForm.Get("name"), r.PostForm.Get("action")
	if !clientName.MatchString(name) {
		invalidField(w, "name", "Укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания")
		return
	}
	if (kind != "codex" && kind != "claude") ||
		(action != "status" && action != "add" && action != "remove") {
		reply(w, http.StatusBadRequest, response{Error: "Укажите имя из строчных латинских букв, цифр, дефиса или подчёркивания"})
		return
	}
	marketplace := chat.Package.valid() || kind == "claude" && chat.ShortcutPin.valid() && e.showClaudeCutover(chat)
	if marketplace && action != "status" {
		reply(w, http.StatusForbidden, response{Error: marketplaceClientChangeNotice})
		return
	}
	if action != "status" {
		if err := e.service.beginHandoffWork(); err != nil {
			reply(w, http.StatusServiceUnavailable, response{Error: err.Error()})
			return
		}
		defer e.service.endHandoffWork()
	}
	endpoint, ready := e.service.registrationEndpoint()
	if action == "add" && (!ready || r.PostForm.Get("endpoint") != endpoint) {
		reply(w, http.StatusConflict, response{Error: "Служба недоступна или её адрес изменился. Проверьте состояние службы в этом окне"})
		return
	}
	client := 0
	if kind == "claude" {
		client = 1
	}
	state := &e.registrations[client]
	if !state.mu.TryLock() {
		view := configured("attention", "Настройки клиента заняты. Нажмите «Проверить запись» перед повтором", false)
		reply(w, http.StatusOK, response{Registration: &view})
		return
	}
	defer state.mu.Unlock()
	target := registration{kind: kind, name: name, endpoint: endpoint, action: action, receiptDir: e.store.Directory,
		service: e.service, state: state}
	view := target.runPlatform(r.Context())
	if marketplace || !e.firstChatAllowed(chat) || !target.listenerReady() {
		view.Suitable = false
	}
	if !e.ownerDiagnostics(chat) {
		view.ConfigPath = ""
		view.ProfileKind = ""
	} else if kind == "claude" && view.ConfigPath != "" && view.Instructions != "" {
		view.Instructions = target.claudeManualInstructions("Добавьте в этот файл")
	}
	if marketplace {
		view.Removable = false
		view.Command = ""
		view.Instructions = ""
	}
	reply(w, http.StatusOK, response{Registration: &view})
}

func (r registration) listenerReady() bool {
	endpoint, ready := r.service.registrationEndpoint()
	return ready && endpoint != "" && endpoint == r.endpoint
}

func (r registration) pluginPath() string {
	return "skills/" + r.name + "/.claude-plugin/plugin.json"
}

func (r registration) manifest() []byte {
	return []byte(fmt.Sprintf(`{"name":%q,"mcpServers":{"gui":{"type":"http","url":%q}}}`+"\n", r.name, r.endpoint))
}

func (r registration) failure(client string) string {
	switch r.action {
	case "add":
		return "Не удалось добавить подключение в " + client
	case "remove":
		return "Не удалось удалить подключение из " + client
	default:
		return "Не удалось проверить настройки " + client
	}
}

func (r registration) manual(message, root string) registrationView {
	if r.action == "remove" || !r.listenerReady() {
		return configured("failed", message, false)
	}
	if r.kind == "claude" {
		config, _ := json.MarshalIndent(map[string]map[string]map[string]string{
			"mcpServers": {r.name: {"type": "http", "url": r.endpoint}},
		}, "", "  ")
		return registrationView{Message: message, Outcome: "attention", Command: string(config),
			Instructions: r.claudeManualInstructions("В файле " + root + " добавьте")}
	}
	return registrationView{
		Message: message, Outcome: "attention",
		Instructions: "Добавьте этот блок в личный config.toml, если имя свободно.",
		Command:      fmt.Sprintf("[mcp_servers.%s]\nurl = %q", r.name, r.endpoint),
	}
}

func (r registration) claudeManualInstructions(opening string) string {
	return fmt.Sprintf("%s подключение для всех проектов Claude Code. Если mcpServers уже есть, добавьте только запись «%s» и сохраните остальные настройки. Откройте новый сеанс Claude Code.", opening, r.name)
}

type clientReceipt struct {
	Requested, Root, Content string
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r registration) receiptPrefix() string {
	return "client-" + digest([]byte(r.kind+"\x00user\x00"+r.name)) + "-"
}

func (r registration) receipt(destination string) string {
	return filepath.Join(r.receiptDir, r.receiptPrefix()+digest([]byte(destination))+".receipt")
}

func loadReceipt(path string) (clientReceipt, error) {
	var receipt clientReceipt
	data, err := os.ReadFile(path)
	if err != nil {
		return receipt, err
	}
	return receipt, json.Unmarshal(data, &receipt)
}

func (r registration) receiptMatches(path string, content []byte) (bool, error) {
	if _, pending := r.state.revoked[path]; pending {
		return false, r.revokeReceipt(path)
	}
	actual, err := loadReceipt(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && actual.Content == digest(content), err
}

func recordReceipt(path, requested, root string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(file).Encode(clientReceipt{requested, root, digest(content)})
	return errors.Join(err, file.Close())
}

func (r registration) revokeReceipt(path string) error {
	// Checking the client can invalidate an existing receipt.
	if r.action == "status" && r.service != nil {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			delete(r.state.revoked, path)
			return nil
		}
		if err := r.service.beginHandoffWork(); err != nil {
			return err
		}
		defer r.service.endHandoffWork()
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		if r.state.revoked == nil {
			r.state.revoked = make(map[string]struct{})
		}
		r.state.revoked[path] = struct{}{}
		return err
	}
	delete(r.state.revoked, path)
	return nil
}

func (r registration) revokeMissingRoot(path string) error {
	entries, err := os.ReadDir(r.receiptDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), r.receiptPrefix()) {
			continue
		}
		receiptPath := filepath.Join(r.receiptDir, entry.Name())
		old, err := loadReceipt(receiptPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if old.Requested == path || old.Root == path {
			if err := r.revokeReceipt(receiptPath); err != nil {
				return err
			}
		}
	}
	return nil
}

func receiptUnavailable() registrationView {
	return configured("attention", "Не удалось подтвердить, что запись можно удалить. Нажмите «Проверить запись»", false)
}

func configured(outcome, message string, receipt bool) registrationView {
	return registrationView{Outcome: outcome, Message: message, Removable: receipt}
}

func nameError(view registrationView) registrationView {
	view.NameError = true
	return view
}

func absentRegistration(view registrationView) registrationView {
	view.Absent = true
	return view
}

func suitable(view registrationView) registrationView {
	view.Matched = true
	view.Suitable = true
	return view
}
