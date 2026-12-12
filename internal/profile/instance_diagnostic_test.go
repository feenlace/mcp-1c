package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestInstallLockDiagnosticKeepsOnlyStageAndNativeCode(t *testing.T) {
	cause := &os.PathError{Op: "private operation", Path: "credential-like marker", Err: syscall.Errno(5)}
	for _, test := range []struct {
		stage       installLockStage
		cause       error
		settingsErr error
		want        string
	}{
		{installLockCreateFile, cause, errDatabase, "install-lock.create-file.native-5"},
		{installLockAcquire, cause, errDatabase, "install-lock.acquire.native-5"},
		{installLockCheckDirectory, errPrivate, errPrivate, "install-lock.check-dir.privacy"},
	} {
		failure := newInstallLockFailure(test.stage, test.cause, test.settingsErr)
		if got := InstallLockDiagnostic(fmt.Errorf("preview: %w", failure)); got != test.want {
			t.Errorf("unexpected diagnostic %q for %s", got, test.stage)
		}
		if got := failure.Error(); got != "не удалось получить блокировку установки" {
			t.Errorf("unexpected customer text %q", got)
		}
	}
	if got := InstallLockDiagnostic(cause); got != "" {
		t.Errorf("unexpected diagnostic for unrelated error %q", got)
	}
}

func TestInstallLockDiagnosticDistinguishesFailedFileCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-parent", "settings.lock")
	lock, failure := lockFile(path, tryInstanceLock)
	if lock != nil {
		lock.Close()
		t.Fatal("created a lock under a missing parent")
	}
	if failure == nil || !strings.HasPrefix(InstallLockDiagnostic(failure), "install-lock.create-file.native-") {
		t.Fatal("missing parent did not report a native create-file failure")
	}
	if lock, err := LockInstance(filepath.Dir(path)); lock != nil || err != errDatabase {
		t.Fatal("configuration lock did not preserve the original error")
	}
}
