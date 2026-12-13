//go:build darwin || linux || windows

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
	"strings"
	"testing"
)

func directClaudeFixture(t *testing.T) (string, registration) {
	t.Helper()
	t.Setenv("ProgramFiles", t.TempDir())
	service := &service{ctx: t.Context(), port: 23456, serve: &http.Server{}}
	return t.TempDir(), registration{
		kind: "claude", name: "fixture", endpoint: service.localMCPURL(), action: "add",
		service: service, state: &clientRegistrationState{}, receiptDir: t.TempDir(),
	}
}

func writeClaudeFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireClaudeFixture(t *testing.T, path, expected string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != expected {
		t.Fatal("the configuration or an unrelated file changed")
	}
}

func TestClaudeManualInstructionsUseTheVisibleOwnerPath(t *testing.T) {
	home, registration := directClaudeFixture(t)
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	editor := &editor{store: dumpTestStore(t), service: registration.service, role: standaloneRole}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".claude.json")
	writeClaudeFixture(t, path, "{}\n")

	status := func(chat chatEntry) registrationView {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/client", nil)
		request.PostForm = url.Values{"client": {"claude"}, "action": {"status"}, "name": {registration.name}}
		writer := httptest.NewRecorder()
		editor.configureClient(writer, request, chat)
		var reply response
		if writer.Code != http.StatusOK || json.Unmarshal(writer.Body.Bytes(), &reply) != nil || reply.Registration == nil {
			t.Fatal("expected the manual registration view")
		}
		return *reply.Registration
	}

	owner := status(chatEntry{})
	if owner.ConfigPath != path || strings.Contains(owner.Instructions, path) || !strings.HasPrefix(owner.Instructions, "Добавьте в этот файл ") {
		t.Error("the owner path must be shown once beside the manual instructions")
	}
	standaloneInstructions := status(chatEntry{ID: "fixture-chat", Client: "Claude Code"})
	if standaloneInstructions.ConfigPath != "" || !strings.Contains(standaloneInstructions.Instructions, path) || standaloneInstructions.Command != owner.Command {
		t.Error("manual instructions without a separate path must still identify the file")
	}
	requireClaudeFixture(t, path, "{}\n")
}

func TestClaudeDirectPreservesJSONAndLegacyState(t *testing.T) {
	home, r := directClaudeFixture(t)
	root := filepath.Join(home, ".claude")
	manifest := filepath.Join(root, r.pluginPath())
	if err := os.MkdirAll(filepath.Dir(manifest), 0700); err != nil {
		t.Fatal(err)
	}
	writeClaudeFixture(t, manifest, string(r.manifest()))
	legacyReceipt := r.receipt("legacy-owned-placement")
	if err := recordReceipt(legacyReceipt, root, root, r.manifest()); err != nil {
		t.Fatal(err)
	}
	const original = "{\r\n \"unknown\":9007199254740993,\n \"mcpServers\" : { \"neighbor\":{\"type\":\"stdio\",\"command\":\"test\"} },\n \"projects\":{\"/p\":{\"mcpServers\":{\"fixture\":{\"url\":\"http://local.invalid\"}}}} }\n"
	path := filepath.Join(home, ".claude.json")
	writeClaudeFixture(t, path, original)
	expectedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	r.action = "status"
	if view := r.runClaude(home, "", true); view.Removable || view.Suitable || view.Matched || !view.Absent || view.Outcome != "checked" || view.ConfigPath != expectedPath || view.Notice == "" {
		t.Fatal("a legacy plugin was treated as a direct record or reported without its notice")
	}
	requireClaudeFixture(t, path, original)
	r.action = "add"
	if view := r.runClaude(home, "", true); !view.Removable || !view.Suitable || !view.Matched || view.Absent || view.Outcome != "applied" {
		t.Fatalf("direct MCP was not created: %s", view.Message)
	}
	added, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	global, err := claudeObject(added, "mcpServers")
	if err != nil {
		t.Fatal(err)
	}
	servers, err := claudeObject(global.member.value, r.name)
	if err != nil || !bytes.Equal(replaceClaudeServers(added, global.member, servers.member.remove(global.member.value)), []byte(original)) {
		t.Fatal("existing bytes or arbitrary precision were changed")
	}
	if view := r.runClaude(home, "", true); view.Outcome != "checked" || !view.Removable {
		t.Fatal("repeat did not find the owned record")
	}
	requireClaudeFixture(t, path, string(added))

	// A user or the stock CLI can replace the whole inode and edit other fields.
	changed := strings.Replace(string(added), "9007199254740993", "9007199254740995", 1)
	replacement := filepath.Join(home, "replacement.json")
	writeClaudeFixture(t, replacement, changed)
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	legacyChanged := string(r.manifest()) + "\n"
	writeClaudeFixture(t, manifest, legacyChanged)
	r.state = &clientRegistrationState{}
	r.action = "remove"
	if view := r.runClaude(home, "", false); view.Outcome != "applied" || view.Removable {
		t.Fatalf("owned entry could not be removed after a rewrite: %s", view.Message)
	}
	requireClaudeFixture(t, path, strings.Replace(original, "9007199254740993", "9007199254740995", 1))
	requireClaudeFixture(t, manifest, legacyChanged)
	if _, err := loadReceipt(legacyReceipt); err != nil {
		t.Fatal("legacy receipt did not survive direct actions")
	}
}

func TestClaudeDirectChoosesActiveFileAndPreservesUserEntry(t *testing.T) {
	home, r := directClaudeFixture(t)
	root := filepath.Join(home, ".claude")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	active, modern, defaultPath := filepath.Join(root, ".config.json"), filepath.Join(root, ".claude.json"), filepath.Join(home, ".claude.json")
	writeClaudeFixture(t, modern, `{"modern":true}`)
	writeClaudeFixture(t, defaultPath, `{"default":true}`)
	user := `{"mcpServers":{"fixture":{"type":"http","url":"` + r.endpoint + `"}}}`
	writeClaudeFixture(t, active, user)
	if view := r.runClaude(home, root, true); !view.Suitable || view.Removable || view.Outcome != "checked" {
		t.Fatal("the preexisting user entry was not usable")
	}
	r.action = "remove"
	if view := r.runClaude(home, "", true); view.Outcome != "failed" {
		t.Fatal("a user entry acquired deletion rights")
	}
	requireClaudeFixture(t, active, user)
	if err := os.Remove(active); err != nil {
		t.Fatal(err)
	}
	r.action = "add"
	if view := r.runClaude(home, root, true); !view.Removable {
		t.Fatalf("explicit default-shaped override did not resolve in the selected directory: %s", view.Message)
	}
	requireClaudeFixture(t, defaultPath, `{"default":true}`)
	writeClaudeFixture(t, modern, user)
	r.action = "status"
	if view := r.runClaude(home, root, false); !view.Suitable || view.Removable {
		t.Fatal("replacing an owned record by a manual equal URL retained deletion rights")
	}
	user = `{"mcpServers":{"fixture":{"type":"http","url":"http://127.0.0.1:2/mcp"}}}`
	writeClaudeFixture(t, modern, user)
	r.action = "add"
	if view := r.runClaude(home, root, true); !view.NameError || view.Removable {
		t.Fatal("different HTTP URL did not cause an understandable name conflict")
	}
	requireClaudeFixture(t, modern, user)
}

func TestClaudeDirectStartsOneMissingOverrideDirectory(t *testing.T) {
	home, r := directClaudeFixture(t)
	root := filepath.Join(home, "Новый каталог Claude")
	r.action = "status"
	if view := r.runClaude(home, root, true); view.Outcome != "checked" || view.Removable {
		t.Fatal("a missing override did not show an absent record")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("status created a Claude directory")
	}
	r.action = "add"
	if view := r.runClaude(home, root, true); view.Outcome != "applied" || !view.Removable {
		t.Fatalf("add did not create its one missing directory: %s", view.Message)
	}
	file := filepath.Join(root, ".claude.json")
	data, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(data, []byte(`"fixture":{"type":"http"`)) {
		t.Fatal("direct record missing in the new directory")
	}
	unsafeParent := filepath.Join(home, "absent-parent")
	if view := r.runClaude(home, filepath.Join(unsafeParent, "selected"), true); view.Outcome != "failed" {
		t.Fatal("add created a chain of missing settings directories")
	}
	if _, err := os.Stat(unsafeParent); !os.IsNotExist(err) {
		t.Fatal("add created a missing ancestor")
	}
}

func TestClaudeDirectRejectsObservedBusyOrChangedTarget(t *testing.T) {
	home, r := directClaudeFixture(t)
	path := filepath.Join(home, ".claude.json")
	lock := path + ".lock"
	if err := os.Mkdir(lock, 0700); err != nil {
		t.Fatal(err)
	}
	if view := r.runClaude(home, "", true); view.Outcome != "attention" {
		t.Fatal("a busy client lock did not stop publication")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("busy operation created a file")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal("operation removed the external lock")
	}

	target, err := openClaudeTarget(home, "")
	if err != nil {
		t.Fatal(err)
	}
	defer target.dir.Close()
	unlock, err := lockClaudeTarget(target)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	alias, err := openClaudeTarget(home, home)
	if err != nil {
		t.Fatal(err)
	}
	defer alias.dir.Close()
	if second, err := lockClaudeTarget(alias); !errors.Is(err, errClaudeConfigBusy) {
		if second != nil {
			second()
		}
		t.Fatal("an alternative selection admitted a second producer for the same file")
	}

	before, err := target.read()
	if err != nil {
		t.Fatal(err)
	}
	const foreign = `{"user":9007199254740993}`
	stage, err := stageClaudeFile(target.dir, before, []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer stage.close()
	writeClaudeFixture(t, path, foreign)
	if err := stage.publish(filepath.Base(path), false); err == nil {
		t.Fatal("no-replace publication replaced a newly created file")
	}
	requireClaudeFixture(t, path, foreign)
	before, err = target.read()
	if err != nil {
		t.Fatal(err)
	}
	if err := target.commit(before, []byte("{}"), func() bool {
		writeClaudeFixture(t, path, `{"changed":true}`)
		return true
	}); !errors.Is(err, errClaudeConfigChanged) {
		t.Fatal("an observed changed input was overwritten")
	}
	requireClaudeFixture(t, path, `{"changed":true}`)
	before, err = target.read()
	if err != nil {
		t.Fatal(err)
	}
	if err := target.commit(before, []byte("{}"), func() bool {
		if err := os.Mkdir(filepath.Join(home, ".claude"), 0700); err != nil {
			t.Fatal(err)
		}
		writeClaudeFixture(t, filepath.Join(home, ".claude", ".config.json"), foreign)
		return true
	}); !errors.Is(err, errClaudeConfigChanged) {
		t.Fatal("an observed change of active filename was overwritten")
	}
	requireClaudeFixture(t, path, `{"changed":true}`)
}

func TestClaudeDirectRefusesBadConfigAndLinkedFile(t *testing.T) {
	home, r := directClaudeFixture(t)
	path := filepath.Join(home, ".claude.json")
	for _, raw := range []string{
		`{}` + `{}`,
		`{"mcpServers":null}`,
		`{"mcpServers":{},"mcpServers":{}}`,
		`{"mcpServers":{"fixture":{},"\u0066ixture":{}}}`,
	} {
		writeClaudeFixture(t, path, raw)
		if view := r.runClaude(home, "", true); view.Outcome != "failed" {
			t.Fatal("invalid or ambiguous configuration accepted a write")
		}
		requireClaudeFixture(t, path, raw)
	}
	writeClaudeFixture(t, path, "{}")
	if err := os.Link(path, filepath.Join(home, "linked.json")); err != nil {
		t.Fatal(err)
	}
	if view := r.runClaude(home, "", true); view.Outcome != "failed" {
		t.Fatal("a configuration with an extra hard link accepted a write")
	}
	requireClaudeFixture(t, path, "{}")
}
