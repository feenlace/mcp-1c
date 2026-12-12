//go:build darwin || linux

package configure

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"golang.org/x/sys/unix"
)

type installedCLI struct {
	program, home, root, requested, envKey string
	dir                                    *os.File
	workDir                                string
	writeLocks                             []*os.File
}

func (r registration) runPlatform(ctx context.Context) registrationView {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return configured("failed", "Не удалось определить личный каталог клиента", false)
	}
	if r.kind == "claude" {
		_, cliErr := exec.LookPath("claude")
		return r.runClaude(home, os.Getenv("CLAUDE_CONFIG_DIR"), cliErr == nil)
	}
	const binary, envKey = "codex", "CODEX_HOME"
	rootName := filepath.Join(home, ".codex")
	if setting := os.Getenv(envKey); setting != "" {
		rootName = filepath.Clean(setting)
	}
	if !filepath.IsAbs(rootName) {
		return configured("failed", "Укажите абсолютный путь к личному каталогу клиента и повторите действие", false)
	}
	root, err := filepath.EvalSymlinks(rootName)
	if errors.Is(err, os.ErrNotExist) {
		if err := r.revokeMissingRoot(rootName); err != nil {
			return receiptUnavailable()
		}
	}
	program, cliErr := exec.LookPath(binary)
	if cliErr != nil {
		view := r.manual(r.failure("Codex")+". Убедитесь, что приложение установлено.", rootName)
		if view.Command != "" {
			view.Details = "Редактор не нашёл команду " + binary + " в PATH."
		}
		return view
	}
	if errors.Is(err, os.ErrNotExist) && r.action == "add" {
		if parent, parentErr := filepath.EvalSymlinks(filepath.Dir(rootName)); parentErr == nil {
			if err = profile.CheckOwnedClientDirectory(parent); err == nil {
				err = os.Mkdir(filepath.Join(parent, filepath.Base(rootName)), 0700)
				if err == nil || os.IsExist(err) {
					root, err = filepath.EvalSymlinks(rootName)
				}
			}
		}
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && r.action == "status" {
			return absentRegistration(configured("checked", "Записи в пользовательских настройках нет", false))
		}
		if errors.Is(err, os.ErrNotExist) && r.action == "remove" {
			return absentRegistration(configured("checked", "Пользовательская запись отсутствует. Право удаления погашено", false))
		}
		return r.manual("Не удалось открыть личные настройки клиента", rootName)
	}
	rootDir, err := openClientRoot(root)
	if err != nil {
		view := r.manual("Нет доступа к личным настройкам клиента. Обратитесь к специалисту", root)
		view.Details = "Каталог настроек должен принадлежать текущему пользователю и не должен разрешать запись другим пользователям."
		return view
	}
	defer rootDir.Close()
	if err := unix.Flock(int(rootDir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return configured("attention", "Настройки клиента заняты. Нажмите «Проверить запись» перед повтором", false)
	}
	cli := installedCLI{program: program, home: home, root: root, requested: rootName, envKey: envKey, dir: rootDir}
	return r.codex(ctx, cli)
}

func openClientRoot(path string) (*os.File, error) {
	if err := profile.CheckOwnedClientDirectory(path); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	return openOwned(fd, err, path)
}

func openOwned(fd int, err error, name string) (*os.File, error) {
	if err != nil {
		return nil, err
	}
	handle := os.NewFile(uintptr(fd), name)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || int(stat.Uid) != os.Geteuid() || stat.Mode&022 != 0 || !profile.CheckClientDescriptorACL(fd) {
		handle.Close()
		return nil, os.ErrPermission
	}
	return handle, nil
}

func (c installedCLI) sameRoot() bool {
	opened, firstErr := c.dir.Stat()
	current, secondErr := os.Lstat(c.root)
	return firstErr == nil && secondErr == nil && os.SameFile(opened, current)
}

func (c installedCLI) call(ctx context.Context, write bool, args ...string) ([]byte, string, error) {
	dir := c.home
	if c.workDir != "" {
		dir = c.workDir
	}
	return c.callFrom(ctx, dir, append(os.Environ(), c.envKey+"="+c.root), write, args...)
}

func (c installedCLI) callFrom(ctx context.Context, dir string, env []string, write bool, args ...string) ([]byte, string, error) {
	if !c.sameRoot() {
		return nil, "", os.ErrPermission
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.program, args...)
	cmd.Dir = dir
	cmd.Env = env
	if write {
		// Inherited flock keeps a replacement GUI behind a writer orphaned by a crash.
		cmd.ExtraFiles = append([]*os.File{c.dir}, c.writeLocks...)
	}
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return out, stderr.String(), err
}
