//go:build darwin && arm64

package configure

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const codexTestEndpoint = "http://127.0.0.1:23456/mcp"

func codexSwitchFixture(t *testing.T, entries string) (registration, codexSwitchActivation, string, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, cwd := filepath.Join(home, ".codex"), filepath.Join(home, "project")
	packageRoot := filepath.Join(root, "plugins", "cache", "feenlace", codexMarketplacePlugin, "1.25.2")
	for _, dir := range []string{cwd, filepath.Join(packageRoot, "bin"), filepath.Join(packageRoot, ".codex-plugin")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"name":"mcp-1c-darwin-arm64","version":"1.25.2","mcpServers":{"1c":{"command":"/bin/sh","cwd":".","args":["bin/launch.sh","--stdio","--marketplace"],"env_vars":["MCP_1C_BASE_URL"]}}}`
	launcher := "fixture launcher bytes"
	write(filepath.Join(packageRoot, ".codex-plugin", "plugin.json"), manifest, 0600)
	write(filepath.Join(packageRoot, "bin", "launch.sh"), launcher, 0700)
	config := filepath.Join(root, "config.toml")
	write(config, "[plugins.\"mcp-1c-darwin-arm64@feenlace\"]\nenabled = true\n"+entries, 0600)
	write(filepath.Join(home, "codex"), `#!/bin/sh
set -eu
config="$CODEX_HOME/config.toml"
here=$(/bin/pwd -P)
case "$2" in
  get)
    [ "$here" = "$CODEX_TEST_PROJECT" ] || [ "$here" = "$HOME" ]
    if /usr/bin/grep -Fqx "[mcp_servers.$3]" "$config"; then
      printf '{"name":"%s","enabled":true,"transport":{"type":"streamable_http","url":"http://127.0.0.1:23456/mcp"}}\n' "$3"
    elif [ "$3" = '1c' ]; then
      printf '{"name":"1c","enabled":true,"transport":{"type":"stdio","command":"/bin/sh","args":["bin/launch.sh","--stdio","--marketplace"],"env_vars":["MCP_1C_BASE_URL"],"cwd":"%s/."}}\n' "$CODEX_TEST_PACKAGE"
    else
      printf "Error: No MCP server named '%s' found.\n" "$3" >&2
      exit 1
    fi ;;
  remove)
    [ "$here" = "$CODEX_TEST_PROJECT" ]
    [ "$3" = 'feenlace-1c' ]
    printf 'remove %s\n' "$3" >> "$CODEX_TEST_WRITES"
    /usr/bin/sed -i '' '/^\[mcp_servers\.feenlace-1c\]$/,$d' "$config" ;;
  add)
    [ "$here" = "$CODEX_TEST_PROJECT" ]
    [ "$3" = '1c' ] && [ "$4" = '--url' ]
    printf 'add %s\n' "$3" >> "$CODEX_TEST_WRITES"
    [ "${CODEX_TEST_FAIL_ADD:-}" = '' ]
    printf '\n[mcp_servers.%s]\nurl = "%s"\n' "$3" "$5" >> "$config"
    [ "${CODEX_TEST_FAIL_AFTER_ADD:-}" = '' ] ;;
  *) exit 99 ;;
esac
`, 0700)
	writes := filepath.Join(home, "writes")
	for key, value := range map[string]string{
		"HOME": home, "CODEX_HOME": root, "PATH": home + ":/usr/bin:/bin",
		"CODEX_TEST_PACKAGE": packageRoot, "CODEX_TEST_PROJECT": cwd, "CODEX_TEST_WRITES": writes,
	} {
		t.Setenv(key, value)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	service := &service{ctx: context.Background(), port: 23456, serve: &http.Server{}}
	r := registration{kind: "codex", name: "1c", action: "add", endpoint: codexTestEndpoint, receiptDir: t.TempDir(), service: service, state: &clientRegistrationState{}}
	approval := codexSwitchActivation{
		confirmed: true, root: root, cwd: cwd, rootIdentity: info, program: filepath.Join(home, "codex"),
		scope:    func(_ context.Context, path, workingDir string) bool { return path == root && workingDir == cwd },
		shortcut: func(_ context.Context, endpoint string) bool { return endpoint == codexTestEndpoint },
		readDuplicate: func(_ context.Context, path, name, endpoint string) bool {
			return path == root && name == "feenlace-1c" && endpoint == codexTestEndpoint
		},
		pack: codexSwitchPackage{"1.25.2", digest([]byte(manifest)), digest([]byte(launcher))},
	}
	return r, approval, config, writes
}

func TestCodexSwitchRefusesBeforeAnyMutation(t *testing.T) {
	for _, test := range []struct {
		name, config string
		change       func(*codexSwitchActivation)
	}{
		{name: "no explicit confirmation", change: func(p *codexSwitchActivation) { p.confirmed = false }},
		{name: "unconfirmed shortcut", change: func(p *codexSwitchActivation) { p.shortcut = func(context.Context, string) bool { return false } }},
		{name: "effective context unconfirmed", change: func(p *codexSwitchActivation) { p.scope = func(context.Context, string, string) bool { return false } }},
		{name: "different physical profile", change: func(p *codexSwitchActivation) { p.root = filepath.Dir(p.root) }},
		{name: "different pinned launcher", change: func(p *codexSwitchActivation) { p.pack.launcherHash = digest([]byte("different")) }},
		{name: "same name raw user record", config: "[mcp_servers.1c]\nurl = \"" + codexTestEndpoint + "\"\n"},
		{name: "duplicate without ownership", config: "[mcp_servers.feenlace-1c]\nurl = \"" + codexTestEndpoint + "\"\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, approval, config, writes := codexSwitchFixture(t, test.config)
			before := mustReadCodexTestFile(t, config)
			if test.change != nil {
				test.change(&approval)
			}
			if view := r.switchCodexClient(context.Background(), approval); view.Removable {
				t.Fatalf("unverified context gained removal rights: %+v", view)
			}
			if before != mustReadCodexTestFile(t, config) {
				t.Fatal("refusal changed config")
			}
			if _, err := os.Stat(writes); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refusal invoked a writer: %v", err)
			}
			entries, err := os.ReadDir(r.receiptDir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("unexpected receipt on refusal: %v %v", entries, err)
			}
		})
	}
}

func TestCodexSwitchGuardIsSeparateFromOrdinaryRegistration(t *testing.T) {
	r, approval, config, writes := codexSwitchFixture(t, "")
	before := mustReadCodexTestFile(t, config)
	if view := r.runPlatform(context.Background()); !strings.Contains(view.Message, "Имя занято") {
		t.Fatalf("ordinary writer did not refuse occupied 1c: %+v", view)
	}
	if before != mustReadCodexTestFile(t, config) {
		t.Fatal("ordinary registration changed the profile")
	}
	view := r.switchCodexClient(context.Background(), approval)
	if !view.Removable || mustReadCodexTestFile(t, writes) != "add 1c\n" {
		t.Fatalf("expected the explicit owned swap: %+v", view)
	}
	view = r.switchCodexClient(context.Background(), approval)
	if !view.Removable || mustReadCodexTestFile(t, writes) != "add 1c\n" {
		t.Fatalf("repeat was not idempotent: %+v", view)
	}
}

func TestCodexSwitchResumesAfterOwnedDuplicateRemoval(t *testing.T) {
	r, approval, config, writes := codexSwitchFixture(t, "[mcp_servers.feenlace-1c]\nurl = \""+codexTestEndpoint+"\"\n")
	duplicate := r
	duplicate.name = "feenlace-1c"
	if err := recordReceipt(duplicate.receipt(config), approval.root, approval.root, []byte(r.endpoint)); err != nil {
		t.Fatal(err)
	}
	intent := r.receipt(config + "#codex-switch")
	t.Setenv("CODEX_TEST_FAIL_ADD", "yes")
	if view := r.switchCodexClient(context.Background(), approval); view.Removable {
		t.Fatalf("failed second write appeared completed: %+v", view)
	}
	if got := mustReadCodexTestFile(t, writes); got != "remove feenlace-1c\nadd 1c\n" {
		t.Fatalf("unexpected mutation sequence: %q", got)
	}
	if _, err := os.Stat(intent); err != nil || strings.Contains(mustReadCodexTestFile(t, config), "mcp_servers.") {
		t.Fatalf("expected durable intent and unshadowed baseline: %v", err)
	}
	t.Setenv("CODEX_TEST_FAIL_ADD", "")
	r.state = &clientRegistrationState{}
	if view := r.switchCodexClient(context.Background(), approval); !view.Removable {
		t.Fatalf("retry did not complete from authoritative state: %+v", view)
	}
	if got := mustReadCodexTestFile(t, writes); got != "remove feenlace-1c\nadd 1c\nadd 1c\n" {
		t.Fatalf("retry reissued the old removal: %q", got)
	}
	if _, err := os.Stat(intent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected completed intent to be gone: %v", err)
	}
}

func TestCodexSwitchReconcilesAnAppliedSecondWriteWithoutAdoptingIt(t *testing.T) {
	for _, test := range []struct {
		name, change, message string
		conflictingReceipt    bool
	}{
		{name: "exact result", message: "Подключение 1c уже работает"},
		{name: "old alias reappeared", change: "\n[mcp_servers.feenlace-1c]\nurl = \"" + codexTestEndpoint + "\"\n", message: "Не удалось подтвердить"},
		{name: "conflicting target receipt", conflictingReceipt: true, message: "Не удалось подтвердить"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, approval, config, writes := codexSwitchFixture(t, "[mcp_servers.feenlace-1c]\nurl = \""+codexTestEndpoint+"\"\n")
			duplicate := r
			duplicate.name = "feenlace-1c"
			if err := recordReceipt(duplicate.receipt(config), approval.root, approval.root, []byte(r.endpoint)); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CODEX_TEST_FAIL_AFTER_ADD", "yes")
			if view := r.switchCodexClient(context.Background(), approval); view.Removable {
				t.Fatalf("failed writer granted removal rights: %+v", view)
			}
			intent := r.receipt(config + "#codex-switch")
			if _, err := os.Stat(intent); err != nil {
				t.Fatalf("expected a pending intent: %v", err)
			}
			expected := mustReadCodexTestFile(t, config)
			if !strings.Contains(expected, "[mcp_servers.1c]") || strings.Contains(expected, "[mcp_servers.feenlace-1c]") {
				t.Fatal("fixture did not apply the switch before reporting failure")
			}
			if test.change != "" {
				expected += test.change
				if err := os.WriteFile(config, []byte(expected), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var previousReceipt string
			if test.conflictingReceipt {
				if err := recordReceipt(r.receipt(config), approval.root, approval.root, []byte("other endpoint")); err != nil {
					t.Fatal(err)
				}
				previousReceipt = mustReadCodexTestFile(t, r.receipt(config))
			}
			r.state = &clientRegistrationState{}
			if view := r.switchCodexClient(context.Background(), approval); view.Removable || !strings.Contains(view.Message, test.message) {
				t.Fatalf("unexpected recovery result: %+v", view)
			}
			if mustReadCodexTestFile(t, writes) != "remove feenlace-1c\nadd 1c\n" || mustReadCodexTestFile(t, config) != expected {
				t.Fatal("recovery issued a new CLI write or changed the configuration")
			}
			if test.conflictingReceipt {
				if mustReadCodexTestFile(t, r.receipt(config)) != previousReceipt {
					t.Fatal("recovery changed the conflicting receipt")
				}
			} else if _, err := os.Stat(r.receipt(config)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("recovery gave unconfirmed configuration an ownership receipt: %v", err)
			}
			keepIntent := test.change != "" || test.conflictingReceipt
			if _, err := os.Stat(intent); keepIntent && err != nil || !keepIntent && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected intent state: %v", err)
			}
		})
	}
}

func TestCodexSwitchDoesNotAdoptAnUnconfirmedWrite(t *testing.T) {
	r, approval, config, writes := codexSwitchFixture(t, "")
	t.Setenv("CODEX_TEST_FAIL_AFTER_ADD", "yes")
	if view := r.switchCodexClient(context.Background(), approval); view.Removable {
		t.Fatalf("failed writer granted removal rights: %+v", view)
	}
	observed := mustReadCodexTestFile(t, config)
	if !strings.Contains(observed, "[mcp_servers.1c]") {
		t.Fatal("fixture did not simulate an applied but unconfirmed write")
	}
	if view := r.switchCodexClient(context.Background(), approval); view.Removable {
		t.Fatalf("retry adopted the unconfirmed entry: %+v", view)
	}
	if mustReadCodexTestFile(t, writes) != "add 1c\n" || mustReadCodexTestFile(t, config) != observed {
		t.Fatal("retry mutated the unconfirmed record")
	}
}

func mustReadCodexTestFile(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}
