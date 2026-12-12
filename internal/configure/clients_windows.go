package configure

import (
	"bytes"
	"context"
	"debug/pe"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

type installedCLI struct {
	program, home, root, requested, envKey, identity string
	dir                                              *os.File
	lock                                             windows.Handle
}

func windowsClientLocation(kind string) (home, root, envKey string, err error) {
	envKey, leaf := "CODEX_HOME", ".codex"
	if kind == "claude" {
		envKey, leaf = "CLAUDE_CONFIG_DIR", ".claude"
		home = os.Getenv("USERPROFILE")
	} else {
		home, err = windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DEFAULT)
		if err != nil {
			return
		}
	}
	root = os.Getenv(envKey)
	if root == "" {
		root = filepath.Join(home, leaf)
	}
	if !filepath.IsAbs(home) || !filepath.IsAbs(root) {
		err = os.ErrInvalid
	}
	return filepath.Clean(home), filepath.Clean(root), envKey, err
}

func windowsClientProgram(binary string) (string, bool) {
	program, err := exec.LookPath(binary + ".exe")
	if err != nil {
		wrapper, _ := exec.LookPath(binary)
		return "", program != "" || wrapper != ""
	}
	if !filepath.IsAbs(program) {
		return "", true
	}
	image, err := pe.Open(program)
	if err != nil {
		return "", true
	}
	image.Close()
	return program, true
}

func (r registration) runPlatform(ctx context.Context) registrationView {
	if r.kind == "claude" {
		home, _, _, err := windowsClientLocation("claude")
		if err != nil {
			return configured("failed", "Не удалось определить личный каталог Claude Code", false)
		}
		program, _ := windowsClientProgram("claude")
		return r.runClaude(home, os.Getenv("CLAUDE_CONFIG_DIR"), program != "")
	}
	const client = "Codex"
	home, root, envKey, err := windowsClientLocation(r.kind)
	if err != nil {
		return configured("failed", "Не удалось определить личный каталог "+client+". Проверьте путь к настройкам клиента", false)
	}
	program, found := windowsClientProgram(r.kind)
	if program == "" && r.action != "remove" {
		if found {
			return configured("failed", "Этот способ установки "+client+" пока не поддерживает настройку из окна", false)
		}
		return configured("failed", "Не удалось найти установленный "+client+". После установки откройте это окно снова", false)
	}
	dir, err := openWindowsClientDir(root)
	if errors.Is(err, os.ErrNotExist) {
		if err := r.revokeMissingRoot(strings.ToLower(root)); err != nil {
			return receiptUnavailable()
		}
		if r.action != "add" {
			return absentRegistration(configured("checked", "Запись в личных настройках отсутствует", false))
		}
		if !r.listenerReady() {
			return configured("failed", "Служба недоступна. Проверьте её состояние в этом окне", false)
		}
		if parent, parentErr := openWindowsClientDir(filepath.Dir(root)); parentErr == nil {
			dir, err = openWindowsClientChild(parent, filepath.Base(root), clientRead, windows.FILE_CREATE, true)
			parent.Close()
			if errors.Is(err, os.ErrExist) {
				dir, err = openWindowsClientDir(root)
			}
		}
	}
	if err != nil {
		return configured("failed", "Не удалось открыть личные настройки "+client+". Проверьте права на каталог и его назначение", false)
	}
	defer dir.Close()
	identity, err := windowsClientID(dir)
	if err != nil {
		return configured("failed", "Не удалось подтвердить личный каталог "+client, false)
	}
	lock, err := windowsClientLock(identity)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return configured("attention", "Настройки клиента заняты. Нажмите «Проверить запись» перед повтором", false)
		}
		return configured("failed", "Не удалось заблокировать настройки клиента. Нажмите «Проверить запись» перед повтором", false)
	}
	defer windows.CloseHandle(lock)
	cli := installedCLI{program: program, home: home, root: root, requested: strings.ToLower(root), envKey: envKey, identity: identity, dir: dir, lock: lock}
	if program == "" {
		return configured("failed", "Не удалось найти Codex для удаления записи", false)
	}
	return r.codex(ctx, cli)
}

func windowsClientLock(identity string) (windows.Handle, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(`Global\mcp-1c-client-` + digest([]byte(user.User.Sid.String()+"/"+identity)))
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateEvent(nil, 1, 0, name)
	if err != nil && h != 0 {
		windows.CloseHandle(h)
	}
	return h, err
}

func (c installedCLI) sameRoot() bool {
	current, err := openWindowsClientDir(c.root)
	if err != nil {
		return false
	}
	defer current.Close()
	identity, err := windowsClientID(current)
	return err == nil && identity == c.identity
}

func (c installedCLI) call(ctx context.Context, write bool, args ...string) ([]byte, string, error) {
	if !c.sameRoot() {
		return nil, "", errCodexDirectoryChanged
	}
	if write {
		if err := checkWindowsCodexReplacement(c.dir); err != nil {
			return nil, "", errCodexConfigPermissions
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.program, args...)
	cmd.Dir = c.home
	cmd.Env = append(os.Environ(), c.envKey+"="+c.root)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if write {
		self := windows.CurrentProcess()
		// Keep both guards alive until the direct writer exits, even if the GUI dies.
		for _, handle := range []windows.Handle{c.lock, windows.Handle(c.dir.Fd())} {
			var inherited windows.Handle
			if err := windows.DuplicateHandle(self, handle, self, &inherited, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
				return nil, "", err
			}
			defer windows.CloseHandle(inherited)
			cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(inherited))
		}
	}
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return out, stderr.String(), err
}
