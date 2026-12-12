//go:build !windows && (!linux || android)

package main

import (
	"os"
	"runtime"

	"golang.org/x/term"
)

// desktopConfigure matches the same-terminal path observed when Finder opened the Mac executable.
func desktopConfigure() bool {
	if runtime.GOOS != "darwin" || len(os.Args) != 1 || os.Getenv("SSH_CONNECTION") != "" ||
		os.Getenv("SSH_CLIENT") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return false
	}
	in, inErr := os.Stdin.Stat()
	out, outErr := os.Stdout.Stat()
	return inErr == nil && outErr == nil && os.SameFile(in, out)
}
