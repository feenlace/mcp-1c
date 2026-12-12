//go:build !windows

package installer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/extension"
)

const installWorkerTarget = "MCP_1C_TEST_INSTALL_TARGET"

func TestOpenInstallWorker(t *testing.T) {
	target := os.Getenv(installWorkerTarget)
	if target == "" {
		t.Skip("subprocess helper")
	}
	if err := Install(extension.Source, target, false, fakePlatformExe(t), "", "", shippedPlatform, false); err != nil {
		t.Fatal(err)
	}
}

func TestOpenInstallKeepsPhysicalTargetLockedUntilInterruptedChildEnds(t *testing.T) {
	dir := newFakeDesigner(t, "held-load")
	target := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	first := openInstallWorker(t, target, dir, t.TempDir())
	var transcript bytes.Buffer
	first.Stdout, first.Stderr = &transcript, &transcript
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if first.ProcessState == nil {
			_ = first.Process.Kill()
			_ = first.Wait()
		}
	})
	waitForHeldDesigner(t, dir)
	if err := first.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if out, err := openInstallWorker(t, alias, dir, t.TempDir()).CombinedOutput(); err == nil || !bytes.Contains(out, []byte("для этой базы уже выполняется установка")) {
		t.Fatalf("same physical target was not busy (error %v)", err)
	}
	otherDir := t.TempDir()
	if out, err := openInstallWorker(t, t.TempDir(), otherDir, t.TempDir()).CombinedOutput(); err != nil {
		t.Fatalf("unrelated target blocked: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "held-load-release"), []byte("finish"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err == nil || !bytes.Contains(transcript.Bytes(), []byte("Применённая версия отсутствует")) {
		t.Fatalf("interrupted install lacked verified outcome (error %v)\n%s", err, transcript.Bytes())
	}
	if ops := writtenOps(fakeCalls(t, dir)); strings.Join(ops, " ") != "/LoadConfigFromFiles" {
		t.Fatalf("unexpected write after interruption: %v", ops)
	}
	if out, err := openInstallWorker(t, alias, dir, t.TempDir()).CombinedOutput(); err == nil || !bytes.Contains(out, []byte("остановлена до записи")) {
		t.Fatalf("completed child did not release its lock or pending changes passed preflight (error %v)", err)
	}
}

func openInstallWorker(t *testing.T, base, fixture, profile string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), fakePlatformExe(t), "-test.run=^TestOpenInstallWorker$")
	cmd.Env = append(os.Environ(), installWorkerTarget+"="+base, fakeDesignerDirEnv+"="+fixture,
		"HOME="+profile, "XDG_CONFIG_HOME="+profile, "LOCALAPPDATA="+profile)
	return cmd
}

func waitForHeldDesigner(t *testing.T, dir string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !readFakeFileExists(dir, "held-load-ready"); {
		if time.Now().After(end) {
			t.Fatal("original child did not reach the load")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpenInstallCancellationBeforeRetryReportsPreviousStages(t *testing.T) {
	dir := newFakeDesigner(t, "hold-after-apply")
	worker := openInstallWorker(t, dir, dir, t.TempDir())
	var transcript bytes.Buffer
	worker.Stdout, worker.Stderr = &transcript, &transcript
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if worker.ProcessState == nil {
			_ = worker.Process.Kill()
			_ = worker.Wait()
		}
	})
	waitForHeldDesigner(t, dir)
	if err := worker.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "held-load-release"), []byte("finish"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := worker.Wait(); err == nil {
		t.Fatal("cancelled retry reported success")
	}
	for _, want := range []string{"Повторная загрузка отменена", "Этап «Применение»", "Применённая версия отсутствует"} {
		if !strings.Contains(transcript.String(), want) {
			t.Fatalf("missing %q after cancellation:\n%s", want, transcript.Bytes())
		}
	}
	if ops := writtenOps(fakeCalls(t, dir)); strings.Join(ops, " ") != "/LoadConfigFromFiles /UpdateDBCfg" {
		t.Fatalf("unexpected writes after interruption: %v", ops)
	}
}

func TestFirstInstallObservationExpiresWithoutKillingLoadOrSendingApply(t *testing.T) {
	dir := newFakeDesigner(t, "held-load")
	sources, err := preparedSources(extension.Source, "")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sources)
	ctx, expire := context.WithCancelCause(t.Context())
	defer expire(context.Canceled)
	done := make(chan error, 1)
	go func() {
		_, err := installLegacyExtension(ctx, sources, legacyDesigner{platform: fakePlatformExe(t), database: dir},
			shippedPlatform, false, &installConfirmation{recheck: func() error { return nil }}, func(InstallStage) {})
		done <- err
	}()
	waitForHeldDesigner(t, dir)
	expire(context.DeadlineExceeded)
	if lock, err := lockInstallDatabase(dir, false); err == nil {
		lock.Close()
		t.Fatal("the held Load lost ownership at the observation deadline")
	}
	if err := os.WriteFile(filepath.Join(dir, "held-load-release"), []byte("finish"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "Редакторская загрузка подтверждена. Применение остановлено до запуска.") {
			t.Fatalf("late Load lost its original process result and readback: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the released original Designer did not complete")
	}
	if ops := writtenOps(fakeCalls(t, dir)); strings.Join(ops, " ") != "/LoadConfigFromFiles" {
		t.Fatalf("unexpected Apply or retry after deadline: %v", ops)
	}
}

func TestOpenReportsVerifiedLoadWhenApplyCannotStart(t *testing.T) {
	dir := newFakeDesigner(t, "remove-before-apply")
	platform := filepath.Join(t.TempDir(), "1cv8")
	if err := os.Symlink(fakePlatformExe(t), platform); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCP_1C_FAKE_PLATFORM_LINK", platform)
	err := Install(extension.Source, dir, false, platform, "", "", shippedPlatform, false)
	for _, want := range []string{"Редакторская загрузка подтверждена", "этапе «Применение»", "Применённая версия отсутствует"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q: %v", want, err)
		}
	}
	if ops := writtenOps(fakeCalls(t, dir)); strings.Join(ops, " ") != "/LoadConfigFromFiles" {
		t.Fatalf("unexpected writes after launch failure: %v", ops)
	}
}

func TestSelectedPlatformPrefersPhysicalVersionOverSourceHint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "8.3.27.2130")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	physical := filepath.Join(dir, "1cv8")
	if err := os.WriteFile(physical, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "1cv8")
	if err := os.Symlink(physical, alias); err != nil {
		t.Fatal(err)
	}
	if got := formatVersionForPlatform(selectedPlatformVersion(alias, "8.3.14")); got != "2.20" {
		t.Fatalf("native read format %s, want 2.20", got)
	}
}
