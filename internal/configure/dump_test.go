package configure

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
)

func dumpTestStore(t *testing.T) *profile.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("LOCALAPPDATA", home)
	store, err := profile.Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestDumpDisableFencesFirstPreviewAndLateCompletion(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceHTTP
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ConfigDumpInfo.xml"), []byte("<ConfigDumpInfo/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	op := &dumpOperation{
		id: s.dumpToken, action: "apply", done: make(chan struct{}), cancel: cancel,
		choice:  profile.DumpSettings{Path: dir, Mode: sourceHTTP, CacheRoot: t.TempDir(), DeepScan: 64},
		preview: dump.DumpSource{Root: dir, XML: true},
	}
	s.dumpRunning, s.dumpLast, s.dumpToken = op, op, rand.Text()
	_, before, release := s.acquireDump(t.Context())
	release()
	if before.Root != dir {
		t.Fatal("first accepted preview was unavailable")
	}

	editor := &editor{store: store, service: s}
	command := s.dumpToken
	if started, err := editor.applyDumpCommand(t.Context(), command, "disable", profile.DumpSettings{}, true); err != nil || !started {
		t.Fatalf("initial disable did not acknowledge its operation: started=%t err=%v", started, err)
	}
	if started, err := editor.applyDumpCommand(t.Context(), command, "disable", profile.DumpSettings{}, true); err != nil || started {
		t.Fatalf("duplicate disable claimed a new operation: started=%t err=%v", started, err)
	}
	if !errors.Is(ctx.Err(), context.Canceled) || s.dumpLast == op || s.source != sourceHTTP {
		t.Fatalf("disable did not cancel and fence the first attach: %v", ctx.Err())
	}
	_, after, release := s.acquireDump(t.Context())
	release()
	if after.Root != "" || after.Index != nil {
		t.Fatal("a new MCP call could still read the canceled source")
	}
	// Exercise a worker whose already-running file work returns after the cancel.
	s.runDump(context.WithoutCancel(ctx), store, op)
	if got, err := store.ReadDump(t.Context()); err != nil || got.Revision != 0 || got.Path != "" || s.dumpActive != nil {
		t.Fatalf("late completion changed the active or saved source: %+v, %v", got, err)
	}
}

func TestDumpStopWaitsForTerminalOperation(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	op := &dumpOperation{done: make(chan struct{}), cancel: cancel}
	s.dumpRunning, s.dumpLast = op, op
	closed := make(chan struct{})
	go func() {
		s.close()
		close(closed)
	}()
	<-ctx.Done()
	select {
	case <-closed:
		t.Fatal("service returned before the canceled operation cleaned up")
	case <-time.After(20 * time.Millisecond):
	}
	s.mu.Lock()
	close(op.done)
	s.mu.Unlock()
	<-closed
}

func TestDumpEPFTogglePersistsAfterDisable(t *testing.T) {
	store := dumpTestStore(t)
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceOffline
	t.Cleanup(s.close)
	choice := profile.DumpSettings{Mode: sourceOffline, CacheRoot: t.TempDir(), DeepScan: 3}
	revision, err := store.SaveDump(t.Context(), choice)
	if err != nil {
		t.Fatal(err)
	}
	choice.Revision = revision
	s.dumpChoice = choice
	for _, enabled := range []bool{true, false} {
		want := sourceHTTP
		if enabled {
			want = sourceEPF
		}
		if err := s.selectEPF(t.Context(), store, enabled, true); err != nil {
			t.Fatal(err)
		}
		got, err := store.ReadDump(t.Context())
		if err != nil || got.Mode != want || got.Path != "" || got.CacheRoot != choice.CacheRoot ||
			got.DeepScan != choice.DeepScan || s.source != want || (s.epf != nil) != enabled {
			t.Fatalf("toggle enable=%v did not preserve the resulting source: %+v, %v", enabled, got, err)
		}
	}
}
