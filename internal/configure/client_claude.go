//go:build darwin || linux

package configure

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func openPluginDir(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	return openOwned(fd, err, name)
}

func soleChild(dir *os.File, name string) bool {
	items, _ := dir.Readdirnames(2)
	return len(items) == 1 && items[0] == name
}

func identities(files ...*os.File) string {
	var result strings.Builder
	for _, file := range files {
		var stat unix.Stat_t
		unix.Fstat(int(file.Fd()), &stat)
		fmt.Fprintf(&result, ":%d:%d", stat.Dev, stat.Ino)
	}
	return result.String()
}

func manifestAt(metadata *os.File, expected []byte) (string, bool) {
	fd, err := unix.Openat(int(metadata.Fd()), pluginManifestFile,
		unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	file, err := openOwned(fd, err, pluginManifestFile)
	if err != nil {
		return "", false
	}
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(len(expected)+1)))
	return identities(file), err == nil && bytes.Equal(data, expected)
}
