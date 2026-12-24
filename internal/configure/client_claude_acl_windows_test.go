package configure

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsClaudeReplacementKeepsPermissions(t *testing.T) {
	restoreProcessOwner(t)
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
	inheritance := func(t *testing.T, path string) windows.SECURITY_DESCRIPTOR_CONTROL {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		control, _, err := sd.Control()
		if err != nil {
			t.Fatal(err)
		}
		return control & windows.SE_DACL_PROTECTED
	}
	for _, creator := range []string{"another program", "another program, closed", "mcp-1c"} {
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
			if creator == "another program, closed" {
				restrictToUser(t, target.path, user.User.Sid)
			}
			protected := inheritance(t, target.path)
			if want := creator != "another program"; (protected != 0) != want {
				t.Fatalf("SE_DACL_PROTECTED before replacement: %t, want %t", protected != 0, want)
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
				if got := inheritance(t, target.path); got != protected {
					t.Fatalf("SE_DACL_PROTECTED after replacement: %t, want %t", got != 0, protected != 0)
				}
			}
		})
	}
}

// Only the permissions change after the file was read: the replacement would undo them.
func TestWindowsClaudeReplacementRefusesChangedPermissions(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{home, path} {
		if err := windows.SetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
			user.User.Sid, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	target, err := openClaudeTarget(home, "")
	if err != nil {
		t.Fatal(err)
	}
	defer target.dir.Close()
	before, err := target.read()
	if err != nil || before.id == "" {
		t.Fatalf("read: %v", err)
	}
	// authorize runs between preparing the new file and the last check of the old one.
	err = target.commit(before, []byte(`{"new":true}`), func() bool {
		restrictToUser(t, path, user.User.Sid)
		return true
	})
	if !errors.Is(err, errClaudeConfigChanged) {
		t.Fatalf("got %v, want %v", err, errClaudeConfigChanged)
	}
	after, err := target.read()
	if err != nil || after.id != before.id || string(after.data) != "{}" {
		t.Fatalf("the file was replaced: %v", err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if dacl, _, err := sd.DACL(); err != nil || control&windows.SE_DACL_PROTECTED == 0 || dacl.AceCount != 1 {
		t.Fatalf("the new permissions are lost: %s, %v", sd, err)
	}
}

// restrictToUser leaves the user the only one with access and stops inheritance.
func restrictToUser(t *testing.T, path string, user *windows.SID) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}
