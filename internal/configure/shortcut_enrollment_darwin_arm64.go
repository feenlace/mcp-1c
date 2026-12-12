package configure

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
)

const shortcutEnrollmentName = "shortcut-codex-source.json"

type shortcutEnrollment struct {
	Root, Program, Endpoint string
	RootID                  shortcutIdentity
}

func writeShortcutJSON(dir, name string, value any) error {
	file, err := os.CreateTemp(dir, ".shortcut-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(json.NewEncoder(file).Encode(value), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, name))
}

func readShortcutJSON(dir, name string, value any) error {
	root, err := openClientRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := readShortcutFile(root, name, 8192)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (e *editor) enrollShortcutUpdate(ctx context.Context, approval codexSwitchActivation, endpoint string) {
	dir, err := openClientRoot(approval.root)
	if err != nil {
		return
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !os.SameFile(info, approval.rootIdentity) {
		return
	}
	cli := installedCLI{program: approval.program, home: approval.cwd, workDir: approval.cwd,
		root: approval.root, requested: approval.root, envKey: "CODEX_HOME", dir: dir}
	if installedCodexUpdateVersion(ctx, cli) != approval.pack.version {
		return
	}
	_ = writeShortcutJSON(e.store.Directory, shortcutEnrollmentName,
		shortcutEnrollment{approval.root, approval.program, endpoint, shortcutID(info)})
}

// Re-establish the narrow Codex scope and prove the owned HTTP route is still effective.
func shortcutUpdateClient(ctx context.Context, dir, home, endpoint string) (installedCLI, error) {
	var binding shortcutEnrollment
	if readShortcutJSON(dir, shortcutEnrollmentName, &binding) != nil ||
		binding.Root != filepath.Join(home, ".codex") || binding.Endpoint != endpoint || !filepath.IsAbs(binding.Program) {
		return installedCLI{}, errShortcutPublisher
	}
	physical, err := filepath.EvalSymlinks(binding.Program)
	if err != nil || physical != binding.Program {
		return installedCLI{}, errShortcutPublisher
	}
	root, err := openClientRoot(binding.Root)
	if err != nil {
		return installedCLI{}, errShortcutPublisher
	}
	cli := installedCLI{program: binding.Program, home: home, workDir: home, root: binding.Root,
		requested: binding.Root, envKey: "CODEX_HOME", dir: root}
	info, infoErr := root.Stat()
	current, readErr := readCodexConfig(root)
	config := filepath.Join(binding.Root, "config.toml")
	registration := registration{kind: "codex", name: "1c", receiptDir: dir}
	owned, receiptErr := loadReceipt(registration.receipt(config))
	if infoErr != nil || shortcutID(info) != binding.RootID || readErr != nil || receiptErr != nil ||
		owned.Root != cli.root || owned.Requested != cli.requested || owned.Content != digest([]byte(endpoint)) ||
		!reflect.DeepEqual(current.servers["1c"], map[string]any{"url": endpoint}) ||
		!freshCodexDefault(ctx, cli.program, home, cli.root) {
		root.Close()
		return installedCLI{}, errShortcutPublisher
	}
	effective, present, err := cli.codexEntry(ctx, "1c")
	if err != nil || !present || !codexHTTPEntry(effective, endpoint) || !cli.sameRoot() {
		root.Close()
		return installedCLI{}, errShortcutPublisher
	}
	return cli, nil
}
