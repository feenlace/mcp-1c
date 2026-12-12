package configure

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/tools"
	"golang.org/x/sys/unix"
)

const shortcutUpdateResult = "shortcut-update-result.json"
const shortcutUpdateReady = "ready\n"
const shortcutPending = "Идёт проверка новой версии. После обновления настройки откроются снова"
const shortcutWorkerPending = "Ярлык обновляется. После обновления настройки откроются снова"
const shortcutCommitMarker = "FEENLACE_MCP_SHORTCUT_COMMIT"

var errShortcutTrial = errors.New("Новая версия не прошла проверку запуска. Откройте настройки прежним ярлыком")
var errShortcutRestore = errors.New("Не удалось вернуть ярлык. Его сохранённая прежняя копия осталась в папке Applications")

type shortcutUpdateRequest struct {
	Endpoint string
	OwnerPID int
}

func (e *editor) shortcutUpdateView(chat chatEntry) (bool, string) {
	e.entry.mu.Lock()
	opened := e.entry.shortcutOpened && chat.shortcutConfirmed && chat.ShortcutOpened && chat.ShortcutPin.valid() &&
		e.entry.shortcutPin == chat.ShortcutPin
	e.entry.mu.Unlock()
	var binding shortcutEnrollment
	if !opened || readShortcutJSON(e.store.Directory, shortcutEnrollmentName, &binding) != nil {
		return false, ""
	}
	var result string
	_ = readShortcutJSON(e.store.Directory, shortcutUpdateResult, &result)
	return true, result
}

func (e *editor) updateShortcut(w http.ResponseWriter, _ *http.Request, chat chatEntry) {
	e.shortcutMu.Lock()
	defer e.shortcutMu.Unlock()
	if e.install.done != nil {
		reply(w, http.StatusConflict, response{Error: extensionBusy})
		return
	}
	eligible, _ := e.shortcutUpdateView(chat)
	endpoint, ready := e.service.registrationEndpoint()
	home, err := shortcutHome(e.store.Directory)
	if !eligible || !ready || e.service.closing.Load() || e.role != standaloneRole || err != nil {
		reply(w, http.StatusConflict, response{Error: errShortcutPublisher.Error()})
		return
	}
	if e.shortcutUpdating {
		reply(w, http.StatusConflict, response{Error: "Проверка обновления уже идёт"})
		return
	}
	apps, err := openClientRoot(filepath.Join(home, "Applications"))
	if err != nil {
		reply(w, http.StatusConflict, response{Error: errShortcutOccupied.Error()})
		return
	}
	defer apps.Close()
	current, err := readShortcut(home, apps, shortcutName)
	if err != nil || current.Tag != e.version || current != chat.ShortcutPin {
		reply(w, http.StatusConflict, response{Error: errShortcutOccupied.Error()})
		return
	}
	if e.service.project.SharedWrite {
		if err := e.service.reserveProjectHandoff(); err != nil {
			reply(w, http.StatusConflict, response{Error: err.Error()})
			return
		}
		defer func() {
			if !e.shortcutUpdating {
				e.service.releaseProjectHandoff()
			}
		}()
	}
	if writeShortcutJSON(e.store.Directory, shortcutUpdateResult, shortcutPending) != nil {
		reply(w, http.StatusConflict, response{Error: errShortcutFiles.Error()})
		return
	}
	cmd := exec.Command(filepath.Join(apps.Name(), shortcutName, executablePath), "configure", ShortcutUpdateArg)
	cmd.SysProcAttr = detachedProcess()
	cmd.Env = append(os.Environ(), "HOME="+home)
	req, _ := json.Marshal(shortcutUpdateRequest{endpoint, os.Getpid()})
	cmd.Stdin = bytes.NewReader(req)
	readyPipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		_ = writeShortcutJSON(e.store.Directory, shortcutUpdateResult, errShortcutFiles.Error())
		reply(w, http.StatusConflict, response{Error: errShortcutFiles.Error()})
		return
	}
	e.shortcutUpdating = true
	go func() {
		signal, _ := io.ReadAll(io.LimitReader(readyPipe, int64(len(shortcutUpdateReady))))
		accepted := string(signal) == shortcutUpdateReady
		if accepted {
			e.stop()
		}
		_ = cmd.Wait()
		e.shortcutMu.Lock()
		if !accepted && manualShortcutPending(e.store.Directory) {
			_ = writeShortcutJSON(e.store.Directory, shortcutUpdateResult, errShortcutTrial.Error())
		}
		if e.service.project.SharedWrite {
			e.service.releaseProjectHandoff()
		}
		e.shortcutUpdating = false
		e.shortcutMu.Unlock()
	}()
	reply(w, http.StatusAccepted, response{ShortcutUpdateText: shortcutPending})
}

func RunShortcutUpdate(ctx context.Context, version string) (failure error) {
	var req shortcutUpdateRequest
	if json.NewDecoder(io.LimitReader(os.Stdin, 2048)).Decode(&req) != nil || req.OwnerPID < 1 {
		return errShortcutPublisher
	}
	uri, err := url.Parse(req.Endpoint)
	if err != nil || uri.Scheme != "http" || uri.Hostname() != "127.0.0.1" || uri.Port() == "" ||
		uri.Path != "/mcp" || uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" {
		return errShortcutPublisher
	}
	dir, err := profile.Directory(false)
	if err != nil {
		return errPrivateSettings
	}
	home, err := shortcutHome(dir)
	if err != nil {
		return err
	}
	apps, err := openClientRoot(filepath.Join(home, "Applications"))
	if err != nil {
		return errShortcutOccupied
	}
	defer apps.Close()
	current, err := readShortcut(home, apps, shortcutName)
	visibleIdentity, idErr := shortcutDirectoryID(apps, shortcutName)
	self, selfErr := os.Executable()
	selfInfo, a := os.Stat(self)
	visible, b := os.Stat(filepath.Join(apps.Name(), shortcutName, executablePath))
	if err != nil || idErr != nil || current.Tag != version || selfErr != nil || a != nil || b != nil || !os.SameFile(selfInfo, visible) {
		return errShortcutOccupied
	}
	admission, err := profile.LockShortcutUpdate(dir, false)
	if err != nil || admission == nil {
		return errManualShortcutBusy
	}
	defer admission.Close()
	defer func() {
		if failure != nil {
			_ = writeShortcutJSON(dir, shortcutUpdateResult, failure.Error())
		}
	}()

	authority, cancel := context.WithTimeout(ctx, 55*time.Second)
	cli, err := shortcutUpdateClient(authority, dir, home, req.Endpoint)
	if err != nil {
		cancel()
		return err
	}
	candidate, launcher, err := verifiedShortcutCandidate(authority, cli, current)
	cli.dir.Close()
	cancel()
	if err != nil {
		return err
	}
	source, err := acquireShortcutCandidate(ctx, dir, home, candidate, launcher)
	if err != nil {
		return err
	}
	stage, stageID, err := stageShortcut(home, apps, source, candidate)
	source.Close()
	if err != nil {
		return err
	}
	defer removeShortcutStage(apps, stage, stageID)

	// Verify the authorized owner and scope again after any download, before stopping A.
	cli, err = shortcutUpdateClient(ctx, dir, home, req.Endpoint)
	if err != nil {
		return err
	}
	cli.dir.Close()
	var old locator
	base, available := shortcutNativePassport(ctx, req.Endpoint)
	if !available || base.ProductVersion != strings.TrimPrefix(current.Tag, "v") ||
		readShortcutJSON(dir, locatorName, &old) != nil || old.PID != req.OwnerPID || old.Role != standaloneRole ||
		!shortcutStillMatches(home, apps, shortcutName, current, visibleIdentity) || ctx.Err() != nil {
		return errShortcutPublisher
	}
	if err := writeShortcutJSON(dir, shortcutUpdateResult, shortcutWorkerPending); err != nil {
		return errShortcutFiles
	}
	if _, err := io.WriteString(os.Stdout, shortcutUpdateReady); err != nil {
		return errShortcutTrial
	}

	trial, err := startShortcutTrial(ctx, dir, filepath.Join(apps.Name(), stage, executablePath))
	if err != nil {
		return errShortcutTrial
	}
	trialOK := verifyShortcutOwner(ctx, dir, req.Endpoint, trial.process.Pid, trial.done, candidate, base)
	if !trial.stop() || !trialOK || ctx.Err() != nil {
		return errShortcutTrial
	}

	if !shortcutStillMatches(home, apps, shortcutName, current, visibleIdentity) ||
		!shortcutStillMatches(home, apps, stage, candidate, stageID) {
		return errShortcutOccupied
	}
	fd := int(apps.Fd())
	if err := unix.RenameatxNp(fd, stage, fd, shortcutName, unix.RENAME_SWAP); err != nil {
		return errShortcutFiles
	}
	committed := false
	defer func() {
		if committed {
			removeShortcutStage(apps, stage, visibleIdentity)
			return
		}
		lock, err := profile.LockInstance(dir)
		if err != nil || lock == nil {
			failure = errShortcutRestore
			return
		}
		defer lock.Close()
		if !shortcutStillMatches(home, apps, shortcutName, candidate, stageID) ||
			!shortcutStillMatches(home, apps, stage, current, visibleIdentity) ||
			unix.RenameatxNp(fd, stage, fd, shortcutName, unix.RENAME_SWAP) != nil {
			failure = errShortcutRestore
		}
	}()

	if !commitOrdinaryShortcut(ctx, dir, filepath.Join(apps.Name(), shortcutName, executablePath), req.Endpoint, candidate, base) {
		return errShortcutTrial
	}
	committed = true
	_ = writeShortcutJSON(dir, shortcutUpdateResult, "Ярлык обновлён до "+strings.TrimPrefix(candidate.Tag, "v"))
	return nil
}

func acquireShortcutCandidate(ctx context.Context, dir, home string, candidate shortcutPackage, launcher []byte) (*os.File, error) {
	file, err := openPackageBinary(home, candidate)
	if err == nil {
		// The worker will verify the bytes before launching the staged candidate.
		return file, nil
	}
	cache, resolveErr := candidate.source(home)
	if _, statErr := os.Lstat(cache); resolveErr != nil || !errors.Is(statErr, os.ErrNotExist) {
		return nil, errShortcutPublisher
	}
	copy, err := os.CreateTemp(dir, ".verified-launcher-*")
	if err != nil {
		return nil, errShortcutFiles
	}
	defer os.Remove(copy.Name())
	_, writeErr := copy.Write(launcher)
	if errors.Join(writeErr, copy.Close()) != nil {
		return nil, errShortcutFiles
	}
	download, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(download, "/bin/sh", copy.Name(), "--version")
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.WaitDelay = time.Second
	result, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(result)) != "mcp-1c version "+candidate.Tag {
		return nil, errShortcutPublisher
	}
	file, err = openPackageBinary(home, candidate)
	if err != nil {
		return nil, errShortcutPublisher
	}
	return file, nil
}

func shortcutDirectoryID(apps *os.File, name string) (shortcutIdentity, error) {
	file, err := openShortcutDirectory(apps, name)
	if err != nil {
		return shortcutIdentity{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return shortcutIdentity{}, err
	}
	return shortcutID(info), nil
}

func shortcutStillMatches(home string, apps *os.File, name string, p shortcutPackage, id shortcutIdentity) bool {
	actual, err := shortcutDirectoryID(apps, name)
	current, readErr := readShortcut(home, apps, name)
	return err == nil && actual == id && readErr == nil && current == p && sameShortcutDirectory(apps)
}

type shortcutTrial struct {
	process *os.Process
	done    <-chan struct{}
}

func waitShortcutCheck(ctx context.Context, stopped <-chan struct{}, check func() bool) bool {
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		if check() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-stopped:
			return false
		case <-tick.C:
		}
	}
	return false
}

func startShortcutTrial(ctx context.Context, dir, executable string) (shortcutTrial, error) {
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var generation string
	ready := waitShortcutCheck(wait, nil, func() bool {
		lock, err := profile.LockInstance(dir)
		if err != nil || lock == nil {
			return false
		}
		defer lock.Close()
		generation, err = instanceGeneration(lock)
		return err == nil
	})
	if !ready {
		return shortcutTrial{}, errShortcutTrial
	}
	cmd := exec.Command(executable, "configure", TrialServiceArg, hex.EncodeToString([]byte(generation)))
	cmd.SysProcAttr = detachedProcess()
	if err := cmd.Start(); err != nil {
		return shortcutTrial{}, errShortcutTrial
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return shortcutTrial{cmd.Process, done}, nil
}

func (t shortcutTrial) stop() bool {
	_ = t.process.Signal(syscall.SIGTERM)
	select {
	case <-t.done:
		return true
	case <-time.After(4 * time.Second):
		_ = t.process.Kill()
	}
	select {
	case <-t.done:
		return true
	case <-time.After(time.Second):
		return false
	}
}

func verifyShortcutOwner(ctx context.Context, dir, endpoint string, pid int, stopped <-chan struct{}, p shortcutPackage, base tools.EnvironmentPassport) bool {
	wait, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var loc locator
	ready := waitShortcutCheck(wait, stopped, func() bool {
		return readShortcutJSON(dir, locatorName, &loc) == nil && loc.PID == pid && loc.Role == standaloneRole
	})
	if !ready {
		return false
	}
	got, ok := shortcutNativePassport(wait, endpoint)
	if !ok || got.ProductVersion != strings.TrimPrefix(p.Tag, "v") {
		return false
	}
	got.ProductVersion = base.ProductVersion
	if got != base {
		return false
	}
	entry, _, _ := resumeInstance(wait, dir, standaloneRole, chatEntry{}, true)
	return entry.verified != "" && checkShortcutEditor(wait, loc, entry.verified, endpoint)
}

// Use the same no-arguments entry as LaunchServices. The short opener still owns
// its detached B process until A acknowledges readiness on the inherited pipe.
func commitOrdinaryShortcut(ctx context.Context, dir, image, endpoint string, p shortcutPackage, base tools.EnvironmentPassport) bool {
	decision, acknowledge, err := os.Pipe()
	if err != nil {
		return false
	}
	defer decision.Close()
	defer acknowledge.Close()
	wait, cancel := context.WithTimeout(ctx, 32*time.Second)
	defer cancel()
	cmd := exec.Command(image)
	cmd.SysProcAttr = detachedProcess()
	cmd.Env = append(os.Environ(), shortcutMarker+"=1", shortcutCommitMarker+"=1")
	cmd.ExtraFiles = []*os.File{decision}
	result, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	decision.Close()
	readiness := make(chan int, 1)
	go func() {
		var pid int
		if json.NewDecoder(io.LimitReader(result, 64)).Decode(&pid) != nil {
			pid = 0
		}
		readiness <- pid
	}()
	confirmed := false
	select {
	case pid := <-readiness:
		confirmed = pid > 0 && verifyShortcutOwner(wait, dir, endpoint, pid, nil, p, base) && wait.Err() == nil
	case <-wait.Done():
	}
	return finishShortcutCommit(cmd, acknowledge, confirmed, wait.Err() != nil)
}

func finishShortcutCommit(cmd *exec.Cmd, acknowledge *os.File, confirmed, expired bool) bool {
	confirmed = confirmed && !expired
	if confirmed {
		_, err := io.WriteString(acknowledge, "commit")
		confirmed = err == nil
	}
	acknowledge.Close()
	// Sending the positive acknowledgement is the commit. Later cancellation
	// must not signal the opener or restore A alongside B's committed owner.
	if !confirmed && expired {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(7 * time.Second):
	}
	return confirmed
}

func openShortcutForUpdate(ctx context.Context, chat chatEntry) error {
	decision := os.NewFile(3, "shortcut-update")
	defer decision.Close()
	info, err := decision.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return errShortcutTrial
	}
	commit := func(pid int) error {
		if err := json.NewEncoder(os.Stdout).Encode(pid); err != nil {
			return errShortcutTrial
		}
		answer, err := io.ReadAll(io.LimitReader(decision, 7))
		if err != nil || string(answer) != "commit" {
			return errShortcutTrial
		}
		return nil
	}
	abort := func(process *os.Process, done <-chan struct{}) { (shortcutTrial{process, done}).stop() }
	return openDetachedWithCommit(ctx, standaloneRole, chat, commit, abort)
}

func checkShortcutEditor(ctx context.Context, loc locator, address, endpoint string) bool {
	return checkPrivateEditor(ctx, loc, address, endpoint, "")
}
