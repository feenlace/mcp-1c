package configure

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Digests of the published package format with variable release fields replaced.
const codexManifestFormat = "dda4019dbb0faf1dcd1c0879108bbd93607ca938153bf55a0a8d08a6baf34b44"
const codexLauncherFormat = "e49d5d8e8f3a4360b4ef7601d00ad820af60c40e05b1e128e5b4884f374e1906"

func currentCodexPackageVersion() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	root := filepath.Join(home, ".codex")
	if selected := os.Getenv("CODEX_HOME"); selected != "" && filepath.Clean(selected) != root {
		return ""
	}
	cwd, err := os.Getwd()
	if err != nil || filepath.Dir(cwd) != codexPackageCache(root) {
		return ""
	}
	version := filepath.Base(cwd)
	if !codexPackageVersion.MatchString(version) {
		return ""
	}
	return version
}

func codexPackageCache(root string) string {
	return filepath.Join(root, "plugins", "cache", "feenlace", codexMarketplacePlugin)
}

func pinnedCodexPackage(root, version string, source shortcutPackage) (codexSwitchPackage, bool) {
	pack := codexSwitchPackage{version: version}
	if !source.valid() || !codexPackageVersion.MatchString(version) {
		return pack, false
	}
	dir := filepath.Join(codexPackageCache(root), version)
	manifest, a := readCodexPackageFile(filepath.Join(dir, ".codex-plugin"), "plugin.json")
	launcher, b := readCodexPackageFile(filepath.Join(dir, "bin"), "launch.sh")
	if a != nil || b != nil {
		return pack, false
	}
	normalManifest := bytes.Replace(manifest, []byte(`"version": "`+version+`"`), []byte(`"version": "@VERSION@"`), 1)
	normalLauncher := bytes.Replace(launcher, []byte("tag='"+source.Tag+"'"), []byte("tag='@TAG@'"), 1)
	normalLauncher = bytes.Replace(normalLauncher, []byte("expected='"+source.SHA+"'"), []byte("expected='@SHA256@'"), 1)
	if bytes.Equal(normalManifest, manifest) || bytes.Equal(normalLauncher, launcher) ||
		digest(normalManifest) != codexManifestFormat || digest(normalLauncher) != codexLauncherFormat {
		return pack, false
	}
	pack.manifestHash, pack.launcherHash = digest(manifest), digest(launcher)
	return pack, true
}

func (e *editor) configureCodexDefault(w http.ResponseWriter, r *http.Request, chat chatEntry) {
	refused := "Не удалось подтвердить обычный профиль Codex. Откройте настройки из плагина Codex в этом профиле."
	if chat.Client != "Codex" || !chat.Package.valid() || chat.CodexPackageVersion == "" {
		reply(w, http.StatusForbidden, response{Error: refused})
		return
	}
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	e.entry.mu.Lock()
	opened := e.entry.shortcutOpened
	e.entry.mu.Unlock()
	if !opened || installedShortcut(e.store.Directory) == "" {
		reply(w, http.StatusConflict, response{Error: "Откройте созданный ярлык настроек, затем вернитесь в эту вкладку."})
		return
	}
	endpoint, ready := e.service.registrationEndpoint()
	if !ready || endpoint != r.PostForm.Get("endpoint") || e.service.closing.Load() || !codexNativePassport(r.Context(), endpoint) {
		reply(w, http.StatusConflict, response{Error: "Служба не смогла прочитать сведения о базе. Проверьте подключение в настройках."})
		return
	}
	home, err := shortcutHome(e.store.Directory)
	if err != nil {
		reply(w, http.StatusConflict, response{Error: refused})
		return
	}
	root := filepath.Join(home, ".codex")
	info, err := os.Lstat(root)
	pack, pinned := pinnedCodexPackage(root, chat.CodexPackageVersion, chat.Package)
	program, lookupErr := exec.LookPath("codex")
	program, pathErr := filepath.EvalSymlinks(program)
	if err != nil || !pinned || lookupErr != nil || pathErr != nil || !info.IsDir() {
		reply(w, http.StatusConflict, response{Error: refused})
		return
	}
	// The receipt and native passport were checked under the same editor locks.
	ownedShortcut := func(context.Context, string) bool { return !e.service.closing.Load() }
	target := registration{"codex", "1c", endpoint, "add", e.store.Directory, e.service, &e.registrations[0]}
	approval := codexSwitchActivation{
		confirmed: true, root: root, cwd: home, program: program, rootIdentity: info, pack: pack,
		scope: func(ctx context.Context, root, cwd string) bool {
			return freshCodexDefault(ctx, program, cwd, root)
		},
		shortcut: ownedShortcut,
		readDuplicate: func(ctx context.Context, _, _, url string) bool {
			return codexNativePassport(ctx, url)
		},
	}
	view := target.switchCodexClient(r.Context(), approval)
	if view.Removable {
		e.enrollShortcutUpdate(r.Context(), approval, endpoint)
		view.Message = "Подключение 1c готово. Перезапустите Codex и откройте новый чат в обычном профиле."
	}
	reply(w, http.StatusOK, response{Registration: &view})
}

func codexNativePassport(ctx context.Context, endpoint string) bool {
	_, ready := shortcutNativePassport(ctx, endpoint)
	return ready
}

func shortcutNativePassport(ctx context.Context, endpoint string) (tools.EnvironmentPassport, bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-1c-settings", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, DisableStandaloneSSE: true, MaxRetries: -1,
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil)
	if err != nil {
		return tools.EnvironmentPassport{}, false
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "environment_passport"})
	if err != nil {
		return tools.EnvironmentPassport{}, false
	}
	return decodeCodexPassport(result)
}

func codexPassportAvailable(result *mcp.CallToolResult) bool {
	_, ok := decodeCodexPassport(result)
	return ok
}

func decodeCodexPassport(result *mcp.CallToolResult) (tools.EnvironmentPassport, bool) {
	var passport tools.EnvironmentPassport
	if result.IsError || len(result.Content) != 1 {
		return passport, false
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		return passport, false
	}
	_, raw, found := strings.Cut(text.Text, "```json\n")
	raw, closed := strings.CutSuffix(raw, "\n```")
	parsed := found && closed && json.Unmarshal([]byte(raw), &passport) == nil &&
		passport.ConfigurationStatus.Source == "live_configuration" && passport.ConfigurationStatus.Status == "available"
	return passport, parsed
}

func freshCodexDefault(ctx context.Context, program, home, root string) bool {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "app-server")
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "HOME="+home, "CODEX_HOME="+root)
	in, err := cmd.StdinPipe()
	if err != nil {
		return false
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	encoder := json.NewEncoder(in)
	decoder := json.NewDecoder(io.LimitReader(out, 4<<20))
	request := func(id int, method string, params any, result any) bool {
		if encoder.Encode(map[string]any{"id": id, "method": method, "params": params}) != nil {
			return false
		}
		for {
			var message struct {
				ID     int
				Result json.RawMessage
			}
			if decoder.Decode(&message) != nil {
				return false
			}
			if message.ID == id {
				return len(message.Result) != 0 && json.Unmarshal(message.Result, result) == nil
			}
		}
	}
	var init struct{ UserAgent string }
	if !request(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "mcp-1c-settings", "version": "1"}}, &init) ||
		!strings.HasPrefix(init.UserAgent, "mcp-1c-settings/0.174.0 ") ||
		encoder.Encode(map[string]string{"method": "initialized"}) != nil {
		return false
	}
	var settings struct {
		Layers []struct {
			Name struct {
				Type, File string
				Profile    *string
			}
			Config         map[string]json.RawMessage
			DisabledReason string
		}
	}
	if !request(2, "config/read", map[string]any{"includeLayers": true, "cwd": home}, &settings) {
		return false
	}
	users := 0
	for _, layer := range settings.Layers {
		switch layer.Name.Type {
		case "user":
			users++
			if layer.Name.File != filepath.Join(root, "config.toml") || layer.Name.Profile != nil || layer.DisabledReason != "" {
				return false
			}
		case "system", "packagedDefaults":
			if layer.Config == nil || len(layer.Config) != 0 || layer.DisabledReason != "" {
				return false
			}
		default:
			return false
		}
	}
	var restrictions struct{ Requirements json.RawMessage }
	return users == 1 && request(3, "configRequirements/read", nil, &restrictions) &&
		bytes.Equal(restrictions.Requirements, []byte("null"))
}
