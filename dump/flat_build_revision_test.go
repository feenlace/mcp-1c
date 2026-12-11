package dump

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
)

type flatBuildEvent struct {
	*levelRecorder
	message string
	act     func() error
	seen    int
	err     error
}

func (h *flatBuildEvent) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == h.message {
		// Record and run under one lock so parallel shard callbacks keep a
		// deterministic observation even if the fixture grows.
		h.mu.Lock()
		h.seen++
		if h.seen == 1 {
			h.err = h.act()
		}
		h.mu.Unlock()
	}
	return h.levelRecorder.Handle(ctx, r)
}

func captureFlatBuildEvent(message string, act func() error) (*flatBuildEvent, func()) {
	observer := &flatBuildEvent{levelRecorder: &levelRecorder{}, message: message, act: act}
	prev := slog.Default()
	slog.SetDefault(slog.New(observer))
	return observer, func() { slog.SetDefault(prev) }
}

func TestFlatBuildRejectsChangedSourceBeforeManifest(t *testing.T) {
	const rel = "CommonModules/Changed/Ext/Module.bsl"
	const id = "ОбщийМодуль.Changed.Модуль"
	const newBody = "// NewFlatRevisionWitness with a different size\n"
	for _, recovery := range []bool{false, true} {
		t.Run(fmt.Sprintf("recovery=%t", recovery), func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			cpath := migCachePath(t, dir, cache)
			var neighbor string
			var before map[string]string
			if recovery {
				writeGenerationDeltaFixture(t, dir, 1)
				oldSig := mustGenSig(t, dir)
				if err := BuildGeneration(dir, cache, oldSig); err != nil {
					t.Fatal(err)
				}
				neighbor = generationDir(cpath, oldSig)
				before = snapshotShardTree(t, []string{neighbor})
			}
			mkBSLFile(t, dir, rel, "// OldFlatRevisionWitness\n")
			if recovery {
				if err := BuildCache(dir, cache, false); err != nil {
					t.Fatal(err)
				}
				// Leave the current manifest and a provably invalid admitted
				// shard name so the normal recovery branch rebuilds it.
				if err := os.Rename(filepath.Join(cpath, "shard_0"), filepath.Join(cpath, "shard_1")); err != nil {
					t.Fatal(err)
				}
			}
			src := filepath.Join(dir, filepath.FromSlash(rel))
			observer, restore := captureFlatBuildEvent("Shard indexed (offline builder)", func() error {
				if _, err := os.Stat(manifestPath(cpath)); !os.IsNotExist(err) {
					return fmt.Errorf("wanted checkpoint before manifest publication: %v", err)
				}
				return os.WriteFile(src, []byte(newBody), 0o644)
			})
			buildErr := BuildCache(dir, cache, false)
			restore()
			if observer.seen != 1 || observer.err != nil {
				t.Fatalf("no proven before-publication source edit: events=%d, error=%v", observer.seen, observer.err)
			}
			if !errors.Is(buildErr, ErrGenerationSourceMoved) {
				t.Errorf("want an error reporting source movement, got %v", buildErr)
			}
			m, err := LoadManifest(cpath)
			if err != nil || m != nil || len(cacheShardDirs(cpath)) != 0 {
				t.Errorf("unstable build left a manifest or shards: m=%t, shards=%v, error=%v", m != nil, cacheShardDirs(cpath), err)
			}
			if neighbor != "" && !sameSnapshot(before, snapshotShardTree(t, []string{neighbor})) {
				t.Fatal("unstable build changed the neighboring READY")
			}
			if buildErr == nil {
				// Surface the effect before a second offline build can hide it.
				idx, err := OpenForServe(dir, cache)
				if err != nil {
					t.Fatal(err)
				}
				<-idx.Done()
				smart, regex, exact := countAllModes(t, idx, "NewFlatRevisionWitness")
				idx.Close()
				t.Errorf("adopted unstable cache returned smart/regex/exact=%d/%d/%d", smart, regex, exact)
			}
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatalf("stable retry: %v", err)
			}
			idx, err := OpenForServe(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			defer idx.Close()
			<-idx.Done()
			requireModuleHits(t, idx, "NewFlatRevisionWitness", "", "", map[string]string{id: newBody})
			requireModuleHits(t, idx, "OldFlatRevisionWitness", "", "", nil)
		})
	}
}

func TestFlatIncrementalManifestRetainsReadRevision(t *testing.T) {
	const rel = "CommonModules/Changed/Ext/Module.bsl"
	const id = "ОбщийМодуль.Changed.Модуль"
	dir, cache := t.TempDir(), t.TempDir()
	cpath := migCachePath(t, dir, cache)
	mkBSLFile(t, dir, rel, "// OriginalFlatWitness\n")
	if err := BuildCache(dir, cache, false); err != nil {
		t.Fatal(err)
	}
	const admitted = "// AdmittedFlatWitness with larger source\n"
	const final = "// LaterFlatWitness with another and larger source\n"
	mkBSLFile(t, dir, rel, admitted)
	src := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	observer, restore := captureFlatBuildEvent("Incremental update", func() error {
		if _, err := os.Stat(manifestPath(cpath)); !os.IsNotExist(err) {
			return fmt.Errorf("wanted the stamp removed before writing the new manifest: %v", err)
		}
		return os.WriteFile(src, []byte(final), 0o644)
	})
	err = BuildCache(dir, cache, false)
	restore()
	if err != nil || observer.err != nil || observer.seen != 1 {
		t.Fatalf("warm update: %v, event count=%d, event error=%v", err, observer.seen, observer.err)
	}
	m, err := LoadManifest(cpath)
	if err != nil || m == nil {
		t.Fatalf("warm manifest not readable: %v", err)
	}
	entry := m.Files[rel]
	if observed := stampOf(info); entry.Size != observed.size || entry.ModTime != observed.modTime {
		t.Fatalf("warm manifest certified a different revision: %+v", entry)
	}
	idx, err := OpenForServe(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	requireModuleHits(t, idx, "LaterFlatWitness", "", "", map[string]string{id: final})
	requireModuleHits(t, idx, "AdmittedFlatWitness", "", "", nil)
}

func TestCertifiedBuildRejectsReplacementBetweenObservationAndRead(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	const rel = "CommonModules/Original/Ext/Module.bsl"
	const id = "ОбщийМодуль.Original.Модуль"
	const originalBody = "// AnchorVersionAlpha\n"
	const replacementBody = "// AnchorVersionBravo\n"
	mkBSLFile(t, dir, rel, originalBody)
	file := filepath.Join(dir, filepath.FromSlash(rel))
	backup := file + ".backup"
	next := file + ".replacement"
	if err := os.WriteFile(next, []byte(replacementBody), 0o644); err != nil {
		t.Fatal(err)
	}
	stamp, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	later := stamp.ModTime().Add(time.Second)
	if err := os.Chtimes(next, later, later); err != nil {
		t.Fatal(err)
	}
	sig := mustGenSig(t, dir)

	build := buildFullGeneration
	defer func() { buildFullGeneration = build }()
	ran := false
	buildFullGeneration = func(opts IndexOptions, input generationInput, root, target string) (_ *generationCertificate, err error) {
		ran = true
		if err := os.Rename(file, backup); err != nil {
			return nil, err
		}
		defer func() {
			if clearErr := os.Remove(file); clearErr != nil && !os.IsNotExist(clearErr) {
				err = errors.Join(err, clearErr)
			}
			err = errors.Join(err, os.Rename(backup, file))
		}()
		if err := os.Rename(next, file); err != nil {
			return nil, err
		}
		return build(opts, input, root, target)
	}
	buildErr := BuildGeneration(dir, cache, sig)
	buildFullGeneration = build
	if !ran || mustGenSig(t, dir) != sig {
		t.Fatal("the test must restore the original observed source revision")
	}
	if !errors.Is(buildErr, ErrGenerationSourceMoved) || GenerationReady(dir, cache, sig) {
		t.Errorf("replacement during read was published: error=%v, READY=%t", buildErr, GenerationReady(dir, cache, sig))
	}
	if buildErr == nil {
		idx, err := OpenGenerationReadOnly(dir, cache, sig)
		if err != nil {
			t.Fatal(err)
		}
		<-idx.Done()
		smart, regex, exact := countAllModes(t, idx, "AnchorVersionBravo")
		idx.Close()
		t.Errorf("wrong revision survived final signature verification: smart/regex/exact=%d/%d/%d", smart, regex, exact)
	}
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatalf("stable retry: %v", err)
	}
	idx, stop := openDeltaFixture(t, dir, cache)
	defer stop()
	requireModuleHits(t, idx, "AnchorVersionAlpha", "", "", map[string]string{id: originalBody})
	requireModuleHits(t, idx, "AnchorVersionBravo", "", "", nil)
}

func TestDeltaRejectsReplacementBetweenObservationAndFingerprint(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	writeGenerationDeltaFixture(t, dir, 20)
	idx := openReloadableIndex(t, dir, cache)
	seed := idx.gensig
	const rel = "CommonModules/Fixture00000/Ext/Module.bsl"
	const id = "ОбщийМодуль.Fixture00000.Модуль"
	const updated = "// DeltaObservedAlpha\n"
	const replacement = "// DeltaObservedBravo\n"
	mkBSLFile(t, dir, rel, updated)
	sig := mustGenSig(t, dir)
	path := filepath.Join(dir, filepath.FromSlash(rel))
	backup, next := path+".backup", path+".replacement"
	if err := os.WriteFile(next, []byte(replacement), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	later := info.ModTime().Add(time.Second)
	if err := os.Chtimes(next, later, later); err != nil {
		t.Fatal(err)
	}

	reload, copyShard := reloadBuildGeneration, copyGenerationShard
	defer func() { reloadBuildGeneration, copyGenerationShard = reload, copyShard }()
	swapped := false
	restore := func() error {
		if !swapped {
			return nil
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(backup, path); err != nil {
			return err
		}
		swapped = false
		return nil
	}
	reloadBuildGeneration = func(opts IndexOptions, root, cpath string, input generationInput, seed string) (reg *readerRegistration, kind generationBuildKind, err error) {
		if err := os.Rename(path, backup); err != nil {
			return nil, generationReused, err
		}
		swapped = true
		defer func() { err = errors.Join(err, restore()) }()
		if err := os.Rename(next, path); err != nil {
			return nil, generationReused, err
		}
		return reload(opts, root, cpath, input, seed)
	}
	copyGenerationShard = func(shard bleve.Index, dst string) error {
		if err := restore(); err != nil {
			return err
		}
		return copyShard(shard, dst)
	}
	rep, err := idx.Reload()
	reloadBuildGeneration, copyGenerationShard = reload, copyShard
	if mustGenSig(t, dir) != sig {
		t.Fatal("the test must restore the observed revision")
	}
	if !errors.Is(err, ErrGenerationSourceMoved) || rep.Changed || idx.gensig != seed || GenerationReady(dir, cache, sig) {
		t.Errorf("replacement during fingerprinting was published: %+v, %v", rep, err)
	}
	if err == nil {
		smart, regex, exact := countAllModes(t, idx, "DeltaObservedBravo")
		t.Errorf("wrong revision survived final signature verification: smart/regex/exact=%d/%d/%d", smart, regex, exact)
	}
	if rep := mustReload(t, idx); !rep.Incremental {
		t.Errorf("retry did not reuse the still-working seed: %+v", rep)
	}
	requireModuleHits(t, idx, "DeltaObservedAlpha", "", "", map[string]string{id: updated})
	requireModuleHits(t, idx, "DeltaObservedBravo", "", "", nil)
}

func TestFailedColdFlatPublicationKeepsNeighbor(t *testing.T) {
	for _, unreadable := range []bool{false, true} {
		t.Run(fmt.Sprintf("unreadable=%t", unreadable), func(t *testing.T) {
			if unreadable && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("requires Unix permissions enforced for this user")
			}
			dir, cache := t.TempDir(), t.TempDir()
			writeGenerationDeltaFixture(t, dir, 1)
			sig := mustGenSig(t, dir)
			if err := BuildGeneration(dir, cache, sig); err != nil {
				t.Fatal(err)
			}
			cpath := migCachePath(t, dir, cache)
			neighbor := generationDir(cpath, sig)
			before := snapshotShardTree(t, []string{neighbor})
			const rel = "CommonModules/New/Ext/Module.bsl"
			const body = "// RecoveredFlatBuildWitness\n"
			mkBSLFile(t, dir, rel, body)
			var observer *flatBuildEvent
			restore := func() {}
			if unreadable {
				path := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.Chmod(path, 0o000); err != nil {
					t.Fatal(err)
				}
				restore = func() {
					if err := os.Chmod(path, 0o644); err != nil {
						t.Error(err)
					}
				}
				if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
					restore()
					t.Fatalf("fixture module can still be read: %v", err)
				}
			} else {
				observer, restore = captureFlatBuildEvent("Shard indexed (offline builder)", func() error {
					return os.Mkdir(manifestPath(cpath)+".tmp", 0o700)
				})
			}
			err := BuildCache(dir, cache, false)
			restore()
			if unreadable {
				if !errors.Is(err, os.ErrPermission) || errors.Is(err, ErrGenerationSourceMoved) {
					t.Fatalf("want permission error without false source movement: %v", err)
				}
			} else if observer.seen != 1 || observer.err != nil || err == nil || !strings.Contains(err.Error(), "writing manifest tmp") {
				t.Fatalf("want manifest publication error, got events=%d, fixture=%v, error=%v", observer.seen, observer.err, err)
			}
			if !sameSnapshot(before, snapshotShardTree(t, []string{neighbor})) || len(cacheShardDirs(cpath)) != 0 {
				t.Fatal("failed build changed neighboring generation or kept partial shards")
			}
			if _, err := os.Lstat(manifestPath(cpath)); !os.IsNotExist(err) {
				t.Fatalf("failed build left a manifest: %v", err)
			}
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatalf("stable retry: %v", err)
			}
			idx, err := OpenForServe(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			defer idx.Close()
			<-idx.Done()
			requireModuleHits(t, idx, "RecoveredFlatBuildWitness", "", "", map[string]string{"ОбщийМодуль.New.Модуль": body})
		})
	}
}
