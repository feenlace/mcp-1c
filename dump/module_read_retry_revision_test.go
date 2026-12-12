package dump

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

const (
	retriedModulePath = "CommonModules/Retried/Ext/Module.bsl"
	retriedModuleID   = "ОбщийМодуль.Retried.Модуль"
	retryBodyA        = "// RetryCommonWitness RetryOriginalWitness\n"
	retryBodyB        = "// RetryCommonWitness RetryReplacementWitness with a different size\n"
)

// waitForModuleRetry runs the normal read under a real open denial, then moves
// either A or B into place for the retry. The result is collected before A is
// restored, so an early return or a phase that only failed Stat is visible.
func waitForModuleRetry[T any](t *testing.T, path string, replace bool, read func() T) T {
	t.Helper()
	restorePermissions := denyModuleRead(t, path)
	backup, next := path+".backup", path+".replacement"
	if replace {
		if err := os.WriteFile(next, []byte(retryBodyB), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var result T
	synctest.Test(t, func(t *testing.T) {
		done := make(chan T, 1)
		go func() { done <- read() }()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("reading completed before the standard retry")
		default:
		}
		if replace {
			if err := os.Rename(path, backup); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Rename(backup, path); err != nil {
					t.Fatal(err)
				}
			}()
			if err := os.Rename(next, path); err != nil {
				t.Fatal(err)
			}
		} else {
			restorePermissions()
		}
		result = <-done
	})
	restorePermissions()
	return result
}

func TestFlatUpdateRetryBindsBytesToRevision(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, retriedModulePath, "// FlatBeforeRetryWitness\n")
	path := filepath.Join(dir, filepath.FromSlash(retriedModulePath))
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	cpath := migCachePath(t, dir, cache)
	manifest, err := LoadManifest(cpath)
	if err != nil || manifest == nil {
		t.Fatalf("load flat: %v", err)
	}
	mkBSLFile(t, dir, retriedModulePath, "\uFEFF"+retryBodyA)
	idx := (IndexOptions{}).newIndexState(dir, cache)
	defer idx.cancel()
	type preparation struct {
		update *flatUpdate
		err    error
	}
	prepare := func() preparation {
		update, err := idx.prepareFlatUpdate(manifest)
		return preparation{update, err}
	}
	moved := waitForModuleRetry(t, path, true, prepare)
	if !errors.Is(moved.err, ErrGenerationSourceMoved) {
		if moved.err != nil || moved.update == nil || len(moved.update.files) != 1 {
			t.Fatalf("unexpected preparation result: %+v", moved)
		}
		old, ok := statStamp(path)
		got := moved.update.files[0]
		if !ok || got.content != retryBodyB || got.stamp == old {
			t.Errorf("retry admitted %q with stamp %+v when A's stamp was %+v", got.content, got.stamp, old)
		}
	}
	stable := waitForModuleRetry(t, path, false, prepare)
	if stable.err != nil || len(stable.update.files) != 1 || stable.update.files[0].content != retryBodyA {
		t.Fatalf("ordinary retry (including BOM) failed: %+v", stable)
	}
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatalf("stable flat build retry: %v", err)
	}
	serving, err := OpenForServe(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer serving.Close()
	<-serving.Done()
	requireModuleHits(t, serving, "RetryOriginalWitness", "", "", map[string]string{retriedModuleID: retryBodyA})
	requireModuleHits(t, serving, "RetryReplacementWitness", "", "", nil)
}

func TestGetContentRetryCachesOnlyTheReadRevision(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, retriedModulePath, "\uFEFF"+retryBodyA)
	path := filepath.Join(dir, filepath.FromSlash(retriedModulePath))
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	idx := migOpen(t, dir, cache, false)
	defer idx.Close()
	if _, ok := idx.contentByName[retriedModuleID]; ok {
		t.Fatal("the test must use a lazy file read")
	}
	type result struct {
		body string
		ok   bool
	}
	read := func() result {
		body, ok := idx.GetContent(retriedModuleID)
		return result{body, ok}
	}
	first := waitForModuleRetry(t, path, true, read)
	if first.ok && first.body != retryBodyB {
		t.Errorf("physical B was readable in the retry, got %+v", first)
	}
	if got := read(); !got.ok || got.body != retryBodyA {
		t.Errorf("GetContent did not observe the return of A: %+v", got)
	}
	requireModuleHits(t, idx, "RetryCommonWitness", "", "", map[string]string{retriedModuleID: retryBodyA})
	requireModuleHits(t, idx, "RetryOriginalWitness", "", "", map[string]string{retriedModuleID: retryBodyA})
	requireModuleHits(t, idx, "RetryReplacementWitness", "", "", nil)

	delete(idx.contentByName, retriedModuleID)
	if got := waitForModuleRetry(t, path, false, read); !got.ok || got.body != retryBodyA {
		t.Fatalf("ordinary GetContent retry (including BOM) failed: %+v", got)
	}
}
