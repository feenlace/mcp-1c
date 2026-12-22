package configure

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsClaudeReplacementKeepsPermissions(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// An elevated runner gives fixtures to Administrators; users own their real files.
	own := func(t *testing.T, path string) {
		t.Helper()
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
			user.User.Sid, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	allow := func() bool { return true }
	for _, creator := range []string{"another program", "mcp-1c"} {
		t.Run(creator, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			own(t, home)
			target, err := openClaudeTarget(home, "")
			if err != nil {
				t.Fatal(err)
			}
			defer target.dir.Close()
			if creator == "mcp-1c" {
				if err := target.commit(claudeConfigSnapshot{}, []byte("{}"), allow); err != nil {
					t.Fatalf("create: %v", err)
				}
			} else {
				if err := os.WriteFile(target.path, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
				own(t, target.path)
			}
			for _, content := range []string{`{"first":true}`, `{"second":true}`} {
				before, err := target.read()
				if err != nil || before.id == "" {
					t.Fatalf("read before replacement: %v", err)
				}
				if err := target.commit(before, []byte(content), allow); err != nil {
					t.Fatalf("replace: %v", err)
				}
				after, err := target.read()
				if err != nil || string(after.data) != content || after.metadata != before.metadata {
					t.Fatalf("replacement changed the permissions or lost the content: %v", err)
				}
			}
		})
	}
}
