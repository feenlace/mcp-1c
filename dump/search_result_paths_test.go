package dump

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSearchResultPathsIssue99(t *testing.T) {
	search := func(t *testing.T, idx *Index, mode SearchMode, query, id, body string) ([]Match, SearchSelection) {
		t.Helper()
		matches, _, selection, err := idx.SearchWithSelection(SearchParams{Query: query, Mode: mode})
		if err != nil || len(matches) != 1 || matches[0].Module != id || matches[0].Line != 1 || !strings.Contains(matches[0].Context, body) {
			t.Fatalf("%s search for %q: matches = %+v, error = %v", mode, query, matches, err)
		}
		return matches, selection
	}
	checkPath := func(t *testing.T, idx *Index, selection SearchSelection, matches []Match, want string) {
		t.Helper()
		paths := idx.SearchResultPaths(selection, matches)
		if want == "" {
			if len(paths) != 0 {
				t.Fatalf("unexpected paths: %v", paths)
			}
		} else if len(paths) != 1 || paths[matches[0].Module] != want {
			t.Fatalf("paths = %v, want %q for %q", paths, want, matches[0].Module)
		}
	}
	checkFiltered := func(t *testing.T, idx *Index, path, query string, total, unscanned int) {
		t.Helper()
		for _, mode := range []SearchMode{SearchModeExact, SearchModeRegex} {
			ms, st, _, err := idx.SearchPageWithSelection(SearchParams{Mode: mode, Query: query}, path, 0)
			if err != nil || st.Total != total || st.Unscanned != unscanned || len(ms) != total {
				t.Fatalf("path %q %s: stats=%+v len=%d error=%v", path, mode, st, len(ms), err)
			}
		}
	}
	const rel = "CommonModules/Job/Ext/Module.bsl"
	const disk = "// Issue99DiskNeedle\n"
	const virtual = "// Issue99VirtualNeedle\n"
	modes := []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex}

	t.Run("File", func(t *testing.T) {
		t.Chdir(t.TempDir())
		const root = "source"
		mkBSLFile(t, root, rel, disk)
		absolute, err := filepath.Abs(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{root, absolute} {
			idx, err := NewIndex(dir, t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = idx.Close() })
			<-idx.Done()
			if err := idx.BuildError(); err != nil {
				t.Fatal(err)
			}
			id := idx.pathToDocID[rel]
			matches, selection := search(t, idx, SearchModeExact, "Issue99DiskNeedle", id, "Issue99DiskNeedle")
			checkPath(t, idx, selection, matches, rel)
			checkFiltered(t, idx, rel, "Issue99DiskNeedle", 1, 0)
			checkPath(t, idx, selection, nil, "")

			idx.pathToDocID[rel] = id + "Other"
			checkPath(t, idx, selection, matches, "")
			checkFiltered(t, idx, rel, "Issue99DiskNeedle", 0, 0)
			idx.pathToDocID[rel] = id
			idx.noteCollapsedKeys([]string{id, id})
			checkPath(t, idx, selection, matches, "")
			checkFiltered(t, idx, rel, "Issue99DiskNeedle", 0, 0)
		}
	})

	t.Run("Link", func(t *testing.T) {
		root := t.TempDir()
		mkBSLFile(t, root, "source.txt", disk)
		link := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "source.txt"), link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unavailable: %v", err)
			}
			t.Fatal(err)
		}
		idx := newReadOnlyGenIndex(t, root, t.TempDir())
		matches, selection := search(t, idx, SearchModeExact, "Issue99DiskNeedle", idx.pathToDocID[rel], "Issue99DiskNeedle")
		checkPath(t, idx, selection, matches, rel)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Fatal(err)
		}
		checkPath(t, idx, selection, matches, "")
		checkFiltered(t, idx, rel, "Issue99DiskNeedle", 0, 1)
	})

	t.Run("PathSyntax", func(t *testing.T) {
		for _, rel := range []string{"/Module.bsl", "../Module.bsl", "C:/Module.bsl", `C:\Module.bsl`, `CommonModules\Module.bsl`, "//host/share/Module.bsl", "Job//Module.bsl", "Job\x00/Module.bsl", "Job\n/Module.bsl", "Job\t/Module.bsl", "Job\u2028/Module.bsl", "Job\u2029/Module.bsl", "Job\xff/Module.bsl", "Module.txt"} {
			if validSearchResultPath(rel) {
				t.Errorf("unexpectedly representable path %q", rel)
			}
		}
	})

	t.Run("Generation", func(t *testing.T) {
		root := t.TempDir()
		const oldRel, newRel = "old/" + rel, "new/" + rel
		const oldBody, newBody = "// Issue99SameNeedle OlderBody\n", "// Issue99SameNeedle NewerBody\n"
		mkBSLFile(t, root, oldRel, oldBody)
		idx := newReadOnlyGenIndex(t, root, t.TempDir())
		id := idx.pathToDocID[oldRel]
		oldMatches, oldSelection := search(t, idx, SearchModeSmart, "Issue99SameNeedle", id, "OlderBody")
		checkPath(t, idx, oldSelection, oldMatches, oldRel)
		oldEntry := idx.contentByName[id]
		oldSource := moduleFileSource{path: idx.pathByName[id], notice: idx.attachmentNotice}
		if !oldEntry.fromFile || oldEntry.source != oldSource || oldSource.notice == nil {
			t.Fatal("old file cache was not warmed under the original attachment")
		}
		sampled, err := readStampedModule(oldSource.path, os.Open, nil)
		if err != nil || string(sampled.data) != oldBody || sampled.stamp != oldEntry.stamp {
			t.Fatalf("old sample = %+v, error = %v", sampled, err)
		}
		info, err := os.Stat(oldSource.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(oldSource.path); err != nil {
			t.Fatal(err)
		}
		mkBSLFile(t, root, newRel, newBody)
		newFile := filepath.Join(root, filepath.FromSlash(newRel))
		if err := os.Chtimes(newFile, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		if stamp, ok := statStamp(newFile); !ok || stamp != sampled.stamp {
			t.Fatalf("new file stamp = %+v, want %+v", stamp, sampled.stamp)
		}
		if report := mustReload(t, idx); !report.Changed {
			t.Fatalf("reload did not attach the new generation: %+v", report)
		}
		current := moduleFileSource{path: idx.pathByName[id], notice: idx.attachmentNotice}
		if idx.pathToDocID[newRel] != id || current.path != newFile || current.path == oldSource.path || current.notice == oldSource.notice {
			t.Fatal("fixture did not keep the ID while replacing the path and attachment")
		}
		checkPath(t, idx, oldSelection, oldMatches, "")
		checkFiltered(t, idx, oldRel, "Issue99SameNeedle", 0, 0)
		checkFiltered(t, idx, newRel, "Issue99SameNeedle", 1, 0)
		if oldSelection.Freshness() != SearchRetired {
			t.Fatal("old selection did not retain the retirement notice")
		}

		store := func(entry cachedModule) {
			idx.contentMu.Lock()
			idx.contentByName[id] = entry
			idx.contentMu.Unlock()
		}
		checkReaders := func(before func()) {
			for _, read := range []func(string) (string, bool){idx.GetContent, idx.contentForScan} {
				before()
				if body, ok := read(id); !ok || body != newBody {
					t.Fatalf("reader returned %q, want %q", body, newBody)
				}
			}
			for _, mode := range modes {
				before()
				matches, selection := search(t, idx, mode, "Issue99SameNeedle", id, "NewerBody")
				if strings.Contains(matches[0].Context, "OlderBody") {
					t.Fatalf("%s returned stale context: %q", mode, matches[0].Context)
				}
				checkPath(t, idx, selection, matches, newRel)
			}
		}
		delayed := func(source moduleFileSource) { idx.publishFileContent(id, source, oldBody, sampled.stamp) }
		for _, source := range []moduleFileSource{oldSource, {path: current.path, notice: oldSource.notice}, {path: oldSource.path, notice: current.notice}} {
			idx.contentMu.Lock()
			delete(idx.contentByName, id)
			idx.contentMu.Unlock()
			delayed(source)
			if _, present := idx.contentByName[id]; present {
				t.Fatal("a superseded read filled an empty cache")
			}
			checkReaders(func() {})
			entry := idx.contentByName[id]
			delayed(source)
			if got := idx.contentByName[id]; got != entry || got.content != newBody {
				t.Fatal("a superseded read replaced the current entry")
			}
			checkReaders(func() { delayed(source) })
			stale := oldEntry
			stale.source = source
			checkReaders(func() { store(stale) })
		}
		if err := idx.IndexDocWithMeta(id, virtual, "ОбщийМодуль", "Модуль"); err != nil {
			t.Fatal(err)
		}
		if body := idx.publishFileContent(id, current, newBody, sampled.stamp); body != virtual {
			t.Fatalf("late file result over current virtual content: %q", body)
		}
		matches, selection := search(t, idx, SearchModeExact, "Issue99VirtualNeedle", id, "Issue99VirtualNeedle")
		checkPath(t, idx, selection, matches, "")
		checkFiltered(t, idx, newRel, "Issue99VirtualNeedle", 0, 0)
		checkFiltered(t, idx, newRel, "Issue99SameNeedle", 0, 0)
	})

	t.Run("VirtualDelete", func(t *testing.T) {
		for _, mode := range []string{"RO", "RW"} {
			t.Run(mode, func(t *testing.T) {
				root := t.TempDir()
				const extRel = "Расширения/Issue99/" + rel
				mkBSLFile(t, root, extRel, disk)
				var idx *Index
				if mode == "RO" {
					idx = newReadOnlyGenIndex(t, root, t.TempDir())
				} else {
					var err error
					idx, err = NewIndex(root, t.TempDir(), false)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = idx.Close() })
					<-idx.Done()
					if idx.readOnly || idx.BuildError() != nil {
						t.Fatalf("flat index readOnly = %v, error = %v", idx.readOnly, idx.BuildError())
					}
				}
				id := idx.pathToDocID[extRel]
				matches, selection := search(t, idx, SearchModeExact, "Issue99DiskNeedle", id, "Issue99DiskNeedle")
				checkPath(t, idx, selection, matches, extRel)
				ingest := func() {
					var err error
					if mode == "RO" {
						err = idx.IndexDocWithMeta(id, virtual, "ОбщийМодуль", "Модуль")
					} else {
						err = idx.IndexDoc(id, virtual)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				ingest()
				for _, searchMode := range modes {
					matches, selection = search(t, idx, searchMode, "Issue99VirtualNeedle", id, "Issue99VirtualNeedle")
					checkPath(t, idx, selection, matches, "")
				}
				checkVirtualDeleteLockOrder(t, idx, id)
				checkPath(t, idx, selection, matches, "")
				if body, ok := idx.GetContent(id); ok || slices.Contains(idx.ModuleNames(), id) {
					t.Fatalf("deleted module still present: %q", body)
				}
				ingest()
				matches, selection = search(t, idx, SearchModeExact, "Issue99VirtualNeedle", id, "Issue99VirtualNeedle")
				checkPath(t, idx, selection, matches, "")
			})
		}
	})
}

func checkVirtualDeleteLockOrder(t *testing.T, idx *Index, id string) {
	t.Helper()
	idx.contentMu.RLock()
	done := make(chan error, 1)
	go func() { done <- idx.DeleteDoc(id) }()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for idx.contentMu.TryRLock() {
		idx.contentMu.RUnlock()
		select {
		case err := <-done:
			idx.contentMu.RUnlock()
			t.Fatalf("delete finished before waiting for the content lock: %v", err)
		case <-timer.C:
			idx.contentMu.RUnlock()
			<-done
			t.Fatal("delete never reached the content lock")
		default:
			runtime.Gosched()
		}
	}
	metadataUnlocked := idx.mu.TryRLock()
	if metadataUnlocked {
		idx.mu.RUnlock()
	}
	idx.contentMu.RUnlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if metadataUnlocked {
		t.Fatal("delete left paths readable while waiting to remove the virtual content")
	}
}
