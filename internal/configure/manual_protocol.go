package configure

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
)

const (
	manualCapability = "manual-profile-v1"
	ownerInfo        = "owner-info"
	manualHandoff    = "manual-handoff"

	manualOK          = "ok"
	manualBusy        = "busy"
	manualStale       = "stale"
	manualUnsupported = "incompatible"
	manualNotReady    = "not-ready"
)

type manualRequest struct {
	Generation, OwnerVersion, NextVersion, Attempt string
}

type manualOwnerInfo struct {
	Role, Generation, Version, Capability string
	Ready                                 bool
	Port                                  int
}

type manualAnswer struct {
	Code    string
	Owner   *manualOwnerInfo `json:",omitempty"`
	Attempt string           `json:",omitempty"`
}

func manualVersionID(s string) bool {
	return s != "" && len(s) <= 128
}

func manualRelease(s string) ([3]uint64, bool) {
	var version [3]uint64
	raw, ok := strings.CutPrefix(s, "v")
	parts := strings.Split(raw, ".")
	if !ok || len(parts) != len(version) {
		return version, false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return version, false
		}
		version[i] = n
	}
	return version, true
}

// compareManualVersions reports the order only for comparable identities.
func compareManualVersions(candidate, installed string) (int, bool) {
	if !manualVersionID(candidate) || !manualVersionID(installed) {
		return 0, false
	}
	if candidate == installed && candidate != "dev" {
		return 0, true
	}
	a, first := manualRelease(candidate)
	b, second := manualRelease(installed)
	if !first || !second {
		return 0, false
	}
	for i := range a {
		if a[i] < b[i] {
			return -1, true
		}
		if a[i] > b[i] {
			return 1, true
		}
	}
	return 0, true
}

func (r resumeRequest) isManual() bool {
	return r.Operation == ownerInfo || r.Operation == manualHandoff
}

func (r resumeRequest) validManual() bool {
	if !entryToken(r.Nonce) || r.Owner != standaloneRole || r.Caller != standaloneRole || r.Chat != (chatEntry{}) {
		return false
	}
	if r.Operation == ownerInfo {
		return r.Manual == nil
	}
	m := r.Manual
	return m != nil && entryToken(m.Generation) && entryToken(m.Attempt) && m.Generation != m.Attempt &&
		manualVersionID(m.OwnerVersion) && manualVersionID(m.NextVersion)
}

func (e *editor) manualResume(w http.ResponseWriter, l locator, request resumeRequest) {
	var answer manualAnswer
	if request.Operation == ownerInfo {
		e.service.mu.Lock()
		answer.Code = manualStale
		if entryToken(e.generation) && manualVersionID(e.version) {
			ready := e.service.manualReady()
			info := &manualOwnerInfo{Role: e.role, Generation: e.generation, Version: e.version, Capability: manualCapability, Ready: ready}
			if ready {
				info.Port = e.service.port
			}
			answer = manualAnswer{Code: manualOK, Owner: info}
		}
		e.service.mu.Unlock()
	} else {
		answer.Code = e.acceptManualHandoff(*request.Manual)
		if answer.Code == manualOK {
			answer.Attempt = request.Manual.Attempt
		}
	}
	data, _ := json.Marshal(answer)
	w.Header().Set("X-MCP-Proof", l.sign("response "+request.message()+" "+string(data)))
	if answer.Code != manualOK {
		w.WriteHeader(http.StatusConflict)
	}
	_, _ = w.Write(data)
	if answer.Attempt != "" {
		_ = http.NewResponseController(w).Flush()
		e.stop()
	}
}

func (s *service) manualReady() bool {
	return s.serve != nil && s.port > 0 && s.port <= 65535 && !s.startingHandoff && !s.closing.Load()
}

func (e *editor) acceptManualHandoff(req manualRequest) string {
	admit, err := manualShortcutAdmission(e.store.Directory)
	if err != nil {
		return manualBusy
	}
	defer admit.release()
	if !e.shortcutMu.TryLock() {
		return manualBusy
	}
	defer e.shortcutMu.Unlock()
	if !e.service.dumpEdit.TryLock() {
		return manualBusy
	}
	defer e.service.dumpEdit.Unlock()
	s := e.service
	if !s.mu.TryLock() {
		return manualBusy
	}
	defer s.mu.Unlock()
	if !entryToken(e.generation) || req.Generation != e.generation || req.OwnerVersion != e.version ||
		!sameInstanceFile(e.instance, filepath.Join(e.store.Directory, profile.InstanceLockFile)) {
		return manualStale
	}
	current, err := instanceGeneration(e.instance)
	if err != nil || current != e.generation {
		return manualStale
	}
	if order, ok := compareManualVersions(req.NextVersion, e.version); !ok || order <= 0 {
		return manualUnsupported
	}
	if s.activeHandoffWork != 0 || s.projectWriteCount != 0 || s.projectHandoff ||
		s.dumpRunning != nil || e.install.done != nil || e.shortcutUpdating {
		return manualBusy
	}
	if !s.manualReady() {
		return manualNotReady
	}
	if err := writeInstanceGeneration(e.instance, req.Attempt); err != nil {
		// Keep the editor usable even if its generation can no longer be proved.
		if writeInstanceGeneration(e.instance, current) != nil {
			e.generation = ""
		}
		return manualNotReady
	}
	s.manualAccepted = true
	s.closing.Store(true)
	return manualOK
}

func writeInstanceGeneration(file *os.File, value string) error {
	n, err := file.WriteAt([]byte(value), instanceGenerationOffset)
	if err != nil {
		return err
	}
	if n != len(value) {
		return io.ErrShortWrite
	}
	if read, err := instanceGeneration(file); err != nil || read != value {
		return errPrivateSettings
	}
	return nil
}

func sameInstanceFile(opened *os.File, path string) bool {
	if opened == nil {
		return false
	}
	a, first := opened.Stat()
	b, second := os.Lstat(path)
	return first == nil && second == nil && os.SameFile(a, b)
}

func exchangeManual(ctx context.Context, l locator, operation string, manual *manualRequest, timeout time.Duration) (manualAnswer, error) {
	if _, _, local := localLocator(l); !local || l.Role != standaloneRole || l.Manual != manualCapability {
		return manualAnswer{}, errOwnerUnknown
	}
	request := resumeRequest{Operation: operation, Caller: standaloneRole, Owner: standaloneRole,
		Nonce: rand.Text(), Expires: time.Now().Add(8 * time.Second).Unix(), Manual: manual}
	if !request.valid() {
		return manualAnswer{}, errOwnerUnknown
	}
	body, err := exchangeResume(ctx, l, request, 1025, timeout)
	if err != nil {
		return manualAnswer{}, err
	}
	var answer manualAnswer
	if len(body.text) > 1024 || json.Unmarshal([]byte(body.text), &answer) != nil {
		return manualAnswer{}, errOwnerUnknown
	}
	if body.status == http.StatusConflict && answer.Owner == nil && answer.Attempt == "" {
		switch answer.Code {
		case manualBusy, manualStale, manualUnsupported, manualNotReady:
			return answer, nil
		}
	}
	if body.status == http.StatusOK && answer.Code == manualOK {
		switch {
		case operation == ownerInfo && answer.Attempt == "":
			info := answer.Owner
			if info != nil && info.Role == standaloneRole && entryToken(info.Generation) && manualVersionID(info.Version) &&
				info.Capability == manualCapability && (info.Ready && info.Port > 0 && info.Port <= 65535 || !info.Ready && info.Port == 0) {
				return answer, nil
			}
		case operation == manualHandoff && answer.Owner == nil && answer.Attempt == manual.Attempt:
			return answer, nil
		}
	}
	return manualAnswer{}, errors.New("Действующая служба не подтвердила состояние профиля. Откройте её настройки и повторите запуск")
}
