package configure

import (
	"os"
	"os/exec"
	"strings"

	"github.com/feenlace/mcp-1c/internal/profile"
	"golang.org/x/sys/unix"
)

func openMacOwnerHome(home string, acceptsACL func(*os.File) bool) (*os.File, error) {
	fd, err := unix.Open(home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), home)
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) == nil && int(stat.Uid) == os.Geteuid() && stat.Mode&022 == 0 &&
		(profile.CheckClientDescriptorACL(fd) || acceptsACL(dir)) {
		return dir, nil
	}
	dir.Close()
	return nil, os.ErrPermission
}

func macDirectoryACL(dir *os.File) (string, bool) {
	cmd := exec.Command("/bin/ls", "-bdle", dir.Name())
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	_, tail, present := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if err != nil || !present || !sameShortcutDirectory(dir) {
		return "", false
	}
	return tail, true
}

func sameShortcutDirectory(dir *os.File) bool {
	opened, a := dir.Stat()
	current, b := os.Lstat(dir.Name())
	return a == nil && b == nil && os.SameFile(opened, current)
}

func openClaudeAccountHome(path string) (*os.File, error) {
	return openMacOwnerHome(path, func(dir *os.File) bool {
		acl, ok := macDirectoryACL(dir)
		if !ok {
			return false
		}
		switch strings.TrimSpace(acl) {
		case "0: group:everyone deny delete", "0: ABCDEFAB-CDEF-ABCD-EFAB-CDEF0000000C deny delete":
			return true
		default:
			return false
		}
	})
}
