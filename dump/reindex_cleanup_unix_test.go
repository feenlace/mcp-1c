//go:build unix

package dump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReindexCloseAtFinalFlatCleanup(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// CleanupCancellationMarker\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	path := migCachePath(t, dir, cache)
	dirs := cacheShardDirs(path)
	before := snapshotShardTree(t, dirs)
	manifest := readFlatFixtureFile(t, manifestPath(path))
	lock := filepath.Join(path, serveLockName)
	if err := syscall.Mkfifo(lock, 0o600); err != nil {
		t.Fatal(err)
	}

	idx, err := NewIndex(dir, cache, true)
	if err != nil {
		t.Fatal(err)
	}
	// The nonblocking writer opens only when the reindex starts its final lock read.
	var writer *os.File
	deadline := time.After(15 * time.Second)
	for {
		writer, err = os.OpenFile(lock, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENXIO) {
			t.Fatal(err)
		}
		select {
		case <-idx.Done():
			t.Fatalf("reindex ended before the final lock read: %v", idx.BuildError())
		case <-deadline:
			idx.cancel()
			t.Fatal("reindex never reached the final lock read")
		case <-time.After(time.Millisecond):
		}
	}
	defer writer.Close()
	if idx.Ready() {
		t.Error("reindex announced readiness before final flat cleanup")
	}
	closed := make(chan error, 1)
	go func() { closed <- idx.Close() }()
	waitRefreshTest(t, idx.ctx.Done())
	_, writeErr := fmt.Fprint(writer, os.Getpid())
	if err := errors.Join(writeErr, writer.Close()); err != nil {
		t.Fatal(err)
	}
	if err := waitRefreshTest(t, closed); err != nil {
		t.Fatal(err)
	}
	if idx.Ready() || !errors.Is(idx.BuildError(), context.Canceled) {
		t.Errorf("cancelled reindex gave ready=%t, error=%v", idx.Ready(), idx.BuildError())
	}
	requireIntactFlat(t, path, dirs, before, manifest)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	retry := migOpen(t, dir, cache, true)
	defer retry.Close()
	requireModuleHits(t, retry, "CleanupCancellationMarker", "", "", map[string]string{
		"ОбщийМодуль.Original.Модуль": "// CleanupCancellationMarker\n",
	})
}
