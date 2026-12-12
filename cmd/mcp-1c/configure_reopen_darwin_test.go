package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestConfigureBuiltManualReopenDeadline(t *testing.T) {
	binary := os.Getenv("MCP_1C_TEST_BINARY")
	if binary == "" {
		t.Skip("set the built GUI image for the isolated reopen test")
	}
	home := t.TempDir()
	owner := startRuntimeEditor(t, binary, home)
	owner.save(t, "http://127.0.0.1:1/fixture", 0, 17, 8, 200)
	before := owner.overview(t)
	if !before.Ready || before.Endpoint == "" || before.Applied.Revision != 1 {
		t.Fatal("the isolated owner did not publish the saved fixture")
	}
	locator := filepath.Join(owner.settingsDir, "configure-instance.json")
	original, err := os.ReadFile(locator)
	if err != nil {
		t.Fatal("could not observe the isolated owner's locator")
	}

	process, err := os.FindProcess(owner.pid)
	if err != nil {
		t.Fatal("could not observe the test-owned process")
	}
	defer process.Release()
	paused := false
	resume := func() {
		if paused {
			if err := process.Signal(syscall.SIGCONT); err != nil {
				t.Error("could not resume the test-owned process")
			}
			paused = false
		}
	}
	defer resume()

	run := func(label string, delay time.Duration, wantTimeout bool) string {
		t.Helper()
		wrapper := isolatedCommand(binary, home, "configure")
		capture := captureRuntimeBrowser(t, wrapper, false)
		ctx, cancel := context.WithTimeout(t.Context(), 14*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, wrapper.Path, wrapper.Args[1:]...)
		cmd.Env = wrapper.Env
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if delay != 0 || wantTimeout {
			if err := process.Signal(syscall.SIGSTOP); err != nil {
				t.Fatal("could not pause the test-owned process")
			}
			paused = true
			defer resume()
		}
		started := time.Now()
		if err := cmd.Start(); err != nil {
			t.Fatal("could not start the isolated reopening command")
		}
		finished := make(chan error, 1)
		go func() { finished <- cmd.Wait() }()

		var runErr error
		if delay == 0 {
			runErr = <-finished
		} else {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case runErr = <-finished:
				resume()
			case <-timer.C:
				resume()
				runErr = <-finished
			}
		}

		elapsed := time.Since(started)
		calls, callErr := os.ReadFile(capture + ".calls")
		t.Logf("%s: elapsed=%s, browser calls=%d", label, elapsed, bytes.Count(calls, []byte("\n")))
		if wantTimeout {
			var exitErr *exec.ExitError
			const message = "Истекло время ожидания ответа действующей службы. Повторите запуск"
			if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1 || strings.TrimSpace(stderr.String()) != message ||
				stdout.Len() != 0 || !errors.Is(callErr, os.ErrNotExist) || elapsed < 8*time.Second || elapsed > 11*time.Second {
				t.Fatal("the timed-out reopening did not exit once with its specific refusal")
			}
			return capture
		}
		if runErr != nil || elapsed >= 8*time.Second || elapsed < delay || stderr.Len() != 0 || callErr != nil ||
			string(calls) != "opened\n" || capturedRuntimeAddress(t, capture) != owner.base {
			t.Fatal("the reopening did not open the same GUI root exactly once")
		}
		return capture
	}

	run("ready owner", 0, false)
	run("temporarily paused owner", time.Second, false)
	timeoutCapture := run("owner paused until caller exit", 0, true)
	run("explicit reopen after timeout and resume", 0, false)
	if _, err := os.Stat(timeoutCapture + ".calls"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the timed-out caller opened a browser after the owner resumed")
	}

	select {
	case <-owner.done:
		t.Fatal("the isolated owner exited during a read-only reopen")
	default:
	}
	if current, err := os.ReadFile(locator); err != nil || !bytes.Equal(current, original) {
		t.Fatal("a reopen changed the isolated owner's identity")
	}
	if after := owner.overview(t); !after.Ready || after.Endpoint != before.Endpoint || after.Applied != before.Applied {
		t.Fatal("a reopen changed the active MCP endpoint or saved profile")
	}
}
