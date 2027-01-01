package dump

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blevesearch/bleve/v2"
)

// migration_safety_test.go covers the three defects the v3 -> v4 schema bump turns
// from latent into certain.
//
// The bump itself stays: without it the anchor fix never reaches the wrongly
// rooted users it exists for (see dumpIndexSchemaVersion and
// TestAWarmGenerationReplaysItsPersistedDocIDs). What it also does is make the
// v3 -> v4 transition, which had never happened before, happen on 100% of
// installations at once. Every path that was merely reachable becomes a path
// everybody takes.

// migWriteModule writes one .bsl under dir.
func migWriteModule(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// migCachePath resolves the per-dump cache dir.
func migCachePath(t *testing.T, dumpDir, cacheDir string) string {
	t.Helper()
	cpath, err := cachePath(dumpDir, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	return cpath
}

// migOpen opens an index and waits for it, failing on a build error.
func migOpen(t *testing.T, dumpDir, cacheDir string, reindex bool) *Index {
	t.Helper()
	idx, err := NewIndex(dumpDir, cacheDir, reindex)
	if err != nil {
		t.Fatal(err)
	}
	<-idx.Done()
	if err := idx.BuildError(); err != nil {
		idx.Close()
		t.Fatalf("build: %v", err)
	}
	return idx
}

// ---------------------------------------------------------------------------
// R5: an unreadable manifest read as NOT stale
// ---------------------------------------------------------------------------

func flatCacheSchemaStale(cpath string) bool {
	_, stale := flatCacheManifest(cpath)
	return stale
}

// TestUnreadableFlatManifestReadsAsStale pins the schema gate's answer for a
// manifest that is THERE and cannot be used.
//
// flatCacheSchemaStale is the only thing standing between a legacy flat cache
// built under another schema and the shards being served under this binary's
// derivation. It answered the question by reading the manifest's stamp, and
// returned "not stale" whenever it could not read one at all: an I/O error, a
// corrupt file, an incompatible manifest version. The shards are then opened and
// the names are re-derived by the CURRENT binary, so the answer becomes v4 module
// names over v3 shard docIDs. Every hit Bleve returns is then a docID GetContent
// cannot resolve, which the search counts into SearchStats.Unreadable and reports
// through tools/search.go:searchShortfallNote as content it could not obtain,
// sending the user to re-run the dump. The state is a stale cache, and it is
// reported as a changed dump.
//
// Absence keeps its old meaning. A cache with shards and no manifest at all is
// the shape a build leaves behind before it writes one, and those shards were
// written by the binary that is running.
func TestUnreadableFlatManifestReadsAsStale(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	migWriteModule(t, dumpDir, "CommonModules/Общий/Ext/Module.bsl", "Процедура Тест()\nКонецПроцедуры\n")
	if err := BuildCache(dumpDir, cacheDir, false); err != nil {
		t.Fatalf("BuildCache: %v", err)
	}
	cpath := migCachePath(t, dumpDir, cacheDir)
	good, err := os.ReadFile(manifestPath(cpath))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	// CONTROL, and it fires first: an intact current-schema manifest reads as NOT
	// stale. Without it every assertion below would also pass on a function that
	// answered "stale" unconditionally, which would cold-rebuild every cache on
	// every start.
	if flatCacheSchemaStale(cpath) {
		t.Fatal("control failed: a freshly built, current-schema flat cache reads as stale")
	}

	cases := map[string]func(){
		"truncated json": func() {
			if err := os.WriteFile(manifestPath(cpath), good[:len(good)/2], 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"not json at all": func() {
			if err := os.WriteFile(manifestPath(cpath), []byte("\x00\x01not a manifest"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"unreadable file": func() {
			// WriteFile applies its mode only when it CREATES the file, so the mode
			// has to be set separately or this case silently degrades into "an intact
			// manifest", which is what it did first time round.
			if err := os.WriteFile(manifestPath(cpath), good, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(manifestPath(cpath), 0o000); err != nil {
				t.Fatal(err)
			}
		},
		"incompatible manifest version": func() {
			bumped := strings.Replace(string(good), `"v":1`, `"v":999`, 1)
			if bumped == string(good) {
				t.Fatalf("could not rewrite the manifest version in %.80s", good)
			}
			if err := os.WriteFile(manifestPath(cpath), []byte(bumped), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, break_ := range cases {
		t.Run(name, func(t *testing.T) {
			break_()
			t.Cleanup(func() {
				_ = os.Chmod(manifestPath(cpath), 0o644)
				if err := os.WriteFile(manifestPath(cpath), good, 0o644); err != nil {
					t.Fatal(err)
				}
			})
			if name == "unreadable file" {
				_, readErr := os.ReadFile(manifestPath(cpath))
				requirePermissionDenied(t, "flat manifest read", readErr)
			}
			// The manifest really is unusable: LoadManifest gives back nothing
			// this binary could gate on.
			m, lerr := LoadManifest(cpath)
			if lerr == nil && m != nil {
				t.Fatalf("control failed: the manifest is still usable (%d files), so the "+
					"gate below is not being asked the question this test is about", len(m.Files))
			}
			if !flatCacheSchemaStale(cpath) {
				t.Error("an unusable manifest reads as NOT stale, so shards of unknown " +
					"provenance are served under this binary's derivation")
			}
		})
	}

	// The other direction, and it is the reason "unusable" and "absent" are not
	// one answer: no manifest at all is not evidence of a foreign schema.
	if err := os.Remove(manifestPath(cpath)); err != nil {
		t.Fatal(err)
	}
	if flatCacheSchemaStale(cpath) {
		t.Error("a cache with NO manifest reads as stale; that is the shape a build " +
			"leaves before it writes one, and its shards are this binary's own")
	}
}

// TestUnusableFlatManifestIsPreservedAndBypassed is the same fact one level up: the
// open ACTS on the gate rather than merely computing it.
func TestUnusableFlatManifestIsPreservedAndBypassed(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	migWriteModule(t, dumpDir, "CommonModules/Общий/Ext/Module.bsl", "Процедура Тест()\nКонецПроцедуры\n")
	if err := BuildCache(dumpDir, cacheDir, false); err != nil {
		t.Fatalf("BuildCache: %v", err)
	}
	cpath := migCachePath(t, dumpDir, cacheDir)
	if err := os.WriteFile(manifestPath(cpath), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := migOpen(t, dumpDir, cacheDir, false)
	defer idx.Close()

	raw, err := os.ReadFile(manifestPath(cpath))
	if err != nil || string(raw) != "{not json" {
		t.Errorf("unusable flat manifest was changed: %q, %v", raw, err)
	}

	matches, _, err := idx.SearchWithStats(SearchParams{Query: "Процедура", Mode: SearchModeExact, Limit: 10})
	if err != nil {
		t.Fatalf("search after the rebuild: %v", err)
	}
	if len(matches) == 0 {
		t.Error("the independently rebuilt index finds nothing")
	}
}

// ---------------------------------------------------------------------------
// R23: --reindex leaves the legacy flat cache behind
// ---------------------------------------------------------------------------

// TestReindexDiscardsTheFlatCacheItWasAskedToDiscard is the durability of
// --reindex.
//
// The generation-aware reindex builds a fresh immutable generation and never
// touches g/, which is the safety property it was written for. What it also never
// touched is the LEGACY FLAT CACHE sitting beside g/ under the same per-dump cache
// dir, and that flat cache is what NewIndex's warm-start path opens on the next
// start. So a user who ran --reindex to get rid of a poisoned cache got a correct
// generation nobody reads and the poisoned cache back on the following start.
//
// MEASURED below: the flat manifest is rewritten with a docID this derivation
// would never produce, exactly as TestAWarmGenerationReplaysItsPersistedDocIDs
// does for a generation, and the poisoned name is what the index serves again
// after a --reindex.
func TestReindexDiscardsTheFlatCacheItWasAskedToDiscard(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	migWriteModule(t, dumpDir, "CommonModules/Общий/Ext/Module.bsl", "Процедура Тест()\nКонецПроцедуры\n")
	if err := BuildCache(dumpDir, cacheDir, false); err != nil {
		t.Fatalf("BuildCache: %v", err)
	}
	cpath := migCachePath(t, dumpDir, cacheDir)

	const poison = "ЛОЖНЫЙ.Ключ.Модуль"
	m, err := LoadManifest(cpath)
	if err != nil || m == nil {
		t.Fatalf("LoadManifest: m=%v err=%v", m, err)
	}
	for rel, entry := range m.Files {
		entry.DocID = poison
		m.Files[rel] = entry
	}
	if err := m.Save(cpath); err != nil {
		t.Fatal(err)
	}

	// Current-schema warm open bypasses inconsistent flat IDs without
	// destroying the flat manifest. Explicit reindex still must discard it.
	before := migOpen(t, dumpDir, cacheDir, false)
	if migHasName(before, poison) {
		t.Errorf("warm open served an inconsistent flat ID: %v", before.ModuleNames())
	}
	before.Close()
	stored, err := LoadManifest(cpath)
	if err != nil || stored == nil || !stored.sameRevision(m) {
		t.Fatalf("warm open replaced the old flat manifest: %+v, %v", stored, err)
	}

	// The reindex.
	re := migOpen(t, dumpDir, cacheDir, true)
	if migHasName(re, poison) {
		re.Close()
		t.Errorf("the reindex itself served the poisoned name: %v", re.ModuleNames())
	}
	re.Close()

	// THE NEXT ORDINARY START. This is where it came back.
	after := migOpen(t, dumpDir, cacheDir, false)
	defer after.Close()
	if migHasName(after, poison) {
		t.Errorf("the start after --reindex serves the poisoned name again, so --reindex "+
			"discarded nothing the next start reads: %v", after.ModuleNames())
	}

	// The generation the reindex built is still there. Dropping the flat cache must
	// not have taken the immutable generations with it.
	if len(generationDirNames(t, cacheDir, dumpDir)) == 0 {
		t.Error("the reindex left no generation behind at all")
	}
}

func TestReindexClosePreservesFlatAndReadyCaches(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	migWriteModule(t, dir, "CommonModules/A/Ext/Module.bsl", "// existing module\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	oldSignature := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, oldSignature); err != nil {
		t.Fatal(err)
	}
	path := migCachePath(t, dir, cache)
	before := snapshotFlatMigrationTree(t, path)
	migWriteModule(t, dir, "CommonModules/B/Ext/Module.bsl", "// new module\n")
	newSignature := mustGenSig(t, dir)

	synctest.Test(t, func(t *testing.T) {
		original := readDumpDir
		defer func() { readDumpDir = original }()
		started, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var reads atomic.Int32
		readDumpDir = func(name string) ([]fs.DirEntry, error) {
			if reads.Add(1) == 1 {
				close(started)
				<-release
				defer close(completed)
			}
			return original(name)
		}
		idx, err := NewIndex(dir, cache, true)
		if err != nil {
			close(release)
			t.Fatal(err)
		}
		<-started
		closed := make(chan error, 1)
		go func() { closed <- idx.Close() }()
		synctest.Wait()
		select {
		case err = <-closed:
		default:
			t.Error("Close waited for the held reindex read")
			close(release)
			<-completed
			<-closed
			synctest.Wait()
			return
		}
		if err != nil || idx.Ready() || !errors.Is(idx.BuildError(), context.Canceled) {
			t.Errorf("close error=%v, ready=%t, build error=%v", err, idx.Ready(), idx.BuildError())
		}
		if !maps.Equal(before, snapshotFlatMigrationTree(t, path)) {
			t.Error("Close changed the flat cache or the existing READY generation")
		}
		close(release)
		<-completed
		synctest.Wait()
		if got := reads.Load(); got != 1 {
			t.Errorf("reindex read %d directories after admitting only the held read", got)
		}
	})
	if !maps.Equal(before, snapshotFlatMigrationTree(t, path)) ||
		!GenerationReady(dir, cache, oldSignature) || GenerationReady(dir, cache, newSignature) {
		t.Fatal("the cancelled reindex changed an existing cache or published the new signature")
	}
}

func TestReindexRetainsFlatFallbackAfterTransientSignatureError(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// existing module\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	oldSignature := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, oldSignature); err != nil {
		t.Fatal(err)
	}
	migWriteModule(t, dir, "CommonModules/Next/Ext/Module.bsl", "// FlatFallbackMarker\n")
	read := readDumpDir
	defer func() { readDumpDir = read }()
	var failed atomic.Bool
	readDumpDir = func(path string) ([]fs.DirEntry, error) {
		if path == dir && failed.CompareAndSwap(false, true) {
			return nil, fs.ErrPermission
		}
		return read(path)
	}
	idx := migOpen(t, dir, cache, true)
	defer idx.Close()
	cpath := migCachePath(t, dir, cache)
	if !failed.Load() || !idx.Ready() || idx.readOnly || idx.lockDir != cpath || !GenerationReady(dir, cache, oldSignature) {
		t.Fatal("an ordinary signature error did not rebuild the unoccupied flat cache beside the former generation")
	}
	manifest, err := LoadManifest(cpath)
	if err != nil || manifest == nil || len(manifest.Files) != 2 {
		t.Fatalf("the fallback did not persist both modules: %v", err)
	}
	requireModuleHits(t, idx, "FlatFallbackMarker", "", "", map[string]string{
		"ОбщийМодуль.Next.Модуль": "// FlatFallbackMarker\n",
	})
}

// TestReindexLeavesAForeignFlatCacheAlone keeps the owning index open in the
// parent while another process runs both reindex paths against its flat cache.
func TestReindexLeavesAForeignFlatCacheAlone(t *testing.T) {
	const childFlag = "MCP_1C_REINDEX_TEST_DUMP"
	if dir := os.Getenv(childFlag); dir != "" {
		idx, err := NewIndex(dir, os.Getenv("MCP_1C_REINDEX_TEST_CACHE"), true)
		if err != nil {
			t.Fatal(err)
		}
		<-idx.Done()
		if os.Getenv("MCP_1C_REINDEX_TEST_MISSING") == "1" {
			if buildErr := idx.BuildError(); idx.Ready() || !errors.Is(buildErr, os.ErrNotExist) || !strings.Contains(buildErr.Error(), dir) {
				t.Errorf("missing dump gave ready=%t, error=%v", idx.Ready(), buildErr)
			}
		} else if !idx.Ready() || idx.BuildError() != nil {
			t.Errorf("normal reindex gave ready=%t, error=%v", idx.Ready(), idx.BuildError())
		}
		if err := idx.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}

	root, cacheDir := t.TempDir(), t.TempDir()
	dumpDir := filepath.Join(root, "dump")
	const module = "ОбщийМодуль.Original.Модуль"
	const content = "// ForeignFlatOwnerMarker\n"
	migWriteModule(t, dumpDir, "CommonModules/Original/Ext/Module.bsl", content)
	if err := BuildCache(dumpDir, cacheDir, false); err != nil {
		t.Fatal(err)
	}
	owner := migOpen(t, dumpDir, cacheDir, false)
	closeOwner := sync.OnceValue(owner.Close)
	t.Cleanup(func() { _ = closeOwner() })
	cpath := migCachePath(t, dumpDir, cacheDir)
	assertOwned := func(t *testing.T) {
		t.Helper()
		if pid, present := readCacheLock(cpath); !present || pid != os.Getpid() {
			t.Errorf("the living owner lost its cache lock: present=%t pid=%d", present, pid)
		}
		requireModuleHits(t, owner, "ForeignFlatOwnerMarker", "", "", map[string]string{module: content})
	}
	assertOwned(t)
	dirs := cacheShardDirs(cpath)
	if len(dirs) != 1 {
		t.Fatalf("expected one live flat shard, got %v", dirs)
	}
	bolt := filepath.Join(dirs[0], "store", "root.bolt")
	boltInfo, err := os.Stat(bolt)
	if err != nil {
		t.Fatal(err)
	}
	// The owner's open Bolt file can change its mtime during normal persistence.
	boltKey := filepath.Base(dirs[0]) + "/store/root.bolt"
	before := snapshotShardTree(t, dirs)
	delete(before, boltKey)
	manifest := readFlatFixtureFile(t, manifestPath(cpath))

	for _, source := range []string{"present", "missing"} {
		t.Run(source, func(t *testing.T) {
			cmdCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(cmdCtx, os.Args[0], "-test.run=^TestReindexLeavesAForeignFlatCacheAlone$")
			cmd.Env = append(os.Environ(), childFlag+"="+dumpDir, "MCP_1C_REINDEX_TEST_CACHE="+cacheDir, "MCP_1C_REINDEX_TEST_MISSING=0")
			restore := func() error { return nil }
			if source == "missing" {
				moved := filepath.Join(root, "temporarily-moved")
				if err := os.Rename(dumpDir, moved); err != nil {
					t.Fatal(err)
				}
				restore = sync.OnceValue(func() error { return os.Rename(moved, dumpDir) })
				t.Cleanup(func() { _ = restore() })
				if _, err := os.Stat(dumpDir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("test dump still exists: %v", err)
				}
				cmd.Env = append(cmd.Env, "MCP_1C_REINDEX_TEST_MISSING=1")
			}
			out, err := cmd.CombinedOutput()
			if restoreErr := restore(); restoreErr != nil {
				t.Fatal(restoreErr)
			}
			if err != nil {
				t.Errorf("child reindex failed its assertions: %v\n%s", err, out)
			}
			assertOwned(t)
			observed := snapshotShardTree(t, cacheShardDirs(cpath))
			delete(observed, boltKey)
			if !sameSnapshot(before, observed) {
				t.Errorf("the living owner's immutable shard files changed: before=%v after=%v", before, observed)
			}
			if current, err := os.Stat(bolt); err != nil || !os.SameFile(boltInfo, current) {
				t.Errorf("the living owner's Bolt file was removed or replaced: %v", err)
			}
			if restored := readFlatFixtureFile(t, manifestPath(cpath)); string(restored) != string(manifest) {
				t.Error("the live owner's flat manifest changed")
			}
		})
	}
	if t.Failed() {
		return
	}
	if err := closeOwner(); err != nil {
		t.Fatal(err)
	}
	if pid, present := readCacheLock(cpath); present {
		t.Fatalf("closed owner left the flat cache locked with PID %d", pid)
	}
	reopened := migOpen(t, dumpDir, cacheDir, false)
	defer reopened.Close()
	requireModuleHits(t, reopened, "ForeignFlatOwnerMarker", "", "", map[string]string{module: content})
}

// migHasName reports whether the index knows a module by exactly this name.
func migHasName(idx *Index, name string) bool {
	for _, n := range idx.ModuleNames() {
		if n == name {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// R24: the GC removes the other binary's generation
// ---------------------------------------------------------------------------

// TestGCKeepsTheNeighbouringBinarysGeneration is the upgrade shape the bump
// creates.
//
// A gensig folds in dumpIndexSchemaVersion, so an upgraded and a not-yet-upgraded
// binary on the same dump and the same cache compute DIFFERENT signatures. The GC
// removed every adopted generation whose signature was not the one it is serving,
// as long as no reader held it, and a binary that is not running holds nothing. So
// the two took turns deleting each other's index and each start paid a full cold
// rebuild: 21 seconds on the 13575-file corpus this branch measures against.
//
// Before the bump the two binaries agreed on the signature and this never
// happened. After it, it is what an upgrade looks like.
func TestGCKeepsTheNeighbouringBinarysGeneration(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	migWriteModule(t, dumpDir, "CommonModules/Общий/Ext/Module.bsl", "Процедура Тест()\nКонецПроцедуры\n")

	// Four generations for one dump. Two carry a foreign schema stamp, the way a
	// binary on the other side of the bump writes them; two carry this binary's.
	oldForeign := migBuildGen(t, dumpDir, cacheDir, "aaaaaaaaaaaaaaa1")
	migStampGeneration(t, dumpDir, cacheDir, oldForeign, dumpIndexSchemaVersion-1)
	newForeign := migBuildGen(t, dumpDir, cacheDir, "bbbbbbbbbbbbbbb2")
	migStampGeneration(t, dumpDir, cacheDir, newForeign, dumpIndexSchemaVersion-1)
	superseded := migBuildGen(t, dumpDir, cacheDir, "ccccccccccccccc3")
	mine, err := GenSig(dumpDir)
	if err != nil {
		t.Fatal(err)
	}
	migBuildGen(t, dumpDir, cacheDir, mine)

	cpath := migCachePath(t, dumpDir, cacheDir)
	// CONTROLS, both directions, before anything is removed. Without them a stamp
	// that never actually landed on disk would make "kept" and "removed" below
	// agree with the code for the wrong reason.
	if got := generationStamp(generationDir(cpath, newForeign)); got == currentGenStamp() {
		t.Fatalf("control failed: the foreign generation is stamped with THIS binary's "+
			"schema (%+v), so nothing about it is foreign", got)
	}
	if got := generationStamp(generationDir(cpath, superseded)); got != currentGenStamp() {
		t.Fatalf("control failed: this binary's own superseded generation is stamped %+v, "+
			"want %+v", got, currentGenStamp())
	}

	removed, err := GCGenerations(dumpDir, cacheDir, mine)
	if err != nil {
		t.Fatalf("GCGenerations: %v", err)
	}

	left := generationDirNames(t, cacheDir, dumpDir)
	sort.Strings(left)
	has := func(g string) bool {
		for _, l := range left {
			if l == g {
				return true
			}
		}
		return false
	}
	if !has(mine) {
		t.Errorf("the GC removed the generation it was told to keep (%s); left=%v", mine, left)
	}
	if !has(newForeign) {
		t.Errorf("the GC removed a generation built under another index schema (%s). That is "+
			"the one a binary on the other side of the bump serves from, and deleting it makes "+
			"every one of its starts a cold rebuild. left=%v removed=%v",
			newForeign, left, removed)
	}
	// The GC is NOT switched off. This binary's own superseded generation is the
	// ordinary case it exists to reclaim, and a rule that kept that too would double
	// every cache dir for nothing.
	if has(superseded) {
		t.Errorf("the GC kept this binary's OWN superseded generation (%s), so nothing is "+
			"ever reclaimed; left=%v", superseded, left)
	}
	// And foreign generations do not accumulate: only the newest per stamp is kept.
	if has(oldForeign) {
		t.Errorf("the GC kept BOTH foreign generations (%s and %s), so a peer that rebuilds "+
			"grows this cache without bound; left=%v", oldForeign, newForeign, left)
	}
}

// migBuildGen builds and adopts a generation under an explicit gensig and returns
// it. The READY sentinel's timestamp orders same-stamp generations, so each build
// is separated far enough to be ordered on a coarse filesystem clock.
func migBuildGen(t *testing.T, dumpDir, cacheDir, gensig string) string {
	t.Helper()
	if err := buildForeignGeneration(t, dumpDir, cacheDir, gensig, dumpIndexSchemaVersion); err != nil {
		t.Fatalf("seeding generation %s: %v", gensig, err)
	}
	cpath := migCachePath(t, dumpDir, cacheDir)
	if !generationReadyDir(generationDir(cpath, gensig)) {
		t.Fatalf("generation %s is not READY", gensig)
	}
	time.Sleep(1100 * time.Millisecond)
	return gensig
}

// migStampGeneration rewrites a generation's manifest to declare another index
// schema, which is what a binary on the other side of the bump leaves behind.
func migStampGeneration(t *testing.T, dumpDir, cacheDir, gensig string, schema int) {
	t.Helper()
	genDir := generationDir(migCachePath(t, dumpDir, cacheDir), gensig)
	m, err := LoadManifest(genDir)
	if err != nil || m == nil {
		t.Fatalf("generation %s carries no readable manifest to restamp: m=%v err=%v", gensig, m, err)
	}
	m.SchemaVersion = schema
	if err := m.Save(genDir); err != nil {
		t.Fatal(err)
	}
}

func TestFlatAdoptionAndIncrementalMutationRequireAdmittedManifest(t *testing.T) {
	for _, remove := range []bool{false, true} {
		name := "replaced"
		if remove {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			root, cache := t.TempDir(), t.TempDir()
			const rel = "Catalogs/Changed/Ext/ObjectModule.bsl"
			mkBSLFile(t, root, rel, "// old\n")
			if err := BuildCache(root, cache, false); err != nil {
				t.Fatal(err)
			}
			cpath := migCachePath(t, root, cache)
			input, err := (IndexOptions{}).observeGeneration(root)
			if err != nil {
				t.Fatal(err)
			}
			admitted, reason, err := flatCacheAdoptable(cpath, root, input.layout)
			if err != nil {
				t.Fatal(err)
			}
			if admitted == nil {
				t.Fatalf("intact flat cache refused: %s", reason)
			}
			dirs := cacheShardDirs(cpath)
			before := snapshotShardTree(t, dirs)

			if remove {
				if err := os.Remove(manifestPath(cpath)); err != nil {
					t.Fatal(err)
				}
			} else {
				replacement, err := LoadManifest(cpath)
				if err != nil || replacement == nil {
					t.Fatalf("cannot load the replacement stamp: %+v, %v", replacement, err)
				}
				entry := replacement.Files[rel]
				entry.DocID = "Справочник.ДругоеИмя.МодульОбъекта"
				replacement.Files[rel] = entry
				if err := replacement.Save(cpath); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := adoptFlatShards(cpath, input, dirs, admitted, noClaim); err == nil ||
				GenerationReady(root, cache, input.sig) || !sameSnapshot(snapshotShardTree(t, dirs), before) {
				t.Fatalf("adoption touched shards after losing the admitted stamp: %v", err)
			}
			if !remove {
				got, err := LoadManifest(cpath)
				if err != nil || got == nil || got.sameRevision(admitted) {
					t.Fatalf("replacement stamp was not restored: %+v, %v", got, err)
				}
				return
			}

			// A writer that already holds the old in-memory manifest must also
			// fail the invalidation fence before touching its opened shards.
			mkBSLFile(t, root, rel, "// a replacement of a different size\n")
			idx := bareIndex(t, root)
			idx.shards, err = openCachedShards(dirs, false, "")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				for _, shard := range idx.shards {
					shard.Close()
				}
			}()
			update, err := idx.prepareFlatUpdate(admitted)
			if err != nil {
				t.Fatal(err)
			}
			// A writable Scorch can persist its loaded snapshot without
			// applying a batch. Keep checking the other files and Bolt's
			// identity, but measure successful writes here by applied batches.
			boltPath := filepath.Join(dirs[0], "store", "root.bolt")
			boltBefore, err := os.Stat(boltPath)
			if err != nil {
				t.Fatal(err)
			}
			opened := snapshotShardTree(t, dirs)
			batches := shardBatchCount(t, idx.shards)
			err = idx.loadFromManifestAndDiff(cpath, admitted, update)
			var pathErr *os.PathError
			if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathErr) || pathErr.Path != manifestPath(cpath) {
				t.Fatalf("missing writer stamp did not stop before mutation: %v", err)
			}
			if _, err := os.Stat(manifestPath(cpath)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("missing writer stamp was republished: %v", err)
			}
			if after := shardBatchCount(t, idx.shards); after != batches {
				t.Fatalf("the fenced update changed the shard batch count from %d to %d", batches, after)
			}
			if after := snapshotShardTree(t, dirs); !maps.Equal(withoutRootBoltStamps(after), withoutRootBoltStamps(opened)) {
				t.Fatalf("the fenced update changed the shard files: %v, want %v", after, opened)
			}
			boltAfter, err := os.Stat(boltPath)
			if err != nil || boltAfter.Size() == 0 || !os.SameFile(boltBefore, boltAfter) {
				t.Fatalf("the fenced update removed, emptied or replaced %s: %v", boltPath, err)
			}

			// Prove that the live Scorch counter counts both write paths.
			const control = "batch-count-control"
			if err := idx.shards[0].Index(control, bslDocumentFor(parseModuleName(control), "// batch control\n")); err != nil {
				t.Fatal(err)
			}
			if got := shardBatchCount(t, idx.shards); got != batches+1 {
				t.Fatalf("Index changed the batch count from %d to %d, want +1", batches, got)
			}
			if err := idx.shards[0].Delete(control); err != nil {
				t.Fatal(err)
			}
			if got := shardBatchCount(t, idx.shards); got != batches+2 {
				t.Fatalf("Delete left the batch count at %d, want %d", got, batches+2)
			}
		})
	}
}

// shardBatchCount returns the number of batches applied since the shards opened.
func shardBatchCount(t *testing.T, shards []bleve.Index) uint64 {
	t.Helper()
	var total uint64
	for _, shard := range shards {
		stats, _ := shard.StatsMap()["index"].(map[string]any)
		n, ok := stats["TotBatches"].(uint64)
		if !ok {
			t.Fatalf("shard stats carry no batch count: %v", stats)
		}
		total += n
	}
	return total
}

// withoutRootBoltStamps retains the file keys and the stamps of other files.
func withoutRootBoltStamps(snapshot map[string]string) map[string]string {
	normalized := maps.Clone(snapshot)
	for name := range normalized {
		if strings.HasSuffix(name, "/store/root.bolt") {
			normalized[name] = ""
		}
	}
	return normalized
}

func TestFlatMigrationIncompleteRollbackStopsStartup(t *testing.T) {
	dir, cache, peerCache := t.TempDir(), t.TempDir(), t.TempDir()
	migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// FlatRollbackMarker\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, peerCache, sig); err != nil {
		t.Fatal(err)
	}
	cpath := migCachePath(t, dir, cache)
	peerPath := generationDir(migCachePath(t, dir, peerCache), sig)
	target := generationDir(cpath, sig)
	flatShard := filepath.Join(cpath, "shard_0")
	before := snapshotFlatMigrationTree(t, flatShard)
	originalManifest, err := os.ReadFile(manifestPath(cpath))
	if err != nil {
		t.Fatal(err)
	}
	originalMove, originalBuild := moveGenerationIntoPlace, buildFullGeneration
	defer func() { moveGenerationIntoPlace, buildFullGeneration = originalMove, originalBuild }()
	buildFullGeneration = func(IndexOptions, generationInput, string, string) (*generationCertificate, error) {
		t.Fatal("terminal rollback must not reach the common producer")
		return nil, nil
	}
	var staged string
	moveGenerationIntoPlace = func(source, dest string) error {
		if dest == target {
			staged = source
			if err := os.Mkdir(flatShard, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(flatShard, "peer-entry"), []byte("occupied flat path"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(peerPath, target); err != nil {
				t.Fatal(err)
			}
		}
		return originalMove(source, dest)
	}
	gen, err := PrepareServeGeneration(t.Context(), dir, cache, false)
	if gen != nil {
		gen.Release()
	}
	preserved, readErr := os.ReadFile(manifestPath(staged))
	var rollbackErr flatMigrationRollbackError
	if gen != nil || !errors.As(err, &rollbackErr) || staged == "" || readErr != nil || string(preserved) != string(originalManifest) {
		t.Fatalf("incomplete rollback must fail startup and keep the original manifest: returned generation=%t, err=%v, retained manifest read=%v", gen != nil, err, readErr)
	}
	if filepath.Dir(staged) != filepath.Dir(cpath) {
		t.Fatal("unstored flat entries are in a live cache cleanup scope")
	}
	if rollbackErr.stage != staged || !strings.Contains(err.Error(), staged) {
		t.Fatalf("terminal error did not preserve the staging path: %v", err)
	}
	if !maps.Equal(snapshotFlatMigrationTree(t, filepath.Join(staged, "shard_0")), before) {
		t.Fatal("terminal error did not preserve the original shard bytes")
	}
	if _, err := os.Stat(manifestPath(cpath)); !os.IsNotExist(err) {
		t.Fatalf("partial flat cache was given an admission manifest: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(flatShard, "peer-entry"))
	if err != nil || string(data) != "occupied flat path" {
		t.Fatalf("rollback overwrote the competing entry: %q, %v", data, err)
	}
	claims, err := os.ReadDir(filepath.Join(target, "readers"))
	if err != nil && !os.IsNotExist(err) || len(claims) != 0 {
		t.Fatalf("concurrent READY winner leaked a claim: %v, %v", claims, err)
	}
	privateClaims, err := os.ReadDir(filepath.Join(staged, "readers"))
	if err != nil && !os.IsNotExist(err) || len(privateClaims) != 0 {
		t.Fatalf("migration staging leaked a claim: %v, %v", privateClaims, err)
	}
}

func snapshotFlatMigrationTree(t *testing.T, path string) map[string]string {
	t.Helper()
	digests := make(map[string]string)
	err := filepath.WalkDir(path, func(file string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(path, file)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		if err == nil {
			digests[rel] = generationDigest(data)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return digests
}

func TestFlatMigrationRestoredOrNotStartedFallsBackOnce(t *testing.T) {
	for _, name := range []string{"staging refusal before moves", "failed publication with complete rollback"} {
		t.Run(name, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// FlatSafeFallbackMarker\n")
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatal(err)
			}
			cpath := migCachePath(t, dir, cache)
			target := generationDir(cpath, mustGenSig(t, dir))
			flat := filepath.Join(cpath, "shard_0")
			before := snapshotFlatMigrationTree(t, flat)
			stamped, err := os.ReadFile(manifestPath(cpath))
			if err != nil {
				t.Fatal(err)
			}
			move, moveEmpty, publish, build := moveFlatCacheEntry, moveEmptyMigrationStage, moveGenerationIntoPlace, buildFullGeneration
			defer func() {
				moveFlatCacheEntry, moveEmptyMigrationStage, moveGenerationIntoPlace, buildFullGeneration = move, moveEmpty, publish, build
			}()
			moves, builds := 0, 0
			moveFlatCacheEntry = func(source, dest string) error {
				moves++
				return move(source, dest)
			}
			moveGenerationIntoPlace = func(source, dest string) error {
				if dest == target && strings.HasPrefix(filepath.Base(source), flatMigrationPrefix) {
					moves++
					return &os.LinkError{Op: "rename", Old: source, New: dest, Err: os.ErrPermission}
				}
				return publish(source, dest)
			}
			if name == "staging refusal before moves" {
				moveEmptyMigrationStage = func(source, dest string) error {
					if err := os.Mkdir(dest, 0o755); err != nil {
						t.Fatal(err)
					}
					defer os.Remove(dest)
					err := moveEmpty(source, dest)
					if err == nil {
						t.Fatal("exclusive move unexpectedly replaced an occupied sibling")
					}
					return err
				}
			}
			buildFullGeneration = func(opts IndexOptions, input generationInput, dump, targetDir string) (*generationCertificate, error) {
				builds++
				after, err := os.ReadFile(manifestPath(cpath))
				if err != nil || string(after) != string(stamped) || !maps.Equal(snapshotFlatMigrationTree(t, flat), before) {
					t.Fatalf("fallback started before flat originals were restored: %v", err)
				}
				return build(opts, input, dump, targetDir)
			}
			gen, err := PrepareServeGeneration(t.Context(), dir, cache, false)
			if err != nil || gen == nil {
				t.Fatalf("recoverable startup failed: %v", err)
			}
			gen.Release()
			if builds != 1 || name == "staging refusal before moves" && moves != 0 ||
				name == "failed publication with complete rollback" && moves != 3 {
				t.Fatalf("unexpected owner counts: %d producer builds and %d moves", builds, moves)
			}
			if found, err := filepath.Glob(filepath.Join(cache, flatMigrationPrefix+"*")); err != nil || len(found) != 0 {
				t.Fatalf("complete rollback unexpectedly retained a stage: %v, %v", found, err)
			}
		})
	}
}

func TestFlatMigrationOccupiedManifestIsPreserved(t *testing.T) {
	for _, entry := range []string{"serve", "legacy open", "exported adoption"} {
		t.Run(entry, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// FlatOccupiedManifestMarker\n")
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatal(err)
			}
			cpath := migCachePath(t, dir, cache)
			target := generationDir(cpath, mustGenSig(t, dir))
			flat := filepath.Join(cpath, "shard_0")
			before := snapshotFlatMigrationTree(t, flat)
			stamped, err := os.ReadFile(manifestPath(cpath))
			if err != nil {
				t.Fatal(err)
			}
			origMove, origBuild := moveGenerationIntoPlace, buildFullGeneration
			defer func() { moveGenerationIntoPlace, buildFullGeneration = origMove, origBuild }()
			buildFullGeneration = func(IndexOptions, generationInput, string, string) (*generationCertificate, error) {
				t.Fatal("incomplete restoration reached the full builder")
				return nil, nil
			}
			const competing = "replacement created by the other fixture writer"
			moveGenerationIntoPlace = func(src, dst string) error {
				if dst == target {
					if err := os.WriteFile(manifestPath(cpath), []byte(competing), 0o644); err != nil {
						t.Fatal(err)
					}
					return &os.LinkError{Op: "rename", Old: src, New: dst, Err: os.ErrPermission}
				}
				return origMove(src, dst)
			}
			switch entry {
			case "serve":
				gen, attemptErr := PrepareServeGeneration(t.Context(), dir, cache, false)
				gen.Release()
				err = attemptErr
			case "legacy open":
				idx, attemptErr := OpenForServe(dir, cache)
				if idx != nil {
					_ = idx.Close()
				}
				err = attemptErr
			case "exported adoption":
				_, _, err = AdoptFlatGeneration(dir, cache)
			}
			var rollbackErr flatMigrationRollbackError
			if !errors.As(err, &rollbackErr) || !strings.Contains(err.Error(), rollbackErr.stage) ||
				!errors.Is(rollbackErr.cause, os.ErrPermission) {
				t.Fatalf("entry %q did not expose a typed rollback error: %v", entry, err)
			}
			ours, err := os.ReadFile(manifestPath(rollbackErr.stage))
			if err != nil || string(ours) != string(stamped) {
				t.Fatalf("unrestored original manifest changed: %v", err)
			}
			replacement, err := os.ReadFile(manifestPath(cpath))
			if err != nil || string(replacement) != competing || !maps.Equal(snapshotFlatMigrationTree(t, flat), before) {
				t.Fatalf("rollback changed the competing manifest or original shard: %v", err)
			}
			assertNoPrivateGeneration(t, cpath, filepath.Base(target))
		})
	}
}

func TestInterruptedFlatMigrationHelper(t *testing.T) {
	if os.Getenv("MCP_1C_FLATMOVETEST_HELPER") != "1" {
		return
	}
	dumpDir := os.Getenv("MCP_1C_FLATMOVETEST_DUMP")
	cacheDir := os.Getenv("MCP_1C_FLATMOVETEST_CACHE")
	statusFile := os.Getenv("MCP_1C_FLATMOVETEST_STATUS")
	original := moveFlatCacheEntry
	moveFlatCacheEntry = func(src, dst string) error {
		if err := original(src, dst); err != nil {
			return err
		}
		if filepath.Base(src) == "shard_0" {
			if err := os.WriteFile(statusFile, []byte(filepath.Dir(dst)), 0o600); err != nil {
				return err
			}
			// The parent terminates this task-owned process after the actual
			// manifest and first shard move. No Go rollback defer will run.
			for {
				time.Sleep(time.Second)
			}
		}
		return nil
	}
	gen, err := PrepareServeGeneration(t.Context(), dumpDir, cacheDir, false)
	gen.Release()
	t.Fatalf("child did not reach the crash checkpoint: %v", err)
}

func TestFlatMigrationInterruptionRetainsFilesAcrossCleanup(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// FlatCrashRetainedMarker\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	cpath := migCachePath(t, dir, cache)
	stamped, err := os.ReadFile(manifestPath(cpath))
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotFlatMigrationTree(t, filepath.Join(cpath, "shard_0"))
	status := filepath.Join(t.TempDir(), "moved")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInterruptedFlatMigrationHelper$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(),
		"MCP_1C_FLATMOVETEST_HELPER=1", "MCP_1C_FLATMOVETEST_DUMP="+dir,
		"MCP_1C_FLATMOVETEST_CACHE="+cache, "MCP_1C_FLATMOVETEST_STATUS="+status,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	exited := false
	defer func() {
		if !exited {
			_ = cmd.Process.Kill()
			<-done
		}
	}()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	var moved string
	for moved == "" {
		if data, err := os.ReadFile(status); err == nil && len(data) > 0 {
			moved = string(data)
			break
		}
		select {
		case err := <-done:
			exited = true
			t.Fatalf("child exited before moving any original shard: %v", err)
		case <-deadline.C:
			t.Fatal("timed out waiting for the first actual shard move")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	err = <-done
	exited = true
	if err == nil {
		t.Fatal("child unexpectedly exited cleanly")
	}
	if filepath.Dir(moved) != filepath.Dir(cpath) || !strings.HasPrefix(filepath.Base(moved), flatMigrationPrefix) {
		t.Fatalf("crashed migration left its originals in a cleanup scope: %q", moved)
	}
	retained, err := os.ReadFile(manifestPath(moved))
	if err != nil || string(retained) != string(stamped) || !maps.Equal(snapshotFlatMigrationTree(t, filepath.Join(moved, "shard_0")), before) {
		t.Fatalf("original staged files missing after abrupt stop: %v", err)
	}

	// Age only the isolated staging tree. Both legacy cleanup scopes would be
	// reachable if the migration directory were placed below cpath.
	stale := time.Now().Add(-2 * buildDirStaleAfter)
	if err := filepath.WalkDir(moved, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, stale, stale)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := reapStaleBuildDirs(cpath); err != nil {
		t.Fatal(err)
	}
	removeFlatCacheContents(cpath)
	retained, err = os.ReadFile(manifestPath(moved))
	if err != nil || string(retained) != string(stamped) || !maps.Equal(snapshotFlatMigrationTree(t, filepath.Join(moved, "shard_0")), before) {
		t.Fatalf("real cache cleanup removed preserved files: %v", err)
	}
	separate := openReloadableIndex(t, dir, t.TempDir())
	if s, r, e := countAllModes(t, separate, "FlatCrashRetainedMarker"); s != 1 || r != 1 || e != 1 {
		t.Fatalf("the separate cache did not serve the source dump: %d/%d/%d", s, r, e)
	}
}

func TestFlatMigrationRestoresWhenGenerationArenaWaitStops(t *testing.T) {
	for _, stage := range []string{"cancel", "timeout", "root-change"} {
		t.Run(stage, func(t *testing.T) {
			parent, cache := t.TempDir(), t.TempDir()
			dir := filepath.Join(parent, "dump")
			migWriteModule(t, dir, "CommonModules/Original/Ext/Module.bsl", "// FlatWaitMarker\n")
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatal(err)
			}
			opts := IndexOptions{}
			probe, err := opts.inspectDumpSource(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer probe.root.Close()
			cpath := migCachePath(t, dir, cache)
			genDir := generationDir(cpath, mustGenSig(t, dir))
			flat := filepath.Join(cpath, "shard_0")
			before := snapshotFlatMigrationTree(t, flat)
			stamped, err := os.ReadFile(manifestPath(cpath))
			if err != nil {
				t.Fatal(err)
			}
			gensDir := filepath.Dir(genDir)
			if err := os.MkdirAll(gensDir, 0o700); err != nil {
				t.Fatal(err)
			}
			lock, err := lockGenerationArena(t.Context(), gensDir, &generationWait{})
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reached := make(chan struct{})
			var once sync.Once
			decision, build := beforeGenerationDecision, buildFullGeneration
			defer func() { beforeGenerationDecision, buildFullGeneration = decision, build }()
			beforeGenerationDecision = func(stage, _ string) {
				if stage == "lock-busy" {
					once.Do(func() { close(reached) })
				}
			}
			buildFullGeneration = func(IndexOptions, generationInput, string, string) (*generationCertificate, error) {
				t.Error("migration lock outcome started another build")
				return nil, errors.New("unexpected fallback")
			}
			done := make(chan error, 1)
			go func() {
				gen, err := opts.prepareServeGeneration(ctx, dir, cache, false, nil, probe, false)
				gen.Release()
				done <- err
			}()
			select {
			case <-reached:
			case err := <-done:
				t.Fatalf("migration did not contend for publication: %v", err)
			}
			_, staged := os.Stat(manifestPath(cpath))
			want := errGenerationWait
			var setupErr error
			switch stage {
			case "cancel":
				want = context.Canceled
				cancel()
			case "root-change":
				want = ErrDumpSourceChanged
				_ = probe.root.Close()
				setupErr = os.Rename(dir, filepath.Join(parent, "original"))
				if setupErr == nil {
					setupErr = os.Mkdir(dir, 0o700)
				}
				_ = lock.Close()
			}
			err = <-done
			if setupErr != nil || !os.IsNotExist(staged) || !errors.Is(err, want) {
				t.Fatalf("migration publication: setup=%v manifest while waiting=%v result=%v want=%v", setupErr, staged, err, want)
			}
			if stage == "root-change" {
				var sourceErr generationSourceError
				if !errors.As(err, &sourceErr) {
					t.Fatalf("source change did not retain its classification: %v", err)
				}
			}
			restored, err := os.ReadFile(manifestPath(cpath))
			if err != nil || string(restored) != string(stamped) || !maps.Equal(snapshotFlatMigrationTree(t, flat), before) {
				t.Fatalf("original flat cache not restored: %v", err)
			}
			if _, err := os.Lstat(genDir); !os.IsNotExist(err) {
				t.Fatalf("unexpected generation after stopped migration: %v", err)
			}
			_ = lock.Close()
			if stage == "root-change" {
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(parent, "original"), dir); err != nil {
					t.Fatal(err)
				}
			}
			gen, err := opts.PrepareServeGeneration(t.Context(), dir, cache, false)
			defer gen.Release()
			if err != nil || gen.cacheUse != CacheReused {
				t.Fatalf("flat cache could not be adopted after contention: %v", err)
			}
		})
	}
}
