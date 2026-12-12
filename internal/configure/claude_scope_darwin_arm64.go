//go:build darwin && arm64

package configure

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// Published package format with the generated plugin version replaced.
const claudeManifestFormat = "cd1a4488386806f7cc2aafd1d9a1ba40104f7cb9065d7927101d463b0e4929d3"

type claudePackageScope struct {
	Launch claudeDefaultLaunch
	Pin    claudeBootstrapPin
}

func currentClaudeScope(source shortcutPackage) string {
	launch, ok := captureClaudeDefaultLaunch(context.Background())
	if !ok || !source.valid() {
		return ""
	}
	plugin := os.Getenv("CLAUDE_PLUGIN_ROOT")
	physical, err := filepath.EvalSymlinks(plugin)
	if err != nil || !filepath.IsAbs(plugin) || physical != plugin {
		return ""
	}
	pin, ok := pinnedClaudePackage(plugin, source)
	if !ok || !claudePinnedFiles(filepath.Join(launch.Root, "plugins", "cache", "feenlace", claudePackageName, pin.Version), pin) {
		return ""
	}
	data, _ := json.Marshal(claudePackageScope{Launch: launch, Pin: pin})
	return string(data)
}

func pinnedClaudePackage(dir string, source shortcutPackage) (claudeBootstrapPin, bool) {
	manifest, a := readCodexPackageFile(filepath.Join(dir, pluginMetadataDir), pluginManifestFile)
	launcher, b := readCodexPackageFile(filepath.Join(dir, "bin"), "launch.sh")
	var metadata struct{ Version string }
	if a != nil || b != nil || json.Unmarshal(manifest, &metadata) != nil || !releaseTag.MatchString("v"+metadata.Version) {
		return claudeBootstrapPin{}, false
	}
	normManifest := bytes.Replace(manifest, []byte(`"version": "`+metadata.Version+`"`), []byte(`"version": "@VERSION@"`), 1)
	normLauncher := bytes.Replace(launcher, []byte("tag='"+source.Tag+"'"), []byte("tag='@TAG@'"), 1)
	normLauncher = bytes.Replace(normLauncher, []byte("expected='"+source.SHA+"'"), []byte("expected='@SHA256@'"), 1)
	if bytes.Equal(normManifest, manifest) || bytes.Equal(normLauncher, launcher) ||
		digest(normManifest) != claudeManifestFormat || digest(normLauncher) != codexLauncherFormat {
		return claudeBootstrapPin{}, false
	}
	return claudeBootstrapPin{Version: metadata.Version, ManifestSHA: digest(manifest), LauncherSHA: digest(launcher), Package: source}, true
}

func (e *editor) showClaudeCutover(chat chatEntry) bool {
	_, ok := e.claudePackageScope(chat)
	return ok
}

func (e *editor) claudePackageScope(chat chatEntry) (claudePackageScope, bool) {
	var scope claudePackageScope
	if chat.ClaudeScope != "" && chat.Client == "Claude Code" && chat.Package.valid() &&
		json.Unmarshal([]byte(chat.ClaudeScope), &scope) == nil && scope.Pin.Package == chat.Package {
		return scope, true
	}
	if !chat.ShortcutPin.valid() {
		return scope, false
	}
	home, err := shortcutHome(e.store.Directory)
	if err != nil {
		return scope, false
	}
	root, err := openClientRoot(filepath.Join(home, ".claude"))
	if err != nil {
		return scope, false
	}
	defer root.Close()
	identity := identities(root)
	data, err := os.ReadFile(claudeCutoverPath(e.store.Directory, root.Name(), identity))
	var saved claudeCutoverReceipt
	if err != nil || json.Unmarshal(data, &saved) != nil || len(saved.Marker) != tokenLength ||
		saved.Launch.Root != root.Name() || saved.Launch.RootIdentity != identity || saved.Pin.Package != chat.ShortcutPin {
		return scope, false
	}
	return claudePackageScope{Launch: saved.Launch, Pin: saved.Pin}, true
}

func (e *editor) configureClaudeCutover(w http.ResponseWriter, r *http.Request, chat chatEntry) {
	scope, ok := e.claudePackageScope(chat)
	if !ok {
		reply(w, http.StatusForbidden, response{Error: "Откройте настройки из плагина Claude Code в обычном профиле"})
		return
	}
	// Share the ordinary Claude writer before entering the editor-wide locks.
	state := &e.registrations[1]
	if !state.mu.TryLock() {
		reply(w, http.StatusConflict, response{Error: errClaudePending.Error()})
		return
	}
	defer state.mu.Unlock()
	e.entry.mu.Lock()
	opened := e.entry.shortcutPin
	e.entry.mu.Unlock()
	if opened != scope.Pin.Package {
		reply(w, http.StatusConflict, response{Error: "Откройте созданный ярлык настроек, затем вернитесь в эту вкладку"})
		return
	}
	view, err := e.cutoverClaude(r.Context(), claudeCutoverRequest{
		Launch: scope.Launch, Pin: scope.Pin, OpenedShortcut: opened, Action: r.PostForm.Get("action"),
	})
	if err != nil {
		reply(w, http.StatusConflict, response{ClaudeCutover: view.State, Error: err.Error()})
		return
	}
	reply(w, http.StatusOK, response{ClaudeCutover: view.State})
}
