package configure

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

const windowsClientTestEndpoint = "http://127.0.0.1:23456/mcp"

func TestWindowsClientStatusExposesFirstChatToOwner(t *testing.T) {
	bin := t.TempDir()
	program := filepath.Join(bin, "codex.exe")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	config := filepath.Join(root, "config.toml")
	if err := os.WriteFile(config, []byte("[mcp_servers.fixture]\nurl = '"+windowsClientTestEndpoint+"'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &service{ctx: t.Context(), port: 23456, serve: &http.Server{}}
	e := &editor{store: dumpTestStore(t), service: s, role: standaloneRole}
	status := func(name string, owner bool) registrationView {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/client", nil)
		r.PostForm = url.Values{"client": {"codex"}, "action": {"status"}, "name": {name}}
		chat := chatEntry{}
		if !owner {
			chat = chatEntry{ID: "fixture-chat", Client: "Codex"}
		}
		w := httptest.NewRecorder()
		e.configureClient(w, r, chat)
		var got response
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Registration == nil {
			t.Fatalf("status did not return a registration view: HTTP %d", w.Code)
		}
		return *got.Registration
	}
	if view := status("fixture", true); view.Outcome != "checked" || !view.Suitable || !view.Matched || view.Removable || view.ConfigPath != config {
		t.Fatalf("owner's matching Windows record did not qualify for guidance: %+v", view)
	}
	if view := status("fixture", false); view.Outcome != "checked" || view.Suitable || !view.Matched || view.ConfigPath != "" || view.ProfileKind != "" {
		t.Fatal("scoped chat supplied standalone guidance or a profile path")
	}
	if view := status("other", true); view.Outcome != "checked" || view.Suitable {
		t.Fatal("missing record supplied guidance")
	}
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	if view := status("fixture", true); view.Outcome != "failed" || view.Suitable {
		t.Fatal("unavailable client supplied guidance")
	}
}

func TestWindowsClaudeRegistrationAcceptsReservedFilenameAsJSONKey(t *testing.T) {
	home, r := directClaudeFixture(t)
	override := t.TempDir()
	bin := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", override)
	t.Setenv("PATH", bin)
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude.exe"), program, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(override, "skills", "fixture", ".claude-plugin", "plugin.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	writeClaudeFixture(t, legacy, string(r.manifest()))
	r.name = "con"
	if view := r.runPlatform(t.Context()); view.Outcome != "applied" || view.NameError || !view.Removable {
		t.Fatalf("Windows JSON key con was rejected: %s", view.Message)
	}
	data, err := os.ReadFile(filepath.Join(override, ".claude.json"))
	if err != nil || !bytes.Contains(data, []byte(`"con":{"type":"http"`)) {
		t.Fatal("the Windows client route did not save its direct entry")
	}
	requireClaudeFixture(t, legacy, string(registration{name: "fixture", endpoint: r.endpoint}.manifest()))
}

func TestWindowsClientDefaultAndOverrideLocations(t *testing.T) {
	scratch := t.TempDir()
	t.Setenv("USERPROFILE", scratch)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home, err := windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DEFAULT)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, key, want string }{
		{"codex", "CODEX_HOME", filepath.Join(home, ".codex")},
		{"claude", "CLAUDE_CONFIG_DIR", filepath.Join(scratch, ".claude")},
	} {
		_, root, key, err := windowsClientLocation(tc.kind)
		if err != nil || key != tc.key || root != tc.want {
			t.Fatalf("wrong default root for %s: %v", tc.kind, err)
		}
		override := filepath.Join(scratch, tc.kind)
		t.Setenv(tc.key, override)
		_, root, _, err = windowsClientLocation(tc.kind)
		if err != nil || root != override {
			t.Fatalf("wrong override root for %s: %v", tc.kind, err)
		}
		t.Setenv(tc.key, "relative")
		if _, _, _, err := windowsClientLocation(tc.kind); err == nil {
			t.Fatalf("%s accepted a relative override", tc.kind)
		}
	}

}

func newWindowsClientFixture(t *testing.T, path string) installedCLI {
	t.Helper()
	root, err := openWindowsClientDir(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	id, err := windowsClientID(root)
	if err != nil {
		t.Fatal(err)
	}
	return installedCLI{dir: root, root: path, requested: path, identity: id}
}

func TestWindowsCodexReceiptFollowsDirectoryNotTOMLFile(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "codex")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "config.toml")
	content := "maximum = 9223372036854775807\n[mcp_servers.fixture]\nurl = '" + windowsClientTestEndpoint + "'\n"
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	cli := newWindowsClientFixture(t, root)
	s := &service{ctx: t.Context(), port: 23456, serve: &http.Server{}}
	r := registration{kind: "codex", name: "fixture", action: "status", endpoint: windowsClientTestEndpoint, service: s, receiptDir: t.TempDir(), state: &clientRegistrationState{}}
	receipt := r.receipt(cli.codexReceiptPath(config))
	if err := recordReceipt(receipt, cli.requested, cli.root, cli.codexReceiptStamp(r.endpoint)); err != nil {
		t.Fatal(err)
	}
	if v := r.codex(t.Context(), cli); !v.Suitable || !v.Removable {
		t.Fatal("passive status did not confirm the own record")
	}
	replacement := filepath.Join(root, "replacement.toml")
	content = "typed_neighbor = true\n" + content
	if err := os.WriteFile(replacement, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, config); err != nil {
		t.Fatal(err)
	}
	if v := r.codex(t.Context(), cli); !v.Suitable || !v.Removable {
		t.Fatal("file replacement in the same root lost the receipt")
	}
	cli.dir.Close()
	if err := os.Rename(root, filepath.Join(home, "previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("[bad TOML"), 0600); err != nil {
		t.Fatal(err)
	}
	restored := newWindowsClientFixture(t, root)
	if cli.identity == restored.identity {
		t.Fatal("fixture did not replace physical directory")
	}
	if v := r.codex(t.Context(), restored); v.Suitable || v.Removable {
		t.Fatal("malformed TOML supplied a registration")
	}
	if _, err := os.Stat(receipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the different directory did not revoke the old receipt before parsing")
	}
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if v := r.codex(t.Context(), restored); !v.Suitable || v.Removable {
		t.Fatal("restored directory inherited a deletion receipt")
	}
	bytes, err := os.ReadFile(config)
	if err != nil || string(bytes) != content {
		t.Fatal("passive check changed the restored file")
	}
	restored.dir.Close()
	if err := os.Rename(root, filepath.Join(home, "replacement")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(home, "previous"), root); err != nil {
		t.Fatal(err)
	}
	original := newWindowsClientFixture(t, root)
	if original.identity != cli.identity {
		t.Fatal("fixture did not restore the original physical directory")
	}
	if v := r.codex(t.Context(), original); !v.Suitable || v.Removable {
		t.Fatal("restoring the original directory revived the lost deletion receipt")
	}
}

func TestWindowsCodexReplacementComparesInheritedReaders(t *testing.T) {
	base := t.TempDir()
	old := filepath.Join(base, "previous")
	root := filepath.Join(base, "current")
	for _, path := range []string{old, root} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(old, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	cli := newWindowsClientFixture(t, root)
	if err := checkWindowsCodexReplacement(cli.dir); err != nil {
		t.Fatalf("a missing config must allow creation: %v", err)
	}
	previousConfig := filepath.Join(old, "config.toml")
	config := filepath.Join(root, "config.toml")
	const content = "typed_neighbor = true\n"
	if err := os.WriteFile(previousConfig, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(previousConfig, config); err != nil {
		t.Fatal(err)
	}
	if _, err := readCodexConfig(cli.dir); err != nil {
		t.Fatalf("fixture should be readable with safe inherited ACL and a stale reader: %v", err)
	}
	if err := checkWindowsCodexReplacement(cli.dir); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("a stale inherited DACL did not block replacement: %v", err)
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != content {
		t.Fatal("replacement check changed the refused config")
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkWindowsCodexReplacement(cli.dir); err != nil {
		t.Fatalf("the normal inherited ACL must allow replacement: %v", err)
	}
	items, err := os.ReadDir(root)
	if err != nil || len(items) != 1 || items[0].Name() != "config.toml" {
		t.Fatal("an ACL witness remained after the check")
	}
}

func TestWindowsClientDirectoriesPinNamesButAllowFileReplacement(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "client")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	cli := newWindowsClientFixture(t, root)
	skills, err := openWindowsClientChild(cli.dir, "skills", clientRead, windows.FILE_CREATE, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { skills.Close() })
	skillsPath := filepath.Join(root, "skills")
	movedSkills := filepath.Join(root, "moved-skills")
	movedRoot := filepath.Join(base, "moved-client")
	if err := os.Rename(root, movedRoot); err == nil {
		t.Fatal("the destination could be renamed while its handle was held")
	}
	if err := os.Rename(skillsPath, movedSkills); err == nil {
		t.Fatal("the skills directory could be renamed during publication")
	}
	for _, name := range []string{"config.toml", "replacement.toml"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(filepath.Join(root, "replacement.toml"), filepath.Join(root, "config.toml")); err != nil {
		t.Fatalf("the directory pin blocked replacing a child file: %v", err)
	}
	if err := skills.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(skillsPath, movedSkills); err != nil {
		t.Fatalf("the skills pin survived close: %v", err)
	}
	if err := cli.dir.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, movedRoot); err != nil {
		t.Fatalf("the client root pin survived close: %v", err)
	}
}

func TestWindowsClientLockSharesPhysicalDirectory(t *testing.T) {
	cli := newWindowsClientFixture(t, t.TempDir())
	first, err := windowsClientLock(cli.identity)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if first != 0 {
			windows.CloseHandle(first)
		}
	}()
	if second, err := windowsClientLock(cli.identity); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if second != 0 {
			windows.CloseHandle(second)
		}
		t.Fatal("same physical directory admitted a second producer")
	}
	windows.CloseHandle(first)
	first = 0
	reopened, err := windowsClientLock(cli.identity)
	if err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(reopened)
}

func TestWindowsClaudeDirectPolicyAndOwnedRemoval(t *testing.T) {
	programFiles := t.TempDir()
	t.Setenv("ProgramFiles", programFiles)
	managed := filepath.Join(programFiles, "ClaudeCode")
	if err := os.Mkdir(managed, 0700); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(managed, "managed-mcp.json")
	root := t.TempDir()
	s := &service{ctx: t.Context(), port: 23456, serve: &http.Server{}}
	r := registration{kind: "claude", name: "con", action: "add", endpoint: windowsClientTestEndpoint, service: s, receiptDir: t.TempDir(), state: &clientRegistrationState{}}
	if err := os.WriteFile(policy, []byte(`{"mcpServers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if v := r.runClaude(root, "", true); v.Suitable || v.Outcome != "failed" || v.Message != claudePolicyDenied {
		t.Fatalf("managed policy did not stop creation: %s", v.Outcome)
	}
	path := filepath.Join(root, ".claude.json")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("managed policy refusal wrote a user config")
	}
	if err := os.Remove(policy); err != nil {
		t.Fatal(err)
	}
	if v := r.runClaude(root, "", true); !v.Suitable || !v.Removable || v.Outcome != "applied" {
		t.Fatalf("could not create direct MCP: %s: %s", v.Outcome, v.Message)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(data, []byte(`"con":{"type":"http"`)) {
		t.Fatal("a valid JSON key was not created")
	}
	if err := os.WriteFile(policy, []byte(`{"mcpServers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"status", "add"} {
		r.action = action
		if v := r.runClaude(root, "", true); v.Suitable || !v.Removable || v.Outcome != "attention" || v.Message != claudePolicyDenied {
			t.Fatalf("changed managed policy did not affect %s: %s", action, v.Outcome)
		}
	}
	r.action = "remove"
	if v := r.runClaude(root, "", true); v.Suitable || v.Removable || v.Outcome != "applied" {
		t.Fatalf("known own direct MCP was not removed: %s", v.Outcome)
	}
}
