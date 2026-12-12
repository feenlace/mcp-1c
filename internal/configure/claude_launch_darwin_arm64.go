//go:build darwin && arm64

package configure

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

const qualifiedClaudeVersion = "2.1.281"
const claudeSigningRequirement = `anchor apple generic and identifier "com.anthropic.claude-code" and certificate leaf[subject.OU] = "Q6L2SF6YDW"`

type claudeDefaultLaunch struct {
	Root, RootIdentity, Project string
	PID                         int
	Started                     unix.Timeval
}

// Capture from the Marketplace child before handing off to the settings owner.
// The launch establishes context for a later effective policy and passport check.
func captureClaudeDefaultLaunch(ctx context.Context) (claudeDefaultLaunch, bool) {
	if os.Getenv("CLAUDE_CONFIG_DIR") != "" {
		return claudeDefaultLaunch{}, false
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return claudeDefaultLaunch{}, false
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return claudeDefaultLaunch{}, false
	}
	handle, err := openClientRoot(filepath.Join(home, ".claude"))
	if err != nil {
		return claudeDefaultLaunch{}, false
	}
	defer handle.Close()

	cwd, err := os.Getwd()
	if err != nil {
		return claudeDefaultLaunch{}, false
	}
	project, err := filepath.EvalSymlinks(cwd)
	if err != nil || project != os.Getenv("CLAUDE_PROJECT_DIR") {
		return claudeDefaultLaunch{}, false
	}
	program := filepath.Join(home, ".local", "share", "claude", "versions", qualifiedClaudeVersion)
	pid := os.Getppid()
	before, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || pid <= 1 || before.Proc.P_starttime == (unix.Timeval{}) ||
		before.Eproc.Ucred.Uid != uint32(os.Geteuid()) || before.Eproc.Pcred.P_ruid != uint32(os.Getuid()) ||
		!signedClaudeProcess(ctx, pid, program) {
		return claudeDefaultLaunch{}, false
	}
	if !defaultClaudeArgv(pid, program) {
		return claudeDefaultLaunch{}, false
	}
	after, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || os.Getppid() != pid || after.Proc.P_starttime != before.Proc.P_starttime ||
		after.Eproc.Ucred.Uid != before.Eproc.Ucred.Uid || after.Eproc.Pcred.P_ruid != before.Eproc.Pcred.P_ruid {
		return claudeDefaultLaunch{}, false
	}
	return claudeDefaultLaunch{handle.Name(), identities(handle), project, pid, before.Proc.P_starttime}, true
}

func defaultClaudeArgv(pid int, program string) bool {
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	defer clear(data)
	return err == nil && claudeArglessExecutable(data, program)
}

func claudeArglessExecutable(data []byte, program string) bool {
	// The native record starts with argc and the executable path, before argv and env.
	if len(data) < 4 || binary.NativeEndian.Uint32(data) != 1 {
		return false
	}
	executable, rest, ok := bytes.Cut(data[4:], []byte{0})
	if !ok || string(executable) != program {
		return false
	}
	arg, _, ok := bytes.Cut(bytes.TrimLeft(rest, "\x00"), []byte{0})
	return ok && len(arg) != 0
}

func signedClaudeProcess(ctx context.Context, pid int, program string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	live := "+" + strconv.Itoa(pid)
	if !verifyAnthropicCLI(ctx, program) ||
		exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", live).Run() != nil {
		return false
	}
	installedHash := claudeCodeHash(ctx, program)
	return installedHash != "" && installedHash == claudeCodeHash(ctx, live)
}

func verifyAnthropicCLI(ctx context.Context, program string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "-R="+claudeSigningRequirement, program).Run() == nil
}

func claudeCodeHash(ctx context.Context, target string) string {
	out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-dvvv", target).CombinedOutput()
	if err != nil {
		return ""
	}
	for line := range bytes.SplitSeq(out, []byte{'\n'}) {
		if hash, ok := bytes.CutPrefix(line, []byte("CDHash=")); ok && len(hash) == 40 {
			if _, err := hex.DecodeString(string(hash)); err == nil {
				return string(hash)
			}
		}
	}
	return ""
}
