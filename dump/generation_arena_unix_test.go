//go:build darwin || linux

package dump

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestGenerationArenaPublishesWithoutDirectoryListing(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\n// CacheRaceMarker\nКонецПроцедуры\n")
	sig := mustGenSig(t, dir)
	genDir := serveClaimGenDir(t, dir, cacheDir, sig)
	gensDir := filepath.Dir(genDir)
	if err := os.MkdirAll(filepath.Dir(gensDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(gensDir, 0o300); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(gensDir, 0o700)
	if _, err := os.ReadDir(gensDir); err == nil {
		t.Skip("user can list the 0300 generations arena")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := BuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(genDir, "old-cache")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ForceRebuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old cache survived: %v", err)
	}
	idx, err := OpenGenerationReadOnly(dir, cacheDir, sig)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	results, total, err := idx.Search(SearchParams{Query: "CacheRaceMarker", Mode: SearchModeSmart, Limit: 10})
	if err != nil || total != 1 || len(results) != 1 {
		t.Fatalf("search on the successor: %d/%d: %v", len(results), total, err)
	}
}

func TestGenerationArenaStagingRefusalWaitsBeforeKeepingReady(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\n// CacheRaceMarker\nКонецПроцедуры\n")
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	genDir := serveClaimGenDir(t, dir, cacheDir, sig)
	gensDir := filepath.Dir(genDir)
	lockPath := filepath.Join(gensDir, generationLockName)
	if err := os.Chmod(lockPath, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(gensDir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(gensDir, 0o700)
	if probe, err := os.MkdirTemp(gensDir, "permission-probe-"); err == nil {
		_ = os.Remove(probe)
		t.Skip("user can create a staging directory in the 0500 arena")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	reached := make(chan struct{})
	var once sync.Once
	orig := beforeGenerationDecision
	defer func() { beforeGenerationDecision = orig }()
	var holder *os.File
	var setupErr error
	beforeGenerationDecision = func(stage, _ string) {
		switch stage {
		case "force-staging-fallback":
			holder, setupErr = lockGenerationArena(t.Context(), gensDir, nil)
		case "lock-busy":
			once.Do(func() { close(reached) })
		}
	}
	type result struct {
		gen *ServeGeneration
		err error
	}
	done := make(chan result, 1)
	go func() {
		gen, err := PrepareServeGeneration(t.Context(), dir, cacheDir, true)
		done <- result{gen, err}
	}()
	select {
	case <-reached:
		if holder == nil || setupErr != nil {
			t.Fatalf("the readable lock was not held during staging refusal: %v", setupErr)
		}
		_ = holder.Close()
	case res := <-done:
		if holder != nil {
			_ = holder.Close()
		}
		res.gen.Release()
		t.Fatalf("staging refusal bypassed the available arena lock: %v", res.err)
	}
	res := <-done
	defer res.gen.Release()
	if res.err != nil || res.gen.cacheUse != CacheKept {
		t.Fatalf("staging refusal did not keep the existing generation: %v", res.err)
	}
	if err := checkServeClaimEntry(res.gen.claim(), genDir); err != nil {
		t.Fatal(err)
	}
	if err := searchGenerationRaceFixture(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
}
