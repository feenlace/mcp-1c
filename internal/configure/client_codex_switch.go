//go:build darwin || linux

package configure

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"

	"golang.org/x/sys/unix"
)

const codexMarketplacePlugin = "mcp-1c-darwin-arm64"

var codexPackageVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Activation is server-owned. Scope must recheck the initiating Codex context,
// including its effective policy. The detached owner's environment is insufficient.
type codexSwitchActivation struct {
	confirmed     bool
	root, cwd     string
	program       string
	rootIdentity  os.FileInfo
	scope         func(context.Context, string, string) bool
	shortcut      func(context.Context, string) bool
	readDuplicate func(context.Context, string, string, string) bool
	pack          codexSwitchPackage
}

type codexSwitchPackage struct {
	version, manifestHash, launcherHash string
}

func (p codexSwitchPackage) installed(before codexConfig, root string) (string, []string, bool) {
	if !codexPackageVersion.MatchString(p.version) || p.manifestHash == "" || p.launcherHash == "" {
		return "", nil, false
	}
	plugins, _ := before.root["plugins"].(map[string]any)
	plugin, _ := plugins[codexMarketplacePlugin+"@feenlace"].(map[string]any)
	if plugin["enabled"] != true {
		return "", nil, false
	}
	dir := filepath.Join(root, "plugins", "cache", "feenlace", codexMarketplacePlugin, p.version)
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil || physical != dir {
		return "", nil, false
	}
	data, err := readCodexPackageFile(filepath.Join(dir, ".codex-plugin"), "plugin.json")
	if err != nil || digest(data) != p.manifestHash {
		return "", nil, false
	}
	var manifest struct {
		Name, Version string
		MCPServers    map[string]struct {
			Command, Cwd string
			Args         []string
			EnvVars      []string `json:"env_vars"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(data, &manifest) != nil || manifest.Name != codexMarketplacePlugin || manifest.Version != p.version {
		return "", nil, false
	}
	server := manifest.MCPServers["1c"]
	if len(manifest.MCPServers) != 1 || server.Command != "/bin/sh" || server.Cwd != "." ||
		!slices.Equal(server.Args, []string{"bin/launch.sh", "--stdio", "--marketplace"}) {
		return "", nil, false
	}
	launcher, err := readCodexPackageFile(filepath.Join(dir, "bin"), "launch.sh")
	return dir, server.EnvVars, err == nil && digest(launcher) == p.launcherHash
}

func readCodexPackageFile(dir, name string) ([]byte, error) {
	root, err := openClientRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fd, err := unix.Openat(int(root.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	file, err := openOwned(fd, err, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, os.ErrPermission
	}
	data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if len(data) > 64<<10 {
		return nil, os.ErrPermission
	}
	return data, err
}

func codexMarketplaceEntry(entry codexEntry, dir string, envVars []string) bool {
	return entry.Enabled && len(entry.EnabledTools) == 0 && len(entry.DisabledTools) == 0 &&
		entry.Transport.Type == "stdio" && entry.Transport.Command == "/bin/sh" && filepath.Clean(entry.Transport.Cwd) == dir &&
		len(entry.Transport.Env) == 0 && slices.Equal(entry.Transport.EnvVars, envVars) &&
		slices.Equal(entry.Transport.Args, []string{"bin/launch.sh", "--stdio", "--marketplace"})
}

// switchCodexClient is separate from the existing browser action. It must not be
// called with a scope inferred from ClientInfo, HOME, or the launcher's cwd.
func (r registration) switchCodexClient(ctx context.Context, approval codexSwitchActivation) registrationView {
	refused := configured("failed", "Не удалось подтвердить обычное подключение Codex. Проверьте, как настроены 1c и feenlace-1c, и снова откройте настройки из плагина Codex.", false)
	if !approval.confirmed || approval.scope == nil || approval.shortcut == nil || approval.rootIdentity == nil || !filepath.IsAbs(approval.program) ||
		r.kind != "codex" || r.name != "1c" || r.action != "add" || r.state == nil || r.service == nil ||
		runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || !filepath.IsAbs(approval.cwd) || !r.listenerReady() {
		return refused
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return refused
	}
	requested := filepath.Join(home, ".codex")
	root, err := filepath.EvalSymlinks(requested)
	if err != nil || root != approval.root {
		return refused
	}
	physicalHome, err := filepath.EvalSymlinks(home)
	if err != nil || root != filepath.Join(physicalHome, ".codex") {
		return refused
	}
	if explicit := os.Getenv("CODEX_HOME"); explicit != "" && filepath.Clean(explicit) != requested && filepath.Clean(explicit) != root {
		return refused
	}
	if !r.state.mu.TryLock() {
		return configured("attention", "Настройки Codex заняты. Повторите действие", false)
	}
	defer r.state.mu.Unlock()
	dir, err := openClientRoot(root)
	if err != nil {
		return refused
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !os.SameFile(info, approval.rootIdentity) || unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return refused
	}
	program, err := exec.LookPath("codex")
	if err != nil {
		return refused
	}
	physicalProgram, err := filepath.EvalSymlinks(program)
	if err != nil || physicalProgram != approval.program {
		return refused
	}
	cli := installedCLI{program: physicalProgram, home: home, root: root, requested: requested, envKey: "CODEX_HOME", dir: dir, workDir: approval.cwd}
	return r.switchCodexLocked(ctx, cli, approval, refused)
}

func (r registration) switchCodexLocked(ctx context.Context, cli installedCLI, approval codexSwitchActivation, refused registrationView) registrationView {
	authorized := func() bool {
		return ctx.Err() == nil && cli.sameRoot() && r.listenerReady() &&
			approval.scope(ctx, cli.root, cli.workDir) && approval.shortcut(ctx, r.endpoint)
	}
	if !authorized() {
		return refused
	}
	before, err := readCodexConfig(cli.dir)
	if err != nil {
		return refused
	}
	packageDir, envVars, installed := approval.pack.installed(before, cli.root)
	if !installed {
		return refused
	}
	want := map[string]any{"url": r.endpoint}
	for name, server := range before.servers {
		fields, _ := server.(map[string]any)
		if name != r.name && name != "feenlace-1c" && fields["url"] == r.endpoint {
			return refused
		}
	}
	stamp := []byte(r.endpoint)
	config := filepath.Join(cli.root, "config.toml")
	duplicate := r
	duplicate.name = "feenlace-1c"
	duplicate.action = "remove"
	intent := r.receipt(config + "#codex-switch")
	intentStamp, _ := json.Marshal([]string{r.endpoint, cli.workDir, approval.pack.manifestHash, approval.pack.launcherHash, identities(cli.dir)})
	pending, err := loadReceipt(intent)
	hasIntent := err == nil
	if (hasIntent && (pending.Root != cli.root || pending.Requested != cli.requested || pending.Content != digest(intentStamp))) ||
		(err != nil && !errors.Is(err, os.ErrNotExist)) {
		return refused
	}
	effective, present, err := cli.codexEntry(ctx, r.name)
	if err != nil || !present {
		return refused
	}
	prior, priorPresent, err := cli.codexEntry(ctx, duplicate.name)
	if err != nil {
		return refused
	}
	rawDuplicate, duplicatePresent := before.servers[duplicate.name]
	if raw, occupied := before.servers[r.name]; occupied {
		if !reflect.DeepEqual(raw, want) || !codexHTTPEntry(effective, r.endpoint) || priorPresent || duplicatePresent {
			return refused
		}
		owns := codexSwitchOwns(r, cli, config, stamp)
		if hasIntent {
			if _, err := os.Lstat(r.receipt(config)); !owns && !errors.Is(err, os.ErrNotExist) {
				return refused
			}
			if err := r.revokeReceipt(intent); err != nil {
				return receiptUnavailable()
			}
		}
		if !owns {
			return configured("checked", "Подключение 1c уже работает в обычном профиле Codex.", false)
		}
		return configured("checked", "Уже настроено. Откройте новый чат Codex", true)
	}
	if !codexMarketplaceEntry(effective, packageDir, envVars) {
		return refused
	}
	if duplicatePresent || priorPresent {
		if !codexSwitchOwns(duplicate, cli, config, stamp) || !reflect.DeepEqual(rawDuplicate, want) || !codexHTTPEntry(prior, r.endpoint) ||
			approval.readDuplicate == nil || !approval.readDuplicate(ctx, cli.root, duplicate.name, r.endpoint) || !authorized() {
			return refused
		}
		if !hasIntent && recordReceipt(intent, cli.requested, cli.root, intentStamp) != nil {
			return receiptUnavailable()
		}
		hasIntent = true
		duplicate.writeCodex(ctx, cli, func(current codexConfig, entry codexEntry, present bool) bool {
			return present && reflect.DeepEqual(before.root, current.root) && codexHTTPEntry(entry, r.endpoint) && authorized()
		})
		// Reconcile the original removal before trying the second write.
		after, readErr := readCodexConfig(cli.dir)
		_, stillEffective, lookupErr := cli.codexEntry(context.WithoutCancel(ctx), duplicate.name)
		if readErr != nil || lookupErr != nil || stillEffective || after.servers[duplicate.name] != nil ||
			!reflect.DeepEqual(before.neighbors(duplicate.name), after.root) {
			return configured("attention", "Переключение Codex не завершено. Проверьте настройки и повторите действие", false)
		}
		before = after
	}
	view := r.writeCodex(ctx, cli, func(current codexConfig, entry codexEntry, present bool) bool {
		if !present || !reflect.DeepEqual(before.root, current.root) || !authorized() {
			return false
		}
		dir, vars, installed := approval.pack.installed(current, cli.root)
		return installed && codexMarketplaceEntry(entry, dir, vars)
	})
	if view.Removable && hasIntent && r.revokeReceipt(intent) != nil {
		return receiptUnavailable()
	}
	if hasIntent && !view.Removable {
		view.Outcome = "attention"
		view.Message = "Переключение Codex не завершено. " + view.Message
	}
	return view
}

func codexSwitchOwns(r registration, cli installedCLI, config string, stamp []byte) bool {
	path := r.receipt(config)
	if _, revoked := r.state.revoked[path]; revoked {
		return false
	}
	receipt, err := loadReceipt(path)
	return err == nil && receipt.Root == cli.root && receipt.Requested == cli.requested && receipt.Content == digest(stamp)
}
