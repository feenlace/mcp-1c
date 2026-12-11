package dump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2"
)

const linkedBSLPath = "CommonModules/Link/Ext/Module.bsl"
const linkedModuleID = "ОбщийМодуль.Link.Модуль"
const linkedOld = "// LinkedAlphaWitness\n"
const linkedNew = "// LinkedBravoWitness\n"

func linkBSLFixture(t *testing.T, dir, target string) {
	t.Helper()
	link := filepath.Join(dir, filepath.FromSlash(linkedBSLPath))
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
}

func replaceFixtureLink(t *testing.T, path, target string) {
	t.Helper()
	temp := path + ".replacement"
	if err := os.Symlink(target, temp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, path); err != nil {
		t.Fatal(err)
	}
}

func linkedTargetsWithEqualStamps(t *testing.T, dir string) (alpha, bravo string) {
	t.Helper()
	mkBSLFile(t, dir, "targets/alpha.txt", linkedOld)
	mkBSLFile(t, dir, "targets/bravo.txt", linkedNew)
	alpha = filepath.Join(dir, "targets", "alpha.txt")
	bravo = filepath.Join(dir, "targets", "bravo.txt")
	before, err := os.Stat(alpha)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(bravo, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(bravo); err != nil || stampOf(after) != stampOf(before) {
		t.Fatalf("target stamps should match: %v", err)
	}
	return alpha, bravo
}

func linkedIntermediateFixture(t *testing.T, dir string) string {
	t.Helper()
	linkedTargetsWithEqualStamps(t, dir)
	path := filepath.Join(dir, "targets", "entry.txt")
	if err := os.Symlink("alpha.txt", path); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	linkBSLFixture(t, dir, path)
	return path
}

func TestLinkedBSLTargetChangeUpdatesGeneration(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	target := filepath.Join(dir, "module.txt")
	mkBSLFile(t, dir, "module.txt", linkedOld)
	linkBSLFixture(t, dir, target)
	idx := openReloadableIndex(t, dir, cache)
	sig := idx.gensig
	const newBody = "// LinkedChangedSizeWitness has different length\n"
	mkBSLFile(t, dir, "module.txt", newBody)
	if mustGenSig(t, dir) == sig {
		t.Error("source signature ignored a revision of the linked target")
	}
	cached, err := LoadManifest(generationDir(migCachePath(t, dir, cache), sig))
	if err != nil || cached == nil {
		t.Fatalf("load manifest: %v", err)
	}
	if diff, err := cached.Diff(dir); err != nil || len(diff.Modified) != 1 || diff.Modified[0] != linkedBSLPath {
		t.Errorf("manifest diff missed the target change: %+v, %v", diff, err)
	}
	rep, err := idx.Reload()
	if err != nil || !rep.Changed || rep.Incremental {
		t.Errorf("linked module update did not take the full path: %+v, %v", rep, err)
	}
	requireModuleHits(t, idx, "LinkedChangedSizeWitness", "", "", map[string]string{linkedModuleID: newBody})
	requireModuleHits(t, idx, "LinkedAlphaWitness", "", "", nil)
}

func TestLinkedBSLFlatDoesNotReuseIdenticallyStampedTarget(t *testing.T) {
	dir, flatServe, flatOffline := t.TempDir(), t.TempDir(), t.TempDir()
	alpha, bravo := linkedTargetsWithEqualStamps(t, dir)
	link := filepath.Join(dir, filepath.FromSlash(linkedBSLPath))
	linkBSLFixture(t, dir, alpha)
	for _, cache := range []string{flatServe, flatOffline} {
		if err := BuildCache(dir, cache, false); err != nil {
			t.Fatal(err)
		}
	}
	prior, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	replaceFixtureLink(t, link, bravo)
	current, err := os.Lstat(link)
	if err != nil || stampOf(current) == stampOf(prior) {
		t.Fatalf("leaf link must have changed: %v", err)
	}

	gen := mustPrepareServeGeneration(t, dir, flatServe)
	idx := NewServePlaceholder(dir)
	idx.FinishServeOpen(flatServe, gen, nil)
	defer idx.Close()
	<-idx.Done()
	requireModuleHits(t, idx, "LinkedBravoWitness", "", "", map[string]string{linkedModuleID: linkedNew})
	requireModuleHits(t, idx, "LinkedAlphaWitness", "", "", nil)
	if !generationReadyDir(generationDir(migCachePath(t, dir, flatServe), gen.Gensig())) {
		t.Fatal("opening the linked dump did not publish a generation")
	}

	if err := BuildCache(dir, flatOffline, false); err != nil {
		t.Fatal(err)
	}
	flatPath := migCachePath(t, dir, flatOffline)
	shards, err := openCachedShards(cacheShardDirs(flatPath), true, defaultBoltTimeout)
	if err != nil {
		t.Fatal(err)
	}
	alias := bleve.NewIndexAlias(shards...)
	for marker, want := range map[string]uint64{"LinkedAlphaWitness": 0, "LinkedBravoWitness": 1} {
		query := bleve.NewMatchQuery(marker)
		query.SetField("content")
		result, err := alias.Search(bleve.NewSearchRequest(query))
		if err != nil || result.Total != want {
			t.Errorf("offline cached %q count: %v, %v, want %d", marker, result, err, want)
		}
	}
	if err := closeCachedShards(shards); err != nil {
		t.Fatal(err)
	}
}

func TestLinkedBSLGenerationTracksIntermediateTarget(t *testing.T) {
	dir := t.TempDir()
	intermediate := linkedIntermediateFixture(t, dir)
	a := mustGenSig(t, dir)
	replaceFixtureLink(t, intermediate, "bravo.txt")
	b := mustGenSig(t, dir)
	if a == b {
		t.Errorf("switching only the intermediate link reused generation %s", a)
	}
	if current := mustGenSig(t, dir); current != b || strings.TrimSpace(b) == "" {
		t.Fatal("unchanged linked dump generated an unstable signature")
	}
}

func TestLinkedBSLSignatureIsRootRelative(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "first")
	mkBSLFile(t, dir, "targets/alpha.txt", linkedOld)
	linkBSLFixture(t, dir, "../../../targets/alpha.txt")
	first, err := (IndexOptions{}).observeGeneration(dir)
	if err != nil {
		t.Fatal(err)
	}
	if link := first.links[linkedBSLPath]; link.target != "targets/alpha.txt" {
		t.Fatalf("unexpected sampled target %q", link.target)
	}
	relocated := filepath.Join(parent, "second")
	if err := os.Rename(dir, relocated); err != nil {
		t.Fatal(err)
	}
	if sig := mustGenSig(t, relocated); sig != first.sig {
		t.Fatalf("relocating the same tree changed %s to %s", first.sig, sig)
	}
	outside := filepath.Join(parent, "outside")
	mkBSLFile(t, outside, "Module.bsl", "// ExcludedDirectoryWitness\n")
	if err := os.Symlink(outside, filepath.Join(relocated, "LinkedDirectory")); err != nil {
		t.Fatal(err)
	}
	if sig := mustGenSig(t, relocated); sig != first.sig {
		t.Fatalf("a linked directory changed the signature: %s to %s", first.sig, sig)
	}
	link := filepath.Join(relocated, filepath.FromSlash(linkedBSLPath))
	for _, target := range []string{filepath.Join(outside, "Module.bsl"), filepath.Join(outside, "absent.txt")} {
		replaceFixtureLink(t, link, target)
		current, err := (IndexOptions{}).observeGeneration(relocated)
		if err != nil {
			t.Fatal(err)
		}
		if current.sig == first.sig || current.hasIndexableModule || current.links[linkedBSLPath].target != "" {
			t.Fatalf("target outside the source inventory was admitted: %+v", current)
		}
		if m := current.generationManifest(); len(m.Files) != 0 {
			t.Fatalf("excluded paths entered the manifest: %+v", m)
		}
	}
}

func TestLinkedBSLGenerationReadsItsSampledTarget(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	intermediate := linkedIntermediateFixture(t, dir)
	sig := mustGenSig(t, dir)
	builder := buildFullGeneration
	defer func() { buildFullGeneration = builder }()
	buildFullGeneration = func(opts IndexOptions, input generationInput, dump, target string) (*generationCertificate, error) {
		replaceFixtureLink(t, intermediate, "bravo.txt")
		defer replaceFixtureLink(t, intermediate, "alpha.txt")
		return builder(opts, input, dump, target)
	}
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatal(err)
	}
	buildFullGeneration = builder
	idx, err := OpenGenerationReadOnly(dir, cache, sig)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	requireModuleHits(t, idx, "LinkedAlphaWitness", "", "", map[string]string{linkedModuleID: linkedOld})
	requireModuleHits(t, idx, "LinkedBravoWitness", "", "", nil)
	ready := readFlatFixtureFile(t, readySentinelPath(generationDir(migCachePath(t, dir, cache), sig)))
	if !strings.Contains(string(ready), "gensig_version=3\n") || strings.Contains(string(ready), "seed_version=") {
		t.Fatalf("unexpected ready marker for linked BSL: %s", ready)
	}
}

func TestAdoptLinkedFlatWithoutCacheIsANoOp(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "module.txt", linkedOld)
	linkBSLFixture(t, dir, "../../../module.txt")
	sig, migrated, err := AdoptFlatGeneration(dir, cache)
	if err != nil || migrated || GenerationReady(dir, cache, sig) {
		t.Fatalf("adoption without a flat cache changed disk state: %s, %t, %v", sig, migrated, err)
	}

	idx, err := OpenForServe(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	if !idx.Ready() || !idx.readOnly || idx.gensig != sig {
		t.Fatalf("serving should prepare the current linked generation: %v", idx.BuildError())
	}
	requireModuleHits(t, idx, "LinkedAlphaWitness", "", "", map[string]string{linkedModuleID: linkedOld})
}
