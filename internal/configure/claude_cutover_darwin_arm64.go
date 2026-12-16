//go:build darwin && arm64

package configure

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"golang.org/x/sys/unix"
)

const (
	claudeCutoverName = "feenlace-1c"
	claudeGUIName     = "plugin:" + claudeCutoverName + ":gui"
	claudePackageName = "mcp-1c-darwin-arm64"
	claudePackageID   = claudePackageName + "@feenlace"
	claudeOldServer   = "plugin:" + claudePackageName + ":1c"
)

type claudeBootstrapPin struct {
	Version, ManifestSHA, LauncherSHA string
	Package                           shortcutPackage
}

// The protected caller supplies this only after a new Claude session actually
// reads live_configuration through the staged entry at the unchanged service.
type claudeCutoverPassport struct {
	Operation, RootIdentity, TargetCWD, Server, Endpoint string
	Source                                               claudeCutoverSource
	Final                                                bool
}

type claudeCutoverSource struct {
	Mode, EPFOwner     string
	Revision           int64
	Selection, Pairing uint64
}

type claudeCutoverRequest struct {
	Launch         claudeDefaultLaunch
	Pin            claudeBootstrapPin
	OpenedShortcut shortcutPackage
	Passport       claudeCutoverPassport
	Action         string
}

type claudeCutoverReceipt struct {
	Operation, RootIdentity, TargetCWD, Endpoint, Server string
	Pin                                                  claudeBootstrapPin
	DisableAcknowledged                                  bool
	Readback                                             bool
	Completed                                            claudeCutoverSource
	Launch                                               claudeDefaultLaunch
	Marker                                               string
	PreparedAt, RetiredAt                                time.Time
}

type claudeCutoverView struct {
	State, Operation, Server string
}

// Cutover retains its package-directory lock and shares the active global
// configuration's parent lock with ordinary direct registration.
func (e *editor) cutoverClaude(ctx context.Context, req claudeCutoverRequest) (claudeCutoverView, error) {
	// This matches the shared settings lock order used by Codex and Save.
	e.saveMu.Lock()
	defer e.saveMu.Unlock()
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	endpoint, ready := e.service.registrationEndpoint()
	if !ready || endpoint == "" ||
		(req.Action != "prepare" && req.Action != "complete" && req.Action != "cancel" && req.Action != "status") {
		return claudeCutoverView{}, errClaudeTarget
	}
	r := registration{kind: "claude", name: claudeCutoverName, endpoint: endpoint, receiptDir: e.store.Directory, service: e.service}
	cli, err := req.open(ctx, r.receiptDir)
	if err != nil {
		return claudeCutoverView{}, err
	}
	defer cli.dir.Close()
	if err := unix.Flock(int(cli.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return claudeCutoverView{}, errClaudePending
	}
	target, err := openClaudeTarget(cli.home, "")
	if err != nil {
		return claudeCutoverView{}, errClaudeTarget
	}
	defer target.dir.Close()
	if target.identity != identities(cli.dir) {
		unlock, err := lockClaudeTarget(target)
		if err != nil {
			return claudeCutoverView{}, errClaudePending
		}
		defer unlock()
		cli.writeLocks = []*os.File{target.dir}
	}
	cli.target = target
	return e.cutoverClaudeLocked(ctx, r, req, cli)
}

func (e *editor) cutoverClaudeLocked(ctx context.Context, r registration, req claudeCutoverRequest, cli claudeCutoverCLI) (claudeCutoverView, error) {
	path := claudeCutoverPath(r.receiptDir, req.Launch.Root, req.Launch.RootIdentity)
	var saved claudeCutoverReceipt
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &saved)
		if err != nil || len(saved.Operation) != tokenLength || saved.RootIdentity != req.Launch.RootIdentity ||
			saved.TargetCWD != cli.project || saved.Endpoint != r.endpoint || saved.Pin != req.Pin ||
			saved.Server != claudeCutoverName || len(saved.Marker) != tokenLength || saved.PreparedAt.IsZero() {
			return claudeCutoverView{}, errClaudeTarget
		}
	} else {
		if errors.Is(err, os.ErrNotExist) && req.Action == "cancel" {
			return claudeCutoverView{State: "cancelled"}, nil
		}
		if !errors.Is(err, os.ErrNotExist) || req.Action != "prepare" && req.Action != "status" {
			return claudeCutoverView{}, errClaudeTarget
		}
	}
	current, err := cli.inspect(ctx, r, req.Pin, saved.Marker)
	if err != nil {
		return claudeCutoverView{}, err
	}
	if saved.Operation == "" {
		if current.server != "" {
			if cli.checkHTTP(ctx, current.server, r.endpoint, true) == nil {
				return claudeCutoverView{State: "existing"}, nil
			}
			return claudeCutoverView{}, errClaudeExisting
		}
		if req.Action == "status" {
			return claudeCutoverView{State: "available"}, nil
		}
		if !current.userEnabled || !current.effectiveEnabled {
			return claudeCutoverView{}, errClaudeTarget
		}
		if err := cli.checkOld(ctx, true); err != nil {
			return claudeCutoverView{}, err
		}
		saved = claudeCutoverReceipt{
			Operation: rand.Text(), RootIdentity: req.Launch.RootIdentity, TargetCWD: cli.project,
			Endpoint: r.endpoint, Server: claudeCutoverName, Pin: req.Pin,
			Launch: req.Launch, Marker: rand.Text(), PreparedAt: time.Now(),
		}
		if err := saveClaudeCutover(path, saved); err != nil {
			return claudeCutoverView{}, errClaudePending
		}
	}
	view := claudeCutoverView{State: "pending", Operation: saved.Operation, Server: saved.Server}
	if saved.Readback || saved.DisableAcknowledged {
		view.State = "verify-new-chat"
	}
	if current.server != "" && current.server != saved.Server {
		return view, errClaudeTarget
	}

	if req.Action == "cancel" {
		return cli.cancelCutover(ctx, r, path, saved, current, view)
	}
	if req.Action == "prepare" && current.server == "" {
		if !current.userEnabled || !current.effectiveEnabled || !r.listenerReady() {
			return view, errClaudeTarget
		}
		if _, _, err := cli.invoke(ctx, true, "mcp", "add", "--transport", "http", "--scope", "user", saved.Server, r.endpoint,
			"--header", claudeConnectionHeader+": "+saved.Marker); err != nil {
			// A confirmed absence must not grant ownership of a future entry.
			if readback, readErr := cli.readMCPEntries(r, saved.Marker); readErr == nil && readback.server == "" {
				if err := os.Remove(path); err == nil {
					view.Operation = ""
					view.State = "available"
				}
			}
			return view, errClaudePending
		}
		current, err = cli.inspect(ctx, r, req.Pin, saved.Marker)
		if err != nil || current.server != saved.Server {
			return view, errClaudePending
		}
	}
	if current.server != saved.Server || cli.checkHTTP(ctx, saved.Server, r.endpoint, false) != nil {
		return view, errClaudePending
	}
	if saved.DisableAcknowledged && !saved.Readback {
		if current.userEnabled || current.effectiveEnabled || cli.checkOld(ctx, false) != nil {
			return view, errClaudePending
		}
		saved.Readback = true
		if saved.RetiredAt.IsZero() {
			saved.RetiredAt = time.Now()
		}
		if err := saveClaudeCutover(path, saved); err != nil {
			return view, errClaudePending
		}
	}
	if req.Action == "prepare" && saved.Completed.Mode == "" {
		return view, nil
	}
	source, ready := e.claudeSource(ctx, saved.Endpoint)
	if req.Action == "prepare" || req.Action == "status" {
		if ready && source == saved.Completed && !current.userEnabled && !current.effectiveEnabled && cli.checkOld(ctx, false) == nil {
			view.State = "complete"
		} else if ready && e.claudeObservedPassport(saved, source).Operation != "" {
			if saved.Readback {
				view.State = "ready-to-finish"
			} else {
				view.State = "ready-to-retire"
			}
		}
		return view, nil
	}
	if req.Passport == (claudeCutoverPassport{}) {
		req.Passport = e.claudeObservedPassport(saved, source)
	}
	if !ready || !saved.matchesPassport(req.Passport, source) {
		return view, errClaudePending
	}
	if saved.Readback && (current.userEnabled || current.effectiveEnabled) {
		return view, errClaudeTarget
	}
	if current.userEnabled {
		if !current.effectiveEnabled || cli.checkOld(ctx, true) != nil {
			return view, errClaudeTarget
		}
		if !cli.toggle(ctx, "disable") {
			return view, errClaudePending
		}
		saved.DisableAcknowledged = true
		saved.RetiredAt = time.Now()
		view.State = "verify-new-chat"
		if err := saveClaudeCutover(path, saved); err != nil {
			return view, errClaudePending
		}
	}
	current, err = cli.inspect(ctx, r, req.Pin, saved.Marker)
	if err != nil || current.userEnabled || current.effectiveEnabled || current.server != saved.Server ||
		cli.checkOld(ctx, false) != nil || cli.checkHTTP(ctx, saved.Server, r.endpoint, false) != nil {
		return view, errClaudePending
	}
	if actual, ok := e.claudeSource(ctx, saved.Endpoint); !ok || actual != source {
		return view, errClaudePending
	}
	if saved.Readback {
		saved.Completed = source
		if err := saveClaudeCutover(path, saved); err != nil {
			return view, errClaudePending
		}
		view.State = "complete"
		return view, nil
	}
	saved.Readback = true
	if saved.RetiredAt.IsZero() {
		saved.RetiredAt = time.Now()
	}
	if err := saveClaudeCutover(path, saved); err != nil {
		return view, errClaudePending
	}
	view.State = "verify-new-chat"
	return view, nil
}

func claudeCutoverPath(profileDir, root, identity string) string {
	return filepath.Join(profileDir, "client-claude-cutover-"+digest([]byte(root+identity))+".receipt")
}

func (e *editor) claudeObservedPassport(saved claudeCutoverReceipt, source claudeCutoverSource) claudeCutoverPassport {
	since := saved.PreparedAt
	if saved.Readback {
		since = saved.RetiredAt
	}
	if since.IsZero() || source.Mode == "" || source == saved.Completed {
		return claudeCutoverPassport{}
	}
	marker := digest([]byte(saved.Marker))
	s := e.service
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		p := session.claudePassport
		if session.claudeMarker == marker && session.claudeStarted.After(since) && p.passport.After(session.claudeStarted) &&
			p.selection == source.Selection && (source.Mode == sourceHTTP && p.revision == source.Revision || source.Mode == sourceEPF && p.pairing == source.Pairing) {
			return claudeCutoverPassport{saved.Operation, saved.RootIdentity, saved.TargetCWD, saved.Server, saved.Endpoint, source, saved.Readback}
		}
	}
	return claudeCutoverPassport{}
}

func (saved claudeCutoverReceipt) matchesPassport(passport claudeCutoverPassport, source claudeCutoverSource) bool {
	return passport == (claudeCutoverPassport{saved.Operation, saved.RootIdentity, saved.TargetCWD, saved.Server, saved.Endpoint, source, saved.Readback})
}

// The caller holds saveMu while using this source to authorize retirement.
func (e *editor) claudeSource(ctx context.Context, endpoint string) (claudeCutoverSource, bool) {
	saved, err := e.store.Read(ctx)
	if err != nil && !errors.Is(err, profile.ErrMissing) {
		return claudeCutoverSource{}, false
	}
	service := e.service
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.serve == nil || service.closing.Load() || service.ctx.Err() != nil || service.localMCPURL() != endpoint {
		return claudeCutoverSource{}, false
	}
	source := claudeCutoverSource{Mode: service.source, Revision: saved.Revision, Selection: service.selection}
	switch source.Mode {
	case sourceHTTP:
		current := service.live.Load()
		if current != nil && source.Revision != 0 && current.settings.Revision == source.Revision {
			return source, true
		}
	case sourceEPF:
		if service.epf != nil {
			status := service.epf.bridge.PairingStatus()
			if status.Ready && status.Paired && e.entry.key != "" {
				source.Pairing = status.Generation
				source.EPFOwner = digest([]byte(e.entry.key))
				return source, true
			}
		}
	}
	return claudeCutoverSource{}, false
}

func (cli claudeCutoverCLI) cancelCutover(ctx context.Context, r registration, path string, saved claudeCutoverReceipt, current claudeCutoverState, view claudeCutoverView) (claudeCutoverView, error) {
	if !current.userEnabled {
		if !saved.DisableAcknowledged || current.effectiveEnabled || !cli.toggle(ctx, "enable") {
			return view, errClaudePending
		}
		var err error
		current, err = cli.inspect(ctx, r, saved.Pin, saved.Marker)
		if err != nil {
			return view, err
		}
	}
	if !current.userEnabled || !current.effectiveEnabled || cli.checkOld(ctx, true) != nil {
		return view, errClaudePending
	}
	if current.server == claudeCutoverName {
		if _, _, err := cli.invoke(ctx, true, "mcp", "remove", "--scope", "user", saved.Server); err != nil {
			return view, errClaudePending
		}
		current, err := cli.inspect(ctx, r, saved.Pin, saved.Marker)
		if err != nil || current.server != "" {
			return view, errClaudePending
		}
	}
	if err := os.Remove(path); err != nil {
		return view, errClaudePending
	}
	return claudeCutoverView{State: "cancelled"}, nil
}

func saveClaudeCutover(path string, saved claudeCutoverReceipt) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".claude-cutover-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(saved)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

var errClaudeTarget = errors.New("Не удалось подтвердить профиль, настройки или пакет Claude Code")
var errClaudeExisting = errors.New("HTTP-подключение уже настроено и останется без изменений. Для этой записи автоматический переход недоступен")
var errClaudePending = errors.New("Подключение Claude Code не завершено. Повторите проверку")

type claudeCutoverCLI struct {
	installedCLI
	project string
	env     []string
	target  *claudeTarget
}

func (req claudeCutoverRequest) open(ctx context.Context, profileDir string) (claudeCutoverCLI, error) {
	launch := req.Launch
	home, err := shortcutHome(profileDir)
	if err != nil || launch.Root != filepath.Join(home, ".claude") || !filepath.IsAbs(launch.Project) ||
		launch.PID <= 1 || launch.Started == (unix.Timeval{}) || !req.Pin.Package.valid() ||
		req.OpenedShortcut != req.Pin.Package || !releaseTag.MatchString("v"+req.Pin.Version) {
		return claudeCutoverCLI{}, errClaudeTarget
	}
	project, err := filepath.EvalSymlinks(launch.Project)
	if err != nil || project != launch.Project {
		return claudeCutoverCLI{}, errClaudeTarget
	}
	apps, err := openClientRoot(filepath.Join(home, "Applications"))
	if err != nil {
		return claudeCutoverCLI{}, errShortcutFiles
	}
	defer apps.Close()
	working, err := readShortcut(home, apps, shortcutName)
	if err != nil || working != req.OpenedShortcut {
		return claudeCutoverCLI{}, errShortcutFiles
	}
	root, err := openClientRoot(launch.Root)
	if err != nil {
		return claudeCutoverCLI{}, errClaudeTarget
	}
	if identities(root) != launch.RootIdentity {
		root.Close()
		return claudeCutoverCLI{}, errClaudeTarget
	}
	program := filepath.Join(home, ".local", "share", "claude", "versions", qualifiedClaudeVersion)
	if !verifyAnthropicCLI(ctx, program) {
		root.Close()
		return claudeCutoverCLI{}, errClaudeTarget
	}
	env := slices.DeleteFunc(os.Environ(), func(key string) bool {
		return strings.HasPrefix(key, "CLAUDE_CONFIG_DIR=") || strings.HasPrefix(key, "CLAUDE_PROJECT_DIR=") || strings.HasPrefix(key, "HOME=")
	})
	env = append(env, "HOME="+home)
	// The verified launcher identifies the physical profile. The user action
	// explicitly targets a fresh invocation in that profile's home directory.
	cli := claudeCutoverCLI{installedCLI: installedCLI{program: program, home: home, root: launch.Root, dir: root}, project: home, env: env}
	out, _, err := cli.invoke(ctx, false, "--version")
	if err != nil || strings.TrimSpace(string(out)) != qualifiedClaudeVersion+" (Claude Code)" {
		root.Close()
		return claudeCutoverCLI{}, errClaudeTarget
	}
	return cli, nil
}

func (cli claudeCutoverCLI) invoke(ctx context.Context, write bool, args ...string) ([]byte, string, error) {
	if cli.target != nil {
		active, err := cli.target.active()
		if err != nil {
			return nil, "", errClaudeTarget
		}
		active.dir.Close()
		// Even a stock mcp get can rewrite global configuration.
		write = true
	}
	return cli.callFrom(ctx, cli.project, cli.env, write, args...)
}

func (cli claudeCutoverCLI) toggle(ctx context.Context, action string) bool {
	out, _, err := cli.invoke(ctx, true, "plugin", action, "--scope", "user", claudePackageID, "--json")
	var ack struct{ Command, Outcome, PluginID, Scope string }
	return err == nil && json.Unmarshal(out, &ack) == nil && ack.Command == action && ack.Outcome == "ok" &&
		ack.PluginID == claudePackageID && ack.Scope == "user"
}

func (cli claudeCutoverCLI) checkOld(ctx context.Context, enabled bool) error {
	out, stderr, err := cli.invoke(ctx, false, "mcp", "get", claudeOldServer)
	if enabled && err == nil && claudeReportHas(string(out), claudeOldServer+":", "Scope: Dynamic config (from command line)", "Status: ✔ Connected") {
		return nil
	}
	if !enabled && err != nil && strings.HasPrefix(strings.TrimSpace(string(out)+stderr), `No MCP server named "`+claudeOldServer+`".`) {
		return nil
	}
	return errClaudeTarget
}

func (cli claudeCutoverCLI) checkHTTP(ctx context.Context, server, endpoint string, requireConnected bool) error {
	out, _, err := cli.invoke(ctx, false, "mcp", "get", server)
	if err != nil || !claudeReportHas(string(out), server+":", "Type: http", "URL: "+endpoint) ||
		requireConnected && !claudeReportHas(string(out), "Status: ✔ Connected") {
		return errClaudePending
	}
	if server == claudeCutoverName && !claudeReportHas(string(out), "Scope: User config (available in all your projects)") {
		return errClaudeTarget
	}
	return nil
}

func claudeReportHas(out string, values ...string) bool {
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	for _, value := range values {
		if !slices.Contains(lines, value) {
			return false
		}
	}
	return true
}
