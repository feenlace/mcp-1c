package dump

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	t.Run("VanishedDuringRetry", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		file := f.openMarker(t)
		reserve := removalReservePath(filepath.Dir(f.genDir), f.sig)
		originalDecision := beforeGenerationDecision
		defer func() { beforeGenerationDecision = originalDecision }()
		var deleteErr error
		beforeGenerationDecision = func(stage, path string) {
			if stage == "reserve-busy" && path == f.genDir {
				deleteErr = os.RemoveAll(reserve)
			}
		}
		f.rebuildAfterSharingConflict(t, func() error {
			if err := file.Close(); err != nil {
				return err
			}
			if err := os.Rename(f.genDir, reserve); err != nil {
				return err
			}
			// A delete may remain pending until the saved identity handle closes.
			_ = os.RemoveAll(reserve)
			_, err := os.Lstat(f.genDir)
			if !os.IsNotExist(err) {
				return fmt.Errorf("old generation did not leave its canonical path: %v", err)
			}
			return nil
		})
		if deleteErr != nil {
			t.Fatal(deleteErr)
		}
		if _, err := os.Lstat(reserve); !os.IsNotExist(err) {
			t.Fatalf("the old reserve remains: %v", err)
		}
		f.requireReplacement(t)
	})
	for _, restore := range []bool{true, false} {
		t.Run(fmt.Sprintf("LegacyLateReader/restore=%t", restore), func(t *testing.T) {
			f := newWindowsRebuildFixture(t)
			file := f.openMarker(t)
			reserve := removalReservePath(filepath.Dir(f.genDir), f.sig)
			var late *readerRegistration
			defer func() { late.Close() }()
			var restoreErr error
			var sawReserve bool
			originalDecision := beforeGenerationDecision
			defer func() { beforeGenerationDecision = originalDecision }()
			beforeGenerationDecision = func(stage, path string) {
				if sawReserve || stage != "reserve-busy" || path != f.genDir {
					return
				}
				sawReserve = true
				if _, err := os.Lstat(f.genDir); !os.IsNotExist(err) {
					restoreErr = fmt.Errorf("reindex occupied the legacy reserve's canonical name: %v", err)
					return
				}
				if restore {
					restoreErr = os.Rename(reserve, f.genDir)
				}
			}
			move := func() error {
				if err := file.Close(); err != nil {
					return err
				}
				var err error
				late, err = registerReader(f.genDir)
				if err != nil {
					return err
				}
				if err := os.Rename(f.genDir, reserve); err != nil {
					return err
				}
				return readerClaimVisible(filepath.Join(reserve, readersDirName), filepath.Base(late.path))
			}
			if restore {
				f.rebuildAfterSharingConflict(t, move)
			} else {
				observer := &windowsSharingLogObserver{levelRecorder: &levelRecorder{}, gen: f.sig, onBusy: move}
				prev := slog.Default()
				slog.SetDefault(slog.New(observer))
				err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig)
				slog.SetDefault(prev)
				if observer.err != nil || observer.conflicts != 1 || !errors.Is(err, errGenerationWait) {
					t.Fatalf("want bounded wait preserving the legacy reserve: conflicts=%d fixture=%v err=%v",
						observer.conflicts, observer.err, err)
				}
				if _, err := os.Lstat(f.genDir); !os.IsNotExist(err) {
					t.Fatalf("reindex occupied the legacy reserve's canonical name: %v", err)
				}
				restoreErr = os.Rename(reserve, f.genDir)
			}
			if !sawReserve || restoreErr != nil {
				t.Fatalf("legacy reserve check/restore: observed=%t error=%v", sawReserve, restoreErr)
			}
			requireRebuildMarker(t, f.marker, "original")
			if err := checkServeClaimEntry(late, f.genDir); err != nil {
				t.Fatal(err)
			}
			f.requireSearch(t)
			late.Close()
			if err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
				t.Fatal(err)
			}
			f.requireReplacement(t)
		})
	}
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

func TestFirstBuildWindowsSharing(t *testing.T) {
	for _, lasting := range []bool{false, true} {
		t.Run(fmt.Sprintf("lasting=%t", lasting), func(t *testing.T) {
			dir, cache := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, "Catalogs/Проба/Ext/ObjectModule.bsl",
				"Процедура Проба()\n\t// маркерПроба\nКонецПроцедуры\n")
			original := moveGenerationIntoPlace
			defer func() { moveGenerationIntoPlace = original }()
			attempts := 0
			moveGenerationIntoPlace = func(stage, genDir string) error {
				attempts++
				if lasting || attempts <= 3 {
					file, err := os.Open(filepath.Join(stage, readySentinelName))
					if err != nil {
						t.Fatal(err)
					}
					defer file.Close()
				}
				return original(stage, genDir)
			}
			gen, err := PrepareServeGeneration(t.Context(), dir, cache, false)
			defer gen.Release()
			published := generationReadyDir(serveClaimGenDir(t, dir, cache, mustGenSig(t, dir)))
			if !lasting && (err != nil || !published || attempts != 4) {
				t.Fatalf("a brief hold cost the build: published=%t attempts=%d error=%v", published, attempts, err)
			}
			if lasting && (generationClaimBusyCode(err) == 0 || published || attempts < 2) {
				t.Fatalf("want the refusal of Windows after a bounded wait: published=%t attempts=%d error=%v", published, attempts, err)
			}
		})
	}
}

func TestGenerationArenaWindowsPreservesReadyOnLockAccessDenied(t *testing.T) {
	f := newWindowsRebuildFixture(t)
	lockPath := filepath.Join(filepath.Dir(f.genDir), generationLockName)
	original, err := windows.GetNamedSecurityInfo(lockPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := original.DACL()
	if err != nil {
		t.Fatal(err)
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := tokenUser.User.Sid.String()
	deny, err := windows.SecurityDescriptorFromString("D:P(D;;GR;;;" + sid + ")(A;;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	denied, _, err := deny.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(lockPath, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, denied, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := windows.SetNamedSecurityInfo(lockPath, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Error(err)
		}
	})
	if lock, err := tryGenerationLock(lockPath); !errors.Is(err, os.ErrPermission) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("the lock fixture did not deny access: %v", err)
	}
	gen, err := PrepareServeGeneration(t.Context(), f.dumpDir, f.cacheDir, true)
	defer gen.Release()
	if err != nil || gen.cacheUse != CacheKept {
		t.Fatalf("reindex did not preserve the readable generation: %v", err)
	}
	requireRebuildMarker(t, f.marker, "original")
	if err := checkServeClaimEntry(gen.claim(), f.genDir); err != nil {
		t.Fatal(err)
	}
	f.requireSearch(t)
}

func TestGenerationArenaWindowsReservationErrorsLeaveTargetAlone(t *testing.T) {
	t.Run("destination", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		original := moveGenerationForRemoval
		defer func() { moveGenerationForRemoval = original }()
		var occupied string
		moveGenerationForRemoval = func(from, to string, retry bool) (bool, error) {
			occupied = to
			if err := os.Mkdir(to, 0o700); err != nil {
				return false, err
			}
			return original(from, to, retry)
		}
		if err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
			t.Fatal(err)
		}
		requireRebuildMarker(t, f.marker, "original")
		if _, err := os.Stat(occupied); err != nil {
			t.Fatalf("occupied destination was disturbed: %v", err)
		}
		f.requireSearch(t)
	})
	t.Run("reserve-disappeared", func(t *testing.T) {
		f := newWindowsRebuildFixture(t)
		original := moveGenerationForRemoval
		defer func() { moveGenerationForRemoval = original }()
		moveGenerationForRemoval = func(from, to string, retry bool) (bool, error) {
			moved, err := original(from, to, retry)
			if err != nil || !moved {
				return moved, err
			}
			return true, os.RemoveAll(to)
		}
		err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig)
		if err == nil || !strings.Contains(err.Error(), "restoring held generation") || generationReadyDir(f.genDir) {
			t.Fatalf("disappearance after reserving must not authorize publication: %v", err)
		}
		moveGenerationForRemoval = original
		if err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
			t.Fatal(err)
		}
		f.requireReplacement(t)
	})
}

func TestGenerationArenaWindowsRefusesLegacyReserveJunction(t *testing.T) {
	f := newWindowsRebuildFixture(t)
	gensDir := filepath.Dir(f.genDir)
	ordinary := filepath.Join(gensDir, "ordinary-fixture")
	if err := os.Rename(f.genDir, ordinary); err != nil {
		t.Fatal(err)
	}
	reserve := removalReservePath(gensDir, f.sig)
	mklinkJunction(t, gensDir, filepath.Base(reserve), filepath.Base(ordinary))
	err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig)
	if err == nil || !strings.Contains(err.Error(), "not an ordinary directory") || generationReadyDir(f.genDir) {
		t.Fatalf("reindex did not refuse the non-ordinary reserve: %v", err)
	}
	requireRebuildMarker(t, filepath.Join(ordinary, filepath.Base(f.marker)), "original")
	if _, err := os.Lstat(reserve); err != nil {
		t.Fatalf("reindex changed the legacy reserve entry: %v", err)
	}
}

func TestGenerationArenaWindowsLeavesForeignAndMalformedReserves(t *testing.T) {
	f := newWindowsRebuildFixture(t)
	gensDir := filepath.Dir(f.genDir)
	foreignSig := strings.Repeat("a", len(f.sig))
	if f.sig == foreignSig {
		foreignSig = strings.Repeat("b", len(f.sig))
	}
	foreign := removalReservePath(gensDir, foreignSig)
	if err := os.Rename(f.genDir, foreign); err != nil {
		t.Fatal(err)
	}
	malformed := filepath.Join(gensDir, generationReservePrefix+f.sig+"-123x-1000")
	if err := os.Mkdir(malformed, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{foreign, malformed} {
		ageDirTree(t, path, time.Now().Add(-2*buildDirStaleAfter))
	}
	err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig)
	if !errors.Is(err, errGenerationWait) || generationReadyDir(f.genDir) {
		t.Fatalf("reindex did not preserve the unresolved matching reserve: %v", err)
	}
	if err := os.Remove(malformed); err != nil {
		t.Fatalf("the malformed reserve was removed or changed: %v", err)
	}
	requireRebuildMarker(t, filepath.Join(foreign, filepath.Base(f.marker)), "original")
	if err := ForceRebuildGeneration(f.dumpDir, f.cacheDir, f.sig); err != nil {
		t.Fatal(err)
	}
	requireRebuildMarker(t, filepath.Join(foreign, filepath.Base(f.marker)), "original")
	f.requireReplacement(t)
}

func TestGenerationArenaRecoversAbandonedWindowsReserveOnDirectBuild(t *testing.T) {
	for _, force := range []bool{true, false} {
		t.Run(fmt.Sprintf("force=%t", force), func(t *testing.T) {
			f := newWindowsRebuildFixture(t)
			reserve := removalReservePath(filepath.Dir(f.genDir), f.sig)
			if err := os.Rename(f.genDir, reserve); err != nil {
				t.Fatal(err)
			}
			ageDirTree(t, reserve, time.Now().Add(-2*buildDirStaleAfter))
			build := BuildGeneration
			if force {
				build = ForceRebuildGeneration
			}
			if err := build(f.dumpDir, f.cacheDir, f.sig); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(reserve); !os.IsNotExist(err) {
				t.Fatalf("unheld abandoned reserve remains: %v", err)
			}
			f.requireReplacement(t)
		})
	}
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
