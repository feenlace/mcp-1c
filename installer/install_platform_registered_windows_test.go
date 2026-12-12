package installer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsDesignerSelectionUsesPhysicalIdentity(t *testing.T) {
	registered := filepath.Join(t.TempDir(), "1cv8.exe")
	other := filepath.Join(t.TempDir(), "1cv8.exe")
	for _, path := range []string{registered, other} {
		if err := os.WriteFile(path, []byte("same visible fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file, err := openWindowsDesignerObject(registered, false)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if !sameWindowsDesignerSelection(registered, info) || sameWindowsDesignerSelection(other, info) {
		t.Fatal("the selected path was not matched by physical identity")
	}
}

func TestWindowsDesignerLoaderIgnoresCallerPath(t *testing.T) {
	t.Setenv("Path", t.TempDir())
	bin := t.TempDir()
	cmd := exec.Command(filepath.Join(bin, "1cv8.exe"))
	if err := setWindowsDesignerLoaderEnvironment(cmd); err != nil {
		t.Fatal(err)
	}
	system, systemErr := windows.GetSystemDirectory()
	root, rootErr := windows.GetSystemWindowsDirectory()
	if systemErr != nil || rootErr != nil || cmd.Dir != bin {
		t.Fatal("the Windows loader directories or the verified working directory were not available")
	}
	want := system + string(os.PathListSeparator) + root
	found := false
	for _, entry := range cmd.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "PATH") {
			if found || value != want {
				t.Fatal("the child PATH includes a non-system directory")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("the child PATH was not set")
	}
}

func TestWindowsDesignerRejectsMissingVendorRuntime(t *testing.T) {
	if libraries, err := holdWindowsDesignerLibraries(t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		for _, file := range libraries {
			file.Close()
		}
		t.Fatal("a bin without the required vendor runtime qualified")
	}
}

func TestWindowsRegisteredDesignerTrust(t *testing.T) {
	if runtime.GOARCH != "amd64" || os.Getenv("MCP_1C_TEST_STOCK_DESIGNER") != "1" {
		t.Skip("requires the qualified Windows stock Designer installation")
	}
	path := filepath.Join(windowsX86PlatformRoot, windowsFirstInstallPlatformVersion, "bin", "1cv8.exe")
	info, release, err := holdRegisteredWindowsDesigner(path, nil)
	if err != nil {
		t.Fatalf("the registered stock component did not qualify: %v", err)
	}
	release()
	if _, release, err := holdRegisteredWindowsDesigner(path, info); err != nil {
		t.Fatalf("the same physical Designer did not qualify again: %v", err)
	} else {
		release()
	}
	unregistered := filepath.Join(t.TempDir(), "bin", "1cv8.exe")
	if _, release, err := holdRegisteredWindowsDesigner(unregistered, info); err == nil {
		release()
		t.Fatal("unregistered path qualified for the installed component")
	}
}
