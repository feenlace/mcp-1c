package dump

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSelectedDumpAdmission(t *testing.T) {
	cfg := "<MetaDataObject><Configuration><Properties><Name>Проверка</Name></Properties></Configuration></MetaDataObject>"
	sub := "<MetaDataObject><Subsystem><Properties><Name>Проверка</Name></Properties></Subsystem></MetaDataObject>"
	form := "<Form><ChildItems><InputField name=\"Проверка\" id=\"1\"/></ChildItems></Form>"
	for _, tt := range []struct {
		name      string
		files     map[string]string
		xml       bool
		modules   int
		marker    string
		issue     MarkerIssue
		ambiguous bool
		summary   string
	}{
		{name: "empty", files: map[string]string{"Foreign.txt": "foreign"}, issue: MarkerMissing},
		{name: "heuristic only", files: map[string]string{"Subsystems/Foreign.txt": "", "Catalogs/Foreign.txt": ""}, issue: MarkerMissing},
		{name: "invalid xml", files: map[string]string{"ConfigDumpInfo.xml": "<Foreign/>", "Configuration.xml": "<Configuration>"}, issue: MarkerUnusable},
		{name: "wrong form location", files: map[string]string{"Notes/Entry/Ext/Form.xml": form}, issue: MarkerMissing},
		{name: "config dump info", files: map[string]string{"Configuration.xml": cfg, "ConfigDumpInfo.xml": "\ufeff<?xml version=\"1.0\"?><ConfigDumpInfo>"}, xml: true, marker: "ConfigDumpInfo.xml"},
		{name: "configuration", files: map[string]string{"Configuration.xml": cfg}, xml: true, marker: "Configuration.xml"},
		{name: "nested configuration", files: map[string]string{"One/Configuration.xml": cfg}, xml: true, marker: "One/Configuration.xml"},
		{name: "mixed markers", files: map[string]string{"One/Configuration.xml": cfg, "Two/ConfigDumpInfo.xml": "<ConfigDumpInfo/>"}, xml: true, issue: MarkerAmbiguous, summary: "One/Configuration.xml"},
		{name: "two configurations", files: map[string]string{"One/Configuration.xml": cfg, "Two/Configuration.xml": cfg}, xml: true, issue: MarkerAmbiguous, ambiguous: true},
		{name: "subsystem", files: map[string]string{"Subsystems/Проверка.xml": sub}, xml: true, issue: MarkerMissing},
		{name: "form", files: map[string]string{"Catalogs/Проверка/Forms/Проверка/Ext/Form.xml": form}, xml: true, issue: MarkerMissing},
		{name: "code", files: map[string]string{"CommonModules/Проверка/Ext/Module.bsl": "Процедура Проверка()\nКонецПроцедуры"}, modules: 1, issue: MarkerMissing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			wantTime := time.Date(2024, 9, 6, 12, 30, 0, 0, time.UTC)
			for name, content := range tt.files {
				mkBSLFile(t, dir, name, content)
				path := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.Chtimes(path, wantTime, wantTime); err != nil {
					t.Fatal(err)
				}
			}
			opts := IndexOptions{}
			probe, err := opts.InspectDumpSource(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if probe.Marker != tt.marker || probe.MarkerIssue != tt.issue || probe.MetadataAmbiguous != tt.ambiguous {
				t.Fatalf("inspection = %+v", probe)
			}
			if tt.marker != "" && !probe.Modified.Equal(wantTime) {
				t.Fatalf("marker time = %s want %s", probe.Modified, wantTime)
			}
			if tt.ambiguous || tt.summary != "" {
				summary, err := ReadMetadataSummary(t.Context(), dir, MetadataSelection{})
				if tt.ambiguous {
					if !errors.Is(err, errMetadataSourceAmbiguous) {
						t.Fatalf("wanted ambiguous summary, got %v", err)
					}
				} else if err != nil || len(summary.Sources) != 1 || summary.Sources[0].Path != tt.summary {
					t.Fatalf("summary sources = %+v, error = %v", summary.Sources, err)
				}
			}
			idx := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
			defer idx.Close()
			<-idx.Done()
			if !tt.xml && tt.modules == 0 {
				if idx.Ready() || !errors.Is(idx.BuildError(), ErrUnrecognizedDump) {
					t.Fatalf("unrecognized selection: ready=%v err=%v", idx.Ready(), idx.BuildError())
				}
				return
			}
			if !idx.Ready() || idx.BuildError() != nil || idx.ModuleCount() != tt.modules {
				t.Fatalf("ready=%v count=%d err=%v", idx.Ready(), idx.ModuleCount(), idx.BuildError())
			}
			if got := idx.DumpSource(); got.Root != dir || got.XML != tt.xml || got.Marker != tt.marker || got.Modified != probe.Modified {
				t.Fatalf("opened source = %+v, inspected = %+v", got, probe)
			}
		})
	}
}

func TestSelectedDumpFormProbeKeepsSixteenMiBLimit(t *testing.T) {
	const form = "<Form/>"
	const limit = 16 << 20
	chunk := "<!--" + strings.Repeat("x", 1017) + "-->"
	atLimit := form + strings.Repeat(chunk, (limit-len(form))/len(chunk))
	atLimit += strings.Repeat(" ", limit-len(atLimit))
	for _, tt := range []struct {
		name, xml    string
		anotherForm  bool
		wantAccepted bool
	}{
		{name: "exact boundary", xml: atLimit, wantAccepted: true},
		{name: "one byte over", xml: atLimit + " "},
		{name: "other form confirms scope", xml: atLimit + " ", anotherForm: true, wantAccepted: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, "Catalogs/Example/Forms/A/Ext/Form.xml", tt.xml)
			if tt.anotherForm {
				mkBSLFile(t, dir, "Catalogs/Example/Forms/B/Ext/Form.xml", form)
			}
			opts := IndexOptions{}
			prepared, err := opts.PrepareDumpCache(t.Context(), dir, cache, false, nil)
			if tt.wantAccepted {
				if err != nil || !prepared.Source.XML || prepared.Modules != 0 || prepared.Source.Marker != "" {
					t.Fatalf("cache preparation=%+v err=%v, want recognition from form XML", prepared, err)
				}
			} else if !errors.Is(err, ErrUnrecognizedDump) {
				t.Fatalf("cache preparation=%+v err=%v, want an unrecognized dump", prepared, err)
			}

			// A separate cache exercises selected open independently of preparation.
			idx := opts.OpenSelectedDump(t.Context(), dir, t.TempDir(), nil)
			defer idx.Close()
			<-idx.Done()
			if idx.Ready() != tt.wantAccepted {
				t.Fatalf("selected open: ready=%v err=%v, want ready=%v", idx.Ready(), idx.BuildError(), tt.wantAccepted)
			}
			if tt.wantAccepted {
				if source := idx.DumpSource(); !source.XML || source.Marker != "" || idx.ModuleCount() != 0 {
					t.Fatalf("selected open recognized something other than form XML: %+v", source)
				}
			} else if !errors.Is(idx.BuildError(), ErrUnrecognizedDump) {
				t.Fatalf("selected open: got %v, want an unrecognized dump", idx.BuildError())
			}
		})
	}
}

func TestPrepareDumpCacheTracksProgressAndRealReplacement(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	opts, err := NewIndexOptions(3)
	if err != nil {
		t.Fatal(err)
	}
	const modules = 190
	for i := range modules {
		mkBSLFile(t, dir, fmt.Sprintf("CommonModules/Module%d/Ext/Module.bsl", i),
			strings.Repeat("Процедура Проверка()\n// маркерПоиска\nКонецПроцедуры\n", 12))
	}

	progress := &IndexProgress{}
	type result struct {
		rep CachePreparation
		err error
	}
	ch := make(chan result, 1)
	go func() {
		rep, err := opts.PrepareDumpCache(t.Context(), dir, cache, false, progress)
		ch <- result{rep, err}
	}()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	var intermediate bool
	var prepared result
observe:
	for {
		select {
		case prepared = <-ch:
			break observe
		case <-tick.C:
			s := progress.Snapshot()
			if s.Phase == IndexBuilding {
				if s.Total != modules || s.Processed > modules {
					t.Fatalf("bad progress during build: %+v", s)
				}
				intermediate = intermediate || s.Processed > 0 && s.Processed < modules
			}
		case <-timeout.C:
			t.Fatal("cache preparation did not finish")
		}
	}
	if got := prepared.rep; prepared.err != nil || got.Disposition != CacheBuilt || got.Modules != modules || !intermediate {
		t.Fatalf("prepared = %+v, error = %v, intermediate = %v", got, prepared.err, intermediate)
	}
	coldPath := prepared.rep.CachePath
	if !strings.HasSuffix(coldPath, "-deep-3") {
		t.Fatalf("wrong cache identity: %s", coldPath)
	}
	warm, err := opts.PrepareDumpCache(t.Context(), dir, cache, false, nil)
	if err != nil || warm.Disposition != CacheReused || warm.CachePath != coldPath {
		t.Fatalf("warm prepare = %+v, error = %v", warm, err)
	}

	idx, err := opts.OpenServeIndex(t.Context(), dir, cache, false)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			idx.Close()
		}
	}()
	<-idx.Done()
	if idx.BuildError() != nil || !idx.Ready() {
		t.Fatalf("CLI warm open: ready=%v err=%v", idx.Ready(), idx.BuildError())
	}
	sig, err := opts.GenSig(dir)
	if err != nil {
		t.Fatal(err)
	}
	gen := generationDir(coldPath, sig)
	sentinel := filepath.Join(gen, "test-held-copy")
	if err := os.WriteFile(sentinel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := opts.PrepareDumpCache(t.Context(), dir, cache, true, nil)
	if err != nil || held.Disposition != CacheKept || held.Modules != modules {
		t.Fatalf("held force = %+v, error = %v", held, err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("held copy missing: %v", err)
	}
	matches, _, err := idx.Search(SearchParams{Query: "маркерПоиска", Mode: SearchModeSmart, Limit: 5})
	if err != nil || len(matches) == 0 {
		t.Fatalf("CLI warm search: matches=%d err=%v", len(matches), err)
	}
	closed = true
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		forced, err := opts.PrepareDumpCache(t.Context(), dir, cache, true, nil)
		if err != nil || forced.Disposition != CacheBuilt || forced.Modules != modules {
			t.Fatalf("force %d = %+v, error = %v", i, forced, err)
		}
		if _, err := os.Stat(sentinel); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old generation survived force %d: %v", i, err)
		}
		if err := os.WriteFile(sentinel, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrepareDumpCacheCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := (IndexOptions{}).PrepareDumpCache(ctx, t.TempDir(), t.TempDir(), false, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preparation: %v", err)
	}
}

func TestFailedForcedStagePreservesPreviousGeneration(t *testing.T) {
	folder, cache := t.TempDir(), t.TempDir()
	dir := filepath.Join(folder, "dump")
	mkBSLFile(t, dir, "CommonModules/Module/Ext/Module.bsl", "Процедура Проверка()\n// маркерПоиска\nКонецПроцедуры")
	opts := IndexOptions{}
	input, err := opts.observeGeneration(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := BuildGeneration(dir, cache, input.sig); err != nil {
		t.Fatal(err)
	}
	cpath, err := opts.CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	ready := readySentinelPath(generationDir(cpath, input.sig))
	before, err := os.Stat(ready)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate the selected folder becoming unavailable after signature capture.
	moved := filepath.Join(folder, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.forceRebuildGeneration(dir, cpath, input, noClaim); err == nil {
		t.Fatal("wanted a staged build failure")
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(ready)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("previous READY was lost: %v", err)
	}
	idx := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
	defer idx.Close()
	<-idx.Done()
	matches, _, err := idx.Search(SearchParams{Query: "маркерПоиска", Mode: SearchModeSmart, Limit: 5})
	if err != nil || len(matches) == 0 {
		t.Fatalf("previous index: matches=%d err=%v", len(matches), err)
	}
}

func TestPrepareDumpCacheReportsLegacyMigrationOutcome(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed_%t", changed), func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			module := "CommonModules/Source/Ext/Module.bsl"
			mkBSLFile(t, dir, module, "// ИсходныйМаркер\n")
			if err := BuildCache(dir, cache, false); err != nil {
				t.Fatal(err)
			}
			cpath, err := CacheDir(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			if len(cacheShardDirs(cpath)) == 0 || GenerationReady(dir, cache, mustGenSig(t, dir)) {
				t.Fatal("expected a legacy flat cache before preparation")
			}
			want := CacheReused
			if changed {
				mkBSLFile(t, dir, module, "// ОбновлённыйМаркерДляПроверки\n")
				want = CacheBuilt
			}
			rep, err := (IndexOptions{}).PrepareDumpCache(t.Context(), dir, cache, false, nil)
			if err != nil || rep.Disposition != want || rep.Modules != 1 {
				t.Fatalf("preparation = %+v, error = %v, want %q", rep, err, want)
			}
		})
	}
}

func TestSelectedSourceRejectsReplacementAfterInspection(t *testing.T) {
	parent, cache := t.TempDir(), t.TempDir()
	dir := filepath.Join(parent, "dump")
	mkBSLFile(t, dir, "ConfigDumpInfo.xml", "<ConfigDumpInfo/>")
	opts := IndexOptions{}
	probe, err := opts.inspectDumpSource(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.root.Close()
	if !probe.source.XML {
		t.Fatal("original XML source was not recognized")
	}
	if err := os.Rename(dir, filepath.Join(parent, "previous")); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, windowsSharingViolation) {
			t.Skipf("Windows does not let the inspected folder be replaced while it is open: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gen, err := opts.prepareServeGeneration(t.Context(), dir, cache, false, nil, probe, false)
	if gen != nil || !errors.Is(err, ErrDumpSourceChanged) {
		gen.Release()
		t.Fatalf("source replacement prepared generation = %q, err = %v", gen.Gensig(), err)
	}
	empty := opts.NewServePlaceholder(dir)
	empty.buildLoadedShards("", false, nil, true, probe)
	close(empty.done)
	defer empty.Close()
	if empty.Ready() || !errors.Is(empty.BuildError(), ErrDumpSourceChanged) {
		t.Fatalf("in-memory replacement ready=%v, err=%v", empty.Ready(), empty.BuildError())
	}
}

func TestPrepareAndReloadRejectIncompleteGeneration(t *testing.T) {
	if runtime.NumCPU() < 2 {
		t.Skip("the production sharder needs two CPUs for a two-shard fixture")
	}
	opts := IndexOptions{}
	dir, cache := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Original/Ext/Module.bsl", "Процедура Проверка()\n// маркерПоиска\nКонецПроцедуры")
	active := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
	defer active.Close()
	<-active.Done()
	if !active.Ready() || active.ModuleCount() != 1 {
		t.Fatalf("original index: ready=%v modules=%d error=%v", active.Ready(), active.ModuleCount(), active.BuildError())
	}

	for i := range 3999 {
		mkBSLFile(t, dir, fmt.Sprintf("CommonModules/Module%d/Ext/Module.bsl", i), "Процедура Проверка()\nКонецПроцедуры")
	}
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatal(err)
	}
	cpath, err := opts.CacheDir(dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	genDir := generationDir(cpath, sig)
	shards := cacheShardDirs(genDir)
	if len(shards) != 2 {
		t.Fatalf("got %d shards, need exactly two", len(shards))
	}
	if err := validateStagedGeneration(dir, genDir, true); err != nil {
		t.Fatalf("complete generation rejected: %v", err)
	}
	if err := os.RemoveAll(shards[1]); err != nil {
		t.Fatal(err)
	}
	if err := validateStagedGeneration(dir, genDir, true); err == nil {
		t.Fatal("an incomplete staged candidate passed validation")
	}
	if rep, err := opts.PrepareDumpCache(t.Context(), dir, cache, false, nil); err == nil {
		t.Fatalf("incomplete cache preparation accepted: %+v", rep)
	}
	if rep, err := active.Reload(); err == nil || rep.Changed {
		t.Fatalf("incomplete reload accepted: %+v, error = %v", rep, err)
	}
	matches, _, err := active.Search(SearchParams{Query: "маркерПоиска", Mode: SearchModeSmart, Limit: 5})
	if err != nil || len(matches) == 0 || active.ModuleCount() != 1 {
		t.Fatalf("previous index lost: matches=%d modules=%d err=%v", len(matches), active.ModuleCount(), err)
	}
}

type indexCancellationHandler struct {
	slog.Handler
	event  string
	cancel context.CancelFunc
}

func (h indexCancellationHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == h.event {
		h.cancel()
	}
	return h.Handler.Handle(ctx, record)
}

func TestPrepareDumpCacheCancellationAtPublication(t *testing.T) {
	for _, tt := range []struct {
		event     string
		published bool
	}{
		{event: "Building index"},
		{event: "Built and adopted index generation", published: true},
	} {
		t.Run(tt.event, func(t *testing.T) {
			opts := IndexOptions{}
			dir, cache := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Source/Ext/Module.bsl", "// маркерПоиска\n")
			first, err := opts.PrepareDumpCache(t.Context(), dir, cache, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			genDir := generationDir(first.CachePath, mustGenSig(t, dir))
			old, err := generationReadyInfo(genDir)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			logger := slog.Default()
			slog.SetDefault(slog.New(indexCancellationHandler{Handler: slog.NewTextHandler(io.Discard, nil), event: tt.event, cancel: cancel}))
			defer slog.SetDefault(logger)

			rep, err := opts.PrepareDumpCache(ctx, dir, cache, true, nil)
			if ctx.Err() == nil {
				t.Fatal("the test did not cancel during the requested phase")
			}
			if tt.published {
				if err != nil || rep.Disposition != CacheBuilt || rep.Modules != 1 {
					t.Fatalf("published result lost on cancellation: preparation = %+v, error = %v", rep, err)
				}
			} else if !errors.Is(err, context.Canceled) || rep.Disposition != "" {
				t.Fatalf("canceled force = %+v, error = %v", rep, err)
			}
			current, err := generationReadyInfo(genDir)
			if err != nil || os.SameFile(old, current) == tt.published {
				t.Fatalf("unexpected previous generation state after cancellation: %v", err)
			}
		})
	}
}

// indexBuildHandler runs act at the start of every index build.
type indexBuildHandler struct {
	slog.Handler
	act func()
}

func (h indexBuildHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "Building index" {
		h.act()
	}
	return h.Handler.Handle(ctx, record)
}

func TestFirstServeBuildRetriesSoonAfterSourceMoves(t *testing.T) {
	const rel = "CommonModules/Source/Ext/Module.bsl"
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 32 * time.Second, ServeRefreshInterval, ServeRefreshInterval}
	dir, cache := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, rel, "// маркерПоиска\n")
	synctest.Test(t, func(t *testing.T) {
		var starts []time.Time
		logger := slog.Default()
		slog.SetDefault(slog.New(indexBuildHandler{Handler: slog.NewTextHandler(io.Discard, nil), act: func() {
			starts = append(starts, time.Now())
			if len(starts) <= len(want) {
				mkBSLFile(t, dir, rel, "// маркерПоиска"+strings.Repeat("\n", len(starts)+1))
			}
		}}))
		defer slog.SetDefault(logger)

		gen, err := (IndexOptions{}).prepareOpen(t.Context(), dir, cache, false, nil, serveSource)
		defer gen.Release()
		if err != nil {
			t.Fatal(err)
		}
		var pauses []time.Duration
		for i := range len(starts) - 1 {
			pauses = append(pauses, starts[i+1].Sub(starts[i]))
		}
		if !slices.Equal(pauses, want) {
			t.Errorf("pauses before the next build = %v, want %v", pauses, want)
		}
	})
}

func TestSelectedEmptyReloadRevalidatesSupportedXML(t *testing.T) {
	for name, content := range map[string]string{
		"Configuration.xml":                     "<Configuration><Properties><Name>Проверка</Name></Properties></Configuration>",
		"Catalogs/Good/Forms/Item/Ext/Form.xml": "<Form><ChildItems><InputField name=\"Quantity\" id=\"1\"/></ChildItems></Form>",
		"Subsystems/Warehouse.xml":              "<MetaDataObject><Subsystem><Properties><Name>Warehouse</Name></Properties></Subsystem></MetaDataObject>",
	} {
		t.Run(name, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, name, content)
			idx := (IndexOptions{}).OpenSelectedDump(t.Context(), dir, cache, nil)
			defer idx.Close()
			<-idx.Done()
			if !idx.Ready() || idx.ModuleCount() != 0 {
				t.Fatalf("opening empty selected XML: %v", idx.BuildError())
			}
			if rep, err := idx.Reload(); err != nil || rep.Changed {
				t.Fatalf("valid XML reload: %+v %v", rep, err)
			}
			cpath, err := CacheDir(dir, cache)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(cpath, "dump.json")
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
				t.Fatal(err)
			}
			rep, err := idx.Reload()
			if !errors.Is(err, ErrUnrecognizedDump) || rep.Changed {
				t.Fatalf("unrecognized XML reload: %+v %v", rep, err)
			}
			after, err := os.Stat(path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("failed XML reload replaced successful cache metadata: %v", err)
			}
		})
	}
}

func TestSelectedFlatDamageRecovery(t *testing.T) {
	for _, suffix := range []string{"root.bolt", ".zap"} {
		t.Run(suffix, func(t *testing.T) {
			dir, cache, cpath, _ := flatZapFixture(t)
			damageShardFiles(t, cpath, suffix, func(raw []byte) []byte {
				if suffix == ".zap" {
					return breakSegmentFooter(truncateFile(raw))
				}
				return truncateFile(raw)
			})
			shards := cacheShardDirs(cpath)
			before := snapshotShardTree(t, shards)
			manifest := readFlatFixtureFile(t, manifestPath(cpath))
			sig := mustGenSig(t, dir)
			opts := IndexOptions{}
			const neighborModule = "CommonModules/Neighbor/Ext/Module.bsl"
			mkBSLFile(t, dir, neighborModule, "// neighborflatsegment\n")
			neighborSig := mustGenSig(t, dir)
			if neighborSig == sig {
				t.Fatal("neighbor must have a different signature in the same cache")
			}
			if err := BuildGeneration(dir, cache, neighborSig); err != nil {
				t.Fatal(err)
			}
			neighbor, err := opts.OpenGenerationReadOnly(dir, cache, neighborSig)
			if err != nil {
				t.Fatal(err)
			}
			defer neighbor.Close()
			<-neighbor.Done()
			neighborDir := generationDir(cpath, neighborSig)
			neighborBefore, err := generationReadyInfo(neighborDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(dir, neighborModule)); err != nil {
				t.Fatal(err)
			}
			if mustGenSig(t, dir) != sig {
				t.Fatal("restoring the selected dump must restore its original signature")
			}
			for range 2 {
				idx := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
				<-idx.Done()
				err := idx.BuildError()
				ready := idx.Ready()
				if closeErr := idx.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
				if ready || GenerationReady(dir, cache, sig) {
					t.Fatal("ordinary open published or served a replacement")
				}
				requireReindexAdvice(t, err)
				if !errors.Is(err, errDamagedShard) || (suffix == "root.bolt" && !errors.Is(err, errTruncatedStore)) {
					t.Errorf("the original damage cause was lost: %v", err)
				}
				requireIntactFlat(t, cpath, shards, before, manifest)
				var classified *RecoverableFlatCacheError
				if !errors.As(err, &classified) || classified.FlatCacheShard() != 0 {
					t.Error("ordinary open did not expose the damaged flat shard through its error chain")
				}
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			logger := slog.Default()
			slog.SetDefault(slog.New(indexCancellationHandler{Handler: slog.NewTextHandler(io.Discard, nil), event: "Building index", cancel: cancel}))
			canceled := opts.RecoverSelectedDump(ctx, dir, cache, nil)
			<-canceled.Done()
			slog.SetDefault(logger)
			defer canceled.Close()
			if ctx.Err() == nil || !errors.Is(canceled.BuildError(), context.Canceled) || canceled.Ready() || GenerationReady(dir, cache, sig) {
				t.Fatalf("cancellation before publication: %v", canceled.BuildError())
			}
			requireIntactFlat(t, cpath, shards, before, manifest)

			recovered := opts.RecoverSelectedDump(t.Context(), dir, cache, nil)
			defer recovered.Close()
			<-recovered.Done()
			if !recovered.Ready() || !GenerationReady(dir, cache, sig) {
				t.Fatalf("explicit recovery: %v", recovered.BuildError())
			}
			requireModuleHits(t, recovered, "witnessflatsegment", "", "", map[string]string{
				"ОбщийМодуль.Witness.Модуль": "// witnessflatsegment\n",
			})
			requireIntactFlat(t, cpath, shards, before, manifest)
			neighborAfter, err := generationReadyInfo(neighborDir)
			if err != nil || !os.SameFile(neighborBefore, neighborAfter) || !neighbor.Ready() {
				t.Fatalf("neighbor generation or reader lost: %v", err)
			}
			requireModuleHits(t, neighbor, "witnessflatsegment", "", "", map[string]string{
				"ОбщийМодуль.Witness.Модуль": "// witnessflatsegment\n",
			})

			ready, err := generationReadyInfo(generationDir(cpath, sig))
			if err != nil {
				t.Fatal(err)
			}
			reopened := opts.RecoverSelectedDump(t.Context(), dir, cache, nil)
			defer reopened.Close()
			<-reopened.Done()
			currentReady, err := generationReadyInfo(generationDir(cpath, sig))
			if err != nil || !os.SameFile(ready, currentReady) || !reopened.Ready() {
				t.Fatalf("recovery replaced a READY generation or could not open it: %v, %v", err, reopened.BuildError())
			}
			requireIntactFlat(t, cpath, shards, before, manifest)
		})
	}
}

func TestRecoverSelectedDumpDoesNotAdoptRepairedFlat(t *testing.T) {
	dir, cache, cpath, segment := flatZapFixture(t)
	stock := readFlatFixtureFile(t, segment)
	if err := os.WriteFile(segment, breakSegmentFooter(slices.Clone(stock)), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := IndexOptions{}
	failed := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
	defer failed.Close()
	<-failed.Done()
	var classified *RecoverableFlatCacheError
	if !errors.As(failed.BuildError(), &classified) {
		t.Fatalf("initial damage not confirmed: %v", failed.BuildError())
	}
	if err := os.WriteFile(segment, stock, 0o600); err != nil {
		t.Fatal(err)
	}
	shards := cacheShardDirs(cpath)
	before := snapshotShardTree(t, shards)
	manifest := readFlatFixtureFile(t, manifestPath(cpath))
	recovery := opts.RecoverSelectedDump(t.Context(), dir, cache, nil)
	defer recovery.Close()
	<-recovery.Done()
	if err := recovery.BuildError(); err == nil || errors.As(err, &classified) || recovery.Ready() || GenerationReady(dir, cache, mustGenSig(t, dir)) {
		t.Fatalf("recovery used expired evidence: %v", err)
	}
	requireIntactFlat(t, cpath, shards, before, manifest)
	opened := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
	defer opened.Close()
	<-opened.Done()
	if !opened.Ready() {
		t.Fatalf("ordinary open of the repaired cache: %v", opened.BuildError())
	}
}

func TestRecoverSelectedDumpDoesNotReplaceDamagedReady(t *testing.T) {
	dir, cache, cpath, _ := flatZapFixture(t)
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cache, sig); err != nil {
		t.Fatal(err)
	}
	genDir := generationDir(cpath, sig)
	damageShardFiles(t, genDir, "root.bolt", truncateFile)
	ready, err := generationReadyInfo(genDir)
	if err != nil {
		t.Fatal(err)
	}
	shards := cacheShardDirs(cpath)
	before := snapshotShardTree(t, shards)
	manifest := readFlatFixtureFile(t, manifestPath(cpath))
	opts := IndexOptions{}
	for _, open := range []func(context.Context, string, string, *IndexProgress) *Index{opts.OpenSelectedDump, opts.RecoverSelectedDump} {
		idx := open(t.Context(), dir, cache, nil)
		<-idx.Done()
		err := idx.BuildError()
		var classified *RecoverableFlatCacheError
		if err == nil || errors.As(err, &classified) || idx.Ready() {
			t.Errorf("READY damage was classified as recoverable flat damage: %v", err)
		}
		requireReindexAdvice(t, err)
		if err := idx.Close(); err != nil {
			t.Fatal(err)
		}
	}
	current, err := generationReadyInfo(genDir)
	if err != nil || !os.SameFile(ready, current) {
		t.Fatalf("existing READY was replaced: %v", err)
	}
	requireIntactFlat(t, cpath, shards, before, manifest)
}

func TestRecoverSelectedDumpKeepsConcurrentReady(t *testing.T) {
	dir, cache, cpath, _ := flatZapFixture(t)
	damageShardFiles(t, cpath, "root.bolt", truncateFile)
	shards := cacheShardDirs(cpath)
	before := snapshotShardTree(t, shards)
	manifest := readFlatFixtureFile(t, manifestPath(cpath))
	sig := mustGenSig(t, dir)
	genDir := generationDir(cpath, sig)
	var started atomic.Bool
	var winner os.FileInfo
	var winnerErr error
	logger := slog.Default()
	slog.SetDefault(slog.New(indexBuildHandler{Handler: slog.NewTextHandler(io.Discard, nil), act: func() {
		if !started.CompareAndSwap(false, true) {
			return
		}
		winnerErr = BuildGeneration(dir, cache, sig)
		if winnerErr == nil {
			winner, winnerErr = generationReadyInfo(genDir)
		}
	}}))
	defer slog.SetDefault(logger)
	recovered := (IndexOptions{}).RecoverSelectedDump(t.Context(), dir, cache, nil)
	defer recovered.Close()
	<-recovered.Done()
	if !started.Load() || winnerErr != nil || winner == nil {
		t.Fatalf("competing builder did not publish READY during recovery: %v", winnerErr)
	}
	current, err := generationReadyInfo(genDir)
	if err != nil || !os.SameFile(winner, current) || !recovered.Ready() {
		t.Fatalf("winner was replaced or was not opened: %v, %v", err, recovered.BuildError())
	}
	requireIntactFlat(t, cpath, shards, before, manifest)
}

func TestRecoverSelectedDumpRequiresDiskCache(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Witness/Ext/Module.bsl", "// diskcachewitness\n")
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(key, "")
	}
	opts := IndexOptions{}
	if _, err := opts.CacheDir(dir, ""); err == nil {
		t.Fatal("fixture did not make cache resolution fail")
	}
	recovery := opts.RecoverSelectedDump(t.Context(), dir, "", nil)
	defer recovery.Close()
	<-recovery.Done()
	if recovery.BuildError() == nil || recovery.Ready() {
		t.Fatal("recovery fell back to an in-memory index")
	}
	ordinary := opts.OpenSelectedDump(t.Context(), dir, "", nil)
	defer ordinary.Close()
	<-ordinary.Done()
	if !ordinary.Ready() {
		t.Fatalf("ordinary in-memory fallback: %v", ordinary.BuildError())
	}
}
