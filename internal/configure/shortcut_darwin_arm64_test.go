package configure

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInstallShortcut(t *testing.T) {
	temp := t.TempDir()
	home, err := filepath.EvalSymlinks(temp)
	if err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(home, "Library", "Application Support", "mcp-1c")
	if err := os.MkdirAll(profileDir, 0700); err != nil {
		t.Fatal(err)
	}
	binary := []byte("publisher-pinned bytes")
	p := shortcutPackage{Tag: "v1.25.2", SHA: fmt.Sprintf("%x", sha256.Sum256(binary))}
	cache := filepath.Join(home, "Library", "Caches")
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	source, err := p.source(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("/bin/chmod", "+a", "everyone deny delete", home).Run(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := exec.Command("/bin/chmod", "-N", home).Run(); err != nil {
			t.Error(err)
		}
	})
	app := filepath.Join(home, shortcutLocation)
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	aliasProfile := filepath.Join(alias, "Library", "Application Support", "mcp-1c")
	if _, err := installShortcut(aliasProfile, p); !errors.Is(err, errShortcutFiles) {
		t.Fatalf("profile reached through a symlink: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("corrupt cached file"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := installShortcut(profileDir, p); !errors.Is(err, errShortcutSource) {
		t.Fatalf("corrupt source: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Dir(app)); err != nil || len(entries) != 0 {
		t.Fatalf("failure left a visible or staging item: %v, %v", entries, err)
	}
	if err := os.WriteFile(app, []byte("existing user item"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := installShortcut(profileDir, p); !errors.Is(err, errShortcutOccupied) {
		t.Fatalf("existing user item: %v", err)
	}
	if data, err := os.ReadFile(app); err != nil || string(data) != "existing user item" {
		t.Fatalf("existing user item changed: %q, %v", data, err)
	}
	if err := os.Remove(app); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, binary, 0700); err != nil {
		t.Fatal(err)
	}
	const quarantine = "com.apple.quarantine"
	attr := []byte("0081;00000000;Test;")
	if err := unix.Setxattr(source, quarantine, attr, 0); err != nil {
		t.Fatal(err)
	}
	if location, err := installShortcut(profileDir, p); err != nil || location != shortcutLocation {
		t.Fatalf("install: %q, %v", location, err)
	}
	installed := filepath.Join(app, executablePath)
	if data, err := os.ReadFile(installed); err != nil || string(data) != string(binary) {
		t.Fatalf("executable copy: %q, %v", data, err)
	}
	var read [100]byte
	if size, err := unix.Getxattr(installed, quarantine, read[:]); err != nil || string(read[:size]) != string(attr) {
		t.Fatalf("quarantine attribute: %q, %v", read, err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if location, err := installShortcut(profileDir, p); err != nil || location != shortcutLocation {
		t.Fatalf("same receipt after cache removal: %q, %v", location, err)
	}
	plist := filepath.Join(app, plistPath)
	if err := os.WriteFile(plist, []byte("changed by user"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := installShortcut(profileDir, p); !errors.Is(err, errShortcutOccupied) {
		t.Fatalf("changed shortcut: %v", err)
	}
	if data, err := os.ReadFile(plist); err != nil || string(data) != "changed by user" {
		t.Fatalf("changed shortcut was overwritten: %q, %v", data, err)
	}
}
