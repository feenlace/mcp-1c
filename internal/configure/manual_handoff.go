package configure

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	errManualUnconfirmed  = errors.New("Действующая служба не подтвердила вход. Проверьте её настройки и снова запустите скачанный файл")
	errManualTimeout      = errors.New("Истекло время ожидания ответа действующей службы. Повторите запуск")
	errManualLegacy       = errors.New("Откройте настройки действующей службы, нажмите «Завершить службу» и снова запустите скачанный файл")
	errManualShortcutBusy = errors.New("Дождитесь окончания обновления ярлыка и снова запустите скачанный файл")
	errManualBusy         = errors.New("Дождитесь завершения операции в действующей службе и снова запустите скачанный файл")
	errManualChanged      = errors.New("Не удалось определить, какая копия MCP использует настройки. Дождитесь окончания переключения и снова запустите скачанный файл")
	errManualStopping     = errors.New("Завершение действующей службы не подтверждено. Проверьте её настройки и снова запустите скачанный файл")
	errManualRead         = errors.New("Не удалось прочитать сохранённые настройки профиля. Проверьте доступ к ним и снова запустите скачанный файл")
	errManualPort         = errors.New("Не удалось занять прежний адрес MCP. Освободите его или проверьте настройки службы, затем снова запустите выбранный файл")
	errManualLocator      = errors.New("Не удалось открыть настройки MCP. Проверьте доступ к папке профиля и снова запустите скачанный файл")
	errManualPage         = errors.New("Не удалось проверить окно новой версии. Снова запустите выбранный файл")
	errManualMCP          = errors.New("Новая версия не ответила на прежнем адресе MCP. Проверьте локальную службу и снова запустите выбранный файл")
)

type manualAdmission struct {
	file *os.File
}

func (a *manualAdmission) release() {
	if a.file != nil {
		a.file.Close()
		a.file = nil
	}
}

type manualStartup struct {
	listener net.Listener
	path     string
	locator  locator
	port     int
}

func (b *manualStartup) close() {
	b.listener.Close()
	os.Remove(b.path)
}

func manualEndpoint(port int) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/mcp"
}

func takeManualInstance(ctx context.Context, dir, version string) (*os.File, string, *manualStartup, error) {
	startup, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	l := readLocator(dir)
	legacy := l.Role == standaloneRole && l.Manual == "" && (l.Handover == handoverEPF || l.Handover == "handover-epf")
	if legacy {
		if gone, err := inspectLegacyOwner(startup, dir, l); !gone {
			return nil, "", nil, err
		}
	}
	if manualShortcutPending(dir) {
		return nil, "", nil, errManualShortcutBusy
	}
	lock, err := profile.LockInstance(dir)
	if lock != nil || err != nil {
		return lock, "", nil, err
	}
	for startup.Err() == nil {
		l = readLocator(dir)
		switch {
		case l.Role == standaloneRole && l.Manual == manualCapability:
			return prepareManualHandoff(ctx, startup, dir, version, l)
		case l.Role == standaloneRole && l.Manual == "" && (l.Handover == handoverEPF || l.Handover == "handover-epf"):
			_, err := inspectLegacyOwner(startup, dir, l)
			if err == nil {
				err = errManualChanged
			}
			return nil, "", nil, err
		case l.Role == marketplaceRole:
			// This is the existing Marketplace-to-owner path.
			lock, address, err := takeInstance(startup, dir, standaloneRole, chatEntry{})
			return lock, address, nil, err
		}
		select {
		case <-startup.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	if errors.Is(startup.Err(), context.DeadlineExceeded) {
		return nil, "", nil, errManualTimeout
	}
	return nil, "", nil, errOwnerUnknown
}

func openManualOwner(ctx context.Context, l locator, timeout time.Duration) (string, error) {
	endpoint, ownerPath, ok := localLocator(l)
	if !ok || l.Role != standaloneRole || l.Handover != handoverEPF {
		return "", errOwnerUnknown
	}
	req := resumeRequest{Operation: openDirect, Caller: standaloneRole, Owner: standaloneRole,
		Nonce: rand.Text(), Expires: time.Now().Add(8 * time.Second).Unix()}
	body, err := exchangeResume(ctx, l, req, 256, timeout)
	if err != nil {
		return "", err
	}
	if body.status != http.StatusOK || body.text != ownerPath {
		return "", errOwnerUnknown
	}
	return "http://" + endpoint.Host + ownerPath, nil
}

func manualBrowserAddress(l locator, verifiedAddress string) string {
	if verifiedAddress == "" || !l.DirectRoutes {
		return verifiedAddress
	}
	owner, _, _ := localLocator(l)
	return "http://" + owner.Host + "/"
}

func connectionRefused(err error) bool {
	const wsaConnectionRefused = syscall.Errno(10061)
	return errors.Is(err, syscall.ECONNREFUSED) || runtime.GOOS == "windows" && errors.Is(err, wsaConnectionRefused)
}

func manualConfirmationError(err error) error {
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return errManualTimeout
	}
	return errManualUnconfirmed
}

func inspectLegacyOwner(ctx context.Context, dir string, l locator) (gone bool, err error) {
	if l.Handover == "handover-epf" {
		endpoint, _, local := localLocator(l)
		if !local {
			return false, errOwnerUnknown
		}
		conn, err := (&net.Dialer{Timeout: 500 * time.Millisecond}).DialContext(ctx, "tcp4", endpoint.Host)
		if connectionRefused(err) {
			return true, nil
		}
		if err != nil {
			return false, manualConfirmationError(err)
		}
		conn.Close()
		// Earlier HTML entry can coexist with a profile requiring a compatible cold migration.
		store, err := profile.Open(ctx, false)
		if err != nil && !errors.Is(err, profile.ErrMissing) {
			return false, errManualRead
		}
		if store != nil {
			defer store.Close()
			if _, err := store.Read(ctx); !manualConnectionRead(err) {
				return false, errManualRead
			}
		}
		return false, checkLegacyStartup(dir, 0, errLegacyOwner)
	}
	address, err := openManualOwner(ctx, l, instanceResumeTimeout)
	if connectionRefused(err) {
		return true, nil
	}
	if err != nil {
		return false, manualConfirmationError(err)
	}
	port, err := preflightManualProfile(ctx, dir)
	if err != nil {
		return false, errManualRead
	}
	if port == 0 || !checkPrivateEditor(ctx, l, address, manualEndpoint(port), "") ||
		!checkManualMCP(ctx, manualEndpoint(port), "") {
		return false, errManualMCP
	}
	return false, checkLegacyStartup(dir, port, errManualLegacy)
}

func checkLegacyStartup(dir string, port int, hint error) error {
	prepared, err := prepareManualStartup(dir, port)
	if err != nil {
		return err
	}
	prepared.close()
	if manualShortcutPending(dir) {
		return errManualShortcutBusy
	}
	return hint
}

func prepareManualHandoff(ctx, startup context.Context, dir, version string, l locator) (*os.File, string, *manualStartup, error) {
	observed, generation, err := readManualGeneration(dir)
	if err != nil {
		return nil, "", nil, err
	}
	defer observed.Close()
	// The shared startup context supplies the deadline for both signed read-only exchanges.
	answer, err := exchangeManual(startup, l, ownerInfo, nil, 0)
	if err != nil || answer.Owner == nil {
		return nil, "", nil, manualConfirmationError(err)
	}
	if generation != answer.Owner.Generation {
		return nil, "", nil, errManualChanged
	}
	info := answer.Owner
	order, comparable := compareManualVersions(version, info.Version)
	if comparable && order <= 0 || version == "dev" && info.Version == "dev" {
		if err := startup.Err(); err != nil {
			return nil, "", nil, manualConfirmationError(err)
		}
		address, err := openManualOwner(startup, l, 0)
		if err != nil {
			return nil, "", nil, manualConfirmationError(err)
		}
		if err := startup.Err(); err != nil {
			return nil, "", nil, manualConfirmationError(err)
		}
		return nil, manualBrowserAddress(l, address), nil, nil
	}
	if !comparable {
		return nil, "", nil, errManualLegacy
	}
	if !info.Ready {
		return nil, "", nil, errManualMCP
	}
	port, err := preflightManualProfile(startup, dir)
	if err != nil {
		return nil, "", nil, errManualRead
	}
	if port != info.Port {
		return nil, "", nil, errManualPort
	}
	prepared, err := prepareManualStartup(dir, port)
	if err != nil {
		return nil, "", nil, err
	}
	keep := false
	defer func() {
		if !keep {
			prepared.close()
		}
	}()

	attempt := manualRequest{Generation: generation, OwnerVersion: info.Version, NextVersion: version, Attempt: rand.Text()}
	if !matchesManualGeneration(observed, dir, generation) || startup.Err() != nil {
		return nil, "", nil, errManualChanged
	}
	answer, err = exchangeManual(startup, l, manualHandoff, &attempt, instanceResumeTimeout)
	if err == nil && answer.Code != manualOK {
		switch answer.Code {
		case manualBusy:
			return nil, "", nil, errManualBusy
		case manualUnsupported:
			return nil, "", nil, errManualLegacy
		case manualNotReady:
			return nil, "", nil, errManualMCP
		default:
			return nil, "", nil, errManualChanged
		}
	}
	// The same marked file confirms acceptance if the response was lost.
	lock, err := awaitManualLock(ctx, dir, observed, generation, attempt.Attempt)
	if errors.Is(err, errManualChanged) {
		address := openManualWinner(ctx, dir, version)
		if address != "" {
			return nil, address, nil, nil
		}
	}
	if err != nil {
		return nil, "", nil, err
	}
	keep = true
	return lock, "", prepared, nil
}

func readManualGeneration(dir string) (*os.File, string, error) {
	file, err := profile.OpenInstanceGeneration(dir)
	if err != nil {
		return nil, "", errManualChanged
	}
	value, err := instanceGeneration(file)
	if err == nil && entryToken(value) && sameInstanceFile(file, filepath.Join(dir, profile.InstanceLockFile)) {
		return file, value, nil
	}
	file.Close()
	return nil, "", errManualChanged
}

func matchesManualGeneration(file *os.File, dir, generation string) bool {
	current, err := instanceGeneration(file)
	return err == nil && current == generation && sameInstanceFile(file, filepath.Join(dir, profile.InstanceLockFile))
}

func awaitManualLock(ctx context.Context, dir string, observed *os.File, previous, attempt string) (*os.File, error) {
	wait, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for wait.Err() == nil {
		if !sameInstanceFile(observed, filepath.Join(dir, profile.InstanceLockFile)) {
			return nil, errManualChanged
		}
		acquired, err := profile.LockInstance(dir)
		if err != nil {
			return nil, errPrivateSettings
		}
		if acquired != nil {
			old, first := observed.Stat()
			newInfo, second := acquired.Stat()
			if first == nil && second == nil && os.SameFile(old, newInfo) && matchesManualGeneration(acquired, dir, attempt) {
				return acquired, nil
			}
			acquired.Close()
			return nil, errManualChanged
		}
		// The generation can belong to a competing handoff or a new live owner.
		if actual, readErr := instanceGeneration(observed); readErr == nil && actual != previous && actual != attempt && entryToken(actual) {
			if l := readLocator(dir); l.Manual == manualCapability {
				answer, err := exchangeManual(wait, l, ownerInfo, nil, instanceResumeTimeout)
				if err == nil && answer.Owner != nil && answer.Owner.Ready && answer.Owner.Generation == actual {
					return nil, errManualChanged
				}
			}
		}
		select {
		case <-wait.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil, errManualStopping
}

func openManualWinner(ctx context.Context, dir, version string) string {
	l := readLocator(dir)
	observed, generation, err := readManualGeneration(dir)
	if err != nil {
		return ""
	}
	defer observed.Close()
	answer, err := exchangeManual(ctx, l, ownerInfo, nil, instanceResumeTimeout)
	if err != nil || answer.Owner == nil || answer.Owner.Generation != generation || !answer.Owner.Ready {
		return ""
	}
	if order, ok := compareManualVersions(version, answer.Owner.Version); ok && order <= 0 &&
		matchesManualGeneration(observed, dir, generation) {
		address, _ := openManualOwner(ctx, l, instanceResumeTimeout)
		return manualBrowserAddress(l, address)
	}
	return ""
}

func preflightManualProfile(ctx context.Context, dir string) (int, error) {
	store, err := profile.OpenUnchangedEditor(ctx)
	if err != nil {
		return 0, err
	}
	defer store.Close()
	return readManualProfile(ctx, store, dir)
}

func readManualProfile(ctx context.Context, store *profile.Store, dir string) (int, error) {
	if store.Directory != dir {
		return 0, errPrivateSettings
	}
	if _, err := store.ReadProject(ctx); err != nil {
		return 0, err
	}
	if _, err := store.ReadDiagnostics(ctx); err != nil {
		return 0, err
	}
	if _, err := store.Read(ctx); !manualConnectionRead(err) {
		return 0, err
	}
	settings, err := store.Service(ctx)
	if err != nil {
		return 0, err
	}
	if _, err := store.ReadDump(ctx); err != nil {
		return 0, err
	}
	if _, err := store.ReadEPFOptions(ctx); err != nil {
		return 0, err
	}
	if _, err := store.ReadEditor(ctx); !manualConnectionRead(err) {
		return 0, err
	}
	if _, err := store.Theme(ctx); err != nil {
		return 0, err
	}
	return settings.Port, nil
}

func manualConnectionRead(err error) bool {
	return err == nil || errors.Is(err, profile.ErrMissing) || errors.Is(err, onec.ErrPublicationURL)
}

func prepareManualStartup(dir string, port int) (*manualStartup, error) {
	listener, err := listenEditor(port)
	if err != nil {
		return nil, err
	}
	l := locator{Endpoint: "http://" + listener.Addr().String() + "/" + rand.Text() + "/resume",
		Key: rand.Text(), Role: standaloneRole, Handover: handoverEPF, Manual: manualCapability, PID: os.Getpid(), DirectRoutes: true}
	path, err := prepareLocator(dir, l)
	if err != nil {
		listener.Close()
		return nil, errManualLocator
	}
	return &manualStartup{listener: listener, port: port, locator: l, path: path}, nil
}

func (b *manualStartup) publish(ctx context.Context, e *editor) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	address := "http://" + e.host + e.prefix
	endpoint := manualEndpoint(b.port)
	if !checkPrivateEditor(wait, b.locator, address, endpoint, e.version) {
		return errManualPage
	}
	if !checkManualMCP(wait, endpoint, e.version) {
		return errManualMCP
	}
	s := e.service
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.startingHandoff || s.serve == nil || s.port != b.port || s.closing.Load() || e.role != standaloneRole ||
		ctx.Err() != nil || !matchesManualGeneration(e.instance, e.store.Directory, e.generation) {
		return errManualChanged
	}
	if err := os.Rename(b.path, filepath.Join(e.store.Directory, locatorName)); err != nil {
		return errManualLocator
	}
	s.startingHandoff = false
	return nil
}

func checkPrivateEditor(ctx context.Context, l locator, address, endpoint, version string) bool {
	owner, path, ok := localLocator(l)
	if !ok || l.Handover != handoverEPF || address != "http://"+owner.Host+path {
		return false
	}
	page, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false
	}
	view, err := localInstanceClient(3 * time.Second).Do(page)
	if err != nil {
		return false
	}
	defer view.Body.Close()
	doc, err := io.ReadAll(io.LimitReader(view.Body, 256<<10))
	return err == nil && view.StatusCode == http.StatusOK && len(view.Cookies()) == 0 &&
		bytes.Contains(doc, []byte(`name="csrf-token"`)) && bytes.Contains(doc, []byte(`<code id="mcp-endpoint">`+endpoint+`</code>`)) &&
		(version == "" || bytes.Contains(doc, []byte("Версия MCP <code>"+html.EscapeString(version)+"</code>")))
}

func checkManualMCP(ctx context.Context, endpoint, version string) bool {
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-1c-local-readiness", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint,
		HTTPClient: localInstanceClient(3 * time.Second), MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return false
	}
	defer session.Close()
	info := session.InitializeResult().ServerInfo
	return info != nil && info.Name == "mcp-1c" && (version == "" || info.Version == version)
}
