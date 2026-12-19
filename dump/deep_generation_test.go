package dump

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestDeepExtensionGenerationBudget(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	const firstPath = "custom/group/01/Catalogs/First/Ext/ObjectModule.bsl"
	const firstKey = "ext.FirstDeep.Справочник.First.МодульОбъекта"
	const secondKey = "ext.SecondDeep.Справочник.Second.МодульОбъекта"
	writeFileOrFatal(t, filepath.Join(root, extManifestClassic), baseConfigManifest())
	writeBSL(t, mkExtensionDump(t, filepath.Join(root, "shallow"), extManifestClassic, "Shallow"), "Catalogs/Shallow/Ext/ObjectModule.bsl", "// shallow\n")
	mkExtensionDump(t, filepath.Join(root, "custom/group/01"), extManifestClassic, "FirstDeep")
	writeBSL(t, root, firstPath, "// first\n")
	writeBSL(t, mkExtensionDump(t, filepath.Join(root, "custom/group/02"), extManifestClassic, "SecondDeep"), "Catalogs/Second/Ext/ObjectModule.bsl", "// second\n")

	options := func(limit int) IndexOptions {
		t.Helper()
		opts, err := NewIndexOptions(limit)
		if err != nil {
			t.Fatal(err)
		}
		return opts
	}
	cacheDir := func(opts IndexOptions) string {
		t.Helper()
		dir, err := opts.CacheDir(root, cache)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	signature := func(opts IndexOptions) string {
		t.Helper()
		input, err := opts.observeGeneration(root)
		if err != nil {
			t.Fatal(err)
		}
		return input.sig
	}
	build := func(opts IndexOptions) string {
		t.Helper()
		gen, err := opts.PrepareServeGeneration(t.Context(), root, cache, false)
		if err != nil {
			t.Fatal(err)
		}
		defer gen.Release()
		return gen.Gensig()
	}
	checkContent := func(idx *Index, wantFirst string, wantSecond bool) {
		t.Helper()
		<-idx.Done()
		if err := idx.BuildError(); err != nil {
			t.Fatal(err)
		}
		if body, ok := idx.GetContent(firstKey); !ok || body != wantFirst {
			t.Fatalf("first extension module = %q, present %t", body, ok)
		}
		if body, ok := idx.GetContent(secondKey); ok != wantSecond || ok && body != "// second\n" {
			t.Fatalf("second extension module = %q, present %t, want present %t", body, ok, wantSecond)
		}
	}
	refuse := func(opts IndexOptions, sig string) {
		t.Helper()
		idx, err := opts.OpenGenerationReadOnly(root, cache, sig)
		if err == nil {
			idx.Close()
			t.Fatalf("opened unavailable generation %q in %s", sig, cacheDir(opts))
		}
	}

	one, two, three := options(1), options(2), options(3)
	defaults := IndexOptions{}
	gen := build(two)
	if gen != signature(three) || gen == signature(one) {
		t.Fatal("fixture must keep the same signature at limits 2 and 3 and distinguish limit 1")
	}
	ready := generationDir(cacheDir(two), gen)
	before := snapshotFingerprints(t, ready)
	refuse(three, gen)
	refuse(defaults, gen)
	for _, opts := range []IndexOptions{three, defaults} {
		if _, err := os.Stat(cacheDir(opts)); !os.IsNotExist(err) {
			t.Fatalf("refusal touched another cache: %v", err)
		}
	}

	idx, err := two.OpenGenerationReadOnly(root, cache, gen)
	if err != nil {
		t.Fatal(err)
	}
	checkContent(idx, "// first\n", true)
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, snapshotFingerprints(t, ready)) {
		t.Fatal("read-only open changed the ready generation")
	}

	sentinel := filepath.Join(ready, readySentinelName)
	if err := os.Remove(sentinel); err != nil {
		t.Fatal(err)
	}
	before = snapshotFingerprints(t, ready)
	refuse(two, gen)
	if !maps.Equal(before, snapshotFingerprints(t, ready)) {
		t.Fatal("opening without READY changed the generation")
	}

	idx, err = one.OpenGenerationReadOnly(root, cache, build(one))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	checkContent(idx, "// first\n", false)
	const marker = "// first reloaded\n"
	writeBSL(t, root, firstPath, marker)
	if report := mustReload(t, idx); !report.Changed {
		t.Fatal("editing the extension did not reload the generation")
	}
	checkContent(idx, marker, false)
	if sig := signature(one); !generationReadyDir(generationDir(cacheDir(one), sig)) || GenerationReady(root, cache, sig) {
		t.Fatal("Reload did not publish the replacement in the limit 1 cache alone")
	}

	explicit := options(64)
	defaultGen := build(explicit)
	if cacheDir(explicit) != cacheDir(defaults) {
		t.Fatal("explicit limit 64 changed the default cache location")
	}
	legacy, err := OpenGenerationReadOnly(root, cache, defaultGen)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	checkContent(legacy, marker, true)
}
