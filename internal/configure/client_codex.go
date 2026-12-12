//go:build darwin || linux || windows

package configure

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type codexConfig struct {
	root    map[string]any
	servers map[string]any
}

var errCodexDirectoryChanged = errors.New("Codex configuration directory changed")
var errCodexConfigPermissions = errors.New("Codex configuration file permissions do not match replacement")

func parseCodexConfig(data []byte) (codexConfig, error) {
	doc := make(map[string]any)
	if err := toml.Unmarshal(data, &doc); err != nil {
		return codexConfig{}, err
	}
	raw, present := doc["mcp_servers"]
	servers, ok := raw.(map[string]any)
	if present && !ok {
		return codexConfig{}, errors.New("invalid MCP table")
	}
	return codexConfig{doc, servers}, nil
}

func (c codexConfig) neighbors(name string) map[string]any {
	delete(c.servers, name)
	if len(c.servers) == 0 {
		delete(c.root, "mcp_servers")
	}
	return c.root
}

type codexEntry struct {
	Name          string   `json:"name"`
	Enabled       bool     `json:"enabled"`
	EnabledTools  []string `json:"enabled_tools"`
	DisabledTools []string `json:"disabled_tools"`
	Transport     struct {
		Type, URL, Command, Cwd string
		Args                    []string
		Env                     map[string]string
		EnvVars                 []string `json:"env_vars"`
	} `json:"transport"`
}

func (c installedCLI) codexEntry(ctx context.Context, name string) (codexEntry, bool, error) {
	out, diagnostic, err := c.call(ctx, false, "mcp", "get", name, "--json")
	if err != nil {
		var status *exec.ExitError
		expected := "Error: No MCP server named '" + name + "' found."
		lines := strings.Split(strings.ReplaceAll(diagnostic, "\r\n", "\n"), "\n")
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if errors.As(err, &status) && status.ExitCode() == 1 && len(out) == 0 &&
			(strings.TrimSpace(diagnostic) == expected ||
				len(lines) > 1 && lines[len(lines)-1] == expected) {
			return codexEntry{}, false, nil
		}
		return codexEntry{}, false, err
	}
	var entry codexEntry
	if json.Unmarshal(out, &entry) != nil || entry.Name != name ||
		(entry.Transport.Type != "streamable_http" && entry.Transport.Type != "stdio") {
		return codexEntry{}, false, errors.New("invalid Codex MCP entry")
	}
	return entry, true, nil
}

func codexTransport(raw any, effective codexEntry) string {
	switch effective.Transport.Type {
	case "streamable_http":
		return "HTTP"
	case "stdio":
		return "stdio"
	}
	if fields, ok := raw.(map[string]any); ok {
		if _, ok := fields["command"]; ok {
			return "stdio"
		}
		if _, ok := fields["url"]; ok {
			return "HTTP"
		}
	}
	return "неизвестный тип"
}

func (r registration) codex(ctx context.Context, cli installedCLI) registrationView {
	view := r.writeCodex(ctx, cli, nil)
	view.ConfigPath = filepath.Join(cli.root, "config.toml")
	personalPath := filepath.Join(cli.home, ".codex")
	personal, err := os.Stat(personalPath)
	switch {
	case err == nil:
		if selected, err := cli.dir.Stat(); err == nil {
			if os.SameFile(personal, selected) {
				view.ProfileKind = "personal"
			} else {
				view.ProfileKind = "separate"
			}
		}
	case os.IsNotExist(err) && cli.sameRoot():
		view.ProfileKind = "separate"
	}
	return view
}

func (r registration) writeCodex(ctx context.Context, cli installedCLI, authorize func(codexConfig, codexEntry, bool) bool) registrationView {
	path := filepath.Join(cli.root, "config.toml")
	receipt := r.receipt(cli.codexReceiptPath(path))
	directoryChanged := func() registrationView {
		if err := r.revokeReceipt(receipt); err != nil {
			return receiptUnavailable()
		}
		return configured("attention", "Каталог Codex изменился. Нажмите «Проверить запись» перед повтором", false)
	}
	if codexDirectoryReceipt && !cli.sameRoot() {
		return directoryChanged()
	}
	stamp := cli.codexReceiptStamp(r.endpoint)
	var owns bool
	if codexDirectoryReceipt {
		var err error
		owns, err = r.receiptMatches(receipt, stamp)
		if err != nil {
			return receiptUnavailable()
		}
		// Invalidate on a different physical root even if its TOML cannot be read.
		if !owns {
			if err := r.revokeReceipt(receipt); err != nil {
				return receiptUnavailable()
			}
		}
	}
	before, err := readCodexConfig(cli.dir)
	if err != nil {
		message := r.failure("Codex") + "."
		if r.action != "status" {
			message += " Настройки Codex остались прежними."
		}
		view := r.manual(message, cli.root)
		view.Details = codexConfigDetails
		return view
	}
	var effective codexEntry
	var effectivePresent bool
	if authorize != nil {
		effective, effectivePresent, err = cli.codexEntry(ctx, r.name)
		if err != nil || !authorize(before, effective, effectivePresent) {
			return configured("failed", "Не удалось подтвердить действующую запись Codex. Настройки остались прежними", false)
		}
	}

	want := map[string]any{"url": r.endpoint}
	raw, rawPresent := before.servers[r.name]
	exact := reflect.DeepEqual(raw, want)
	if !exact {
		if err := r.revokeReceipt(receipt); err != nil {
			return receiptUnavailable()
		}
		owns = false
	}
	if !codexDirectoryReceipt {
		var err error
		owns, err = r.receiptMatches(receipt, stamp)
		if err != nil {
			return receiptUnavailable()
		}
	}
	if r.action == "status" {
		if exact {
			return suitable(configured("checked", "Запись найдена.", owns))
		}
		if rawPresent {
			return nameError(registrationView{Outcome: "failed", Message: "Имя занято в Codex. Выберите другое имя", Details: "Тип записи в личном config.toml: " + codexTransport(raw, codexEntry{})})
		}
		return absentRegistration(configured("checked", "Записи в пользовательских настройках нет", false))
	}
	if authorize == nil {
		effective, effectivePresent, err = cli.codexEntry(ctx, r.name)
		if errors.Is(err, errCodexDirectoryChanged) {
			return directoryChanged()
		}
		if err != nil {
			return configured("failed", r.failure("Codex")+". Нажмите «Проверить запись» перед повтором", false)
		}
	}
	enabled := effectivePresent && effective.Enabled && effective.Transport.Type == "streamable_http" && effective.Transport.URL == r.endpoint

	if r.action != "remove" {
		if exact && enabled {
			view := configured("checked", "Уже настроено.", owns)
			if codexHTTPEntry(effective, r.endpoint) {
				view = suitable(view)
			}
			return view
		}
		if rawPresent || effectivePresent && authorize == nil {
			return nameError(registrationView{Outcome: "failed", Message: "Имя занято в Codex. Выберите другое имя", Details: "Тип существующей записи: " + codexTransport(raw, effective), Removable: owns})
		}
	}
	add := r.action == "add"
	if add && !r.listenerReady() {
		return configured("failed", "Служба недоступна. Проверьте её состояние в этом окне", false)
	}
	if !add && !owns {
		return configured("failed", "Удаление доступно только для неизменённой записи, созданной этим окном настроек", false)
	}
	args := []string{"mcp", "remove", r.name}
	if add {
		args = []string{"mcp", "add", r.name, "--url", r.endpoint}
	}
	_, _, writeErr := cli.call(ctx, true, args...)
	if errors.Is(writeErr, errCodexConfigPermissions) {
		return configured("failed", "Не удалось подтвердить, что Codex сохранит владельца и права config.toml. Проверьте права файла и каталога", false)
	}
	after, err := readCodexConfig(cli.dir)
	newRaw, newPresent := after.servers[r.name]
	if err == nil && !reflect.DeepEqual(newRaw, want) {
		if err := r.revokeReceipt(receipt); err != nil {
			return receiptUnavailable()
		}
	}
	post, postPresent, lookupErr := cli.codexEntry(context.WithoutCancel(ctx), r.name)
	if errors.Is(writeErr, errCodexDirectoryChanged) || errors.Is(lookupErr, errCodexDirectoryChanged) {
		return directoryChanged()
	}
	targetOK := !newPresent
	if add {
		targetOK = reflect.DeepEqual(newRaw, want) && postPresent && post.Enabled &&
			post.Transport.Type == "streamable_http" && post.Transport.URL == r.endpoint
		if authorize != nil || codexDirectoryReceipt {
			targetOK = targetOK && codexHTTPEntry(post, r.endpoint)
		}
	}
	if err != nil || lookupErr != nil || !reflect.DeepEqual(before.neighbors(r.name), after.neighbors(r.name)) {
		return configured("attention", "Настройки Codex могли измениться. Нажмите «Проверить запись» перед повтором", false)
	}
	if writeErr != nil || !targetOK {
		if add && targetOK {
			return configured("attention", "Codex сохранил подключение и сообщил об ошибке. Нажмите «Проверить запись» перед повтором", false)
		}
		return configured("attention", "Codex не подтвердил действие. Нажмите «Проверить запись» перед повтором", false)
	}
	if !add {
		return absentRegistration(configured("applied", "Пользовательская запись удалена", false))
	}
	if err := recordReceipt(receipt, cli.requested, cli.codexReceiptPath(cli.root), stamp); err != nil {
		view := configured("attention", "Адрес настроен. Не удалось сохранить право удаления в этом окне настроек", false)
		if codexHTTPEntry(post, r.endpoint) {
			view = suitable(view)
		}
		return view
	}
	view := configured("applied", "Запись добавлена.", true)
	if codexHTTPEntry(post, r.endpoint) {
		view = suitable(view)
	}
	return view
}

func codexHTTPEntry(entry codexEntry, endpoint string) bool {
	return entry.Enabled && len(entry.EnabledTools) == 0 && len(entry.DisabledTools) == 0 &&
		entry.Transport.Type == "streamable_http" && entry.Transport.URL == endpoint
}
