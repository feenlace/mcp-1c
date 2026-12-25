//go:build !windows

package dump

import (
	"os"
	"testing"
)

// denyFileRead replaces the file with a regular one that fails to read even for
// root, whom permission bits do not stop: address zero is not mapped.
func denyFileRead(t *testing.T, path string) {
	t.Helper()
	const unreadable = "/proc/self/mem"
	if _, err := os.Stat(unreadable); err != nil {
		t.Skip("needs " + unreadable)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unreadable, path); err != nil {
		t.Fatal(err)
	}
}
