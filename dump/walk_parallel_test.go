package dump

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// walkBSLFilesReference is the sequential walk walkBSLFiles replaces.
func walkBSLFilesReference(root string) ([]bslFile, error) {
	var got []bslFile
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".bsl") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		got = append(got, bslFile{path, filepath.ToSlash(rel), d})
		return nil
	})
	return got, err
}

// bslFileLines formats walked files for comparison.
func bslFileLines(files []bslFile) []string {
	var lines []string
	for _, f := range files {
		lines = append(lines, fmt.Sprintf("%s|%s|%s|%v", f.path, f.rel, f.entry.Name(), f.entry.Type()))
	}
	return lines
}

func walkBSLFilesLines(t *testing.T, root string) ([]string, error) {
	t.Helper()
	files, err := walkBSLFiles(context.Background(), root)
	return bslFileLines(files), err
}

func writeWalkFile(t testing.TB, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWalkBSLFilesMatchesWalkDir(t *testing.T) {
	root := t.TempDir()
	// Names where sorting whole paths would differ from the walk order
	// ("a-b", "a.x" and "a b" sort below "a/"), Cyrillic, case, deep and empty
	// directories, a directory named *.bsl, non-.bsl files and many sibling
	// directories.
	for _, f := range []string{
		"a/b/Module.bsl", "a.x/c/Module.bsl", "a-b/Module.BSL", "a b/Module.bsl", "a/Module.bsl",
		"Документы/Заказ/Ext/ObjectModule.bsl", "Документы/Заказ/Ext/Form.xml",
		"Общие модули/Общий/Ext/Module.bsl", "deep/1/2/3/4/5/6/7/8/Module.bsl",
		"root.bsl", "Configuration.xml", "dir.bsl/Module.bsl",
	} {
		writeWalkFile(t, root, f)
	}
	for i := range 300 {
		writeWalkFile(t, root, fmt.Sprintf("wide/d%03d/Ext/Module.bsl", i))
	}
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A link to a directory is listed, not entered - also when its name ends in
	// .bsl. Windows without the symlink privilege gets a junction instead.
	for _, name := range []string{"link", "link.bsl"} {
		if err := os.Symlink(filepath.Join(root, "a"), filepath.Join(root, name)); err != nil {
			if runtime.GOOS != "windows" {
				t.Fatal(err)
			}
			mklinkJunction(t, root, name, "a")
		}
	}

	// The root as given and with a trailing separator ("--dump C:\dump\").
	for _, start := range []string{root, root + string(filepath.Separator)} {
		ref, wantErr := walkBSLFilesReference(start)
		got, err := walkBSLFilesLines(t, start)
		if err != nil || wantErr != nil {
			t.Fatalf("errors: %v, reference %v", err, wantErr)
		}
		want := bslFileLines(ref)
		if !slices.Equal(got, want) {
			t.Fatalf("walkBSLFiles(%q) differs from filepath.WalkDir\n got: %q\nwant: %q", start, got, want)
		}
		if !slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "|link.bsl|link.bsl|") }) {
			t.Fatalf("the linked directory named link.bsl is missing: %q", got)
		}
	}
}

func TestWalkBSLFilesRootNotDirectory(t *testing.T) {
	dir := t.TempDir()
	writeWalkFile(t, dir, "Module.bsl")
	writeWalkFile(t, dir, "Configuration.xml")
	writeWalkFile(t, dir, "real/Ext/Module.bsl")
	// A root that is a link to a directory is not entered (WalkDir Lstat's it).
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "linked")); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		mklinkJunction(t, dir, "linked", "real")
	}
	for _, root := range []string{
		filepath.Join(dir, "Module.bsl"),
		filepath.Join(dir, "Configuration.xml"),
		filepath.Join(dir, "missing"),
		filepath.Join(dir, "linked"),
	} {
		ref, wantErr := walkBSLFilesReference(root)
		want := bslFileLines(ref)
		got, err := walkBSLFilesLines(t, root)
		if !slices.Equal(got, want) || (err == nil) != (wantErr == nil) {
			t.Fatalf("root %s: got %q, %v; want %q, %v", root, got, err, want, wantErr)
		}
	}
}

// With several unreadable directories the error is the one filepath.WalkDir
// meets first.
func TestWalkBSLFilesReadError(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"a/x.bsl", "b-c/y.bsl", "b/z/w.bsl", "c/v.bsl"} {
		writeWalkFile(t, root, f)
	}
	failing := map[string]error{
		filepath.Join(root, "c"):      errors.New("c"),
		filepath.Join(root, "b-c"):    errors.New("b-c"),
		filepath.Join(root, "b", "z"): errors.New("b/z"),
	}
	readDir := func(name string) ([]fs.DirEntry, error) {
		entries, err := os.ReadDir(name)
		if e, ok := failing[name]; ok {
			return entries, e
		}
		return entries, err
	}
	// Walk order: a, b, b/z, b-c, c.
	_, err := walkBSLFilesWith(context.Background(), root, readDir)
	if !errors.Is(err, failing[filepath.Join(root, "b", "z")]) {
		t.Fatalf("got %v, want the error of b/z", err)
	}
}

// On a read error walkBSLFilesWith gives the files before the failed directory
// and nothing after it, while walkBSLFiles and the module list give nothing.
func TestWalkBSLFilesGivesNoPartialResult(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"a/x.bsl", "b/y.bsl", "b/z/w.bsl", "c/v.bsl"} {
		writeWalkFile(t, root, f)
	}
	errZ := errors.New("b/z")
	read := readDumpDir
	t.Cleanup(func() { readDumpDir = read })
	readDumpDir = func(name string) ([]fs.DirEntry, error) {
		if name == filepath.Join(root, "b", "z") {
			return nil, errZ
		}
		return read(name)
	}
	files, err := walkBSLFilesWith(context.Background(), root, readDumpDir)
	var rels []string
	for _, f := range files {
		rels = append(rels, f.rel)
	}
	if !errors.Is(err, errZ) || !slices.Equal(rels, []string{"a/x.bsl", "b/y.bsl"}) {
		t.Fatalf("walkBSLFilesWith: %q, %v; want the files before b/z and its error", rels, err)
	}
	if files, err := walkBSLFiles(context.Background(), root); !errors.Is(err, errZ) || files != nil {
		t.Fatalf("walkBSLFiles: %d files, %v; want none and the error of b/z", len(files), err)
	}
	idx := &Index{ctx: context.Background(), names: []string{"Old"}, contentByName: map[string]cachedModule{}, pathByName: map[string]string{}}
	if err := idx.loadBSLPaths(root); !errors.Is(err, errZ) || !slices.Equal(idx.names, []string{"Old"}) {
		t.Fatalf("loadBSLPaths: %v, names %q; want the error of b/z and the old list", err, idx.names)
	}
}

// A failure later in WalkDir's order that comes after an earlier one, while a
// directory before both is still being read, does not replace it.
func TestWalkBSLFilesKeepsTheEarlierFailure(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"0/Module.bsl", "a/Module.bsl", "b/Module.bsl"} {
		writeWalkFile(t, root, f)
	}
	errA, errB := errors.New("a"), errors.New("b")
	bStarted, aFailed, bFailed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	// The pauses let the walk take each failure before the next read returns.
	after := func(ch chan struct{}) { time.AfterFunc(50*time.Millisecond, func() { close(ch) }) }
	readDir := func(name string) ([]fs.DirEntry, error) {
		switch filepath.Base(name) {
		case "0":
			<-bFailed
		case "a":
			// b must be taken before a fails, or it is dropped unread.
			<-bStarted
			after(aFailed)
			return nil, errA
		case "b":
			close(bStarted)
			<-aFailed
			after(bFailed)
			return nil, errB
		}
		return os.ReadDir(name)
	}
	if _, err := walkBSLFilesWith(context.Background(), root, readDir); !errors.Is(err, errA) {
		t.Fatalf("got %v, want the error of a", err)
	}
}

// Once a directory fails to read, the walk returns its error without waiting
// for the reads of later directories already started, and starts no directory
// WalkDir would visit after it, the failed one's subdirectories included. The
// reads left running finish on their own and the readers exit; the next walk is
// not affected.
func TestWalkBSLFilesSkipsTheTreeAfterAReadError(t *testing.T) {
	root := t.TempDir()
	writeWalkFile(t, root, "a/sub/Module.bsl")
	const later = 3 * bslWalkWorkers
	for i := range later {
		writeWalkFile(t, root, fmt.Sprintf("b%02d/sub/Module.bsl", i))
	}
	goroutines := runtime.NumGoroutine()
	errA := errors.New("a")
	var (
		mu          sync.Mutex
		started     []string
		running     atomic.Int32
		lateStarted = make(chan struct{})
		lateOnce    sync.Once
		release     = make(chan struct{})
		waited      atomic.Bool
	)
	readDir := func(name string) ([]fs.DirEntry, error) {
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return nil, err
		}
		rel = filepath.ToSlash(rel)
		mu.Lock()
		started = append(started, rel)
		mu.Unlock()
		switch rel {
		case ".":
			return os.ReadDir(name)
		case "a":
			// Fail only once a later read is held, so there is one to wait for.
			select {
			case <-lateStarted:
			case <-time.After(5 * time.Second):
			}
			entries, _ := os.ReadDir(name)
			return entries, errA
		}
		// Later directories are held until the walk has returned.
		running.Add(1)
		defer running.Add(-1)
		lateOnce.Do(func() { close(lateStarted) })
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			waited.Store(true)
		}
		return os.ReadDir(name)
	}
	files, err := walkBSLFilesWith(context.Background(), root, readDir)
	close(release)
	if waited.Load() {
		t.Fatal("the walk waited for the reads of later directories")
	}
	if !errors.Is(err, errA) || len(files) != 0 {
		t.Fatalf("got %d files, %v; want the error of a", len(files), err)
	}
	for deadline := time.Now().Add(5 * time.Second); running.Load() > 0 || runtime.NumGoroutine() > goroutines; {
		if time.Now().After(deadline) {
			t.Fatalf("%d held reads and %d goroutines over the start still running", running.Load(), runtime.NumGoroutine()-goroutines)
		}
		time.Sleep(time.Millisecond)
	}
	// Besides the root and a, only the later directories taken while a was being
	// read: at most one per other reader, the first ones in WalkDir's order.
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(started)
	if len(started) < 3 || started[0] != "." || started[1] != "a" || len(started) > 1+bslWalkWorkers {
		t.Fatalf("read %q", started)
	}
	for _, rel := range started[2:] {
		var i int
		if _, err := fmt.Sscanf(rel, "b%02d", &i); err != nil || rel != fmt.Sprintf("b%02d", i) || i >= bslWalkWorkers-1 {
			t.Fatalf("read %s after the failure of a: %q", rel, started)
		}
	}

	files, err = walkBSLFiles(context.Background(), root)
	if err != nil || len(files) != 1+later {
		t.Fatalf("next walk: %d files, %v", len(files), err)
	}
}

func TestCompareWalkOrder(t *testing.T) {
	// The order filepath.WalkDir visits these paths.
	order := []string{"a", "a/b", "a/b/c", "a b", "a-b", "a.x", "a.x/c", "aa", "b", "Б"}
	for i, a := range order {
		for j, b := range order {
			if got, want := compareWalkOrder(a, b), cmp.Compare(i, j); got != want {
				t.Errorf("compareWalkOrder(%q, %q) = %d, want %d", a, b, got, want)
			}
		}
	}
}

// The walk must read several directories at once: each read below waits until
// bslWalkWorkers reads are in progress.
func TestWalkBSLFilesReadsDirectoriesAtOnce(t *testing.T) {
	if bslWalkWorkers < 2 {
		t.Fatalf("bslWalkWorkers = %d: the walk is sequential", bslWalkWorkers)
	}
	root := t.TempDir()
	for i := range bslWalkWorkers {
		writeWalkFile(t, root, fmt.Sprintf("d%d/Module.bsl", i))
	}
	var (
		mu      sync.Mutex
		inside  int
		overlap = make(chan struct{})
		failed  atomic.Bool
	)
	readDir := func(name string) ([]fs.DirEntry, error) {
		if name == root {
			// Let the other readers fall asleep on the empty queue first.
			time.Sleep(50 * time.Millisecond)
		} else if !failed.Load() {
			mu.Lock()
			if inside++; inside == bslWalkWorkers {
				close(overlap)
			}
			mu.Unlock()
			select {
			case <-overlap:
			case <-time.After(5 * time.Second):
				failed.Store(true)
				return nil, errors.New("the directories were not read at once")
			}
		}
		return os.ReadDir(name)
	}
	if _, err := walkBSLFilesWith(context.Background(), root, readDir); err != nil {
		t.Fatal(err)
	}
}

// The dump signature names cached generations: a change of the walk must not
// change it, or every cache is rebuilt. The value was computed by the
// filepath.WalkDir walk this one replaced.
func TestGenSigKeptByTheParallelWalk(t *testing.T) {
	root := t.TempDir()
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, f := range []string{
		"a/b/Module.bsl", "a.x/c/Module.bsl", "a-b/Module.BSL", "a b/Module.bsl", "a/Module.bsl",
		"Документы/Заказ/Ext/ObjectModule.bsl", "root.bsl", "Configuration.xml",
	} {
		writeWalkFile(t, root, f)
		if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(f)), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	got, err := genSig(root, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := "56960f4367733669"; got != want {
		t.Fatalf("genSig = %s, want %s", got, want)
	}
}

// BenchmarkWalkBSLFiles compares the walk with filepath.WalkDir on a tree laid
// out like a configuration dump: a directory for about every module.
func BenchmarkWalkBSLFiles(b *testing.B) {
	root := b.TempDir()
	for i := range 1000 {
		for _, f := range []string{
			"Ext/ObjectModule.bsl", "Ext/ManagerModule.bsl", "Forms/ItemForm/Ext/Form.xml",
			"Forms/ItemForm/Ext/Form/Module.bsl", "Forms/ListForm/Ext/Form/Module.bsl",
		} {
			writeWalkFile(b, root, fmt.Sprintf("Catalogs/Catalog%04d/%s", i, f))
		}
	}
	ref, err := walkBSLFilesReference(root)
	if err != nil {
		b.Fatal(err)
	}
	files, err := walkBSLFiles(context.Background(), root)
	if err != nil {
		b.Fatal(err)
	}
	if !slices.Equal(bslFileLines(files), bslFileLines(ref)) {
		b.Fatal("walkBSLFiles differs from filepath.WalkDir")
	}
	b.Run("WalkDir", func(b *testing.B) {
		for b.Loop() {
			if _, err := walkBSLFilesReference(root); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("walkBSLFiles", func(b *testing.B) {
		for b.Loop() {
			if _, err := walkBSLFiles(context.Background(), root); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// A cancelled walk stops reading directories and reports the cancellation.
func TestWalkBSLFilesStopsWhenCancelled(t *testing.T) {
	root := t.TempDir()
	for i := range 50 {
		writeWalkFile(t, root, fmt.Sprintf("d%02d/Ext/Module.bsl", i))
	}
	ctx, cancel := context.WithCancel(context.Background())
	var reads atomic.Int32
	readDir := func(name string) ([]fs.DirEntry, error) {
		if reads.Add(1) == 3 {
			cancel()
		}
		return os.ReadDir(name)
	}
	files, err := walkBSLFilesWith(ctx, root, readDir)
	if !errors.Is(err, context.Canceled) || files != nil {
		t.Fatalf("got %d files, %v; want context.Canceled", len(files), err)
	}
	// 101 directories; each reader can be past its check when cancel lands.
	if n := reads.Load(); n > 3+bslWalkWorkers {
		t.Fatalf("%d directories read after the cancellation", n-3)
	}
	if _, err := walkBSLFiles(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("walk with a done context: %v", err)
	}
	writeWalkFile(t, root, "Module.bsl")
	for _, r := range []string{filepath.Join(root, "Module.bsl"), filepath.Join(root, "missing")} {
		if _, err := walkBSLFiles(ctx, r); !errors.Is(err, context.Canceled) {
			t.Fatalf("walk of %s with a done context: %v", r, err)
		}
	}
}

// errCountingContext counts the Err calls made on it.
type errCountingContext struct {
	context.Context
	calls atomic.Int32
}

func (c *errCountingContext) Err() error {
	c.calls.Add(1)
	return c.Context.Err()
}

// The signature and the module list pass their own context into the walk, which
// checks it once per directory: a walk on context.Background() would not stop
// a server shutdown or a background refresh check until the whole dump is read.
func TestWalkBSLFilesGetsTheCallersContext(t *testing.T) {
	// One module, so the callers' own checks per module do not add up to the
	// walk's checks per directory.
	root := t.TempDir()
	const dirs = 40
	for i := range dirs {
		writeWalkFile(t, root, fmt.Sprintf("d%02d/Form.xml", i))
	}
	writeWalkFile(t, root, "Module.bsl")
	ctx := &errCountingContext{Context: context.Background()}
	if _, err := signGenerationContext(ctx, root, detectExtensionLayout(root), 1, 1, nil); err != nil {
		t.Fatal(err)
	}
	if n := ctx.calls.Load(); n <= dirs {
		t.Fatalf("signGenerationContext: %d context checks for %d directories", n, dirs)
	}
	ctx.calls.Store(0)
	idx := &Index{ctx: ctx, contentByName: map[string]cachedModule{}, pathByName: map[string]string{}}
	if err := idx.loadBSLPaths(root); err != nil {
		t.Fatal(err)
	}
	if n := ctx.calls.Load(); n <= dirs {
		t.Fatalf("loadBSLPaths: %d context checks for %d directories", n, dirs)
	}
}

// countingEntry counts the Info and Type calls on a walked file.
type countingEntry struct {
	fs.DirEntry
	use func()
}

func (e countingEntry) Info() (fs.FileInfo, error) {
	e.use()
	return e.DirEntry.Info()
}

func (e countingEntry) Type() fs.FileMode {
	e.use()
	return e.DirEntry.Type()
}

// countWalkedFileUses has walkBSLFiles return files that call use on each Info
// or Type call. The walk itself calls neither, so the calls come after it.
func countWalkedFileUses(t *testing.T, use func()) {
	read := readDumpDir
	t.Cleanup(func() { readDumpDir = read })
	readDumpDir = func(name string) ([]fs.DirEntry, error) {
		entries, err := read(name)
		for i, e := range entries {
			if !e.IsDir() {
				entries[i] = countingEntry{e, use}
			}
		}
		return entries, err
	}
}

// A signature cancelled after the walk asks for no more file metadata and is
// not returned.
func TestSignatureStopsWhenCancelledAfterTheWalk(t *testing.T) {
	root := t.TempDir()
	for i := range 40 {
		writeWalkFile(t, root, fmt.Sprintf("d%02d/Module.bsl", i))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var infos atomic.Int32
	countWalkedFileUses(t, func() { infos.Add(1); cancel() })
	sig, err := signGenerationContext(ctx, root, detectExtensionLayout(root), 1, 1, nil)
	if !errors.Is(err, context.Canceled) || sig != "" {
		t.Fatalf("got %q, %v; want context.Canceled", sig, err)
	}
	if n := infos.Load(); n != 1 {
		t.Fatalf("Info called %d times after the cancellation", n-1)
	}
}

// A module list cancelled after the walk checks no more files and keeps the
// list already installed, also when the cancellation comes with the last file.
func TestLoadBSLPathsStopsWhenCancelledAfterTheWalk(t *testing.T) {
	for _, modules := range []int{1, 40} {
		t.Run(fmt.Sprint(modules), func(t *testing.T) {
			root := t.TempDir()
			for i := range modules {
				writeWalkFile(t, root, fmt.Sprintf("d%02d/Module.bsl", i))
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checks atomic.Int32
			countWalkedFileUses(t, func() { checks.Add(1); cancel() })
			idx := &Index{ctx: ctx, names: []string{"Old"}, contentByName: map[string]cachedModule{}, pathByName: map[string]string{}}
			if err := idx.loadBSLPaths(root); !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want context.Canceled", err)
			}
			if n := checks.Load(); n != 1 {
				t.Fatalf("%d files checked after the cancellation", n-1)
			}
			if !slices.Equal(idx.names, []string{"Old"}) || len(idx.pathByName) != 0 {
				t.Fatalf("a new list was installed: %q", idx.names)
			}
		})
	}
}

// touchedEntry counts every call on a directory entry.
type touchedEntry struct {
	fs.DirEntry
	calls *atomic.Int32
}

func (e touchedEntry) Name() string {
	e.calls.Add(1)
	return e.DirEntry.Name()
}

func (e touchedEntry) IsDir() bool {
	e.calls.Add(1)
	return e.DirEntry.IsDir()
}

func (e touchedEntry) Type() fs.FileMode {
	e.calls.Add(1)
	return e.DirEntry.Type()
}

func (e touchedEntry) Info() (fs.FileInfo, error) {
	e.calls.Add(1)
	return e.DirEntry.Info()
}

// A read that returns after the cancellation has its entries dropped unlooked
// at, and the queued directories are discarded at once, not taken one by one.
func TestWalkBSLFilesDropsTheWorkLeftAtCancellation(t *testing.T) {
	root := t.TempDir()
	const dirs = 100
	for i := range dirs {
		writeWalkFile(t, root, fmt.Sprintf("d%03d/sub/Module.bsl", i))
	}
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &errCountingContext{Context: parent}
	var atCancel, touched atomic.Int32
	readDir := func(name string) ([]fs.DirEntry, error) {
		entries, err := os.ReadDir(name)
		if filepath.Base(name) == "d000" {
			cancel()
			atCancel.Store(ctx.calls.Load())
			for i, e := range entries {
				entries[i] = touchedEntry{e, &touched}
			}
		}
		return entries, err
	}
	files, err := walkBSLFilesWith(ctx, root, readDir)
	if !errors.Is(err, context.Canceled) || files != nil {
		t.Fatalf("got %d files, %v; want context.Canceled", len(files), err)
	}
	if n := touched.Load(); n != 0 {
		t.Fatalf("%d calls on the entries read after the cancellation", n)
	}
	// About a hundred directories were queued; taking them one by one would
	// check the context once for each.
	if n := ctx.calls.Load() - atCancel.Load(); n > 4*bslWalkWorkers {
		t.Fatalf("%d context checks after the cancellation", n)
	}
}

// cancelledAfterFirstCheck reports no error to its first Err call and
// context.Canceled to the later ones.
type cancelledAfterFirstCheck struct {
	context.Context
	calls atomic.Int32
}

func (c *cancelledAfterFirstCheck) Err() error {
	if c.calls.Add(1) == 1 {
		return nil
	}
	return context.Canceled
}

// A cancellation that comes while the root is Lstat'ed wins over the result.
func TestWalkBSLFilesCancelledDuringLstat(t *testing.T) {
	dir := t.TempDir()
	writeWalkFile(t, dir, "Module.bsl")
	for _, root := range []string{filepath.Join(dir, "Module.bsl"), filepath.Join(dir, "missing"), dir} {
		ctx := &cancelledAfterFirstCheck{Context: context.Background()}
		if files, err := walkBSLFiles(ctx, root); !errors.Is(err, context.Canceled) || files != nil {
			t.Fatalf("%s: got %d files, %v; want context.Canceled", root, len(files), err)
		}
	}
}

// failingInfoEntry is a walked file whose Info fails.
type failingInfoEntry struct {
	fs.DirEntry
	err error
}

func (e failingInfoEntry) Info() (fs.FileInfo, error) { return nil, e.err }

// With a module whose Info fails and a directory that fails to read, the
// signature reports the one WalkDir meets first, as it did when it walked with
// WalkDir and called Info on each module in turn.
func TestSignatureReportsTheFirstFailureInWalkOrder(t *testing.T) {
	errInfo, errRead := errors.New("info"), errors.New("read")
	for _, c := range []struct {
		module, failedDir string
		want              error
	}{
		{"a/Module.bsl", "b", errInfo},
		{"b/Module.bsl", "a", errRead},
	} {
		t.Run(c.module, func(t *testing.T) {
			root := t.TempDir()
			writeWalkFile(t, root, c.module)
			writeWalkFile(t, root, c.failedDir+"/Module.bsl")
			read := readDumpDir
			t.Cleanup(func() { readDumpDir = read })
			// When a fails, it fails after b's module is taken, so that only the
			// files before the failed directory are signed, not all collected.
			bTaken := make(chan struct{})
			readDumpDir = func(name string) ([]fs.DirEntry, error) {
				if filepath.Base(name) == c.failedDir {
					if c.failedDir == "a" {
						select {
						case <-bTaken:
						case <-time.After(5 * time.Second):
						}
					}
					return nil, errRead
				}
				if filepath.Base(name) == "b" {
					defer time.AfterFunc(50*time.Millisecond, func() { close(bTaken) })
				}
				entries, err := read(name)
				for i, e := range entries {
					if !e.IsDir() {
						entries[i] = failingInfoEntry{e, errInfo}
					}
				}
				return entries, err
			}
			sig, err := signGenerationContext(context.Background(), root, detectExtensionLayout(root), 1, 1, nil)
			if !errors.Is(err, c.want) || sig != "" {
				t.Fatalf("got %q, %v; want %v", sig, err, c.want)
			}
		})
	}
}
