package dump

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
)

func writeGenerationDeltaFixture(t *testing.T, dir string, count int) {
	t.Helper()
	for i := range count {
		mkBSLFile(t, dir, fmt.Sprintf("CommonModules/Fixture%05d/Ext/Module.bsl", i), "// fixture filler\n")
	}
}

func openDeltaFixture(t *testing.T, dir, cache string) (*Index, func()) {
	t.Helper()
	idx, err := OpenGenerationReadOnly(dir, cache, mustGenSig(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	<-idx.Done()
	if err := idx.BuildError(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		if err := idx.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return idx, stop
}

func primeDeltaFixture(t *testing.T, dir, cache string) (*Index, func()) {
	t.Helper()
	if err := BuildGeneration(dir, cache, mustGenSig(t, dir)); err != nil {
		t.Fatal(err)
	}
	return openDeltaFixture(t, dir, cache)
}

func checkDeltaDepth(t *testing.T, dir, cache, sig string, depth int) {
	t.Helper()
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	cert, _, ok := readGenerationCertificate(generationDir(cpath, sig), sig)
	if !ok || cert.depth != depth {
		t.Fatalf("generation certificate = %+v, valid %t; want depth %d", cert, ok, depth)
	}
}

func TestGenerationDeltaMatchesFullBuild(t *testing.T) {
	for _, count := range []int{32, 4000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			dir, deltaCache, fullCache := t.TempDir(), t.TempDir(), t.TempDir()
			writeGenerationDeltaFixture(t, dir, count)
			const edited = "CommonModules/Edited/Ext/Module.bsl"
			const hidden = "CommonModules/Hidden/Ext/Module.bsl"
			const removed = "CommonModules/Removed/Ext/Module.bsl"
			const oldName = "CommonModules/BeforeRename/Ext/Module.bsl"
			const newName = "CommonModules/AfterRename/Ext/Module.bsl"
			const sameIDOld = "CommonModules/SameID/Wrapper/Module.bsl"
			const sameIDNew = "CommonModules/SameID/Ext/Module.bsl"
			const added = "Catalogs/Added/Ext/ObjectModule.bsl"
			mkBSLFile(t, dir, edited, "// DeltaTerm DeltaTerm FormerTerm\n// align\n")
			mkBSLFile(t, dir, hidden, "\ufeff// DeltaTerm HiddenOld\n")
			mkBSLFile(t, dir, removed, "// DeltaTerm RemoveTerm\n")
			mkBSLFile(t, dir, oldName, "// DeltaTerm RenameTerm\n")
			mkBSLFile(t, dir, sameIDOld, "// DeltaTerm StableIdTerm\n")
			idx, stop := primeDeltaFixture(t, dir, deltaCache)
			seed := idx.gensig
			checkDeltaDepth(t, dir, deltaCache, seed, 0)
			seedPeer, _ := openDeltaFixture(t, dir, deltaCache)
			originalID := idx.pathToDocID[sameIDOld]
			hiddenPath := filepath.Join(dir, filepath.FromSlash(hidden))
			before, err := os.Stat(hiddenPath)
			if err != nil {
				t.Fatal(err)
			}
			mkBSLFile(t, dir, hidden, "\ufeff// DeltaTerm HiddenNew\n")
			if err := os.Chtimes(hiddenPath, before.ModTime(), before.ModTime()); err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(hiddenPath)
			if err != nil || after.Size() != before.Size() || after.ModTime().UnixMilli() != before.ModTime().UnixMilli() {
				t.Fatalf("same-stamp edit fixture changed its stamp: %v", err)
			}
			mkBSLFile(t, dir, edited, "// DeltaTerm DeltaTerm EditedTerm\n// DeltaTerm more\n")
			mkBSLFile(t, dir, added, "// DeltaTerm AddedTerm\n")
			for _, rel := range []string{removed, oldName, sameIDOld} {
				if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
					t.Fatal(err)
				}
			}
			mkBSLFile(t, dir, newName, "// DeltaTerm RenameTerm\n")
			mkBSLFile(t, dir, sameIDNew, "// DeltaTerm StableIdTerm\n")
			report := mustReload(t, idx)
			if !report.Rebuilt || !report.Incremental || !report.Changed {
				t.Fatalf("wanted a positive incremental result, got %+v", report)
			}
			checkDeltaDepth(t, dir, deltaCache, report.SigAfter, 1)
			if !GenerationReady(dir, deltaCache, seed) || seedPeer.gensig != seed {
				t.Fatalf("reload reaped the peer's held generation %s", seed)
			}
			if got := idx.pathToDocID[sameIDNew]; got == "" || got != originalID {
				t.Fatalf("rename retaining ID changed that ID: %q, want %q", got, originalID)
			}
			if idx.pathToDocID[sameIDOld] != "" || idx.pathToDocID[oldName] != "" || idx.pathToDocID[removed] != "" {
				t.Fatal("obsolete paths remain in the incremental manifest")
			}
			stop()
			idx, _ = openDeltaFixture(t, dir, deltaCache)
			full := openReloadableIndex(t, dir, fullCache)
			checkDeltaDepth(t, dir, fullCache, full.gensig, 0)
			if !maps.Equal(idx.pathToDocID, full.pathToDocID) || !slices.Equal(idx.ModuleNames(), full.ModuleNames()) {
				t.Fatal("reopened generation inventory differs from the clean build")
			}
			cpath, err := CacheDir(dir, deltaCache)
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := LoadManifest(generationDir(cpath, idx.gensig))
			if err != nil || manifest == nil {
				t.Fatalf("reading reopened manifest: %v", err)
			}
			n := len(full.shards)
			if len(idx.shards) != n || n != shardCount(len(manifest.Files)) {
				t.Fatalf("incremental and clean shard counts differ: %d / %d", len(idx.shards), n)
			}
			for i, expected := range generationShardCounts(manifest, n) {
				if err := validateShardCount(idx.shards[i], expected); err != nil {
					t.Fatalf("reopened physical shard %d: %v", i, err)
				}
			}
			if n == 1 {
				hits, _, err := full.Search(SearchParams{Mode: SearchModeSmart, Query: "DeltaTerm", Limit: 25})
				if err != nil {
					t.Fatal(err)
				}
				scores := make(map[float64]bool)
				for _, hit := range hits {
					scores[hit.Score] = true
				}
				if len(scores) < 2 || len(scores) == len(hits) {
					t.Fatalf("fixture requires both tied and distinct smart scores: %v", hits)
				}
			}
			for _, mode := range []SearchMode{SearchModeSmart, SearchModeRegex, SearchModeExact} {
				for _, test := range []struct {
					term, category string
					limit          int
					total          int
				}{
					{"DeltaTerm", "", 25, -1}, {"DeltaTerm", "", 3, -1}, {"DeltaTerm", "Справочник", 5, 1},
					{"FormerTerm", "", 5, 0}, {"RemoveTerm", "", 5, 0}, {"HiddenOld", "", 5, 0},
					{"HiddenNew", "", 5, 1}, {"EditedTerm", "", 5, 1}, {"StableIdTerm", "", 5, 1},
					{"RenameTerm", "", 5, 1}, {"AddedTerm", "", 5, 1},
				} {
					params := SearchParams{Mode: mode, Query: test.term, Category: test.category, Limit: test.limit}
					got, stats, err := idx.SearchWithStats(params)
					want, fullStats, fullErr := full.SearchWithStats(params)
					if err != nil || fullErr != nil || stats != fullStats ||
						(test.total >= 0 && stats.Total != test.total) || !slices.Equal(got, want) {
						t.Fatalf("%+v delta: %+v %+v (%v); full: %+v %+v (%v)",
							params, got, stats, err, want, fullStats, fullErr)
					}
				}
			}
		})
	}
}

func TestGenerationDeltaBudgetBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		budget   generationDeltaBudget
		old, new int64
		want     bool
	}{
		{"sixty-fourth path", generationDeltaBudget{paths: 63, limit: 64}, 0, 1, true},
		{"sixty-fifth path", generationDeltaBudget{paths: 64, limit: 64}, 0, 1, false},
		{"quarter inclusive", generationDeltaBudget{paths: 2, limit: 12 / 4}, 1, 0, true},
		{"above a quarter", generationDeltaBudget{paths: 3, limit: 12 / 4}, 1, 1, false},
		{"eight MiB combined", generationDeltaBudget{limit: 8}, 3 << 20, 5 << 20, true},
		{"above eight MiB combined", generationDeltaBudget{limit: 8}, 3 << 20, (5 << 20) + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.budget.add(tc.old, tc.new); got != tc.want {
				t.Fatalf("budget result %t, want %t", got, tc.want)
			}
		})
	}
}

func TestGenerationDeltaPhysicalShardOrdinals(t *testing.T) {
	dir := t.TempDir()
	for i := 10; i >= 0; i-- {
		shard := filepath.Join(dir, fmt.Sprintf("shard_%d", i))
		if err := os.MkdirAll(filepath.Join(shard, "store"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shard, "index_meta.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths, err := numericGenerationShards(dir, 11)
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range paths {
		if got, want := filepath.Base(path), fmt.Sprintf("shard_%d", i); got != want {
			t.Fatalf("position %d = %q, want %q", i, got, want)
		}
	}
}

func TestGenerationDeltaDepthReset(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	idx, stop := primeDeltaFixture(t, dir, cache)
	for i := 1; i <= 10; i++ {
		const edited = "CommonModules/Cycle/Ext/Module.bsl"
		const alternate = "CommonModules/Alternate/Ext/Module.bsl"
		marker := fmt.Sprintf("CycleToken%d", i)
		mkBSLFile(t, dir, edited, "// "+marker+"\n")
		if i%2 == 1 {
			mkBSLFile(t, dir, alternate, "// AlternateCycleToken\n")
		} else if err := os.Remove(filepath.Join(dir, filepath.FromSlash(alternate))); err != nil {
			t.Fatal(err)
		}
		report := mustReload(t, idx)
		depth := i % (maxGenerationDeltaDepth + 1)
		if !report.Rebuilt || report.Incremental != (depth != 0) {
			t.Fatalf("iteration %d: %v", i, report)
		}
		checkDeltaDepth(t, dir, cache, report.SigAfter, depth)
		if s, r, e := countAllModes(t, idx, marker); s != 1 || r != 1 || e != 1 {
			t.Fatalf("iteration %d lost fresh marker: %d/%d/%d", i, s, r, e)
		}
		if s, r, e := countAllModes(t, idx, "AlternateCycleToken"); s != i%2 || r != i%2 || e != i%2 {
			t.Fatalf("iteration %d alternate membership: %d/%d/%d", i, s, r, e)
		}
		if i == 4 || i == 9 {
			stop()
			idx, stop = openDeltaFixture(t, dir, cache)
		}
	}
}

func TestGenerationDeltaStartupHasOneFallbackOwner(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	seed := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, seed); err != nil {
		t.Fatal(err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	flat := filepath.Join(cpath, "shard_0", "preserved")
	if err := os.MkdirAll(filepath.Dir(flat), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flat, []byte("flat cache fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	mkBSLFile(t, dir, "CommonModules/Edited/Ext/Module.bsl", "// StartupDeltaTerm\n")
	target := mustGenSig(t, dir)

	copyOriginal, fullOriginal := copyGenerationShard, buildFullGeneration
	defer func() { copyGenerationShard, buildFullGeneration = copyOriginal, fullOriginal }()
	failFull := errors.New("fixture terminal full build error")
	copied, full := 0, 0
	failCopy := func(shard bleve.Index, dst string) error {
		copied++
		if err := copyOriginal(shard, dst); err != nil {
			t.Fatal(err)
		}
		return errors.New("fixture copy failure after private work")
	}
	copyGenerationShard = failCopy
	buildFullGeneration = func(opts IndexOptions, input generationInput, dump, targetDir string) (*generationCertificate, error) {
		full++
		contents, err := os.ReadDir(targetDir)
		if err != nil || len(contents) != 0 {
			t.Fatalf("fallback staging still has partial work: %v %v", contents, err)
		}
		return nil, failFull
	}
	gen, err := PrepareServeGeneration(t.Context(), dir, cache, false)
	if gen != nil || !errors.Is(err, failFull) || copied != 1 || full != 1 {
		t.Fatalf("startup outcome: generation=%v error=%v copy attempts=%d full attempts=%d", gen, err, copied, full)
	}
	assertNoPrivateGeneration(t, cpath, target)
	if !GenerationReady(dir, cache, seed) {
		t.Fatal("failure removed the previous generation")
	}
	seedClaims, err := os.ReadDir(filepath.Join(generationDir(cpath, seed), "readers"))
	if err != nil || len(seedClaims) != 0 {
		t.Fatalf("seed has leaked reader claims: %v %v", seedClaims, err)
	}
	copyGenerationShard, buildFullGeneration = copyOriginal, fullOriginal
	gen, err = PrepareServeGeneration(t.Context(), dir, cache, false)
	if err != nil || gen.Gensig() != target {
		t.Fatalf("retry failed: %v %v", gen, err)
	}
	gen.Release()
	checkDeltaDepth(t, dir, cache, target, 1)
	data, err := os.ReadFile(flat)
	if err != nil || string(data) != "flat cache fixture" {
		t.Fatalf("ineligible flat artifact was modified: %q %v", data, err)
	}

	idx, _ := openDeltaFixture(t, dir, cache)
	mkBSLFile(t, dir, "CommonModules/AddedAgain/Ext/Module.bsl", "// AfterCopyRecoveryTerm\n")
	copyGenerationShard = failCopy
	report := mustReload(t, idx)
	if copied != 2 || !report.Rebuilt || report.Incremental {
		t.Fatalf("one copy failure should publish a clean full fallback: %+v, %d copies", report, copied)
	}
	checkDeltaDepth(t, dir, cache, report.SigAfter, 0)
	if s, r, e := countAllModes(t, idx, "AfterCopyRecoveryTerm"); s != 1 || r != 1 || e != 1 {
		t.Fatalf("full fallback did not expose the new module: %d/%d/%d", s, r, e)
	}
}

func assertNoPrivateGeneration(t *testing.T, cpath, sig string) {
	t.Helper()
	if _, err := os.Lstat(generationDir(cpath, sig)); !os.IsNotExist(err) {
		t.Fatalf("partial target remains: %v", err)
	}
	entries, err := os.ReadDir(generationsDir(cpath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), buildTmpPrefix) {
			t.Fatalf("private staging leaked: %s", entry.Name())
		}
	}
}

func TestGenerationDeltaCancellationSkipsFullFallback(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	idx := openReloadableIndex(t, dir, cache)
	seed := idx.gensig
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AfterCancelTerm\n")
	target := mustGenSig(t, dir)
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	copyOriginal, fullOriginal := copyGenerationShard, buildFullGeneration
	defer func() { copyGenerationShard, buildFullGeneration = copyOriginal, fullOriginal }()
	copies := 0
	copyGenerationShard = func(shard bleve.Index, dst string) error {
		copies++
		err := copyOriginal(shard, dst)
		cancel()
		return err
	}
	buildFullGeneration = func(IndexOptions, generationInput, string, string) (*generationCertificate, error) {
		t.Fatal("fallback after canceled private copy")
		return nil, nil
	}
	gen, err := PrepareServeGeneration(ctx, dir, cache, false)
	if gen != nil || !errors.Is(err, context.Canceled) || copies != 1 {
		t.Fatalf("cancel did not stop one attempted private copy: %v %v %d", gen, err, copies)
	}
	assertNoPrivateGeneration(t, cpath, target)
	if idx.gensig != seed || idx.ModuleCount() != 20 {
		t.Fatal("cancellation displaced the attached generation")
	}
	copyGenerationShard, buildFullGeneration = copyOriginal, fullOriginal
	if report := mustReload(t, idx); !report.Incremental {
		t.Fatalf("retry did not use the protected seed: %v", report)
	}
}

func TestGenerationDeltaSourceChangesBeforePublication(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	idx := openReloadableIndex(t, dir, cache)
	seed := idx.gensig
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// BeforeMoveTerm\n")
	beforeMove := mustGenSig(t, dir)
	held, release := holdGenerationSourceCheck(t, dir)
	defer release()
	copyOriginal := copyGenerationShard
	defer func() { copyGenerationShard = copyOriginal }()
	copied := make(chan struct{}, 2)
	copyGenerationShard = func(shard bleve.Index, dst string) error {
		err := copyOriginal(shard, dst)
		copied <- struct{}{}
		return err
	}
	done := make(chan error, 1)
	go func() { _, err := idx.Reload(); done <- err }()
	select {
	case <-held:
	case <-time.After(15 * time.Second):
		t.Fatal("incremental build did not reach final verification")
	}
	if len(copied) != 1 {
		t.Fatal("supersession fixture did not copy a seed shard")
	}
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AfterMoveTermWithDifferentSize\n")
	release()
	if err := <-done; !errors.Is(err, ErrGenerationSourceMoved) {
		t.Fatalf("supersession was not reported: %v", err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	assertNoPrivateGeneration(t, cpath, beforeMove)
	_, _, selection, err := idx.SearchWithSelection(SearchParams{Mode: SearchModeSmart, Query: "fixture"})
	if err != nil || idx.gensig != seed || selection.Freshness() != SearchStale {
		t.Fatalf("supersession displaced seed or cleared warning: %s %v %v", idx.gensig, selection.Freshness(), err)
	}
	copyGenerationShard = copyOriginal
	if retry := mustReload(t, idx); !retry.Incremental {
		t.Fatalf("stable retry did not take incremental branch: %v", retry)
	}
	if s, r, e := countAllModes(t, idx, "AfterMoveTermWithDifferentSize"); s != 1 || r != 1 || e != 1 {
		t.Fatalf("stable retry did not expose newest export: %d/%d/%d", s, r, e)
	}
}

func TestGenerationDeltaOldReadyAndInvalidSeedsFallBack(t *testing.T) {
	for _, test := range []struct {
		name, field, replacement string
		removeManifest           bool
	}{
		{name: "pre-upgrade READY", field: "seed_version=1\n"},
		{name: "foreign schema", field: fmt.Sprintf("schema_version=%d\n", dumpIndexSchemaVersion),
			replacement: "schema_version=1\n"},
		{name: "foreign zap", field: fmt.Sprintf("zap_version=%d\n", zapSegmentVersion),
			replacement: "zap_version=1\n"},
		{name: "missing manifest", removeManifest: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			writeGenerationDeltaFixture(t, dir, 20)
			seed := mustGenSig(t, dir)
			if err := BuildGeneration(dir, cache, seed); err != nil {
				t.Fatal(err)
			}
			cpath, err := CacheDir(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			seedDir := generationDir(cpath, seed)
			if test.removeManifest {
				if err := os.Remove(manifestPath(seedDir)); err != nil {
					t.Fatal(err)
				}
			} else {
				ready := readySentinelPath(seedDir)
				data, err := os.ReadFile(ready)
				if err != nil || !strings.Contains(string(data), test.field) {
					t.Fatalf("seed fixture lacks expected READY field: %v", err)
				}
				if err := os.WriteFile(ready, []byte(strings.Replace(string(data), test.field, test.replacement, 1)), 0o644); err != nil {
					t.Fatal(err)
				}
				// Changing only the optional certification metadata preserves
				// ordinary direct attachment of a target matching the signature.
				gen := mustPrepareServeGeneration(t, dir, cache)
				if gen.Gensig() != seed {
					t.Fatal("a matching legacy READY did not remain warm")
				}
				gen.Release()
			}
			mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AfterLegacyTerm\n")
			gen := mustPrepareServeGeneration(t, dir, cache)
			gen.Release()
			checkDeltaDepth(t, dir, cache, gen.Gensig(), 0)
			idx, _ := openDeltaFixture(t, dir, cache)
			mkBSLFile(t, dir, "CommonModules/Next/Ext/Module.bsl", "// AfterFullTerm\n")
			if report := mustReload(t, idx); !report.Incremental {
				t.Fatalf("certification after full rebuild was not reusable: %+v", report)
			}
		})
	}
}

func TestGenerationDeltaRekeyAndReshardFallBack(t *testing.T) {
	t.Run("collision with retained extension", func(t *testing.T) {
		dir, cache, full := t.TempDir(), t.TempDir(), t.TempDir()
		writeGenerationDeltaFixture(t, dir, 20)
		mkExtensionDump(t, filepath.Join(dir, "Old"), extManifestClassic, "Общее")
		mkBSLFile(t, dir, "Old/"+collisionObjectRel, "// RetainedCollisionMarker\n")
		idx := openReloadableIndex(t, dir, cache)
		old := idx.pathToDocID["Old/"+collisionObjectRel]
		mkExtensionDump(t, filepath.Join(dir, "New"), extManifestClassic, "Общее")
		mkBSLFile(t, dir, "New/"+collisionObjectRel, "// AddedCollisionMarker\n")
		report := mustReload(t, idx)
		if !report.Rebuilt || report.Incremental || idx.pathToDocID["Old/"+collisionObjectRel] == old {
			t.Fatalf("collision was not fully rekeyed: %+v %q", report, old)
		}
		independent := openReloadableIndex(t, dir, full)
		if !maps.Equal(idx.pathToDocID, independent.pathToDocID) || slices.Contains(idx.ModuleNames(), old) {
			t.Fatal("full fallback did not remove the former colliding key")
		}
	})
	t.Run("shard count transition", func(t *testing.T) {
		if shardCount(4000) == 1 {
			t.Skip("the runtime exposes one CPU")
		}
		dir, cache := t.TempDir(), t.TempDir()
		writeGenerationDeltaFixture(t, dir, 3999)
		idx := openReloadableIndex(t, dir, cache)
		if len(idx.shards) != 1 {
			t.Fatal("fixture did not start with one shard")
		}
		mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// ReshardTerm\n")
		report := mustReload(t, idx)
		if !report.Rebuilt || report.Incremental || len(idx.shards) != 2 {
			t.Fatalf("shard count transition did not rebuild: %+v (%d shards)", report, len(idx.shards))
		}
	})
}

func TestGenerationDeltaNonregularSourceKeepsFullPath(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	const source = "module.txt"
	const link = "CommonModules/Link/Ext/Module.bsl"
	mkBSLFile(t, dir, source, "// InRootLinkedModule\n")
	linkPath := filepath.Join(dir, filepath.FromSlash(link))
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, source), linkPath); err != nil {
		t.Skipf("local test environment cannot create an in-root file link: %v", err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	idx := openReloadableIndex(t, dir, cache)
	manifest, err := LoadManifest(generationDir(cpath, idx.gensig))
	if err != nil || manifest == nil {
		t.Fatalf("full manifest for linked BSL is unavailable: %v", err)
	}
	entry := manifest.Files[link]
	actual, err := os.Stat(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	linkInfo, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	if entry.DocID == "" || entry.Size != actual.Size() || actual.Size() == linkInfo.Size() {
		t.Fatalf("manifest lost the target's distinct revision stamp: %+v", entry)
	}
	if _, _, ok := readGenerationCertificate(generationDir(cpath, idx.gensig), idx.gensig); ok {
		t.Fatal("generation containing a linked BSL was certified")
	}
	if s, r, e := countAllModes(t, idx, "InRootLinkedModule"); s != 1 || r != 1 || e != 1 {
		t.Fatalf("valid linked BSL was not searchable: %d/%d/%d", s, r, e)
	}
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AddedWhileLinkedTerm\n")
	report := mustReload(t, idx)
	if !report.Rebuilt || report.Incremental {
		t.Fatalf("linked BSL generation must use the full path: %+v", report)
	}
}

func TestGenerationDeltaConcurrentBuildersReportWinner(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	owner := openReloadableIndex(t, dir, cache)
	peer, _ := openDeltaFixture(t, dir, cache)
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// SharedDeltaTerm\n")
	original := observeGenerationForVerification
	both := make(chan struct{}, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer func() { observeGenerationForVerification = original }()
	defer unblock()
	observeGenerationForVerification = func(opts IndexOptions, ctx context.Context, path string) (generationInput, error) {
		both <- struct{}{}
		<-release
		return original(opts, ctx, path)
	}
	type result struct {
		rep ReloadReport
		err error
	}
	finished := make(chan result, 2)
	for _, idx := range []*Index{owner, peer} {
		go func() { rep, err := idx.Reload(); finished <- result{rep, err} }()
	}
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for range 2 {
		select {
		case <-both:
		case <-timeout.C:
			unblock()
			for range 2 {
				<-finished
			}
			t.Fatal("both builders did not reach publication")
		}
	}
	unblock()
	left, right := <-finished, <-finished
	if left.err != nil || right.err != nil || !left.rep.Changed || !right.rep.Changed ||
		left.rep.SigAfter != right.rep.SigAfter || left.rep.Rebuilt == right.rep.Rebuilt ||
		left.rep.Rebuilt != left.rep.Incremental || right.rep.Rebuilt != right.rep.Incremental {
		t.Fatalf("expected one incremental winner and one target reuse: %+v %+v", left, right)
	}
	checkDeltaDepth(t, dir, cache, left.rep.SigAfter, 1)
	for _, idx := range []*Index{owner, peer} {
		if s, r, e := countAllModes(t, idx, "SharedDeltaTerm"); s != 1 || r != 1 || e != 1 {
			t.Fatalf("builder attached the wrong result: %d/%d/%d", s, r, e)
		}
	}
}

func TestGenerationDeltaPreservesObservedMovementDuringRead(t *testing.T) {
	dir := t.TempDir()
	const rel = "Module.bsl"
	const stable = "// FirstSample\n"
	const different = "// Export rewrote the module to a different size\n"
	mkBSLFile(t, dir, rel, stable)
	path := filepath.Join(dir, rel)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	mkBSLFile(t, dir, rel, different)
	attempts := 0
	_, err = retryModuleRead(path, func() (string, error) {
		attempts++
		digest, err := fingerprintModule(root, rel, stampOf(info), make([]byte, 4096))
		if attempts == 1 {
			if !errors.Is(err, ErrGenerationSourceMoved) {
				t.Fatalf("the real fingerprint did not observe a changed size: %v", err)
			}
			// A later export can restore the recorded revision before a retry.
			mkBSLFile(t, dir, rel, stable)
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
		return digest, err
	})
	if !errors.Is(err, ErrGenerationSourceMoved) || attempts != 1 {
		t.Fatalf("observed movement was lost: error=%v read attempts=%d", err, attempts)
	}

	attempts = 0
	value, err := retryModuleRead(path, func() (string, error) {
		attempts++
		if attempts == 1 {
			return "", os.ErrPermission
		}
		return "read after transient access failure", nil
	})
	if err != nil || attempts != 2 || value == "" {
		t.Fatalf("ordinary I/O retry was changed: error=%v read attempts=%d", err, attempts)
	}
}

func TestGenerationDeltaObservedMovementSkipsPublicationAndFallback(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	idx := openReloadableIndex(t, dir, cache)
	seed := idx.gensig
	const rel = "CommonModules/Added/Ext/Module.bsl"
	mkBSLFile(t, dir, rel, "// InitiallySignedMarker\n")
	input, err := idx.options.observeGenerationContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	mkBSLFile(t, dir, rel, "// ExportChangedAfterObservationMarker\n")
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	oldBuild, oldCopy := buildFullGeneration, copyGenerationShard
	defer func() { buildFullGeneration, copyGenerationShard = oldBuild, oldCopy }()
	buildFullGeneration = func(IndexOptions, generationInput, string, string) (*generationCertificate, error) {
		t.Fatal("proved source movement reached full fallback")
		return nil, nil
	}
	copyGenerationShard = func(bleve.Index, string) error {
		t.Fatal("proved source movement reached private shard copy")
		return nil
	}
	reg, kind, err := idx.options.produceGeneration(dir, cpath, input, seed, withClaim)
	if reg != nil || kind != generationReused || !errors.Is(err, ErrGenerationSourceMoved) {
		t.Fatalf("unexpected producer outcome after observed movement: registration=%v kind=%v error=%v", reg, kind, err)
	}
	assertNoPrivateGeneration(t, cpath, input.sig)
	if idx.gensig != seed || idx.ModuleCount() != 20 {
		t.Fatal("proved source movement displaced the previously attached generation")
	}
	buildFullGeneration, copyGenerationShard = oldBuild, oldCopy
	report := mustReload(t, idx)
	if !report.Incremental || report.SigAfter == input.sig {
		t.Fatalf("stable retry did not publish the newest revision as a delta: %+v", report)
	}
	if s, r, e := countAllModes(t, idx, "ExportChangedAfterObservationMarker"); s != 1 || r != 1 || e != 1 {
		t.Fatalf("stable retry did not expose the new source: %d/%d/%d", s, r, e)
	}
}

func TestGenerationDeltaFingerprintBatch(t *testing.T) {
	previous := runtime.GOMAXPROCS(2)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })

	t.Run("movement takes priority over an ordinary read error", func(t *testing.T) {
		dir := t.TempDir()
		writeGenerationDeltaFixture(t, dir, 2)
		input, err := (IndexOptions{}).observeGenerationContext(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, input.files[0].rel)); err != nil {
			t.Fatal(err)
		}
		mkBSLFile(t, dir, input.files[1].rel, "// source moved after observation\n")
		old, target := input.generationManifest(), input.generationManifest()
		if _, err := planGenerationEdits(input, dir, old, target, 2); !errors.Is(err, ErrGenerationSourceMoved) {
			t.Fatalf("batch hid observed source movement: %v", err)
		}
		if !maps.Equal(old.Files, target.Files) {
			t.Fatal("applied fingerprints from a failed batch")
		}
	})

	t.Run("cancellation during the batch", func(t *testing.T) {
		dir := t.TempDir()
		writeGenerationDeltaFixture(t, dir, 2)
		input, err := (IndexOptions{}).observeGenerationContext(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		batch := &generationBatchContext{
			Context: ctx,
			entered: make(chan struct{}, 2),
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(batch.release) })
		defer release()
		input.ctx = batch
		old, target := input.generationManifest(), input.generationManifest()
		finished := make(chan error, 1)
		go func() {
			_, err := planGenerationEdits(input, dir, old, target, 2)
			finished <- err
		}()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for range 2 {
			select {
			case <-batch.entered:
			case <-deadline.C:
				t.Fatal("both batch workers did not reach the read check")
			}
		}
		cancel()
		release()
		select {
		case err := <-finished:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("batch did not return cancellation: %v", err)
			}
		case <-deadline.C:
			t.Fatal("canceled batch did not finish")
		}
		if !maps.Equal(old.Files, target.Files) {
			t.Fatal("applied fingerprints from a canceled batch")
		}
	})
}

type generationBatchContext struct {
	context.Context
	checks  atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (ctx *generationBatchContext) Err() error {
	err := ctx.Context.Err()
	// Hold both workers at their read checks after the caller has admitted the batch.
	if n := ctx.checks.Add(1); n == 2 || n == 3 {
		ctx.entered <- struct{}{}
		<-ctx.release
	}
	return err
}
