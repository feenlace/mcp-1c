package profile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const InstanceLockFile = "configure.lock"

type installLockStage string

const (
	installLockResolveDirectory installLockStage = "resolve-dir"
	installLockCreateDirectory  installLockStage = "create-dir"
	installLockCheckDirectory   installLockStage = "check-dir"
	installLockCreateFile       installLockStage = "create-file"
	installLockCheckFile        installLockStage = "check-file"
	installLockOpenFile         installLockStage = "open-file"
	installLockAcquire          installLockStage = "acquire"
)

type installLockFailure struct {
	code        string
	settingsErr error
}

func (*installLockFailure) Error() string {
	return "не удалось получить блокировку установки"
}

func newInstallLockFailure(stage installLockStage, cause, settingsErr error) *installLockFailure {
	category := "unavailable"
	var native syscall.Errno
	if errors.As(cause, &native) && native != 0 {
		category = fmt.Sprintf("native-%d", uint64(native))
	} else if cause == errPrivate || settingsErr == errPrivate {
		category = "privacy"
	}
	return &installLockFailure{code: "install-lock." + string(stage) + "." + category, settingsErr: settingsErr}
}

// InstallLockDiagnostic returns only the safe stage and native code for installer lock failures.
func InstallLockDiagnostic(err error) string {
	var failure *installLockFailure
	if errors.As(err, &failure) {
		return failure.code
	}
	return ""
}

// LockInstance keeps the ownership lock until the returned file is closed.
func LockInstance(dir string) (*os.File, error) {
	f, failure := lockFile(filepath.Join(dir, InstanceLockFile), tryInstanceLock)
	if failure != nil {
		return nil, failure.settingsErr
	}
	return f, nil
}

// OpenInstanceGeneration opens the private ownership file without competing for its lock.
func OpenInstanceGeneration(dir string) (*os.File, error) {
	path := filepath.Join(dir, InstanceLockFile)
	if err := checkPrivate(path, false); err != nil {
		return nil, err
	}
	return os.Open(path)
}

// LockInstallTarget keeps the installer lock for one canonical infobase identity until closed.
func LockInstallTarget(target string) (*os.File, error) {
	dir, err := installLockDirectory()
	if err != nil {
		return nil, newInstallLockFailure(installLockResolveDirectory, err, errDatabase)
	}
	if err := createDirectory(dir); err != nil && !os.IsExist(err) {
		return nil, newInstallLockFailure(installLockCreateDirectory, err, errDatabase)
	}
	if err := checkPrivate(dir, true); err != nil {
		return nil, newInstallLockFailure(installLockCheckDirectory, err, errPrivate)
	}
	f, failure := lockFile(filepath.Join(dir, fmt.Sprintf("install-%x.lock", sha256.Sum256([]byte(target)))), tryInstanceLock)
	if failure != nil {
		return nil, failure
	}
	return f, nil
}

func lockFile(path string, tryLock func(*os.File) (bool, error)) (*os.File, *installLockFailure) {
	stage := installLockCreateFile
	if err := ownNewFiles(); err != nil {
		return nil, newInstallLockFailure(stage, err, errDatabase)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if os.IsExist(err) {
		if err := checkPrivate(path, false); err != nil {
			return nil, newInstallLockFailure(installLockCheckFile, err, errPrivate)
		}
		stage = installLockOpenFile
		f, err = os.OpenFile(path, os.O_RDWR, 0600)
	}
	if err != nil {
		return nil, newInstallLockFailure(stage, err, errDatabase)
	}
	locked, err := tryLock(f)
	if !locked {
		f.Close()
	}
	if err != nil {
		return nil, newInstallLockFailure(installLockAcquire, err, errDatabase)
	}
	if !locked {
		return nil, nil
	}
	return f, nil
}
