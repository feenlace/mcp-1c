package dump

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
)

// flatShardSetFixture builds a two-shard flat cache over 4000 modules plus one
// module, ОбщийМодуль.Marker<n>.Модуль with the word FlatShardMarker, that
// shardForID routes to shard_1.
func flatShardSetFixture(t *testing.T) (dir, cache string) {
	t.Helper()
	if shardCount(4001) != 2 {
		t.Skipf("4001 modules make %d shards on this runtime, not 2", shardCount(4001))
	}
	dir, cache = t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 4000)
	mkBSLFile(t, dir, "CommonModules/Fixture00001/Ext/Module.bsl", "// FlatShardRemoved\n")
	for i := 0; ; i++ {
		if shardForID(fmt.Sprintf("ОбщийМодуль.Marker%03d.Модуль", i), 2) == 1 {
			mkBSLFile(t, dir, fmt.Sprintf("CommonModules/Marker%03d/Ext/Module.bsl", i), "// FlatShardMarker\n")
			break
		}
	}
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	return dir, cache
}

// copyFlatCache copies the flat cache of dir from cache into a new cache dir.
func copyFlatCache(t *testing.T, dir, cache string) (copied, cpath string) {
	t.Helper()
	from, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	copied = t.TempDir()
	if cpath, err = CacheDir(dir, copied); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(cpath, os.DirFS(from)); err != nil {
		t.Fatal(err)
	}
	return copied, cpath
}

func shardMetaTime(t *testing.T, cpath string) time.Time {
	t.Helper()
	info, err := os.Stat(filepath.Join(cpath, "shard_0", "index_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

// checkCompleteIndex requires every module in the shards and the marker in smart
// search, which reads only the shards.
func checkCompleteIndex(t *testing.T, idx *Index) {
	t.Helper()
	var docs uint64
	for _, shard := range idx.shards {
		n, err := shard.DocCount()
		if err != nil {
			t.Fatal(err)
		}
		docs += n
	}
	if docs != 4001 || len(idx.shards) != 2 {
		t.Fatalf("%d documents in %d shards, want 4001 in 2", docs, len(idx.shards))
	}
	if smart, _, _ := countAllModes(t, idx, "FlatShardMarker"); smart != 1 {
		t.Fatalf("smart search finds the marker in %d modules, want 1", smart)
	}
}

// A flat cache with a shard missing is neither opened as it is nor adopted as a
// generation: the flat open rebuilds it and the serve open builds a generation
// of its own. An intact cache, also after a flat update, opens without a rebuild.
func TestFlatCacheShardsMatchManifest(t *testing.T) {
	dir, cache := flatShardSetFixture(t)

	t.Run("shard missing/flat", func(t *testing.T) {
		copied, cpath := copyFlatCache(t, dir, cache)
		removeShard1(t, cpath)
		idx := migOpen(t, dir, copied, false)
		defer idx.Close()
		checkCompleteIndex(t, idx)
	})
	t.Run("shard missing/serve", func(t *testing.T) {
		copied, cpath := copyFlatCache(t, dir, cache)
		removeShard1(t, cpath)
		dirs := cacheShardDirs(cpath)
		before := snapshotShardTree(t, dirs)
		manifest := readFlatFixtureFile(t, manifestPath(cpath))
		gen := mustPrepareServeGeneration(t, dir, copied)
		idx := NewServePlaceholder(dir)
		idx.FinishServeOpen(copied, gen, nil)
		defer idx.Close()
		<-idx.Done()
		if err := idx.BuildError(); err != nil {
			t.Fatal(err)
		}
		sig := mustGenSig(t, dir)
		if !idx.Ready() || !idx.readOnly || idx.gensig != sig || !GenerationReady(dir, copied, sig) {
			t.Fatalf("want a READY read-only generation %s, got %s (ready=%t, read-only=%t)", sig, idx.gensig, idx.Ready(), idx.readOnly)
		}
		checkCompleteIndex(t, idx)
		requireIntactFlat(t, cpath, dirs, before, manifest)
	})
	t.Run("intact", func(t *testing.T) {
		copied, cpath := copyFlatCache(t, dir, cache)
		built := shardMetaTime(t, cpath)
		idx := migOpen(t, dir, copied, false)
		checkCompleteIndex(t, idx)
		idx.Close()
		if !shardMetaTime(t, cpath).Equal(built) {
			t.Fatal("an intact flat cache was rebuilt")
		}

		const removed = "ОбщийМодуль.Fixture00001.Модуль"
		const added = "ОбщийМодуль.FlatShardAdded.Модуль"
		if shardForID(removed, 2) != 1 || shardForID(added, 2) != 0 {
			t.Fatal("the update must remove from shard 1 and add to shard 0")
		}
		idx = migOpen(t, dir, copied, false)
		requireFlatShardCounts(t, idx, 2000, 2001)
		requireModuleHits(t, idx, "FlatShardRemoved", "", "", map[string]string{removed: "// FlatShardRemoved\n"})
		if err := idx.Close(); err != nil {
			t.Fatal(err)
		}

		mkBSLFile(t, dir, "CommonModules/FlatShardAdded/Ext/Module.bsl", "// FlatShardUpdate\n")
		if err := os.RemoveAll(filepath.Join(dir, "CommonModules", "Fixture00001")); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			idx = migOpen(t, dir, copied, false)
			checkCompleteIndex(t, idx)
			requireFlatShardCounts(t, idx, 2001, 2000)
			requireModuleHits(t, idx, "FlatShardUpdate", "", "", map[string]string{added: "// FlatShardUpdate\n"})
			requireModuleHits(t, idx, "FlatShardRemoved", "", "", nil)
			if err := idx.Close(); err != nil {
				t.Fatal(err)
			}
			if !shardMetaTime(t, cpath).Equal(built) {
				t.Fatal("the flat cache was rebuilt")
			}
		}
	})
}

func removeShard1(t *testing.T, cpath string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(cpath, "shard_1")); err != nil {
		t.Fatal(err)
	}
}

func readFlatFixtureFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireIntactFlat(t *testing.T, cpath string, dirs []string, before map[string]string, manifest []byte) {
	t.Helper()
	got := cacheShardDirs(cpath)
	if !slices.Equal(got, dirs) || !sameSnapshot(snapshotShardTree(t, got), before) ||
		!bytes.Equal(readFlatFixtureFile(t, manifestPath(cpath)), manifest) {
		t.Fatal("the rejected flat cache changed")
	}
}

func requireFlatShardCounts(t *testing.T, idx *Index, want ...uint64) {
	t.Helper()
	if len(idx.shards) != len(want) {
		t.Fatalf("got %d shards, want %d", len(idx.shards), len(want))
	}
	for i, expected := range want {
		if got, err := idx.shards[i].DocCount(); err != nil || got != expected {
			t.Fatalf("shard %d contains %d documents, want %d: %v", i, got, expected, err)
		}
	}
}

// Use explicit old shards with a small dump, as after a large dump shrinks.
func smallFlatShardFixture(t *testing.T, count int) (dir, cache, cpath, previous string) {
	t.Helper()
	dir, cache = t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 1)
	previous = mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, previous); err != nil {
		t.Fatal(err)
	}
	writeGenerationDeltaFixture(t, dir, 12)
	mkBSLFile(t, dir, "CommonModules/Fixture00001/Ext/Module.bsl", "// fixturemissingmarker\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := LoadManifest(cpath)
	if err != nil || manifest == nil {
		t.Fatalf("manifest: %v", err)
	}
	paths := make(map[string]string, len(manifest.Files))
	var ids []string
	for path, entry := range manifest.Files {
		paths[entry.DocID] = filepath.Join(dir, filepath.FromSlash(path))
		ids = append(ids, entry.DocID)
	}
	getContent := func(id string) (string, error) { return readModuleContentErr(paths[id]) }
	var progress atomic.Int64
	for i, names := range splitByHash(ids, count) {
		if len(names) == 0 {
			t.Fatalf("fixture shard %d is empty", i)
		}
		path := filepath.Join(cpath, fmt.Sprintf("shard_%d", i))
		s, err := buildShardOffline(path, names, getContent, i, count, buildBSLMapping(), &progress)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return dir, cache, cpath, previous
}

func TestFlatShardTopology(t *testing.T) {
	dir, cache, _, _ := smallFlatShardFixture(t, 3)
	const markerID = "ОбщийМодуль.Fixture00001.Модуль"
	t.Run("intact below the shard threshold", func(t *testing.T) {
		idx := migOpen(t, dir, cache, false)
		defer idx.Close()
		if len(idx.shards) != 3 {
			t.Fatalf("rewrote a healthy old cache into %d shards", len(idx.shards))
		}
		requireModuleHits(t, idx, "fixturemissingmarker", "", "", map[string]string{markerID: "// fixturemissingmarker\n"})
	})
	for _, tc := range []struct {
		name, from, to string
	}{
		{"middle missing", "shard_1", ""},
		{"tail missing", "shard_2", ""},
		{"same contents renamed", "shard_2", "shard_3"},
		{"numeric alias", "shard_1", "shard_01"},
		{"all shards missing", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copied, cpath := copyFlatCache(t, dir, cache)
			if tc.to != "" {
				if err := os.Rename(filepath.Join(cpath, tc.from), filepath.Join(cpath, tc.to)); err != nil {
					t.Fatal(err)
				}
			} else {
				for _, path := range cacheShardDirs(cpath) {
					if tc.from == "" || filepath.Base(path) == tc.from {
						if err := os.RemoveAll(path); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			dirs := cacheShardDirs(cpath)
			before := snapshotShardTree(t, dirs)
			manifest := readFlatFixtureFile(t, manifestPath(cpath))
			gen := mustPrepareServeGeneration(t, dir, copied)
			idx := NewServePlaceholder(dir)
			idx.FinishServeOpen(copied, gen, nil)
			<-idx.Done()
			defer idx.Close()
			if err := idx.BuildError(); err != nil {
				t.Fatal(err)
			}
			requireFlatShardCounts(t, idx, 12)
			requireModuleHits(t, idx, "fixturemissingmarker", "", "", map[string]string{markerID: "// fixturemissingmarker\n"})
			requireIntactFlat(t, cpath, dirs, before, manifest)
		})
	}
	t.Run("equal sum, different counts", func(t *testing.T) {
		_, copied := copyFlatCache(t, dir, cache)
		m, err := LoadManifest(copied)
		if err != nil || m == nil {
			t.Fatalf("manifest: %v", err)
		}
		shards, err := openCachedShards(cacheShardDirs(copied), false, "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			for _, shard := range shards {
				shard.Close()
			}
		}()
		from := shardForID(markerID, len(shards))
		to := (from + 1) % len(shards)
		if err := shards[from].Delete(markerID); err != nil {
			t.Fatal(err)
		}
		if err := shards[to].Index(markerID, bslDocumentFor(parseModuleName(markerID), "// fixturemissingmarker")); err != nil {
			t.Fatal(err)
		}
		var sum uint64
		for _, shard := range shards {
			count, err := shard.DocCount()
			if err != nil {
				t.Fatal(err)
			}
			sum += count
		}
		if sum != uint64(len(m.Files)) || checkFlatShards(shards, m) == nil {
			t.Fatalf("a moved document left %d documents, want %d and rejection by shard count", sum, len(m.Files))
		}
	})
}

func TestOpenForServeFlatMigrationCannotWriteGeneration(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforcing Unix permission bits for this user")
	}
	for _, unreadable := range []bool{false, true} {
		t.Run(fmt.Sprintf("unreadable=%t", unreadable), func(t *testing.T) {
			dir, cache, cpath, previous := smallFlatShardFixture(t, 2)
			removeShard1(t, cpath)
			gens := generationsDir(cpath)
			if err := os.Chmod(gens, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(gens, 0o755) })
			if probe, err := os.MkdirTemp(gens, "permission-probe-"); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("MkdirTemp under frozen g/ got %q, %v", probe, err)
			}
			probe, err := os.CreateTemp(cpath, "permission-probe-")
			if err != nil {
				t.Fatal(err)
			}
			probe.Close()
			os.Remove(probe.Name())
			oldGeneration := generationDir(cpath, previous)
			neighbor := snapshotShardTree(t, []string{oldGeneration})
			dirs := cacheShardDirs(cpath)
			before := snapshotShardTree(t, dirs)
			manifest := readFlatFixtureFile(t, manifestPath(cpath))
			path := filepath.Join(dir, "CommonModules", "Fixture00001", "Ext", "Module.bsl")
			const id = "ОбщийМодуль.Fixture00001.Модуль"
			assertPreserved := func() {
				t.Helper()
				requireIntactFlat(t, cpath, dirs, before, manifest)
				if !sameSnapshot(neighbor, snapshotShardTree(t, []string{oldGeneration})) {
					t.Fatal("the neighboring generation changed")
				}
			}
			open := func() *Index {
				t.Helper()
				idx, err := OpenForServe(dir, cache)
				if err != nil {
					t.Fatal(err)
				}
				<-idx.Done()
				return idx
			}
			if unreadable {
				if err := os.Chmod(path, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(path, 0o644) })
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
				if _, err := readModuleContentErr(path); !errors.Is(err, os.ErrPermission) {
					t.Fatalf("retrying the visible module read returned %v", err)
				}
				idx := open()
				err := idx.BuildError()
				if idx.Ready() || !errors.Is(err, os.ErrPermission) || !strings.Contains(fmt.Sprint(err), path) ||
					!strings.Contains(fmt.Sprint(err), gens) || len(idx.shards) != 0 {
					t.Errorf("want both errors and no partial shards, ready=%t, shards=%d, error=%v", idx.Ready(), len(idx.shards), err)
				}
				if _, reloadErr := idx.Reload(); !errors.Is(reloadErr, err) {
					t.Errorf("reload lost the initial build error: got %v, want %v", reloadErr, err)
				}
				if closeErr := idx.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
				if _, reloadErr := idx.Reload(); !errors.Is(reloadErr, ErrReloadClosed) {
					t.Errorf("reload on closed index: got %v, want %v", reloadErr, ErrReloadClosed)
				}
				assertPreserved()
				if err := os.Chmod(path, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			idx := open()
			if !idx.Ready() || idx.BuildError() != nil || idx.shards[0].Name() != "" ||
				GenerationReady(dir, cache, mustGenSig(t, dir)) {
				t.Errorf("want successful in-memory fallback, ready=%t, error=%v", idx.Ready(), idx.BuildError())
			}
			requireModuleHits(t, idx, "fixturemissingmarker", "", "", map[string]string{id: "// fixturemissingmarker\n"})
			hits := make(map[string]string)
			for i := range 12 {
				if i != 1 {
					hits[fmt.Sprintf("ОбщийМодуль.Fixture%05d.Модуль", i)] = "// fixture filler\n"
				}
			}
			requireModuleHits(t, idx, "fixture filler", "", "", hits)
			idx.Close()
			assertPreserved()

			if err := os.Chmod(gens, 0o755); err != nil {
				t.Fatal(err)
			}
			idx = open()
			defer idx.Close()
			if !idx.Ready() || !idx.readOnly || !GenerationReady(dir, cache, mustGenSig(t, dir)) {
				t.Fatalf("restored disk permissions did not let a generation publish: %v", idx.BuildError())
			}
			requireModuleHits(t, idx, "fixturemissingmarker", "", "", map[string]string{id: "// fixturemissingmarker\n"})
			requireModuleHits(t, idx, "fixture filler", "", "", hits)
			requireIntactFlat(t, cpath, dirs, before, manifest)
		})
	}
}

func TestBuildCacheFlatRecoveryPermissionErrors(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires enforcing Unix permission bits for this user")
	}
	t.Run("opening", func(t *testing.T) {
		dir, cache, cpath, previous := smallFlatShardFixture(t, 2)
		bolt := filepath.Join(cpath, "shard_0", "store", "root.bolt")
		if err := os.Chmod(bolt, 0o400); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(bolt, 0o600) })
		if f, err := os.OpenFile(bolt, os.O_RDWR, 0); !errors.Is(err, os.ErrPermission) {
			if f != nil {
				f.Close()
			}
			t.Fatalf("the shard file can still be opened for writing: %v", err)
		}
		dirs := cacheShardDirs(cpath)
		before := snapshotShardTree(t, dirs)
		manifest := readFlatFixtureFile(t, manifestPath(cpath))
		if err := BuildCache(dir, cache, false); !errors.Is(err, os.ErrPermission) {
			t.Errorf("want the shard opening error, got %v", err)
		}
		requireIntactFlat(t, cpath, dirs, before, manifest)
		if !GenerationReady(dir, cache, previous) {
			t.Fatal("the neighboring generation was lost")
		}
		if err := os.Chmod(bolt, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := BuildCache(dir, cache, false); err != nil {
			t.Fatalf("retry: %v", err)
		}
	})
	t.Run("removing", func(t *testing.T) {
		dir, cache, cpath, previous := smallFlatShardFixture(t, 2)
		extra := filepath.Join(cpath, "shard_1")
		if err := os.Rename(extra, filepath.Join(cpath, "shard_2")); err != nil {
			t.Fatal(err)
		}
		extra = filepath.Join(cpath, "shard_2")
		mkBSLFile(t, extra, "retained/marker", "proof of partial removal")
		blocker := filepath.Join(extra, "retained")
		if err := os.Chmod(blocker, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(blocker, 0o755) })
		if err := os.Remove(filepath.Join(blocker, "marker")); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("removal should fail: %v", err)
		}
		manifest := readFlatFixtureFile(t, manifestPath(cpath))
		if err := BuildCache(dir, cache, false); !errors.Is(err, os.ErrPermission) {
			t.Errorf("want the removal error, got %v", err)
		}
		if !bytes.Equal(manifest, readFlatFixtureFile(t, manifestPath(cpath))) {
			t.Fatal("replaced the old manifest after a partial removal")
		}
		if !GenerationReady(dir, cache, previous) {
			t.Fatal("the neighboring generation was lost")
		}
		if err := os.Chmod(blocker, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := BuildCache(dir, cache, false); err != nil {
			t.Fatalf("retry: %v", err)
		}
		idx := migOpen(t, dir, cache, false)
		defer idx.Close()
		requireFlatShardCounts(t, idx, 12)
	})
}

type closeTestIndex = bleve.Index

type failingFlatShardClose struct {
	closeTestIndex
	err   error
	calls int
}

func (s *failingFlatShardClose) Close() error {
	s.calls++
	return s.err
}

func TestFinishCacheBuildReportsCloseError(t *testing.T) {
	closeErr := errors.New("shard close failed")
	buildErr := errors.New("index build failed")
	for _, initialErr := range []error{nil, buildErr} {
		idx := (IndexOptions{}).newIndexState(t.TempDir(), t.TempDir())
		shard := &failingFlatShardClose{err: closeErr}
		idx.shards = []bleve.Index{shard}
		if initialErr == nil {
			idx.ready.Store(true)
		} else {
			idx.setBuildErr(initialErr)
		}
		close(idx.done)
		err := finishCacheBuild(idx)
		if !errors.Is(err, closeErr) || (initialErr != nil && !errors.Is(err, initialErr)) || shard.calls != 1 {
			t.Fatalf("close calls=%d, error=%v, primary error=%v", shard.calls, err, initialErr)
		}
	}
}

const misplacedEdited = "ОбщийМодуль.Fixture00002.Модуль"
const misplacedDeleted = "ОбщийМодуль.Fixture00005.Модуль"

func smallMisplacedFlatFixture(t *testing.T) (dir, cache string, idx *Index) {
	t.Helper()
	dir, cache, cpath, _ := smallFlatShardFixture(t, 3)
	for i := range 12 {
		if i == 2 || i == 5 {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, "CommonModules", fmt.Sprintf("Fixture%05d", i))); err != nil {
			t.Fatal(err)
		}
	}
	mkBSLFile(t, dir, "CommonModules/Fixture00002/Ext/Module.bsl", "// DynamicFlatCommon DynamicFlatOld\n")
	mkBSLFile(t, dir, "CommonModules/Fixture00005/Ext/Module.bsl", "// DynamicFlatDeleted\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	if shardForID(misplacedEdited, 3) != 1 || shardForID(misplacedDeleted, 3) != 0 ||
		shardForID(misplacedEdited, 2) != 0 || shardForID(misplacedDeleted, 2) != 1 {
		t.Fatal("the old and new shard positions must disagree")
	}
	if err := os.RemoveAll(filepath.Join(cpath, "shard_2")); err != nil {
		t.Fatal(err)
	}

	idx = migOpen(t, dir, cache, false)
	requireFlatShardCounts(t, idx, 1, 1)
	for i, id := range []string{misplacedDeleted, misplacedEdited} {
		onDisk, err := idx.shards[i].Document(id)
		wrong, wrongErr := idx.shards[1-i].Document(id)
		if err != nil || wrongErr != nil || onDisk == nil || wrong != nil {
			t.Fatalf("wrong fixture position for %q: %v, %v", id, err, wrongErr)
		}
	}
	return dir, cache, idx
}

func TestFlatUpdateChecksPlacementBeforeMutating(t *testing.T) {
	dir, cache, idx := smallMisplacedFlatFixture(t)
	const edited = misplacedEdited
	const deleted = misplacedDeleted
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}

	mkBSLFile(t, dir, "CommonModules/Fixture00002/Ext/Module.bsl", "// FlatPlacementUpdatedMarker\n")
	if err := os.RemoveAll(filepath.Join(dir, "CommonModules", "Fixture00005")); err != nil {
		t.Fatal(err)
	}
	idx = migOpen(t, dir, cache, false)
	for attempt := range 2 {
		var edits, deletions int
		for i, shard := range idx.shards {
			for _, id := range []string{edited, deleted} {
				found, err := shard.Document(id)
				if err != nil {
					t.Fatal(err)
				}
				if found == nil {
					continue
				}
				if id == edited {
					edits++
					if i != shardForID(id, len(idx.shards)) {
						t.Errorf("edited ID retained in physical shard %d on open %d", i, attempt)
					}
				} else {
					deletions++
				}
			}
		}
		if edits != 1 || deletions != 0 {
			t.Errorf("physical occurrences after open %d: changed=%d, removed=%d", attempt, edits, deletions)
		}
		requireModuleHits(t, idx, "FlatPlacementUpdatedMarker", "", "", map[string]string{edited: "// FlatPlacementUpdatedMarker\n"})
		requireModuleHits(t, idx, "fixture filler", "", "", nil)
		if err := idx.Close(); err != nil {
			t.Fatal(err)
		}
		if attempt == 0 {
			idx = migOpen(t, dir, cache, false)
		}
	}
}
