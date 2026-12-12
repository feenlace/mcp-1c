package configure

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var errServiceStartup = errors.New("Не удалось запустить локальную службу. Проверьте доступ к личным настройкам и повторите открытие или запустите mcp-1c configure на этом компьютере")
var errLegacyOwner = errors.New("Действующая служба использует прежний вход. В её настройках нажмите «Завершить службу» и снова откройте настройки")
var errOwnerUnknown = errors.New("Запуск локальной службы не подтверждён. Повторите открытие настроек")

// OpenMarketplace asks the local owner for the settings address scoped to this chat.
func OpenMarketplace(ctx context.Context, id string, source MarketplaceSource, params *mcp.InitializeParams) error {
	return openDetached(ctx, marketplaceRole, marketplaceEntry(id, source, params))
}

func openDetached(ctx context.Context, role string, chat chatEntry) error {
	return openDetachedWithCommit(ctx, role, chat, nil, nil)
}

func openDetachedWithCommit(ctx context.Context, role string, chat chatEntry, commit func(int) error, abort func(*os.Process, <-chan struct{})) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := profile.Directory(true)
	if err != nil {
		return errPrivateSettings
	}
	startup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var child <-chan struct{}
	var owner *os.Process
	var ownerDone <-chan struct{}
	var committed bool
	defer func() {
		if abort != nil && owner != nil && !committed {
			abort(owner, ownerDone)
		}
	}()
	var exited, sawOwner, legacyOwner bool
	var handover *string
	for startup.Err() == nil {
		lock, err := profile.LockInstance(dir)
		if err != nil {
			return errPrivateSettings
		}
		if lock != nil {
			legacyOwner = false
			generation, err := instanceGeneration(lock)
			lock.Close()
			if err != nil {
				return errPrivateSettings
			}
			if exited {
				return errServiceStartup
			}
			if child == nil && (!sawOwner || handover != nil && *handover == generation) && startup.Err() == nil {
				owner, child, err = startOwner(generation, commit != nil)
				if err != nil {
					return errServiceStartup
				}
				ownerDone = child
			}
		} else {
			sawOwner = true
			entry, generation, legacy := resumeInstance(startup, dir, role, chat, true)
			legacyOwner = legacy
			if entry.browser != "" {
				if commit != nil && (owner == nil || exited) {
					return errOwnerUnknown
				}
				if err := launchBrowser(ctx, entry.browser); err != nil {
					return err
				}
				if commit == nil {
					return nil
				}
				if err := commit(owner.Pid); err != nil {
					return err
				}
				committed = true
				return nil
			}
			if generation != nil {
				// An accepted handover applies only to the owner that replied.
				handover = generation
			}
		}
		select {
		case <-child:
			child, exited = nil, true
		case <-startup.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	if legacyOwner {
		return errLegacyOwner
	}
	return errOwnerUnknown
}

func startOwner(generation string, preserveSchema bool) (*os.Process, <-chan struct{}, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	// This owner outlives the request, its client's stdio, and its process group.
	action := ServiceArg
	if preserveSchema {
		action = TrialServiceArg
	}
	cmd := exec.Command(executable, "configure", action, hex.EncodeToString([]byte(generation)))
	cmd.SysProcAttr = detachedProcess()
	cmd.Env = []string{}
	// Keep profile, executable lookup and HTTP settings in the owner's scope.
	for _, key := range []string{
		"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "MCP_1C_CACHE_DIR", "LOCALAPPDATA", "APPDATA", "ProgramFiles",
		"SYSTEMROOT", "PATH", "PATHEXT", "TMPDIR", "TMP", "TEMP",
		"CODEX_HOME", "CLAUDE_CONFIG_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR",
	} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	if runtime.GOOS == "linux" {
		for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS"} {
			if value, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return cmd.Process, done, nil
}
