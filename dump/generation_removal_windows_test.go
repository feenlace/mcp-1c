package dump

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestGenerationClaimBusyCode(t *testing.T) {
	tests := []struct {
		err  error
		want windows.Errno
	}{
		{windows.ERROR_ACCESS_DENIED, windows.ERROR_ACCESS_DENIED},
		{windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION},
		{windows.ERROR_FILE_NOT_FOUND, 0},
		{windows.ERROR_PATH_NOT_FOUND, 0},
		{windows.ERROR_ALREADY_EXISTS, 0},
		{fs.ErrPermission, 0},
	}
	for _, tt := range tests {
		err := fmt.Errorf("claim failed: %w", &os.LinkError{Op: "rename", Err: tt.err})
		if got := generationClaimBusyCode(err); got != tt.want {
			t.Errorf("classifying %v: got %d, want %d", tt.err, uint32(got), uint32(tt.want))
		}
	}
}

func TestGenerationDirectoryFileID(t *testing.T) {
	tests := []struct {
		name string
		file [16]byte
		want bool
	}{
		{name: "unsupported"},
		{
			name: "nonunique",
			file: [16]byte{
				0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
				0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
			},
		},
		{name: "valid with zero upper bytes", file: [16]byte{1}, want: true},
	}
	for _, tt := range tests {
		id := generationDirectoryID{volume: 1, file: tt.file}
		if got := id.hasKnownFileID(); got != tt.want {
			t.Errorf("%s: identity admitted = %t, want %t", tt.name, got, tt.want)
		}
	}
}

func TestForceRebuildGeneration_WindowsSharing(t *testing.T) {
	t.Run("Transient", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		file := f.openMarker(t)
		f.rebuildAfterSharingConflict(t, file.Close)
		f.requireReplacement(t)
	})
	t.Run("Lasting", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		file := f.openMarker(t)
		logs := f.rebuildAfterSharingConflict(t, nil)
		err := windowsForceDropError(logs)
		if generationClaimBusyCode(err) == 0 ||
			(!strings.Contains(err.Error(), "opening generation removal handle") &&
				!strings.Contains(err.Error(), "renaming generation by handle")) {
			t.Fatalf("want a terminal sharing error from an added attempt, got %v", err)
		}
		requireRebuildMarker(t, f.marker, "original")
		f.requireSearch(t)
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
			t.Fatal(err)
		}
		f.requireReplacement(t)
	})
	t.Run("LateReader", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		file := f.openMarker(t)
		var reader *readerRegistration
		defer func() { reader.Close() }()
		logs := f.rebuildAfterSharingConflict(t, func() error {
			if err := file.Close(); err != nil {
				return err
			}
			var err error
			reader, err = registerReader(f.genDir)
			return err
		})
		if !strings.Contains(strings.Join(logs.atLevel(slog.LevelWarn), "\n"), "reindex: a live reader holds") {
			t.Fatal("late reader did not stop the retry")
		}
		if err := checkServeClaimEntry(reader, f.genDir); err != nil {
			t.Fatal(err)
		}
		requireRebuildMarker(t, f.marker, "original")
		f.requireSearch(t)
	})
	t.Run("IncompleteRegistry", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		file := f.openMarker(t)
		logs := f.rebuildAfterSharingConflict(t, func() error {
			if err := file.Close(); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(f.genDir, readersDirName), nil, 0o644)
		})
		if err := windowsForceDropError(logs); err == nil || !strings.Contains(err.Error(), "reader registry") {
			t.Fatalf("want a registry refusal, got %v", err)
		}
		requireRebuildMarker(t, f.marker, "original")
		f.requireSearch(t)
	})
	t.Run("ChangedDirectory", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		replacementCache := t.TempDir()
		if err := BuildGeneration(f.dumpDir, replacementCache, f.sig); err != nil {
			t.Fatal(err)
		}
		replacement := serveClaimGenDir(t, f.dumpDir, replacementCache, f.sig)
		if err := os.WriteFile(filepath.Join(replacement, "rebuild-probe"), []byte("replacement"), 0o644); err != nil {
			t.Fatal(err)
		}
		saved := filepath.Join(replacementCache, "original")
		file := f.openMarker(t)
		logs := f.rebuildAfterSharingConflict(t, func() error {
			if err := file.Close(); err != nil {
				return err
			}
			if err := os.Rename(f.genDir, saved); err != nil {
				return err
			}
			return os.Rename(replacement, f.genDir)
		})
		if err := windowsForceDropError(logs); err == nil || !strings.Contains(err.Error(), "generation directory changed") {
			t.Fatalf("want an identity-change refusal, got %v", err)
		}
		requireRebuildMarker(t, f.marker, "replacement")
		requireRebuildMarker(t, filepath.Join(saved, "rebuild-probe"), "original")
		f.requireSearch(t)
	})
}

type windowsRebuildFixture struct {
	dumpDir, cacheDir, sig, genDir, marker string
}

func newWindowsRebuildFixture(t *testing.T) windowsRebuildFixture {
	t.Helper()
	f := windowsRebuildFixture{dumpDir: t.TempDir(), cacheDir: t.TempDir()}
	mkBSLFile(t, f.dumpDir, "Catalogs/Проба/Ext/ObjectModule.bsl",
		"Процедура Проба()\n\t// маркерПроба\nКонецПроцедуры\n")
	f.sig = mustGenSig(t, f.dumpDir)
	if err := BuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
		t.Fatal(err)
	}
	f.genDir = serveClaimGenDir(t, f.dumpDir, f.cacheDir, f.sig)
	f.marker = filepath.Join(f.genDir, "rebuild-probe")
	if err := os.WriteFile(f.marker, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f windowsRebuildFixture) openMarker(t *testing.T) *os.File {
	t.Helper()
	file, err := os.Open(f.marker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

type windowsSharingLogObserver struct {
	*levelRecorder
	gen       string
	onBusy    func() error
	conflicts int
	err       error
}

func (o *windowsSharingLogObserver) Handle(ctx context.Context, r slog.Record) error {
	if r.Level == slog.LevelInfo && r.Message == "reindex: Windows removal claim is busy" {
		var gen, stage string
		var code uint64
		r.Attrs(func(a slog.Attr) bool {
			switch a.Key {
			case "gen":
				gen = a.Value.String()
			case "stage":
				stage = a.Value.String()
			case "errno":
				code = a.Value.Uint64()
			}
			return true
		})
		if gen == o.gen && stage == "rename" &&
			(code == uint64(windows.ERROR_ACCESS_DENIED) || code == uint64(windows.ERROR_SHARING_VIOLATION)) {
			o.conflicts++
			if o.conflicts == 1 && o.onBusy != nil {
				o.err = o.onBusy()
			}
		}
	}
	return o.levelRecorder.Handle(ctx, r)
}

func (f windowsRebuildFixture) rebuildAfterSharingConflict(t *testing.T, onBusy func() error) *levelRecorder {
	t.Helper()
	observer := &windowsSharingLogObserver{levelRecorder: &levelRecorder{}, gen: f.sig, onBusy: onBusy}
	prev := slog.Default()
	slog.SetDefault(slog.New(observer))
	defer slog.SetDefault(prev)
	if err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
		t.Fatal(err)
	}
	if observer.conflicts != 1 || observer.err != nil {
		t.Fatalf("want one original sharing refusal, got %d with fixture error %v", observer.conflicts, observer.err)
	}
	return observer.levelRecorder
}

func windowsForceDropError(logs *levelRecorder) error {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for _, r := range logs.records {
		if r.Level != slog.LevelError || !strings.HasPrefix(r.Message, "reindex: refusing to drop the current generation") {
			continue
		}
		var err error
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "error" {
				err, _ = a.Value.Any().(error)
			}
			return err == nil
		})
		return err
	}
	return nil
}

func (f windowsRebuildFixture) requireReplacement(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(f.marker); !os.IsNotExist(err) {
		t.Fatalf("generation did not rebuild, marker stat: %v", err)
	}
	f.requireSearch(t)
}

func (f windowsRebuildFixture) requireSearch(t *testing.T) {
	t.Helper()
	idx, err := OpenGenerationReadOnly(f.dumpDir, f.cacheDir, f.sig)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	if err := idx.BuildError(); err != nil {
		t.Fatal(err)
	}
	matches, total, err := idx.Search(SearchParams{Query: "маркерПроба", Mode: SearchModeSmart, Limit: 10})
	if err != nil || len(matches) != 1 || total != 1 {
		t.Fatalf("want one match from the published generation, got %d/%d: %v", len(matches), total, err)
	}
}

func requireRebuildMarker(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("want marker %q, got %q: %v", want, data, err)
	}
}

func TestGenerationDirectoryIdentityThroughJunction(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "parent", "directory")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(target, "rebuild-probe")
	if err := os.WriteFile(marker, []byte("target"), 0o644); err != nil {
		t.Fatal(err)
	}
	mklinkJunction(t, root, "linked-parent", "parent")
	mklinkJunction(t, root, "linked-leaf", `parent\directory`)
	identity := func(path string, access, share uint32) (generationDirectoryID, error) {
		name, err := generationWindowsPath(path)
		if err != nil {
			t.Fatal(err)
		}
		handle, err := openGenerationDirectory(&name[0], access, share)
		if err != nil {
			t.Fatalf("open %s with access %#x: %v", path, access, err)
		}
		defer windows.CloseHandle(handle)
		return generationDirectoryIdentity(handle)
	}
	direct, err := identity(target, windows.FILE_READ_ATTRIBUTES, generationFullShare)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []struct{ access, share uint32 }{
		{windows.FILE_READ_ATTRIBUTES, generationFullShare},
		{windows.FILE_READ_ATTRIBUTES | windows.DELETE, generationReadShare},
	} {
		got, err := identity(filepath.Join(root, "linked-parent", "directory"), mode.access, mode.share)
		if err != nil || got != direct {
			t.Fatalf("ordinary directory under linked parent: same ID=%v, error=%v", got == direct, err)
		}
		_, err = identity(filepath.Join(root, "linked-leaf"), mode.access, mode.share)
		if err == nil || !strings.Contains(err.Error(), "not an ordinary directory") {
			t.Fatalf("final junction did not fail ordinary-directory admission: %v", err)
		}
	}
	requireRebuildMarker(t, marker, "target")
}
