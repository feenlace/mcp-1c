//go:build unix

package dump

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestMetadataPredefinedFIFO(t *testing.T) {
	root, rel, sel := predefinedFixture(t, "Catalogs", "Catalog", "Steps")
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	predefinedJSON(t, root, sel, "unavailable")
}
