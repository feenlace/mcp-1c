package dump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func incompleteGenerationFixture(t *testing.T) (dir, cache, cpath, a, b string) {
	t.Helper()
	dir, cache, cpath, a = smallFlatShardFixture(t, 2)
	b = mustGenSig(t, dir)
	moved, migrated, err := AdoptFlatGeneration(dir, cache)
	if err != nil || !migrated || moved != b {
		t.Fatalf("creating B with two adopted shards: %s, %t, %v", moved, migrated, err)
	}
	g := generationDir(cpath, b)
	if len(cacheShardDirs(g)) != 2 {
		t.Fatal("fixture B must have two physical shards")
	}
	removeShard1(t, g)
	return dir, cache, cpath, a, b
}

func requireNoGenerationClaim(t *testing.T, genDir string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(genDir, "readers"))
	if err != nil && !os.IsNotExist(err) || len(entries) != 0 {
		t.Errorf("rejected generation still has a reader claim: %v, %v", entries, err)
	}
}

func TestIncompleteReadyRefusedBeforeServing(t *testing.T) {
	dir, cache, cpath, _, b := incompleteGenerationFixture(t)
	g := generationDir(cpath, b)
	mapping := readFlatFixtureFile(t, filepath.Join(cpath, "dump.json"))
	for _, entry := range []string{"direct", "library", "cli"} {
		t.Run(entry, func(t *testing.T) {
			var idx *Index
			var err error
			switch entry {
			case "direct":
				idx, err = OpenGenerationReadOnly(dir, cache, b)
			case "library":
				idx, err = OpenForServe(dir, cache)
			case "cli":
				gen := mustPrepareServeGeneration(t, dir, cache)
				idx = NewServePlaceholder(dir)
				idx.FinishServeOpen(cache, gen, nil)
			}
			if err == nil {
				defer idx.Close()
				<-idx.Done()
				err = idx.BuildError()
				if idx.Ready() {
					t.Errorf("started serving incomplete READY from %s", entry)
				}
			}
			if err == nil || !strings.Contains(err.Error(), "--reindex") ||
				!strings.Contains(err.Error(), "--cache-dir") {
				t.Errorf("want an actionable attachment error, got %v", err)
			}
			requireNoGenerationClaim(t, g)
			if !GenerationReady(dir, cache, b) {
				t.Fatal("the rejected READY was removed")
			}
			if string(mapping) != string(readFlatFixtureFile(t, filepath.Join(cpath, "dump.json"))) {
				t.Fatal("the rejected READY was published as a successful mapping")
			}
		})
	}
}

func TestReadyWithoutInventoryRequiresAnObservedEmptyDump(t *testing.T) {
	dir, cache, cpath, _, b := incompleteGenerationFixture(t)
	g := generationDir(cpath, b)
	if err := os.RemoveAll(filepath.Join(g, "shard_0")); err != nil {
		t.Fatal(err)
	}
	// A declared nonempty manifest with no shards is invalid for every entry.
	idx, err := OpenGenerationReadOnly(dir, cache, b)
	if err == nil {
		<-idx.Done()
		err = idx.BuildError()
		idx.Close()
	}
	if err == nil {
		t.Error("accepted a nonempty manifest without shards")
	}
	if err := os.Remove(manifestPath(g)); err != nil {
		t.Fatal(err)
	}
	// The observed current signature came from a nonempty dump.
	gen := mustPrepareServeGeneration(t, dir, cache)
	idx = NewServePlaceholder(dir)
	idx.FinishServeOpen(cache, gen, nil)
	defer idx.Close()
	<-idx.Done()
	if idx.Ready() || idx.BuildError() == nil {
		t.Error("accepted only a sentinel for an observed nonempty dump")
	}
	requireNoGenerationClaim(t, g)

	// A direct open of an older signature does not infer inventory from a
	// different current dump.
	old, err := OpenGenerationReadOnly(dir, cache, b)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	<-old.Done()
	if !old.Ready() || old.ModuleCount() != 0 {
		t.Fatalf("arbitrary ready signature lost empty compatibility: %v", old.BuildError())
	}
}

func TestIncompleteReadyDoesNotReplaceServingGeneration(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		name := "manual"
		if automatic {
			name = "automatic"
		}
		t.Run(name, func(t *testing.T) {
			dir, cache, cpath, a, b := incompleteGenerationFixture(t)
			idx, err := OpenGenerationReadOnly(dir, cache, a)
			if err != nil {
				t.Fatal(err)
			}
			defer idx.Close()
			<-idx.Done()
			const id = "ОбщийМодуль.Fixture00000.Модуль"
			requireModuleHits(t, idx, "fixture filler", "", "", map[string]string{id: "// fixture filler\n"})
			mapping := readFlatFixtureFile(t, filepath.Join(cpath, "dump.json"))
			if automatic {
				idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
			} else if rep, err := idx.Reload(); err == nil || rep.Changed {
				t.Errorf("manual reload claimed a corrupt B succeeded: %+v, %v", rep, err)
			}
			if !idx.Ready() || idx.gensig != a || idx.ModuleCount() != 1 {
				t.Errorf("corrupt B replaced A: ready=%t, sig=%s, count=%d", idx.Ready(), idx.gensig, idx.ModuleCount())
			}
			_, stats, selected, err := idx.SearchWithSelection(SearchParams{Query: "fixture filler", Mode: SearchModeSmart})
			if err != nil || stats.Total != 1 || selected.Freshness() != SearchStale {
				t.Errorf("A should remain searchable and marked stale: hits=%d, freshness=%v, error=%v", stats.Total, selected.Freshness(), err)
			}
			requireNoGenerationClaim(t, generationDir(cpath, b))
			if string(mapping) != string(readFlatFixtureFile(t, filepath.Join(cpath, "dump.json"))) {
				t.Fatal("failed replacement rewrote the generation mapping")
			}
			requireModuleHits(t, idx, "fixture filler", "", "", map[string]string{id: "// fixture filler\n"})
		})
	}
}

func TestReadyWithShardsRequiresReadableManifest(t *testing.T) {
	dir, cache, cpath, _, b := incompleteGenerationFixture(t)
	g := generationDir(cpath, b)
	for _, name := range []string{"malformed", "absent"} {
		t.Run(name, func(t *testing.T) {
			var err error
			if name == "malformed" {
				err = os.WriteFile(manifestPath(g), []byte("{"), 0o644)
			} else {
				err = os.Remove(manifestPath(g))
			}
			if err != nil {
				t.Fatal(err)
			}
			idx, err := OpenGenerationReadOnly(dir, cache, b)
			if err == nil {
				defer idx.Close()
				<-idx.Done()
				err = idx.BuildError()
			}
			if err == nil || !strings.Contains(err.Error(), "manifest") {
				t.Errorf("want a manifest error for %s READY, got %v", name, err)
			}
			requireNoGenerationClaim(t, g)
		})
	}
}

func TestReadyInventoryFollowsIndexableModulePolicy(t *testing.T) {
	for _, inside := range []bool{false, true} {
		name := "skipped link keeps a genuinely empty generation"
		if inside {
			name = "indexable link requires inventory"
		}
		t.Run(name, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			targetRoot := t.TempDir()
			if inside {
				targetRoot = dir
			}
			target := filepath.Join(targetRoot, "module.txt")
			if err := os.WriteFile(target, []byte("// IndexableLinkWitness\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, "CommonModules", "Link", "Ext", "Module.bsl")
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlinks are unavailable: %v", err)
			}
			open := func() (*Index, string) {
				gen := mustPrepareServeGeneration(t, dir, cache)
				idx := NewServePlaceholder(dir)
				idx.FinishServeOpen(cache, gen, nil)
				<-idx.Done()
				return idx, gen.Gensig()
			}
			idx, sig := open()
			if !idx.Ready() {
				t.Errorf("a freshly built generation was refused: %v", idx.BuildError())
			} else if inside {
				requireModuleHits(t, idx, "IndexableLinkWitness", "", "", map[string]string{
					"ОбщийМодуль.Link.Модуль": "// IndexableLinkWitness\n",
				})
			} else {
				requireModuleHits(t, idx, "IndexableLinkWitness", "", "", nil)
			}
			if err := idx.Close(); err != nil {
				t.Fatal(err)
			}
			if !inside {
				return
			}

			cpath, err := CacheDir(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			genDir := generationDir(cpath, sig)
			for _, name := range []string{"shard_0", manifestFileName} {
				if err := os.RemoveAll(filepath.Join(genDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			idx, _ = open()
			defer idx.Close()
			if idx.Ready() || idx.BuildError() == nil {
				t.Fatal("sentinel-only READY was accepted despite an indexable link")
			}
			requireNoGenerationClaim(t, genDir)
		})
	}
}
