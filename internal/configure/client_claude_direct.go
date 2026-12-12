//go:build darwin || linux || windows

package configure

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

var (
	errClaudeConfigBusy    = errors.New("Claude configuration busy")
	errClaudeConfigChanged = errors.New("Claude configuration changed")
)

type claudeConfigSnapshot struct {
	data     []byte
	id       string
	metadata claudeFileMetadata
}

type claudeTarget struct {
	home, override            string
	requested, path, identity string
	dir                       *os.File
}

func claudeConfigPath(home, override string) (string, error) {
	if !filepath.IsAbs(home) || override != "" && !filepath.IsAbs(override) {
		return "", os.ErrInvalid
	}
	root := override
	if root == "" {
		root = filepath.Join(home, ".claude")
	}
	legacy := filepath.Join(root, ".config.json")
	if _, err := os.Lstat(legacy); err == nil {
		return legacy, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if override == "" {
		return filepath.Join(home, ".claude.json"), nil
	}
	return filepath.Join(root, ".claude.json"), nil
}

func openClaudeTarget(home, override string) (*claudeTarget, error) {
	selected, err := claudeConfigPath(home, override)
	if err != nil {
		return nil, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(selected))
	if err != nil {
		return nil, err
	}
	physicalHome, homeErr := filepath.EvalSymlinks(home)
	dir, err := openClaudeParent(parent, homeErr == nil && parent == physicalHome)
	if err != nil {
		return nil, err
	}
	identity, err := claudeDirectoryIdentity(dir)
	if err != nil {
		dir.Close()
		return nil, err
	}
	return &claudeTarget{home, override, selected, filepath.Join(parent, filepath.Base(selected)), identity, dir}, nil
}

func createClaudeOverride(home, override, requested string) (*claudeTarget, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(override)))
	if err != nil {
		return nil, err
	}
	physicalHome, homeErr := filepath.EvalSymlinks(home)
	dir, err := openClaudeParent(parent, homeErr == nil && parent == physicalHome)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := filepath.Base(override)
	child, err := createClaudeChild(dir, name)
	if err != nil {
		return nil, err
	}
	defer child.Close()
	id, err := claudeDirectoryIdentity(child)
	if err != nil {
		return nil, err
	}
	target, err := openClaudeTarget(home, override)
	if err != nil {
		return nil, err
	}
	if target.identity != id || target.requested != requested {
		target.dir.Close()
		return nil, errClaudeConfigChanged
	}
	return target, nil
}

func (t *claudeTarget) read() (claudeConfigSnapshot, error) {
	return readClaudeFile(t.dir, filepath.Base(t.path), 0)
}

func (t *claudeTarget) busy() error {
	if _, err := os.Lstat(t.path + ".lock"); !os.IsNotExist(err) {
		return errClaudeConfigBusy
	}
	return nil
}

func (t *claudeTarget) active() (*claudeTarget, error) {
	current, err := openClaudeTarget(t.home, t.override)
	if err != nil {
		return nil, errClaudeConfigChanged
	}
	if current.path != t.path || current.identity != t.identity {
		current.dir.Close()
		return nil, errClaudeConfigChanged
	}
	return current, nil
}

func (t *claudeTarget) recheck(before claudeConfigSnapshot) error {
	current, err := t.active()
	if err != nil {
		return err
	}
	defer current.dir.Close()
	found, err := current.read()
	if err != nil || found.id != before.id || found.metadata != before.metadata || !bytes.Equal(found.data, before.data) {
		return errClaudeConfigChanged
	}
	return current.busy()
}

func (t *claudeTarget) commit(before claudeConfigSnapshot, after []byte, authorize func() bool) error {
	stage, err := stageClaudeFile(t.dir, before, after)
	if err != nil {
		return err
	}
	defer stage.close()
	if !authorize() {
		return errClaudeConfigChanged
	}
	if err := t.recheck(before); err != nil {
		return err
	}
	if err := stage.publish(filepath.Base(t.path), before.id != ""); err != nil {
		return err
	}
	current, err := t.active()
	if err != nil {
		return err
	}
	defer current.dir.Close()
	committed, err := current.read()
	if err != nil || !bytes.Equal(committed.data, after) ||
		before.id != "" && committed.metadata != before.metadata {
		return errClaudeConfigChanged
	}
	return nil
}

func (r registration) claudeDirectReceipts() registration {
	r.kind = "claude-direct"
	return r
}

func (r registration) claudeDirectReceipt(target *claudeTarget) string {
	return r.claudeDirectReceipts().receipt(target.identity + "\x00" + target.path)
}

func (r registration) runClaude(home, override string, installed bool) (view registrationView) {
	receipts := r.claudeDirectReceipts()
	target, err := openClaudeTarget(home, override)
	if os.IsNotExist(err) {
		path, pathErr := claudeConfigPath(home, override)
		if pathErr == nil && receipts.revokeMissingRoot(path) != nil {
			return receiptUnavailable()
		}
		if override != "" {
			if r.action == "status" {
				return absentRegistration(configured("checked", "Прямой записи в личных настройках Claude Code нет", false))
			}
			if r.action == "add" && installed && r.listenerReady() {
				if reason := claudeDirectPolicy(home, override, r.name, r.endpoint); reason != "" {
					return configured("failed", reason, false)
				}
				target, err = createClaudeOverride(home, override, path)
			}
		}
	}
	if err != nil {
		return configured("failed", "Не удалось открыть личный файл настроек Claude Code. Проверьте путь и права доступа", false)
	}
	defer target.dir.Close()
	defer func() { view.ConfigPath = target.path }()
	unlock, err := lockClaudeTarget(target)
	if err != nil {
		return claudeDirectFailure(err)
	}
	defer unlock()
	snapshot, err := target.read()
	if err != nil {
		return configured("failed", "Не удалось прочитать личный файл настроек Claude Code. Проверьте путь и права доступа", false)
	}
	data := snapshot.data
	if snapshot.id == "" {
		data = []byte("{}\n")
	}
	root, err := claudeObject(data, "mcpServers")
	if err != nil {
		return claudeDirectFailure(err)
	}
	var servers claudeJSONObject
	if root.member.value != nil {
		servers, err = claudeObject(root.member.value, r.name)
		if err != nil {
			return claudeDirectFailure(err)
		}
	}
	leaf := servers.member.value
	entry, plainOrMarked := claudeHTTPEntry(leaf)
	compatible := plainOrMarked && entry.URL == r.endpoint
	receipt := r.claudeDirectReceipt(target)
	stamp, _ := json.Marshal(entry)
	owned, err := receipts.receiptMatches(receipt, stamp)
	if err != nil {
		return receiptUnavailable()
	}
	owned = owned && compatible && len(entry.Headers) == 1
	if !owned {
		if err := receipts.revokeReceipt(receipt); err != nil {
			return receiptUnavailable()
		}
	}

	legacy := r.claudeLegacyEndpoint(home, override)
	var policyReason string
	if r.action != "remove" && (compatible || leaf == nil) {
		policyReason = claudeDirectPolicy(home, override, r.name, r.endpoint)
	}
	switch {
	case r.action == "remove" && !owned:
		return configured("failed", "Удаление доступно только для неизменённой записи, созданной этим окном настроек", false)
	case policyReason != "":
		if owned {
			return configured("attention", policyReason, true)
		}
		return configured("failed", policyReason, false)
	case r.action != "remove" && compatible && (owned || len(entry.Headers) == 0):
		return suitable(r.claudeDirectView("checked", "Прямая пользовательская запись найдена.", owned, legacy))
	case leaf != nil && !owned:
		return nameError(configured("failed", "Имя уже занято в Claude Code. Выберите другое имя", false))
	case r.action == "status":
		if !installed && (legacy == "" || legacy == r.endpoint) {
			return absentRegistration(r.manual("Прямой записи в личных настройках Claude Code нет. Не найден установленный Claude Code", target.path))
		}
		return absentRegistration(r.claudeDirectView("checked", "Прямой записи в личных настройках Claude Code нет", false, legacy))
	case r.action == "add" && legacy != "" && legacy != r.endpoint:
		return nameError(configured("failed", "Прежний плагин с этим именем использует другой адрес MCP. Выберите другое имя", false))
	}
	if r.action == "add" {
		if !installed {
			return r.manual("Не найден установленный Claude Code", target.path)
		}
		if !r.listenerReady() {
			return configured("failed", "Служба недоступна. Проверьте её состояние в этом окне", false)
		}
	}
	if err := target.busy(); err != nil {
		return claudeDirectFailure(err)
	}
	var after []byte
	if r.action == "add" {
		entry = claudeServerEntry{Type: "http", URL: r.endpoint, Headers: map[string]string{claudeConnectionHeader: rand.Text()}}
		stamp, _ = json.Marshal(entry)
		if root.member.value == nil {
			after = root.add(data, "mcpServers", (claudeJSONObject{insert: 1}).add([]byte("{}"), r.name, stamp))
		} else {
			after = replaceClaudeServers(data, root.member, servers.add(root.member.value, r.name, stamp))
		}
		// Reserve the private receipt first. If publication fails, the receipt
		// cannot authorize an absent entry or a different marker on retry.
		if err := recordReceipt(receipt, target.requested, target.path, stamp); err != nil {
			return receiptUnavailable()
		}
	} else {
		after = replaceClaudeServers(data, root.member, servers.member.remove(root.member.value))
	}
	if err := target.commit(snapshot, after, func() bool {
		matches, err := receipts.receiptMatches(receipt, stamp)
		return err == nil && matches && (r.action != "add" || r.listenerReady())
	}); err != nil {
		return claudeDirectFailure(err)
	}
	if r.action == "add" {
		return suitable(r.claudeDirectView("applied", "Прямое MCP-подключение добавлено в личные настройки Claude Code", true, legacy))
	}
	if err := receipts.revokeReceipt(receipt); err != nil {
		return receiptUnavailable()
	}
	return absentRegistration(r.claudeDirectView("applied", "Прямая запись MCP удалена", false, legacy))
}

func replaceClaudeServers(data []byte, member claudeJSONMember, servers []byte) []byte {
	return slices.Concat(data[:member.valueAt], servers, data[member.end:])
}

func (r registration) claudeDirectView(outcome, message string, owned bool, legacy string) registrationView {
	view := configured(outcome, message, owned)
	if legacy == r.endpoint && legacy != "" {
		view.Notice = "Прежний плагин с этим адресом может снова появиться в Claude Code после удаления прямой записи."
	}
	return view
}

func claudeDirectFailure(err error) registrationView {
	switch {
	case errors.Is(err, errClaudeJSON):
		return configured("failed", "Не удалось разобрать пользовательские записи MCP в Claude Code. Проверьте формат настроек", false)
	case errors.Is(err, errClaudeConfigBusy):
		return configured("attention", "Настройки Claude Code заняты. Завершите редактирование и проверьте запись", false)
	default:
		return configured("attention", "Настройки изменились или запись не подтверждена. Проверьте запись и повторите действие", false)
	}
}

func (r registration) claudeLegacyEndpoint(home, override string) string {
	if !filepath.IsLocal(r.name) {
		return ""
	}
	root := override
	if root == "" {
		root = filepath.Join(home, ".claude")
	}
	parent, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	dir, err := openClaudeParent(parent, false)
	if err != nil {
		return ""
	}
	for _, name := range []string{"skills", r.name, pluginMetadataDir} {
		child, err := openClaudeChild(dir, name)
		dir.Close()
		if err != nil {
			return ""
		}
		dir = child
	}
	defer dir.Close()
	file, err := readClaudeFile(dir, pluginManifestFile, 128<<10)
	if err != nil {
		return ""
	}
	var manifest struct {
		Name       string
		McpServers map[string]claudeServerEntry
	}
	if json.Unmarshal(file.data, &manifest) != nil || manifest.Name != r.name || manifest.McpServers["gui"].Type != "http" {
		return ""
	}
	return manifest.McpServers["gui"].URL
}
