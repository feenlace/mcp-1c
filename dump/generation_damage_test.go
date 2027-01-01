package dump

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	damagedDumpEnv   = "MCP1C_TEST_DAMAGED_DUMP"
	damagedCacheEnv  = "MCP1C_TEST_DAMAGED_CACHE"
	damagedActiveEnv = "MCP1C_TEST_DAMAGED_ACTIVE"
	damagedFlatEnv   = "MCP1C_TEST_DAMAGED_FLAT"
)

// damagedGenerationFixture returns a dump whose current generation has every
// shard file with this suffix rewritten, and the older intact generation.
func damagedGenerationFixture(t *testing.T, suffix string, damage func([]byte) []byte) (dir, cache, active, genDir string) {
	t.Helper()
	dir, cache = t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 1)
	active = mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, active); err != nil {
		t.Fatal(err)
	}
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AddedTerm\n")
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatal(err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	genDir = generationDir(cpath, sig)
	damageShardFiles(t, genDir, suffix, damage)
	return dir, cache, active, genDir
}

func damageShardFiles(t *testing.T, genDir, suffix string, damage func([]byte) []byte) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(genDir, "shard_*", "store", "*"+suffix))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no %s files to damage: %v", suffix, err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err == nil {
			err = os.WriteFile(path, damage(data), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func breakSegmentFooter(data []byte) []byte {
	tail := min(len(data), 64)
	return append(data[:len(data)-tail], bytes.Repeat([]byte{0xff}, tail)...)
}

// requireDamageRefused opens and reloads the fixture in a child process: damage
// can end the process, and a panic inside Bleve leaves its files open.
func requireDamageRefused(t *testing.T, dir, cache, active string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDamagedGenerationHelperProcess$", "-test.timeout=60s")
	cmd.Env = append(os.Environ(), damagedDumpEnv+"="+dir, damagedCacheEnv+"="+cache, damagedActiveEnv+"="+active)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("opening a damaged generation: %v\n%s", err, out)
	}
}

func TestDamagedGenerationHelperProcess(t *testing.T) {
	dir, cache := os.Getenv(damagedDumpEnv), os.Getenv(damagedCacheEnv)
	if dir == "" || cache == "" {
		t.Skip("runs as a child of the damaged generation tests")
	}
	active, err := OpenGenerationReadOnly(dir, cache, os.Getenv(damagedActiveEnv))
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	<-active.Done()

	gen := mustPrepareServeGeneration(t, dir, cache)
	genDir := generationDir(gen.cachePath, gen.Gensig())
	idx := NewServePlaceholder(dir)
	idx.FinishServeOpen(cache, gen, nil)
	defer idx.Close()
	if idx.Ready() {
		t.Error("started serving a damaged generation")
	}
	requireReindexAdvice(t, idx.BuildError())
	requireNoGenerationClaim(t, genDir)

	rep, err := active.Reload()
	requireReindexAdvice(t, err)
	if rep.Changed || !active.Ready() || active.ModuleCount() != 1 {
		t.Errorf("a damaged generation replaced the serving index: %+v", rep)
	}
	requireNoGenerationClaim(t, genDir)
}

func requireReindexAdvice(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "--reindex") || !strings.Contains(err.Error(), "--cache-dir") {
		t.Errorf("want an actionable attachment error, got %v", err)
	}
}

func TestDamagedSegmentAdvisesReindex(t *testing.T) {
	dir, cache, active, _ := damagedGenerationFixture(t, ".zap", breakSegmentFooter)
	requireDamageRefused(t, dir, cache, active)
}

// truncateFile keeps the Bolt header, so only the lost pages are missing.
func truncateFile(data []byte) []byte { return data[:min(len(data)/2, 4*os.Getpagesize())] }

func TestTruncatedGenerationRefusedBeforeOpen(t *testing.T) {
	for _, suffix := range []string{"root.bolt", ".zap"} {
		t.Run(suffix, func(t *testing.T) {
			dir, cache, active, genDir := damagedGenerationFixture(t, suffix, truncateFile)
			requireDamageRefused(t, dir, cache, active)
			if t.Failed() {
				return // the same open would end this process
			}
			if _, err := openGenerationShards(genDir); err == nil || !strings.Contains(err.Error(), suffix+" has ") {
				t.Errorf("the refusal does not name the truncated file: %v", err)
			}

			gen, err := PrepareServeGeneration(context.Background(), dir, cache, true)
			if err != nil {
				t.Fatal(err)
			}
			idx := NewServePlaceholder(dir)
			idx.FinishServeOpen(cache, gen, nil)
			defer idx.Close()
			if !idx.Ready() || idx.ModuleCount() != 2 {
				t.Errorf("--reindex did not restore the index: %v", idx.BuildError())
			}
		})
	}
}

func TestMissingShardFileAdvisesReindex(t *testing.T) {
	for _, suffix := range []string{"root.bolt", ".zap"} {
		t.Run(suffix, func(t *testing.T) {
			dir, cache, active, genDir := damagedGenerationFixture(t, suffix, truncateFile)
			paths, err := filepath.Glob(filepath.Join(genDir, "shard_*", "store", "*"+suffix))
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range paths {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			requireDamageRefused(t, dir, cache, active)
		})
	}
}

// dropRecordedSizes makes READY look like one written before it listed files.
func dropRecordedSizes(t *testing.T, genDir string) string {
	t.Helper()
	data, err := os.ReadFile(readySentinelPath(genDir))
	if err != nil {
		t.Fatal(err)
	}
	old, _, found := strings.Cut(string(data), "file=")
	if !found {
		t.Fatalf("READY records no file sizes:\n%s", data)
	}
	if err := os.WriteFile(readySentinelPath(genDir), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	return old
}

func TestGenerationWithoutRecordedSizesStillOpens(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 1)
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatal(err)
	}
	cpath, err := CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	genDir := generationDir(cpath, sig)
	old := dropRecordedSizes(t, genDir)
	gen := mustPrepareServeGeneration(t, dir, cache)
	idx := NewServePlaceholder(dir)
	idx.FinishServeOpen(cache, gen, nil)
	defer idx.Close()
	if !idx.Ready() || gen.cacheUse == CacheBuilt {
		t.Errorf("an older generation was not reused: %s, %v", gen.cacheUse, idx.BuildError())
	}
	if after, err := os.ReadFile(readySentinelPath(genDir)); err != nil || string(after) != old {
		t.Errorf("READY was rewritten: %v\n%s", err, after)
	}
}

func TestTruncatedGenerationWithoutRecordedSizesRefused(t *testing.T) {
	dir, cache, active, genDir := damagedGenerationFixture(t, "root.bolt", truncateFile)
	dropRecordedSizes(t, genDir)
	requireDamageRefused(t, dir, cache, active)
}

// TestUnreadableReadyRefusesGeneration: the sizes are unknown, so even intact shards must stay closed.
func TestUnreadableReadyRefusesGeneration(t *testing.T) {
	for name, damage := range map[string]func([]byte) []byte{
		"intact":    func(data []byte) []byte { return data },
		"truncated": truncateFile,
	} {
		t.Run(name, func(t *testing.T) {
			dir, cache, active, genDir := damagedGenerationFixture(t, "root.bolt", damage)
			denyFileRead(t, readySentinelPath(genDir))
			if !generationReadyDir(genDir) {
				t.Fatal("the generation is no longer published")
			}
			requireDamageRefused(t, dir, cache, active)
		})
	}
}

// TestTruncatedFlatCache covers the cache of --build-index, which has no READY.
// "serve" starts the server and "build" repeats --build-index, both expecting the
// advice. "rebuild" repeats --build-index and expects a new cache.
func TestTruncatedFlatCache(t *testing.T) {
	for _, tc := range []struct{ suffix, open string }{
		{"root.bolt", "serve"}, {".zap", "serve"}, {"root.bolt", "rebuild"}, {".zap", "build"},
	} {
		t.Run(tc.open+"/"+tc.suffix, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			writeGenerationDeltaFixture(t, dir, 20)
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatal(err)
			}
			cpath, err := CacheDir(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			damageShardFiles(t, cpath, tc.suffix, func(data []byte) []byte {
				if tc.suffix == ".zap" {
					// Bleve reads the last bytes left as a footer. Segments differ
					// from build to build, so make the outcome the same every time.
					return breakSegmentFooter(truncateFile(data))
				}
				return truncateFile(data)
			})
			shards := cacheShardDirs(cpath)
			before := snapshotShardTree(t, shards)
			manifest := readFlatFixtureFile(t, manifestPath(cpath))
			cmd := exec.Command(os.Args[0], "-test.run=^TestTruncatedFlatCacheHelperProcess$", "-test.timeout=60s")
			cmd.Env = append(os.Environ(), damagedDumpEnv+"="+dir, damagedCacheEnv+"="+cache, damagedFlatEnv+"="+tc.open)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("opening a truncated flat cache: %v\n%s", err, out)
			}
			if tc.open == "serve" {
				requireIntactFlat(t, cpath, shards, before, manifest)
				if GenerationReady(dir, cache, mustGenSig(t, dir)) {
					t.Fatal("ordinary serve published a replacement before explicit recovery")
				}
			}
			gen, err := PrepareServeGeneration(context.Background(), dir, cache, tc.open != "rebuild")
			if err != nil {
				t.Fatal(err)
			}
			idx := NewServePlaceholder(dir)
			idx.FinishServeOpen(cache, gen, nil)
			defer idx.Close()
			if !idx.Ready() || idx.ModuleCount() != 20 {
				t.Errorf("search did not recover: %d modules, %v", idx.ModuleCount(), idx.BuildError())
			}
		})
	}
}

func TestTruncatedFlatCacheHelperProcess(t *testing.T) {
	dir, cache, open := os.Getenv(damagedDumpEnv), os.Getenv(damagedCacheEnv), os.Getenv(damagedFlatEnv)
	if open == "" {
		t.Skip("runs as a child of TestTruncatedFlatCache")
	}
	if open != "serve" {
		err := BuildCache(dir, cache, false)
		if open == "build" {
			requireReindexAdvice(t, err)
		} else if err != nil {
			t.Errorf("--build-index did not replace the damaged cache: %v", err)
		}
		return
	}
	idx, err := (IndexOptions{}).OpenServeIndex(context.Background(), dir, cache, false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	if idx.Ready() {
		t.Error("started serving a damaged flat cache")
	}
	requireReindexAdvice(t, idx.BuildError())
}

func TestAdoptedGenerationRecordsSizes(t *testing.T) {
	dir, cache, cpath, _ := smallFlatShardFixture(t, 2)
	sig, migrated, err := AdoptFlatGeneration(dir, cache)
	if err != nil || !migrated {
		t.Fatalf("adoption: %t, %v", migrated, err)
	}
	data, err := os.ReadFile(readySentinelPath(generationDir(cpath, sig)))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shard_0/store/root.bolt", "shard_1/store/root.bolt"} {
		if !strings.Contains(string(data), " "+name+"\n") {
			t.Errorf("READY does not record %s:\n%s", name, data)
		}
	}
}

func TestTruncatedSeedFallsBackToFullBuild(t *testing.T) {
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
	damageShardFiles(t, generationDir(cpath, seed), "root.bolt", truncateFile)
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AddedTerm\n")
	gen := mustPrepareServeGeneration(t, dir, cache)
	gen.Release()
	checkDeltaDepth(t, dir, cache, gen.Gensig(), 0)
}

// breakIDDictionary damages the _id dictionary: the shard opens, the panic comes when edits are written to its copy.
func breakIDDictionary(data []byte) []byte {
	from, n := len(data)*5/16, len(data)/16
	copy(data[from:from+n], bytes.Repeat([]byte{0xff}, n))
	return data
}

// TestDamagedSeedFallsBackToFullBuild: the seed keeps its sizes, so only Bleve notices the damage.
func TestDamagedSeedFallsBackToFullBuild(t *testing.T) {
	for name, damage := range map[string]func([]byte) []byte{"copy": breakSegmentFooter, "update": breakIDDictionary} {
		t.Run(name, func(t *testing.T) {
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
			damageShardFiles(t, generationDir(cpath, seed), ".zap", damage)
			mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "// AddedTerm\n")
			// A process of its own: after the panic the files of the seed stay open.
			cmd := exec.Command(os.Args[0], "-test.run=^TestDamagedSeedHelperProcess$", "-test.timeout=60s")
			cmd.Env = append(os.Environ(), damagedDumpEnv+"="+dir, damagedCacheEnv+"="+cache)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("building from a damaged seed: %v\n%s", err, out)
			}
			checkDeltaDepth(t, dir, cache, mustGenSig(t, dir), 0)
		})
	}
}

func TestDamagedSeedHelperProcess(t *testing.T) {
	dir, cache := os.Getenv(damagedDumpEnv), os.Getenv(damagedCacheEnv)
	if dir == "" || cache == "" {
		t.Skip("runs as a child of TestDamagedSeedFallsBackToFullBuild")
	}
	gen, err := (IndexOptions{}).prepareOpen(context.Background(), dir, cache, false, nil, serveSource)
	if err != nil {
		t.Fatal(err)
	}
	gen.Release()
}
