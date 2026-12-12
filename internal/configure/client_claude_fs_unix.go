//go:build darwin || linux

package configure

import (
	"crypto/rand"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

type claudeFileMetadata struct {
	mode uint32
	gid  uint32
}

func openClaudeParent(path string, accountHome bool) (*os.File, error) {
	if accountHome {
		return openClaudeAccountHome(path)
	}
	return openClientRoot(path)
}
func openClaudeChild(dir *os.File, name string) (*os.File, error) { return openPluginDir(dir, name) }

func createClaudeChild(parent *os.File, name string) (*os.File, error) {
	if err := unix.Mkdirat(int(parent.Fd()), name, 0700); err != nil {
		return nil, err
	}
	return openClaudeChild(parent, name)
}

func claudeDirectoryIdentity(dir *os.File) (string, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &stat); err != nil {
		return "", err
	}
	return identities(dir), nil
}

func lockClaudeTarget(t *claudeTarget) (func(), error) {
	if err := unix.Flock(int(t.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errClaudeConfigBusy
	}
	return func() {}, nil // The verified directory handle owns the lock.
}

func readClaudeFile(dir *os.File, name string, limit int64) (claudeConfigSnapshot, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return claudeConfigSnapshot{}, nil
	}
	f, err := openOwned(fd, err, name)
	if err != nil {
		return claudeConfigSnapshot{}, err
	}
	defer f.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 {
		return claudeConfigSnapshot{}, os.ErrPermission
	}
	var reader io.Reader = f
	if limit > 0 {
		reader = io.LimitReader(reader, limit+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil || limit > 0 && int64(len(data)) > limit {
		return claudeConfigSnapshot{}, errors.Join(err, os.ErrInvalid)
	}
	return claudeConfigSnapshot{data, identities(f), claudeFileMetadata{uint32(stat.Mode) & 0777, stat.Gid}}, nil
}

type claudeStage struct {
	parent int
	name   string
}

func stageClaudeFile(dir *os.File, before claudeConfigSnapshot, content []byte) (*claudeStage, error) {
	stage := &claudeStage{int(dir.Fd()), ".mcp-1c-claude-" + rand.Text()}
	fd, err := unix.Openat(stage.parent, stage.name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), stage.name)
	_, err = file.Write(content)
	if err == nil && before.id != "" {
		err = errors.Join(unix.Fchown(fd, -1, int(before.metadata.gid)), unix.Fchmod(fd, before.metadata.mode))
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		stage.close()
		return nil, err
	}
	return stage, nil
}

func (stage *claudeStage) close() { unix.Unlinkat(stage.parent, stage.name, 0) }

func (stage *claudeStage) publish(name string, replace bool) error {
	if replace {
		return unix.Renameat(stage.parent, stage.name, stage.parent, name)
	}
	if err := unix.Linkat(stage.parent, stage.name, stage.parent, name, 0); err != nil {
		return err
	}
	// The published copy must have one link before private-file readback.
	return unix.Unlinkat(stage.parent, stage.name, 0)
}

func claudeDirectPolicy(home, override, server, endpoint string) string { return "" }
