package dump

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const refreshMarker = "AutonomousRefreshMarker"

func refreshFixture(t *testing.T) (*Index, string, string) {
	t.Helper()
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Original/Ext/Module.bsl", "Процедура OriginalMarker() Экспорт\nКонецПроцедуры\n")
	return openReloadableIndex(t, dir, cacheDir), dir, cacheDir
}

func refreshSearch(t *testing.T, idx *Index, mode SearchMode, total int, freshness SearchFreshness) SearchSelection {
	t.Helper()
	_, stats, selected, err := idx.SearchWithSelection(SearchParams{Query: refreshMarker, Mode: mode})
	if err != nil || stats.Total != total || selected.Freshness() != freshness {
		t.Fatalf("%s search total=%d freshness=%v error=%v; want total=%d freshness=%v",
			mode, stats.Total, selected.Freshness(), err, total, freshness)
	}
	return selected
}

func requireCheckTime(t *testing.T, selected SearchSelection, after, before time.Time) time.Time {
	t.Helper()
	if _, ok := selected.CheckAge(); !ok || selected.checkedAt == nil || selected.checkedAt.Before(after) || selected.checkedAt.After(before) {
		t.Fatalf("selection check time %v outside [%v, %v]", selected.checkedAt, after, before)
	}
	return *selected.checkedAt
}

func waitRefreshTest[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-time.After(15 * time.Second):
		t.Fatal("index operation did not complete")
		var zero T
		return zero
	}
}

func holdRefreshObservation(t *testing.T, idx *Index) (release func(), done <-chan struct{}) {
	t.Helper()
	sampled, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(resume) }) }
	t.Cleanup(func() {
		release()
		waitRefreshTest(t, finished)
	})
	go func() {
		defer close(finished)
		idx.refreshOnce(t.Context(), func(ctx context.Context, dir string) (generationInput, error) {
			input, err := idx.options.observeGenerationContext(ctx, dir)
			close(sampled)
			<-resume
			return input, err
		})
	}()
	waitRefreshTest(t, sampled)
	return release, finished
}

func TestRefreshSelectedDumpUpdatesSourceAndCheckTime(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "ConfigDumpInfo.xml", "<ConfigDumpInfo/>")
	mkBSLFile(t, dir, "CommonModules/Original/Ext/Module.bsl", "// OriginalMarker\n")
	opts := IndexOptions{}
	idx := opts.OpenSelectedDump(t.Context(), dir, cache, nil)
	defer idx.Close()
	<-idx.Done()
	if !idx.Ready() || !idx.DumpSource().XML {
		t.Fatalf("selected source did not open: %v", idx.BuildError())
	}
	sig := idx.gensig
	marker := filepath.Join(dir, "ConfigDumpInfo.xml")
	mtime := idx.DumpSource().Modified.Add(time.Second)
	if err := os.Chtimes(marker, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	idx.refreshOnce(t.Context(), opts.observeGenerationContext)
	if idx.gensig != sig || !idx.DumpSource().Modified.Equal(mtime) {
		t.Fatalf("background check did not refresh the source marker on the same generation: %v", idx.DumpSource().Modified)
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), start, time.Now())

	mkBSLFile(t, dir, "CommonModules/New/Ext/Module.bsl", "// "+refreshMarker+"\n")
	start = time.Now()
	idx.refreshOnce(t.Context(), opts.observeGenerationContext)
	if idx.gensig == sig || !idx.DumpSource().Modified.Equal(mtime) {
		t.Fatal("background refresh did not attach the new generation of the selected source")
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 1, SearchCurrent), start, time.Now())
}

func TestRefreshNoOpKeepsSelectionAndFencesOldObservation(t *testing.T) {
	idx, dir, _ := refreshFixture(t)
	smart := refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent)
	exact := refreshSearch(t, idx, SearchModeExact, 0, SearchCurrent)
	regex := refreshSearch(t, idx, SearchModeRegex, 0, SearchCurrent)
	for _, selected := range []SearchSelection{smart, exact, regex} {
		if _, known := selected.CheckAge(); known {
			t.Fatal("an arbitrary signature open was treated as a fresh source check")
		}
	}
	manualStart := time.Now()

	temp := "CommonModules/Temporary/Ext/Module.bsl"
	mkBSLFile(t, dir, temp, "// transient export\n")
	release, done := holdRefreshObservation(t, idx)
	if err := os.Remove(filepath.Join(dir, temp)); err != nil {
		t.Fatal(err)
	}
	if rep, err := idx.Reload(); err != nil || rep.Changed {
		t.Fatalf("manual no-op: %+v, %v", rep, err)
	}
	manualCheck := requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), manualStart, time.Now())
	release()
	waitRefreshTest(t, done)
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), manualCheck, manualCheck)
	probeStart := time.Now()
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	probeCheck := requireCheckTime(t, refreshSearch(t, idx, SearchModeRegex, 0, SearchCurrent), probeStart, time.Now())
	for _, mode := range []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex} {
		requireCheckTime(t, refreshSearch(t, idx, mode, 0, SearchCurrent), probeCheck, probeCheck)
	}
	if _, known := smart.CheckAge(); known {
		t.Fatal("old selection gained a later check time")
	}

	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	for _, selected := range []SearchSelection{smart, exact, regex} {
		if got := selected.Freshness(); got != SearchRetired {
			t.Errorf("delayed A result freshness=%v; want retired after the real swap", got)
		}
	}
	for _, mode := range []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex} {
		requireCheckTime(t, refreshSearch(t, idx, mode, 1, SearchCurrent), probeCheck, time.Now())
	}
}

func TestRefreshRejectsOldObservationAcrossReturningSignature(t *testing.T) {
	idx, dir, _ := refreshFixture(t)
	start := idx.gensig
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	oldSelection := refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent)
	oldCheck := requireCheckTime(t, oldSelection, time.Time{}, time.Now())
	added := "CommonModules/Added/Ext/Module.bsl"
	mkBSLFile(t, dir, added, "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	release, done := holdRefreshObservation(t, idx)
	if report, err := idx.Reload(); err != nil || !report.Changed {
		t.Fatalf("manual A to B: %+v, %v", report, err)
	}
	if err := os.Remove(filepath.Join(dir, added)); err != nil {
		t.Fatal(err)
	}
	returnStart := time.Now()
	if report, err := idx.Reload(); err != nil || !report.Changed || report.SigAfter != start {
		t.Fatalf("manual B to A: %+v, %v", report, err)
	}
	release()
	waitRefreshTest(t, done)
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), returnStart, time.Now())
	if oldSelection.Freshness() != SearchRetired {
		t.Fatal("returning signature revived a retired attachment")
	}
	requireCheckTime(t, oldSelection, oldCheck, oldCheck)
}

func holdReloadBuild(t *testing.T, hold func(*readerRegistration, error)) {
	t.Helper()
	original := reloadBuildGeneration
	t.Cleanup(func() { reloadBuildGeneration = original })
	reloadBuildGeneration = func(opts IndexOptions, dir, cpath string, input generationInput, seed string) (*readerRegistration, generationBuildKind, error) {
		reg, kind, err := original(opts, dir, cpath, input, seed)
		hold(reg, err)
		return reg, kind, err
	}
}

func waitForReloadJoin(t *testing.T, idx *Index) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		idx.reloadState.Lock()
		joined := idx.automaticReload != nil && idx.automaticReload.joined
		idx.reloadState.Unlock()
		if joined {
			return
		}
		select {
		case <-deadline:
			t.Fatal("manual reload did not join the background activation")
		case <-ticker.C:
		}
	}
}

func TestRefreshSharesBuildWithManualAndAllowsWaiterCancellation(t *testing.T) {
	idx, dir, _ := refreshFixture(t)
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")

	held, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	calls := 0
	holdReloadBuild(t, func(*readerRegistration, error) {
		calls++
		if calls == 1 {
			close(held)
			<-release
		}
	})
	t.Cleanup(func() {
		unblock()
		waitRefreshTest(t, completed)
	})
	go func() {
		defer close(completed)
		idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	}()
	waitRefreshTest(t, held)
	refreshSearch(t, idx, SearchModeSmart, 0, SearchRefreshing)
	_, _, unchanged, _ := idx.SearchWithSelection(SearchParams{Query: "OriginalMarker"})
	if unchanged.Freshness() != SearchRefreshing {
		t.Fatal("a positive result did not carry the refreshing state")
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelled := make(chan error, 1)
	go func() {
		_, err := idx.ReloadContext(ctx)
		cancelled <- err
	}()
	waitForReloadJoin(t, idx)
	if _, err := idx.Reload(); !errors.Is(err, ErrReloadInProgress) {
		t.Fatalf("second manual caller: %v", err)
	}
	cancel()
	if err := waitRefreshTest(t, cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled manual waiter: %v", err)
	}

	manual := make(chan error, 1)
	manualStart := time.Now()
	go func() {
		rep, err := idx.ReloadContext(t.Context())
		if err == nil && (!rep.Changed || !rep.Rebuilt) {
			err = errors.New("shared refresh did not report the completed build")
		}
		manual <- err
	}()
	waitForReloadJoin(t, idx)
	unblock()
	waitRefreshTest(t, completed)
	if err := waitRefreshTest(t, manual); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("built the same target %d times", calls)
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeExact, 1, SearchCurrent), manualStart, time.Now())
}

func TestRefreshManualUsesNormalPolicyAfterAutomaticClaimRefusal(t *testing.T) {
	idx, dir, cacheDir := refreshFixture(t)
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	target := serveFrozenPrepared(t, dir, cacheDir)
	targetDir := serveClaimGenDir(t, dir, cacheDir, target)
	// Deny candidate registration while leaving its sealed shards usable.
	freezeTree(t, targetDir)
	serveFrozenClaimRefused(t, targetDir)

	held, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	calls := 0
	holdReloadBuild(t, func(reg *readerRegistration, err error) {
		calls++
		if calls == 1 {
			if err != nil || reg == nil || !reg.claimless {
				t.Error("did not reach the claimless READY target")
			}
			close(held)
			<-release
		}
	})
	t.Cleanup(func() {
		unblock()
		waitRefreshTest(t, completed)
	})
	go func() {
		defer close(completed)
		idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	}()
	waitRefreshTest(t, held)
	if idx.UnprotectedReason() != "" {
		t.Fatal("protected A was already degraded")
	}
	refreshSearch(t, idx, SearchModeSmart, 0, SearchRefreshing)

	manual := make(chan error, 1)
	go func() {
		rep, err := idx.ReloadContext(t.Context())
		if err == nil && (!rep.Changed || rep.Rebuilt || rep.SigAfter != target) {
			err = errors.New("manual reload did not reuse the existing READY target")
		}
		manual <- err
	}()
	waitForReloadJoin(t, idx)
	unblock()
	waitRefreshTest(t, completed)
	if err := waitRefreshTest(t, manual); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || idx.UnprotectedReason() == "" {
		t.Fatalf("want two claim attempts and a manual protection notice, got %d attempts", calls)
	}
	refreshSearch(t, idx, SearchModeSmart, 1, SearchCurrent)
}

func holdGenerationSourceCheck(t *testing.T, dir string) (held <-chan struct{}, release func()) {
	t.Helper()
	entered, proceed := make(chan struct{}), make(chan struct{})
	original := observeGenerationForVerification
	release = sync.OnceFunc(func() { close(proceed) })
	var gate sync.Once
	observeGenerationForVerification = func(opts IndexOptions, ctx context.Context, path string) (generationInput, error) {
		if path == dir {
			gate.Do(func() {
				close(entered)
				<-proceed
			})
		}
		return original(opts, ctx, path)
	}
	t.Cleanup(func() {
		release()
		observeGenerationForVerification = original
	})
	return entered, release
}

func TestRefreshDoesNotPublishGenerationWhenExportMovesDuringBuild(t *testing.T) {
	idx, dir, cacheDir := refreshFixture(t)
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	previousCheck := requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), time.Time{}, time.Now())
	module := "CommonModules/Added/Ext/Module.bsl"
	mkBSLFile(t, dir, module, "// B version while exporting\n")
	before := mustGenSig(t, dir)
	held, release := holdGenerationSourceCheck(t, dir)
	finished := make(chan struct{})
	t.Cleanup(func() {
		release()
		waitRefreshTest(t, finished)
	})
	go func() {
		defer close(finished)
		idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	}()
	waitRefreshTest(t, held)
	refreshSearch(t, idx, SearchModeSmart, 0, SearchRefreshing)
	mkBSLFile(t, dir, module, "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	release()
	waitRefreshTest(t, finished)
	if GenerationReady(dir, cacheDir, before) {
		t.Fatal("published READY under the superseded source signature")
	}
	oldGen := serveClaimGenDir(t, dir, cacheDir, before)
	if _, err := os.Stat(oldGen); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("superseded generation still has a directory or claim: %v", err)
	}
	for _, ent := range mustReadRefreshDir(t, filepath.Dir(oldGen)) {
		if strings.HasPrefix(ent.Name(), buildTmpPrefix) {
			t.Fatal("private build left behind after confirmed source movement")
		}
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchStale), previousCheck, previousCheck)
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 1, SearchCurrent), previousCheck, time.Now())
}

func mustReadRefreshDir(t *testing.T, path string) []fs.DirEntry {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestRefreshKeepsKnownStateOnUnreadableOrEmptySourceAndRecovers(t *testing.T) {
	idx, dir, _ := refreshFixture(t)
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	previousCheck := requireCheckTime(t, refreshSearch(t, idx, SearchModeExact, 0, SearchCurrent), time.Time{}, time.Now())
	if err := os.RemoveAll(filepath.Join(dir, "CommonModules")); err != nil {
		t.Fatal(err)
	}
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	requireCheckTime(t, refreshSearch(t, idx, SearchModeExact, 0, SearchStale), previousCheck, previousCheck)
	if _, err := idx.Reload(); err == nil || idx.ModuleCount() != 1 {
		t.Fatal("manual reload replaced a good generation with an empty index")
	}
	moved := filepath.Join(t.TempDir(), "unavailable")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	requireCheckTime(t, refreshSearch(t, idx, SearchModeExact, 0, SearchStale), previousCheck, previousCheck)
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	mkBSLFile(t, dir, "CommonModules/Restored/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	requireCheckTime(t, refreshSearch(t, idx, SearchModeExact, 1, SearchCurrent), previousCheck, time.Now())
}

func TestRefreshServiceCadenceIsIndependentOfSearchAndJoinsOnClose(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Original/Ext/Module.bsl", "Процедура OriginalMarker() Экспорт\nКонецПроцедуры\n")
	gen, err := PrepareServeGeneration(t.Context(), dir, cacheDir, false)
	if err != nil {
		t.Fatal(err)
	}
	idx := NewServePlaceholder(dir)
	idx.FinishServeOpen(cacheDir, gen, nil)
	closeIndex := sync.OnceFunc(func() {
		if err := idx.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeIndex)
	if !idx.Ready() {
		t.Fatal(idx.BuildError())
	}

	cpath := filepath.Dir(filepath.Dir(serveClaimGenDir(t, dir, cacheDir, idx.gensig)))
	if err := os.Remove(filepath.Join(cpath, "dump.json")); err != nil {
		t.Fatal(err)
	}

	const interval = 20 * time.Millisecond
	started := make(chan time.Time, 3)
	release := make(chan struct{})
	idx.startRefresh(t.Context(), interval, func(ctx context.Context, dir string) (generationInput, error) {
		started <- time.Now()
		select {
		case <-ctx.Done():
			return generationInput{}, ctx.Err()
		case <-release:
			return idx.options.observeGenerationContext(ctx, dir)
		}
	})
	waitRefreshTest(t, started)
	for range 50 {
		refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent)
	}
	select {
	case <-started:
		t.Fatal("a search or elapsed tick admitted another probe while the first was blocked")
	case <-time.After(2 * interval):
	}
	releasedAt := time.Now()
	release <- struct{}{}
	if startedAt := waitRefreshTest(t, started); startedAt.Sub(releasedAt) < interval {
		t.Fatal("the service did not wait a full interval after its last probe")
	}
	if _, err := os.Stat(filepath.Join(cpath, "dump.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an unchanged service probe rewrote the mapping: %v", err)
	}
	closeIndex()
	select {
	case <-idx.refreshDone:
	default:
		t.Fatal("closing the index left its worker running")
	}
}

func TestColdGenerationConfirmsMovementAfterFinalSourceReadError(t *testing.T) {
	for _, changed := range []bool{false, true} {
		name := "unchanged source"
		if changed {
			name = "file disappeared during final traversal"
		}
		t.Run(name, func(t *testing.T) {
			dir, cacheDir := t.TempDir(), t.TempDir()
			module := "CommonModules/Original/Ext/Module.bsl"
			mkBSLFile(t, dir, module, "// original export\n")
			originalSignature := mustGenSig(t, dir)

			initialObserve := observeGenerationForVerification
			t.Cleanup(func() { observeGenerationForVerification = initialObserve })
			observeGenerationForVerification = func(_ IndexOptions, _ context.Context, path string) (generationInput, error) {
				target := filepath.Join(path, module)
				if changed {
					if err := os.Remove(target); err != nil {
						t.Fatal(err)
					}
					mkBSLFile(t, dir, "CommonModules/Replacement/Ext/Module.bsl",
						"Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
				}
				err := fs.ErrPermission
				if changed {
					err = fs.ErrNotExist
				}
				return generationInput{}, &fs.PathError{Op: "lstat", Path: target, Err: err}
			}
			gen, err := PrepareServeGeneration(t.Context(), dir, cacheDir, false)
			if gen != nil {
				gen.Release()
				t.Fatal("failed final source read published a generation")
			}
			if changed {
				if !errors.Is(err, ErrGenerationSourceMoved) || !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("changed source did not return retryable movement: %v", err)
				}
			} else if !errors.Is(err, fs.ErrPermission) || errors.Is(err, ErrGenerationSourceMoved) {
				t.Fatalf("ordinary source read failure was misclassified: %v", err)
			}
			if GenerationReady(dir, cacheDir, originalSignature) {
				t.Fatal("generation became READY after the failed final read")
			}
			if changed {
				observeGenerationForVerification = initialObserve
				gen, err := PrepareServeGeneration(t.Context(), dir, cacheDir, false)
				if err != nil {
					t.Fatal(err)
				}
				idx := NewServePlaceholder(dir)
				idx.FinishServeOpen(cacheDir, gen, nil)
				t.Cleanup(func() { _ = idx.Close() })
				refreshSearch(t, idx, SearchModeSmart, 1, SearchCurrent)
			}
		})
	}
}

func TestRefreshManualJoinAfterStoppingMaintenance(t *testing.T) {
	for _, reason := range []string{"maintenance", "source error", "signal", "close"} {
		t.Run(reason, func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, "CommonModules/Original/Ext/Module.bsl", "Процедура OriginalMarker() Экспорт\nКонецПроцедуры\n")
			gen, err := PrepareServeGeneration(t.Context(), dir, cache, false)
			if err != nil {
				t.Fatal(err)
			}
			idx := NewServePlaceholder(dir)
			idx.FinishServeOpen(cache, gen, nil)
			closeIndex := sync.OnceValue(idx.Close)
			t.Cleanup(func() { _ = closeIndex() })
			if !idx.Ready() {
				t.Fatal(idx.BuildError())
			}
			before := idx.gensig
			previousCheck := requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), time.Time{}, time.Now())
			mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
			target := mustGenSig(t, dir)
			original := observeGenerationForVerification
			var verifications int
			observeGenerationForVerification = func(opts IndexOptions, ctx context.Context, path string) (generationInput, error) {
				verifications++
				if reason == "source error" && verifications == 1 {
					return generationInput{}, fs.ErrPermission
				}
				return original(opts, ctx, path)
			}
			t.Cleanup(func() { observeGenerationForVerification = original })
			held, release := holdGenerationSourceCheck(t, dir)
			serveCtx, signal := context.WithCancel(t.Context())
			stopRefresh := idx.StartRefresh(serveCtx, 5*time.Millisecond)
			var closed chan error
			var manualDone chan struct{}
			t.Cleanup(func() {
				signal()
				stopRefresh()
				release()
				waitRefreshTest(t, idx.refreshDone)
				if manualDone != nil {
					waitRefreshTest(t, manualDone)
				}
				if closed != nil {
					waitRefreshTest(t, closed)
				}
			})
			waitRefreshTest(t, held)
			refreshSearch(t, idx, SearchModeSmart, 0, SearchRefreshing)
			var report ReloadReport
			var reloadErr error
			manualDone = make(chan struct{})
			go func() {
				defer close(manualDone)
				report, reloadErr = idx.ReloadContext(t.Context())
			}()
			waitForReloadJoin(t, idx)
			switch reason {
			case "maintenance":
				stopRefresh()
			case "signal":
				signal()
				waitRefreshTest(t, idx.ctx.Done())
			case "close":
				closed = make(chan error, 1)
				go func() { closed <- closeIndex() }()
				waitRefreshTest(t, idx.ctx.Done())
			}
			release()
			waitRefreshTest(t, manualDone)
			if closed != nil {
				if err := waitRefreshTest(t, closed); err != nil {
					t.Error(err)
				}
				closed = nil
			}
			switch reason {
			case "maintenance":
				if reloadErr != nil || !report.Changed || !report.Rebuilt || report.SigBefore != before || report.SigAfter != target || verifications != 2 {
					t.Fatalf("live manual reload did not publish the target after one cancelled attempt: %+v, %v, verifications=%d", report, reloadErr, verifications)
				}
				refreshSearch(t, idx, SearchModeSmart, 1, SearchCurrent)
			case "source error":
				if !errors.Is(reloadErr, fs.ErrPermission) || report.Changed || verifications != 1 {
					t.Fatalf("ordinary failure was not shared: %+v, %v, verifications=%d", report, reloadErr, verifications)
				}
				requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchStale), previousCheck, previousCheck)
			case "signal", "close":
				if !errors.Is(reloadErr, context.Canceled) && !errors.Is(reloadErr, ErrReloadClosed) {
					t.Fatalf("shutdown did not stop the joined reload: %+v, %v", report, reloadErr)
				}
			}
			if want := reason == "maintenance"; GenerationReady(dir, cache, target) != want {
				t.Fatalf("target READY state differs from %t", want)
			}
		})
	}
}

func TestRefreshStoppingMaintenanceCancelsBeforePublicationAndKeepsIndexOpen(t *testing.T) {
	idx, dir, cacheDir := refreshFixture(t)
	idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	previousCheck := requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchCurrent), time.Time{}, time.Now())
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	target := mustGenSig(t, dir)
	held, release := holdGenerationSourceCheck(t, dir)
	stopRefresh := idx.StartRefresh(t.Context(), 5*time.Millisecond)
	t.Cleanup(func() {
		stopRefresh()
		release()
		waitRefreshTest(t, idx.refreshDone)
	})
	waitRefreshTest(t, held)
	refreshSearch(t, idx, SearchModeSmart, 0, SearchRefreshing)
	stopRefresh()
	release()
	waitRefreshTest(t, idx.refreshDone)
	if GenerationReady(dir, cacheDir, target) {
		t.Fatal("cancellation published the pending generation")
	}
	cpath, err := idx.options.CacheDir(dir, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range mustReadRefreshDir(t, generationsDir(cpath)) {
		if strings.HasPrefix(entry.Name(), buildTmpPrefix) {
			t.Fatal("the cancelled maintenance left its private build behind")
		}
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 0, SearchStale), previousCheck, previousCheck)
	if report, err := idx.Reload(); err != nil || !report.Changed {
		t.Fatalf("maintenance cancellation stopped independent manual reload: %+v, %v", report, err)
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeExact, 1, SearchCurrent), previousCheck, time.Now())
}

func TestRefreshSharesCompletedCheckWithJoinedManual(t *testing.T) {
	idx, dir, _ := refreshFixture(t)
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")
	original := observeGenerationForVerification
	var verified time.Time
	observeGenerationForVerification = func(opts IndexOptions, ctx context.Context, path string) (generationInput, error) {
		input, err := original(opts, ctx, path)
		verified = input.checkTime()
		return input, err
	}
	t.Cleanup(func() { observeGenerationForVerification = original })
	held, release := holdGenerationSourceCheck(t, dir)
	finished := make(chan struct{})
	t.Cleanup(func() { release(); waitRefreshTest(t, finished) })
	go func() {
		defer close(finished)
		idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	}()
	waitRefreshTest(t, held)
	manual := make(chan error, 1)
	go func() {
		_, err := idx.ReloadContext(t.Context())
		manual <- err
	}()
	waitForReloadJoin(t, idx)
	release()
	waitRefreshTest(t, finished)
	if err := waitRefreshTest(t, manual); err != nil {
		t.Fatal(err)
	}
	requireCheckTime(t, refreshSearch(t, idx, SearchModeSmart, 1, SearchCurrent), verified, verified)
}

func TestRefreshCheckAge(t *testing.T) {
	now := time.Now()
	zero, future, past := time.Time{}, now.Add(time.Hour), now.Add(-61*time.Second)
	for _, checkedAt := range []*time.Time{nil, &zero, &future} {
		if age, known := (SearchSelection{checkedAt: checkedAt}).CheckAge(); known || age != 0 {
			t.Errorf("invalid check time %v produced %v, %v", checkedAt, age, known)
		}
	}
	if age, known := (SearchSelection{checkedAt: &past}).CheckAge(); !known || age < 61*time.Second || age > time.Since(past) {
		t.Errorf("valid check time produced %v, %v", age, known)
	}
}
