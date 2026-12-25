package dump

import (
	"bytes"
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
