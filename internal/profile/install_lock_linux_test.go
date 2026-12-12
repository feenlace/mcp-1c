package profile

import (
	"fmt"
	"os"
	"testing"
)

func TestInstallLockDirectoryUsesEffectiveUIDInsteadOfEnvironment(t *testing.T) {
	want := fmt.Sprintf("/tmp/mcp-1c-installer-%d", os.Geteuid())
	for _, root := range []string{t.TempDir(), t.TempDir()} {
		for _, variable := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "TMPDIR", "TMP", "TEMP"} {
			t.Setenv(variable, root)
		}
		got, err := installLockDirectory()
		if err != nil || got != want {
			t.Fatalf("lock directory = %q, want %q (error %v)", got, want, err)
		}
	}
}
