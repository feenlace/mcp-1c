package dump

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSignatureCancelsDuringFinalInfo(t *testing.T) {
	for _, laterFailure := range []bool{false, true} {
		t.Run(fmt.Sprint(laterFailure), func(t *testing.T) {
			root := t.TempDir()
			writeWalkFile(t, root, "a/Module.bsl")
			if laterFailure {
				writeWalkFile(t, root, "b/Module.bsl")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			laterReturned := make(chan struct{})
			var infos atomic.Int32
			read := readDumpDir
			t.Cleanup(func() { readDumpDir = read })
			readDumpDir = func(path string) ([]fs.DirEntry, error) {
				switch path {
				case filepath.Join(root, "b"):
					defer close(laterReturned)
					return nil, fs.ErrPermission
				case filepath.Join(root, "a"):
					if laterFailure {
						select {
						case <-laterReturned:
						case <-time.After(5 * time.Second):
							return nil, errors.New("later ReadDir did not reach its failure")
						}
					}
					entries, err := read(path)
					for i, entry := range entries {
						entries[i] = countingEntry{entry, func() { infos.Add(1); cancel() }}
					}
					return entries, err
				default:
					return read(path)
				}
			}
			observed := generationInput{files: []generationFile{{rel: "previous", size: 12}}, regular: false}
			sig, err := signGenerationContext(ctx, root, extensionLayout{}, 1, 1, &observed)
			if infos.Load() != 1 || ctx.Err() == nil {
				t.Fatalf("fixture did not cancel during Info: calls=%d, context=%v", infos.Load(), ctx.Err())
			}
			if sig != "" || !errors.Is(err, context.Canceled) {
				t.Errorf("signature=%q, error=%v, want empty signature and context.Canceled", sig, err)
			}
			if !slices.Equal(observed.files, []generationFile{{rel: "previous", size: 12}}) || observed.regular {
				t.Errorf("cancelled signature changed the previous observation: %+v", observed.files)
			}
		})
	}
}

type cancelOnIsDir struct {
	fs.DirEntry
	cancel context.CancelFunc
}

func (e cancelOnIsDir) IsDir() bool {
	e.cancel()
	return e.DirEntry.IsDir()
}

func TestWalkBSLFilesCancelsWithinDirectoryEntries(t *testing.T) {
	root := t.TempDir()
	for i := range 12 {
		writeWalkFile(t, root, fmt.Sprintf("%02d.bsl", i))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var touched atomic.Int32
	read := func(path string) ([]fs.DirEntry, error) {
		entries, err := os.ReadDir(path)
		for i, entry := range entries {
			if i == 0 {
				entries[i] = cancelOnIsDir{entry, cancel}
			} else {
				entries[i] = touchedEntry{entry, &touched}
			}
		}
		return entries, err
	}
	if files, err := walkBSLFilesWith(ctx, root, read); files != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("files=%v, error=%v, want no files and context.Canceled", files, err)
	}
	if n := touched.Load(); n != 0 {
		t.Fatalf("accessed subsequent entries %d times after cancellation", n)
	}
}

func TestSignatureReturnsEarlyInfoErrorDuringLaterRead(t *testing.T) {
	root := t.TempDir()
	writeWalkFile(t, root, "a.bsl")
	writeWalkFile(t, root, "b/sub/Module.bsl")
	entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var descendants, infos atomic.Int32
	errInfo := errors.New("early Info")
	read := readDumpDir
	t.Cleanup(func() { readDumpDir = read })
	readDumpDir = func(path string) ([]fs.DirEntry, error) {
		switch path {
		case filepath.Join(root, "b"):
			close(entered)
			defer close(returned)
			<-release
			return read(path)
		case root:
			entries, err := read(path)
			for i, entry := range entries {
				if entry.Name() == "a.bsl" {
					entries[i] = countingEntry{failingInfoEntry{entry, errInfo}, func() {
						select {
						case <-entered:
							infos.Add(1)
						case <-time.After(5 * time.Second):
						}
					}}
				}
			}
			return entries, err
		default:
			descendants.Add(1)
			return read(path)
		}
	}
	result := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		unblock()
		waitRefreshTest(t, finished)
		select {
		case <-entered:
			waitRefreshTest(t, returned)
		default:
		}
	})
	go func() {
		defer close(finished)
		_, err := signGenerationContext(t.Context(), root, extensionLayout{}, 1, 1, nil)
		result <- err
	}()
	waitRefreshTest(t, entered)
	select {
	case err := <-result:
		if !errors.Is(err, errInfo) {
			t.Fatalf("signature error=%v, want %v", err, errInfo)
		}
	case <-time.After(time.Second):
		t.Error("early Info error did not reach the caller while the later ReadDir was held")
		unblock()
		if err := waitRefreshTest(t, result); !errors.Is(err, errInfo) {
			t.Fatalf("signature error after release=%v, want %v", err, errInfo)
		}
	}
	unblock()
	waitRefreshTest(t, returned)
	waitRefreshTest(t, finished)
	if infos.Load() != 1 {
		t.Fatalf("test reached Info %d times, want one", infos.Load())
	}
	if n := descendants.Load(); !t.Failed() && n != 0 {
		t.Fatalf("walk started %d descendants of a read returned after terminal failure", n)
	}
}

// A Done call lets the fixture synchronize with a cancellable wait without a sleep.
type entryWaitContext struct {
	context.Context
	wait func()
}

func (c entryWaitContext) Done() <-chan struct{} {
	c.wait()
	return c.Context.Done()
}

func TestWalkBSLFilesBoundsReadsAcrossFailedReloadAndRetry(t *testing.T) {
	idx, root, _ := refreshFixture(t)
	start := idx.gensig
	const held = bslWalkWorkers - 1
	writeWalkFile(t, root, "A/Module.bsl")
	for i := range 2 * bslWalkWorkers {
		writeWalkFile(t, root, fmt.Sprintf("B%02d/sub/Module.bsl", i))
	}

	errA := errors.New("A ReadDir")
	var retrying, holdingRetry atomic.Bool
	var active, peak, unadmitted atomic.Int32
	oldEntered := make(chan struct{}, held)
	oldReturned := make(chan struct{}, held)
	oldRelease := make([]func(), held)
	oldGates := make([]chan struct{}, held)
	allOldEntered := make(chan struct{})
	for i := range oldGates {
		oldGates[i] = make(chan struct{})
		oldRelease[i] = sync.OnceFunc(func() { close(oldGates[i]) })
	}
	retryEntered := make(chan struct{}, 2*bslWalkWorkers)
	releaseRetry := make(chan struct{})
	unblockRetry := sync.OnceFunc(func() { close(releaseRetry) })
	overCap := make(chan struct{})
	signalOverCap := sync.OnceFunc(func() { close(overCap) })
	read := readDumpDir
	t.Cleanup(func() { readDumpDir = read })
	readDumpDir = func(path string) ([]fs.DirEntry, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for highest := peak.Load(); n > highest && !peak.CompareAndSwap(highest, n); highest = peak.Load() {
		}
		if n > bslWalkWorkers {
			signalOverCap()
		}
		if retrying.Load() {
			if holdingRetry.Load() && filepath.Dir(path) == root && (filepath.Base(path) == "A" || strings.HasPrefix(filepath.Base(path), "B")) {
				retryEntered <- struct{}{}
				<-releaseRetry
			}
			return read(path)
		}
		if path == filepath.Join(root, "A") {
			select {
			case <-allOldEntered:
				return nil, errA
			case <-time.After(5 * time.Second):
				return nil, errors.New("late ReadDir calls did not enter before A")
			}
		}
		for i, gate := range oldGates {
			if path == filepath.Join(root, fmt.Sprintf("B%02d", i)) {
				oldEntered <- struct{}{}
				<-gate
				defer func() { oldReturned <- struct{}{} }()
				return read(path)
			}
		}
		return read(path)
	}
	first := make(chan error, 1)
	firstDone := make(chan struct{})
	var retryDone <-chan struct{}
	oldWaiting := 0
	t.Cleanup(func() {
		for _, release := range oldRelease {
			release()
		}
		unblockRetry()
		waitRefreshTest(t, firstDone)
		if retryDone != nil {
			waitRefreshTest(t, retryDone)
		}
		for range oldWaiting {
			waitRefreshTest(t, oldReturned)
		}
	})
	go func() {
		defer close(firstDone)
		_, err := idx.Reload()
		first <- err
	}()
	for range held {
		waitRefreshTest(t, oldEntered)
		oldWaiting++
	}
	close(allOldEntered)
	if err := waitRefreshTest(t, first); !errors.Is(err, errA) || idx.gensig != start {
		t.Fatalf("failed reload error=%v, generation=%s, want A failure and original %s", err, idx.gensig, start)
	}
	if smart, regex, exact := countAllModes(t, idx, "OriginalMarker"); smart != 1 || regex != 1 || exact != 1 {
		t.Fatalf("failed reload changed served results: smart=%d regex=%d exact=%d", smart, regex, exact)
	}

	holdingRetry.Store(true)
	retrying.Store(true)
	retry := make(chan error, 1)
	retried := make(chan struct{})
	retryDone = retried
	retryWaiting := make(chan struct{})
	reachedWait := sync.OnceFunc(func() { close(retryWaiting) })
	go func() {
		defer close(retried)
		files, err := walkBSLFilesWith(entryWaitContext{t.Context(), reachedWait}, root, readDumpDir)
		if err == nil && len(files) != 2+2*bslWalkWorkers {
			err = fmt.Errorf("retry found %d files", len(files))
		}
		retry <- err
	}()
	waitRefreshTest(t, retryEntered)
	select {
	case <-overCap:
		t.Errorf("overlapping failed reload and retry entered %d ReadDir calls, want at most %d", peak.Load(), bslWalkWorkers)
	case <-retryWaiting:
		other := t.TempDir()
		writeWalkFile(t, other, "Other/Module.bsl")
		otherDone := make(chan error, 1)
		go func() {
			files, err := walkBSLFilesWith(t.Context(), other, os.ReadDir)
			if err == nil && len(files) != 1 {
				err = fmt.Errorf("unrelated walk found %d files", len(files))
			}
			otherDone <- err
		}()
		if err := waitRefreshTest(t, otherDone); err != nil {
			t.Fatal(err)
		}

		waiting, cancel := context.WithCancel(t.Context())
		defer cancel()
		waitingEntered := make(chan struct{})
		signalWaiting := sync.OnceFunc(func() { close(waitingEntered) })
		cancelled := make(chan error, 1)
		go func() {
			_, err := walkBSLFilesWith(entryWaitContext{waiting, signalWaiting}, root, func(path string) ([]fs.DirEntry, error) {
				unadmitted.Add(1)
				return os.ReadDir(path)
			})
			cancelled <- err
		}()
		waitRefreshTest(t, waitingEntered)
		cancel()
		if err := waitRefreshTest(t, cancelled); !errors.Is(err, context.Canceled) || unadmitted.Load() != 0 {
			t.Fatalf("cancelled waiting walk: reads=%d, err=%v", unadmitted.Load(), err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("retry did not wait for capacity or exceed the cap")
	}
	for _, release := range oldRelease {
		release()
		waitRefreshTest(t, oldReturned)
		oldWaiting--
		waitRefreshTest(t, retryEntered)
	}
	holdingRetry.Store(false)
	unblockRetry()
	if err := waitRefreshTest(t, retry); err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got > bslWalkWorkers || active.Load() != 0 {
		t.Errorf("peak=%d, remaining reads=%d, want peak at most %d and no reads left", got, active.Load(), bslWalkWorkers)
	}
	if rep, err := idx.Reload(); err != nil || !rep.Changed || rep.SigAfter == start {
		t.Fatalf("healthy reload after retry: %+v, %v", rep, err)
	}
}

func TestRefreshManualReloadFinishesDuringOldProbeRead(t *testing.T) {
	idx, root, _ := refreshFixture(t)
	initial := idx.gensig
	late := filepath.Join(root, "zHeld")
	if err := os.Mkdir(late, 0755); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(root, "CommonModules", "Original", "Ext")
	entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	listed := make(chan struct{})
	signalListed := sync.OnceFunc(func() { close(listed) })
	unblock := sync.OnceFunc(func() { close(release) })
	var held atomic.Bool
	var active, peak atomic.Int32
	read := readDumpDir
	t.Cleanup(func() { readDumpDir = read })
	readDumpDir = func(path string) ([]fs.DirEntry, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for highest := peak.Load(); n > highest && !peak.CompareAndSwap(highest, n); highest = peak.Load() {
		}
		if path == late && held.CompareAndSwap(false, true) {
			close(entered)
			defer close(returned)
			<-release
		}
		if path == original {
			defer signalListed()
		}
		return read(path)
	}
	probeDone := make(chan struct{})
	manualDone := make(chan struct{})
	var manualStarted bool
	t.Cleanup(func() {
		unblock()
		waitRefreshTest(t, probeDone)
		if manualStarted {
			waitRefreshTest(t, manualDone)
		}
		if held.Load() {
			waitRefreshTest(t, returned)
		}
	})
	go func() {
		defer close(probeDone)
		idx.refreshOnce(t.Context(), idx.options.observeGenerationContext)
	}()
	waitRefreshTest(t, entered)
	waitRefreshTest(t, listed)
	mkBSLFile(t, root, "CommonModules/Added/Ext/Module.bsl", "Процедура "+refreshMarker+"() Экспорт\nКонецПроцедуры\n")

	type manualResult struct {
		report ReloadReport
		err    error
	}
	manual := make(chan manualResult, 1)
	manualStarted = true
	go func() {
		defer close(manualDone)
		report, err := idx.Reload()
		manual <- manualResult{report, err}
	}()
	res := waitRefreshTest(t, manual)
	if res.err != nil || !res.report.Changed || res.report.SigBefore != initial || res.report.SigAfter == initial {
		t.Fatalf("manual reload while probe was held: %+v, %v", res.report, res.err)
	}
	selected := refreshSearch(t, idx, SearchModeExact, 1, SearchCurrent)
	unblock()
	waitRefreshTest(t, probeDone)
	if idx.gensig != res.report.SigAfter || selected.Freshness() != SearchCurrent {
		t.Fatalf("obsolete probe changed manual generation or freshness: %s %v", idx.gensig, selected.Freshness())
	}
	refreshSearch(t, idx, SearchModeExact, 1, SearchCurrent)
	if got := peak.Load(); got > bslWalkWorkers || active.Load() != 0 {
		t.Fatalf("peak=%d, remaining reads=%d, want peak at most %d and no reads left", got, active.Load(), bslWalkWorkers)
	}
	t.Logf("automatic/manual peak ReadDir calls: %d", peak.Load())
}

type heldDirClassification struct {
	fs.DirEntry
	hold func()
}

func (e heldDirClassification) IsDir() bool {
	e.hold()
	return e.DirEntry.IsDir()
}

func TestSignatureDemandKeepsLastAvailableReadSlot(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "A")
	child := filepath.Join(a, "inner")
	writeWalkFile(t, root, "A/inner/Module.bsl")
	for _, folder := range []string{"Z0", "Z1", "Z2"} {
		writeWalkFile(t, root, folder+"/Module.bsl")
	}

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		oldEntered := make(chan struct{}, bslWalkWorkers-1)
		oldRelease := make(chan struct{})
		failOld := make(chan struct{})
		unblockOld := sync.OnceFunc(func() { close(oldRelease) })
		failFirst := sync.OnceFunc(func() { close(failOld) })
		defer unblockOld()
		defer failFirst()
		var active, peak atomic.Int32
		enter := func() {
			n := active.Add(1)
			for highest := peak.Load(); n > highest && !peak.CompareAndSwap(highest, n); highest = peak.Load() {
			}
		}
		errOld, errEarly := errors.New("old A ReadDir"), errors.New("early Info")
		old := make(chan error, 1)
		go func() {
			_, err := walkBSLFilesWith(ctx, root, func(path string) ([]fs.DirEntry, error) {
				enter()
				defer active.Add(-1)
				switch path {
				case root:
					return os.ReadDir(path)
				case a:
					<-failOld
					return nil, errOld
				default:
					oldEntered <- struct{}{}
					<-oldRelease
					return os.ReadDir(path)
				}
			})
			old <- err
		}()
		for range bslWalkWorkers - 1 {
			waitRefreshTest(t, oldEntered)
		}
		failFirst()
		if err := waitRefreshTest(t, old); !errors.Is(err, errOld) {
			t.Fatalf("old walk error=%v, want %v", err, errOld)
		}

		classifying, releaseClassification := make(chan struct{}), make(chan struct{})
		holdClassification := sync.OnceFunc(func() {
			close(classifying)
			<-releaseClassification
		})
		lateEntered, releaseLate := make(chan string, bslWalkWorkers-1), make(chan struct{})
		unblockClassification := sync.OnceFunc(func() { close(releaseClassification) })
		unblockLate := sync.OnceFunc(func() { close(releaseLate) })
		defer unblockClassification()
		defer unblockLate()
		read := readDumpDir
		defer func() { readDumpDir = read }()
		readDumpDir = func(path string) ([]fs.DirEntry, error) {
			enter()
			defer active.Add(-1)
			entries, err := os.ReadDir(path)
			switch path {
			case root:
			case a:
				for i, entry := range entries {
					entries[i] = heldDirClassification{entry, holdClassification}
				}
			case child:
				for i, entry := range entries {
					entries[i] = failingInfoEntry{entry, errEarly}
				}
			default:
				lateEntered <- path
				<-releaseLate
			}
			return entries, err
		}
		retry := make(chan error, 1)
		go func() {
			sig, err := signGenerationContext(ctx, root, extensionLayout{}, 1, 1, nil)
			if sig != "" {
				err = fmt.Errorf("retry produced signature %q despite metadata failure", sig)
			}
			retry <- err
		}()
		waitRefreshTest(t, classifying)
		// A's ReadDir has returned. Classification now holds its earlier child
		// back until the coordinator settles with the single free read permit.
		synctest.Wait()
		select {
		case path := <-lateEntered:
			t.Errorf("the last available slot went to later %s during A classification", filepath.Base(path))
		default:
		}
		unblockClassification()
		synctest.Wait()
		select {
		case err := <-retry:
			if !errors.Is(err, errEarly) {
				t.Errorf("retry error=%v, want %v", err, errEarly)
			}
		default:
			t.Error("the early Info error did not arrive before releasing unrelated reads")
			unblockLate()
			if err := waitRefreshTest(t, retry); !errors.Is(err, errEarly) {
				t.Errorf("retry error after releasing later read=%v, want %v", err, errEarly)
			}
		}
		unblockOld()
		unblockLate()
		synctest.Wait()
		if peak.Load() != bslWalkWorkers || active.Load() != 0 {
			t.Errorf("peak=%d, remaining reads=%d, want peak %d and no reads left", peak.Load(), active.Load(), bslWalkWorkers)
		}
	})
}

func TestWalkBSLFilesDefersLaterBranchDescendants(t *testing.T) {
	root := t.TempDir()
	want := []string{"A/Inner/Module.bsl", "B/Inner/Module.bsl"}
	for _, rel := range want {
		writeWalkFile(t, root, rel)
	}

	synctest.Test(t, func(t *testing.T) {
		branch := filepath.Join(root, "A")
		child := filepath.Join(branch, "Inner")
		later := filepath.Join(root, "B")
		branchEntered, releaseBranch := make(chan struct{}), make(chan struct{})
		childEntered, releaseChild := make(chan struct{}), make(chan struct{})
		laterListed, laterChildEntered := make(chan struct{}), make(chan struct{})
		unblockBranch := sync.OnceFunc(func() { close(releaseBranch) })
		unblockChild := sync.OnceFunc(func() { close(releaseChild) })
		defer unblockBranch()
		defer unblockChild()
		read := func(path string) ([]fs.DirEntry, error) {
			switch path {
			case branch:
				close(branchEntered)
				<-releaseBranch
			case child:
				close(childEntered)
				<-releaseChild
			case later:
				defer close(laterListed)
			case filepath.Join(later, "Inner"):
				close(laterChildEntered)
			}
			return os.ReadDir(path)
		}
		type result struct {
			files []bslFile
			err   error
		}
		done := make(chan result, 1)
		go func() {
			files, err := walkBSLFilesWith(context.Background(), root, read)
			done <- result{files, err}
		}()
		waitRefreshTest(t, branchEntered)
		waitRefreshTest(t, laterListed)
		synctest.Wait()
		select {
		case <-laterChildEntered:
			t.Error("walk expanded the later branch before the first branch was listed")
		default:
		}
		unblockBranch()
		waitRefreshTest(t, childEntered)
		synctest.Wait()
		select {
		case <-laterChildEntered:
			t.Error("walk expanded the later branch while the first branch still had a pending read")
		default:
		}
		unblockChild()
		res := waitRefreshTest(t, done)
		var rels []string
		for _, file := range res.files {
			rels = append(rels, file.rel)
		}
		if res.err != nil || !slices.Equal(rels, want) {
			t.Fatalf("walk files=%q, error=%v, want %q", rels, res.err, want)
		}
		waitRefreshTest(t, laterChildEntered)
	})
}
