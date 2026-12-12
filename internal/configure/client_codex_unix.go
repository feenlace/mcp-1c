//go:build darwin || linux

package configure

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

const codexConfigDetails = "Проверьте синтаксис TOML и свойства личного config.toml. Ожидается обычный файл владельца с режимом 0600, без ACL и дополнительных жёстких ссылок."

func (c installedCLI) codexReceiptPath(path string) string { return path }

const codexDirectoryReceipt = false

func (c installedCLI) codexReceiptStamp(endpoint string) []byte { return []byte(endpoint) }

func readCodexConfig(dir *os.File) (codexConfig, error) {
	fd, err := unix.Openat(int(dir.Fd()), "config.toml", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return parseCodexConfig(nil)
	}
	file, err := openOwned(fd, err, "config.toml")
	if err != nil {
		return codexConfig{}, err
	}
	defer file.Close()
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode != unix.S_IFREG|0600 || stat.Nlink != 1 {
		return codexConfig{}, os.ErrPermission
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return codexConfig{}, err
	}
	return parseCodexConfig(data)
}
