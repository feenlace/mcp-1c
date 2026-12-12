//go:build !windows

package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func darwinPlatformFile(t *testing.T, path string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDarwinInstallPlatformSelectsLatestUsableFullEngine(t *testing.T) {
	root := t.TempDir()
	opt, applications := filepath.Join(root, "opt"), filepath.Join(root, "Applications")
	full := filepath.Join(opt, "1cv8")
	darwinPlatformFile(t, filepath.Join(full, "8.3.25.1234", "1cv8"), 0700)
	want := darwinPlatformFile(t, filepath.Join(full, "8.3.27.2130", "1cv8"), 0700)
	darwinPlatformFile(t, filepath.Join(full, "8.3.28.1", "1cv8"), 0600)
	if err := os.MkdirAll(filepath.Join(full, "8.3.29.1", "1cv8"), 0700); err != nil {
		t.Fatal(err)
	}
	darwinPlatformFile(t, filepath.Join(opt, "1cv8t", "8.5.1.1150", "1cv8t"), 0700)
	launcher := darwinPlatformFile(t, filepath.Join(applications, "1cv8.localized", detachedDarwinLauncherVersion,
		"1cv8.app", "Contents", "MacOS", "1cv8"), 0700)
	linked := filepath.Join(full, "8.3.30.1", "1cv8")
	if err := os.MkdirAll(filepath.Dir(linked), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(launcher, linked); err != nil {
		t.Fatal(err)
	}
	hardLink := filepath.Join(full, "8.3.31.1", "1cv8")
	if err := os.MkdirAll(filepath.Dir(hardLink), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(launcher, hardLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(launcher), filepath.Join(full, "8.3.32.1")); err != nil {
		t.Fatal(err)
	}
	if got, err := darwinInstallPlatform("", opt, applications); got != want || err != nil {
		t.Fatalf("discovered %q, want %q (error %v)", got, want, err)
	}
}

func TestDarwinInstallPlatformRefusesLauncherWithoutADirectEngine(t *testing.T) {
	root := t.TempDir()
	opt, applications := filepath.Join(root, "opt"), filepath.Join(root, "Applications")
	launcher := darwinPlatformFile(t, filepath.Join(applications, "1cv8.localized", detachedDarwinLauncherVersion,
		"1cv8.app", "Contents", "MacOS", "1cv8"), 0700)
	if got, err := darwinInstallPlatform("", opt, applications); got != "" || err == nil || !strings.Contains(err.Error(), "--platform") {
		t.Fatalf("a launcher was accepted as an automatic direct engine: %q, error %v", got, err)
	}
	alias := filepath.Join(root, "selected-platform")
	if err := os.Symlink(launcher, alias); err != nil {
		t.Fatal(err)
	}
	direct := filepath.Join(opt, "1cv8", detachedDarwinLauncherVersion, "1cv8")
	if err := os.MkdirAll(filepath.Dir(direct), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(launcher, direct); err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []string{launcher, alias, direct} {
		if got, err := darwinInstallPlatform(explicit, opt, applications); got != "" || err == nil ||
			!strings.Contains(err.Error(), filepath.Join(opt, "1cv8", detachedDarwinLauncherVersion, "1cv8")) {
			t.Fatalf("launcher or physical alias accepted: %q, error %v", got, err)
		}
	}
}

func TestDarwinInstallPlatformPreservesExplicitEngineAndScript(t *testing.T) {
	root := t.TempDir()
	opt, applications := filepath.Join(root, "opt"), filepath.Join(root, "Applications")
	darwinPlatformFile(t, filepath.Join(applications, "1cv8.localized", detachedDarwinLauncherVersion,
		"1cv8.app", "Contents", "MacOS", "1cv8"), 0700)
	direct := darwinPlatformFile(t, filepath.Join(opt, "1cv8", detachedDarwinLauncherVersion, "1cv8"), 0700)
	alias := filepath.Join(root, "direct-engine")
	if err := os.Symlink(direct, alias); err != nil {
		t.Fatal(err)
	}
	custom := darwinPlatformFile(t, filepath.Join(root, "custom", "1cv8"), 0700)
	for _, explicit := range []string{direct, alias, custom} {
		if got, err := darwinInstallPlatform(explicit, opt, applications); got != explicit || err != nil {
			t.Fatalf("explicit executable changed: %q became %q (error %v)", explicit, got, err)
		}
	}
}

func TestGUIQualifiedDarwinInstallerCanBeChosenAlongsideNewerDesigner(t *testing.T) {
	root := t.TempDir()
	opt, applications := filepath.Join(root, "opt"), filepath.Join(root, "Applications")
	qualified := darwinPlatformFile(t, darwinQualifiedInstallPath(opt), 0700)
	physical, err := filepath.EvalSymlinks(qualified)
	if err != nil {
		t.Fatal(err)
	}
	if path, version, err := selectDarwinInstallPlatform("", opt, applications); err != nil || path != physical || version != firstInstallPlatformVersion {
		t.Fatalf("default selection did not choose the qualified Designer: %v", err)
	}
	newer := darwinPlatformFile(t, filepath.Join(opt, "1cv8", "8.3.28.1", "1cv8"), 0700)
	if path, err := darwinInstallPlatform("", opt, applications); err != nil || path != newer {
		t.Fatalf("ordinary discovery did not preserve the newest direct Designer: %v", err)
	}
	if path, _, err := selectDarwinInstallPlatform("", opt, applications); err == nil || path != "" {
		t.Fatal("an unqualified default GUI Designer was selected")
	}
	if path, version, err := selectDarwinInstallPlatform(physical, opt, applications); err != nil || path != physical || version != firstInstallPlatformVersion {
		t.Fatalf("explicit qualified Designer was hidden by a newer release: %v", err)
	}
	arbitrary := darwinPlatformFile(t, filepath.Join(root, "unsafe", firstInstallPlatformVersion, "1cv8"), 0700)
	for _, choice := range []string{newer, arbitrary} {
		if path, _, err := selectDarwinInstallPlatform(choice, opt, applications); err == nil || path != "" || strings.Contains(err.Error(), "unsafe") {
			t.Fatal("unqualified explicit Designer accepted or echoed")
		}
	}
	if err := os.Remove(qualified); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(arbitrary, qualified); err != nil {
		t.Fatal(err)
	}
	if path, _, err := selectDarwinInstallPlatform(qualified, opt, applications); err == nil || path != "" {
		t.Fatal("an explicit alias to an unqualified Designer was accepted")
	}
}
