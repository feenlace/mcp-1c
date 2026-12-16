package configure

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
)

const locatorName = "configure-instance.json"

type locator struct {
	Endpoint, Key, Role string
	Handover            string `json:",omitempty"`
	Manual              string `json:",omitempty"`
	PID                 int    `json:",omitempty"`
	DirectRoutes        bool   `json:",omitempty"`
}

type entry struct {
	mu             sync.Mutex
	tabs           map[string]chatEntry
	nonces         map[string]int64
	key            string
	shortcutOpened bool
	shortcutPin    shortcutPackage
}

func (l locator) sign(value string) string {
	mac := hmac.New(sha256.New, []byte(l.Key))
	io.WriteString(mac, value)
	return hex.EncodeToString(mac.Sum(nil))
}

var tokenLength = len(rand.Text())

// Windows locks byte zero. The generation stays readable while the owner holds it.
const instanceGenerationOffset = 1

func instanceGeneration(lock *os.File) (string, error) {
	data := make([]byte, tokenLength)
	n, err := lock.ReadAt(data, instanceGenerationOffset)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return string(data[:n]), nil
}

const standaloneRole = "standalone"
const marketplaceRole = "marketplace"
const openDirect = "open-direct"
const handoverDirect = "handover-direct"
const handoverEPF = "handover-epf-direct"

// MarketplaceSource describes the caller's active connection without connection details.
type MarketplaceSource struct {
	Kind, Name string
	Revision   int64
}

func (s MarketplaceSource) valid() bool {
	switch s.Kind {
	case "profile":
		return s.Revision > 0 && len(s.Name) <= 480
	case "legacy", "explicit", "unavailable":
		return s.Name == "" && s.Revision == 0
	default:
		return false
	}
}

type chatEntry struct {
	ID, Client          string
	Source              MarketplaceSource
	Package             shortcutPackage `json:",omitzero"`
	CodexPackageVersion string          `json:",omitempty"`
	ShortcutOpened      bool            `json:",omitempty"`
	ShortcutPin         shortcutPackage `json:",omitzero"`
	ClaudeScope         string          `json:",omitempty"`
	shortcutConfirmed   bool
}

func (e *editor) issueAddress(chat chatEntry) (string, error) {
	e.service.mu.Lock()
	starting := e.service.startingHandoff
	e.service.mu.Unlock()
	if starting {
		return "", errManualStarting
	}
	e.entry.mu.Lock()
	defer e.entry.mu.Unlock()
	if e.service.closing.Load() {
		return "", errors.New("Служба завершает работу")
	}
	if chat.ID == "" && !chat.ShortcutOpened {
		return e.prefix, nil
	}
	tab := rand.Text()
	e.entry.tabs[tab] = chat
	return "/chat/" + tab + "/", nil
}

// Browser paths are selected after validating the unchanged signed resume response.
func (l locator) browserPath(verifiedPath string, chat chatEntry) string {
	if !l.DirectRoutes {
		return verifiedPath
	}
	if chat.ID == "" && !chat.ShortcutOpened {
		return "/"
	}
	section := "connection"
	if chat.ShortcutOpened {
		section = "start"
	}
	tab := strings.TrimSuffix(strings.TrimPrefix(verifiedPath, "/chat/"), "/")
	return "/chat/" + section + "#tab=" + tab
}

func (e *editor) confirmShortcut(w http.ResponseWriter, r *http.Request, tab string) {
	e.entry.mu.Lock()
	chat, ok := e.entry.tabs[tab]
	if !ok || e.role != standaloneRole || chat.ID != "" || !chat.ShortcutOpened || !chat.ShortcutPin.valid() || e.service.closing.Load() {
		e.entry.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if !chat.shortcutConfirmed {
		chat.shortcutConfirmed = true
		e.entry.tabs[tab] = chat
		e.entry.shortcutOpened = true
		e.entry.shortcutPin = chat.ShortcutPin
	}
	e.entry.mu.Unlock()
	allowed, status := e.shortcutUpdateView(chat)
	reply(w, http.StatusOK, response{ShortcutUpdateAllowed: &allowed, ShortcutUpdateText: status})
}

func (e *editor) chatTab(tab string) (chatEntry, bool) {
	e.entry.mu.Lock()
	defer e.entry.mu.Unlock()
	chat, ok := e.entry.tabs[tab]
	return chat, ok
}

func (e *editor) instanceLocator() locator {
	l := locator{Endpoint: "http://" + e.host + e.prefix + "resume", Key: e.entry.key, Role: e.role, Handover: handoverEPF, PID: os.Getpid(), DirectRoutes: true}
	if e.role == standaloneRole {
		l.Manual = manualCapability
	}
	return l
}

func prepareLocator(dir string, l locator) (string, error) {
	file, err := os.CreateTemp(dir, "configure-instance-*")
	if err != nil {
		return "", err
	}
	encoded := json.NewEncoder(file).Encode(l)
	closed := file.Close()
	if err := errors.Join(encoded, closed); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func (e *editor) publishLocator() error {
	path, err := prepareLocator(e.store.Directory, e.instanceLocator())
	if err != nil {
		return err
	}
	defer os.Remove(path)
	return os.Rename(path, filepath.Join(e.store.Directory, locatorName))
}

type resumeRequest struct {
	Operation, Caller, Owner, Nonce string
	Chat                            chatEntry
	Expires                         int64
	Manual                          *manualRequest `json:",omitempty"`
}

func (r resumeRequest) message() string {
	data, _ := json.Marshal(r)
	return string(data)
}

func (r resumeRequest) valid() bool {
	now := time.Now().Unix()
	if r.Expires < now || r.Expires > now+10 || len(r.Nonce) != tokenLength || r.Owner != standaloneRole && r.Owner != marketplaceRole {
		return false
	}
	if r.isManual() {
		return r.validManual()
	}
	if r.Manual != nil {
		return false
	}
	if r.Caller == standaloneRole {
		validPin := r.Chat.ShortcutPin == (shortcutPackage{}) || r.Chat.ShortcutPin.valid()
		if r.Chat != (chatEntry{}) && !(r.Operation == openDirect && validPin && r.Chat == (chatEntry{ShortcutOpened: true, ShortcutPin: r.Chat.ShortcutPin})) {
			return false
		}
		return r.Operation == openDirect && r.Owner == standaloneRole || (r.Operation == handoverDirect || r.Operation == handoverEPF) && r.Owner == marketplaceRole
	}
	if r.Caller != marketplaceRole || r.Operation != openDirect || len(r.Chat.ID) != tokenLength || r.Chat.ShortcutOpened ||
		r.Chat.ShortcutPin != (shortcutPackage{}) || !r.Chat.Source.valid() || (r.Chat.ClaudeScope != "" && (r.Chat.Client != "Claude Code" || !r.Chat.Package.valid())) {
		return false
	}
	return r.Chat.Client == "Codex" || r.Chat.Client == "Claude Code" || r.Chat.Client == "MCP"
}

func (e *editor) acceptNonce(nonce string, expires int64) bool {
	e.entry.mu.Lock()
	defer e.entry.mu.Unlock()
	now := time.Now().Unix()
	for previous, deadline := range e.entry.nonces {
		if deadline < now {
			delete(e.entry.nonces, previous)
		}
	}
	if _, replayed := e.entry.nonces[nonce]; replayed {
		return false
	}
	e.entry.nonces[nonce] = expires
	return true
}

func (e *editor) resume(w http.ResponseWriter, r *http.Request) {
	var request resumeRequest
	l := locator{Key: e.entry.key}
	var wire bytes.Buffer
	decoder := json.NewDecoder(io.TeeReader(http.MaxBytesReader(w, r.Body, 4096), &wire))
	if len(r.Header.Values("Origin")) != 0 || decoder.Decode(&request) != nil ||
		!request.valid() || request.Owner != e.role ||
		!hmac.Equal([]byte(r.Header.Get("X-MCP-Proof")), []byte(l.sign("request "+request.message()))) ||
		request.isManual() && (decoder.Decode(new(json.RawMessage)) != io.EOF || wire.String() != request.message()) ||
		!e.acceptNonce(request.Nonce, request.Expires) {
		http.NotFound(w, r)
		return
	}
	if request.isManual() {
		e.manualResume(w, l, request)
		return
	}
	var answer string
	switch request.Operation {
	case openDirect:
		path, err := e.issueAddress(request.Chat)
		if err != nil {
			http.Error(w, "Не удалось открыть настройки MCP", http.StatusServiceUnavailable)
			return
		}
		answer = path
	case handoverDirect, handoverEPF:
		e.shortcutMu.Lock()
		e.service.mu.Lock()
		allowed := e.install.done == nil && !e.service.closing.Load() && (request.Operation == handoverEPF || e.service.source == sourceHTTP)
		if allowed {
			e.service.closing.Store(true)
		}
		e.service.mu.Unlock()
		e.shortcutMu.Unlock()
		if !allowed {
			w.WriteHeader(http.StatusConflict)
			return
		}
	}
	w.Header().Set("X-MCP-Proof", l.sign("response "+request.message()+" "+answer))
	io.WriteString(w, answer)
	if request.Operation == handoverDirect || request.Operation == handoverEPF {
		// A lost acknowledgement is recovered by the caller through the same instance lock.
		_ = http.NewResponseController(w).Flush()
		e.stop()
	}
}

func readLocator(dir string) locator {
	data, err := os.ReadFile(filepath.Join(dir, locatorName))
	var l locator
	if err != nil || json.Unmarshal(data, &l) != nil {
		return locator{}
	}
	return l
}

type instanceEntry struct {
	verified, browser string
}

func (l locator) entryAddress(host, verifiedPath string, chat chatEntry) instanceEntry {
	origin := "http://" + host
	return instanceEntry{verified: origin + verifiedPath, browser: origin + l.browserPath(verifiedPath, chat)}
}

func resumeInstance(ctx context.Context, dir, role string, chat chatEntry, requireStandalone bool) (instanceEntry, *string, bool) {
	l := readLocator(dir)
	endpoint, ownerPath, ok := localLocator(l)
	if !ok {
		return instanceEntry{}, nil, false
	}
	if l.Handover != handoverEPF {
		legacy := l.Handover == "handover-epf" && l.PID > 0 && (l.Role == standaloneRole || l.Role == marketplaceRole)
		return instanceEntry{}, nil, legacy
	}
	request := resumeRequest{Operation: openDirect, Caller: role, Owner: l.Role, Nonce: rand.Text(), Chat: chat, Expires: time.Now().Add(8 * time.Second).Unix()}
	var handoverGeneration *string
	if (role == standaloneRole || requireStandalone) && l.Role == marketplaceRole {
		request.Caller, request.Chat = standaloneRole, chatEntry{}
		request.Operation = handoverEPF
		if requireStandalone {
			file, err := os.Open(filepath.Join(dir, profile.InstanceLockFile))
			if err != nil {
				return instanceEntry{}, nil, false
			}
			generation, err := instanceGeneration(file)
			file.Close()
			if err != nil {
				return instanceEntry{}, nil, false
			}
			handoverGeneration = &generation
		}
	}
	if !request.valid() {
		return instanceEntry{}, nil, false
	}
	body, err := exchangeResume(ctx, l, request, 256, instanceResumeTimeout)
	if err != nil || body.status != http.StatusOK {
		return instanceEntry{}, nil, false
	}
	name := body.text
	if request.Operation != openDirect {
		if name == "" {
			return instanceEntry{}, handoverGeneration, false
		}
		return instanceEntry{}, nil, false
	}
	if chat.ID != "" || chat.ShortcutOpened {
		tab, found := strings.CutPrefix(name, "/chat/")
		tab, finished := strings.CutSuffix(tab, "/")
		if !found || !finished || !entryToken(tab) {
			return instanceEntry{}, nil, false
		}
	} else if name != ownerPath {
		return instanceEntry{}, nil, false
	}
	return l.entryAddress(endpoint.Host, name, chat), nil, false
}

const instanceResumeTimeout = 500 * time.Millisecond

type signedResume struct {
	status int
	text   string
}

func exchangeResume(ctx context.Context, l locator, request resumeRequest, limit int64, timeout time.Duration) (signedResume, error) {
	message := request.message()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.Endpoint, strings.NewReader(message))
	if err != nil {
		return signedResume{}, err
	}
	req.Header.Set("X-MCP-Proof", l.sign("request "+message))
	client := localInstanceClient(timeout)
	resp, err := client.Do(req)
	if err != nil {
		return signedResume{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return signedResume{}, err
	}
	name := string(body)
	if !hmac.Equal([]byte(resp.Header.Get("X-MCP-Proof")), []byte(l.sign("response "+message+" "+name))) {
		return signedResume{}, errOwnerUnknown
	}
	return signedResume{status: resp.StatusCode, text: name}, nil
}

func localInstanceClient(timeout time.Duration) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: (&net.Dialer{}).DialContext, DisableKeepAlives: true},
		Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func localLocator(l locator) (*url.URL, string, bool) {
	if l.Key == "" {
		return nil, "", false
	}
	endpoint, err := url.Parse(l.Endpoint)
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.User != nil ||
		endpoint.RawPath != "" || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return nil, "", false
	}
	port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
	token, finished := strings.CutSuffix(strings.TrimPrefix(endpoint.Path, "/"), "/resume")
	if err != nil || port == 0 || !finished || !entryToken(token) || l.Endpoint != "http://"+endpoint.Host+"/"+token+"/resume" {
		return nil, "", false
	}
	return endpoint, "/" + token + "/", true
}

func entryToken(token string) bool {
	if len(token) != tokenLength {
		return false
	}
	for _, c := range token {
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

func takeInstance(ctx context.Context, dir, role string, chat chatEntry) (*os.File, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		lock, err := profile.LockInstance(dir)
		if err != nil || lock != nil {
			return lock, "", err
		}
		entry, _, legacy := resumeInstance(ctx, dir, role, chat, false)
		if entry.browser != "" {
			return nil, entry.browser, nil
		}
		select {
		case <-ctx.Done():
			if legacy {
				return nil, "", errLegacyOwner
			}
			return nil, "", errors.New("Действующая служба не подтвердила открытие. Повторите открытие настроек")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func showBrowser(output io.Writer, address string, err error) {
	if err != nil {
		fmt.Fprintln(output, "Откройте настройки в браузере на этом компьютере:")
		fmt.Fprintln(output, address)
	} else {
		fmt.Fprintln(output, "Запрос на открытие настроек передан системному браузеру.")
	}
}

// launchBrowser reports only the result of dispatch, without exposing the private address.
func launchBrowser(ctx context.Context, address string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- openBrowser(ctx, address) }()
	select {
	case err := <-result:
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return errBrowserUnknown
		case errors.Is(err, os.ErrPermission):
			return errors.New("Система отклонила открытие браузера. Проверьте разрешения и повторите запрос в чате на этом компьютере")
		case errors.Is(err, errNoDesktop):
			return errNoDesktop
		default:
			return errors.New("Системный браузер не принял запрос. Проверьте, что браузер по умолчанию доступен, и повторите запрос в чате на этом компьютере")
		}
	case <-ctx.Done():
		return errBrowserUnknown
	}
}

var errBrowserUnknown = errors.New("Результат открытия браузера не получен. Проверьте вкладки и при необходимости повторите запрос в чате на этом компьютере")
var errNoDesktop = errors.New("Открыть браузер здесь не удалось. Повторите запрос в чате на компьютере с браузером")
