//go:build !windows

package profile

import (
	"os"
	"testing"
)

func writeServiceLogFixture(t *testing.T, root *os.Root, name string, data []byte) {
	t.Helper()
	if err := root.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}
