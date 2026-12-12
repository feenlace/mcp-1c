//go:build darwin || linux

package configure

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFolderCommandPreservesUnixPathBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), ` Каталог "с пробелом" `)
	cmd := exec.CommandContext(t.Context(), "/usr/bin/printf", "%s\n", path)
	if got, err := folderCommandOutput(cmd, 0); err != nil || got != path || !validFolderPath(got) {
		t.Fatal("the helper output changed the selected Unicode path")
	}
	if got := stripMacFolderTerminator(path + "/"); got != path {
		t.Fatal("the macOS directory terminator changed the folder name")
	}
	if got := stripMacFolderTerminator("/"); got != "/" {
		t.Fatal("the macOS picker lost the filesystem root")
	}
}
