//go:build !windows

package configure

import (
	"context"
	"os"
	"os/exec"
	"runtime"
)

func openBrowser(ctx context.Context, address string) error {
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "open"
	} else if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errNoDesktop
	}
	return exec.CommandContext(ctx, command, address).Run()
}
