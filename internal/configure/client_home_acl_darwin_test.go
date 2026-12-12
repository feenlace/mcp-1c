package configure

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestClaudeDirectAcceptsOnlyTheStockOwnerHomeACL(t *testing.T) {
	home, r := directClaudeFixture(t)
	for _, test := range []struct {
		path, rule string
	}{
		{home, "everyone deny delete"},
		{filepath.Join(home, "other-claude"), "everyone deny delete"},
	} {
		if test.path != home {
			if err := os.Mkdir(test.path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := exec.Command("/bin/chmod", "+a", test.rule, test.path).Run(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := exec.Command("/bin/chmod", "-N", test.path).Run(); err != nil {
				t.Error(err)
			}
		})
	}
	if view := r.runClaude(home, "", true); view.Outcome != "applied" || !view.Removable {
		t.Fatalf("stock owner HOME ACL prevented direct registration: %s", view.Message)
	}
	r.action = "status"
	if view := r.runClaude(home, "", false); view.Outcome != "checked" || !view.Removable {
		t.Fatal("stock owner HOME ACL prevented passive status")
	}
	r.action = "remove"
	if view := r.runClaude(home, "", false); view.Outcome != "applied" {
		t.Fatal("stock owner HOME ACL prevented removal")
	}
	r.action = "add"
	if view := r.runClaude(home, filepath.Join(home, "other-claude"), true); view.Outcome != "failed" {
		t.Fatal("the HOME ACL exception applied to an arbitrary profile directory")
	}
	unsafeOverride := filepath.Join(home, "other-claude", "new-profile")
	if view := r.runClaude(home, unsafeOverride, true); view.Outcome != "failed" {
		t.Fatal("add created a profile under an unsafe parent")
	}
	if _, err := os.Stat(unsafeOverride); !os.IsNotExist(err) {
		t.Fatal("add created a directory under the unsafe parent")
	}
	if err := exec.Command("/bin/chmod", "+a", "everyone deny write", home).Run(); err != nil {
		t.Fatal(err)
	}
	r.action = "status"
	if view := r.runClaude(home, "", false); view.Outcome != "failed" {
		t.Fatal("the stock HOME exception accepted an additional ACL entry")
	}
}
