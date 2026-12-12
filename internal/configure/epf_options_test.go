package configure

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/internal/profile"
)

func TestExpertEPFValidatesBeforeReservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "код подключения.epf-code")
	basic := url.Values{"revision": {"0"}, "mode": {"file"}, "name": {"fixture_1"}, "port": {"28053"}, "code-file": {path},
		"web-origin": {"https://example.test"}, "timeout": {"2"}, "max-response": {"1"}}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.PostForm = basic
	accepted, err := parseEPFOptions(r)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := expertEPFConnection(accepted)
	if err != nil || connection.Endpoint != "epf://fixture_1" || connection.Listen != "127.0.0.1:28053" || connection.TokenFile != path ||
		connection.WebOrigin != "https://example.test" || accepted.TimeoutSeconds != 2 || accepted.MaxResponseMiB != 1 {
		t.Fatal("form did not carry the existing CLI transport semantics")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("validating the form reserved its code file")
	}
	for key, value := range map[string]string{
		"code-file": "relative-code", "name": "invalid=entry", "port": "65536", "web-origin": "https://example.test/path",
		"timeout": "9999999999999999999", "max-response": "0",
	} {
		previous := basic.Get(key)
		basic.Set(key, value)
		if _, err := parseEPFOptions(r); err == nil {
			t.Fatalf("unsupported %s was accepted", key)
		}
		basic.Set(key, previous)
	}
}

func TestExpertEPFViewRequiresLiveFileCodeOrExistingPair(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceEPF
	s.epfOptions.Mode = profile.EPFFile
	s.epf = &guiBridge{fileCode: true, port: 18081}
	listener := epf.PairingStatus{Ready: true}
	if view := s.epfView(listener); view.Ready || view.Issue != errEPFFilePairing.Error() {
		t.Fatal("an expired or undelivered file code appeared ready")
	}
	if view := s.epfView(epf.PairingStatus{Ready: true, ExpiresAt: time.Now().Add(time.Minute)}); !view.Ready || view.Port != s.epf.port {
		t.Fatal("an issued file code was omitted")
	}
	if view := s.epfView(epf.PairingStatus{Ready: true, Paired: true}); !view.Ready || !view.Paired {
		t.Fatal("a paired file connector requires no outstanding code")
	}
	s.epfOptions.Mode, s.epf.fileCode = profile.EPFAutomatic, false
	if view := s.epfView(listener); !view.Ready || view.Issue != "" {
		t.Fatal("the automatic bridge must allow a first code to be requested")
	}
}

func TestExpertEPFPrivateRouteAndLegacyActivationBoundary(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceHTTP
	s.epfOptions = profile.EPFOptions{Mode: profile.EPFFile, CodeFile: "/synthetic/private-code-file"}
	e := &editor{service: s, host: "127.0.0.1:8000", prefix: "/scope/", role: standaloneRole,
		csrf:  "fixture-csrf",
		entry: entry{tabs: map[string]chatEntry{routeFixtureTab: {ID: "fixture-chat"}}}}
	for _, key := range []struct {
		path, values string
		status       int
	}{
		{"/scope/epf-options", "", 403}, {"/chat/epf-options", "", 404}, {"/chat/epf", "enabled=true", 403},
		{"/chat/dump-action", url.Values{"mode": {"epf"}, "action": {"use-live"}, "revision": {"0"}, "command": {s.dumpToken}}.Encode(), 403},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://"+e.host+key.path, strings.NewReader(key.values))
		r.Header.Set("Origin", "http://"+e.host)
		r.Header.Set("X-CSRF-Token", tabCSRF(e.csrf, routeFixtureTab))
		if strings.HasPrefix(key.path, "/chat/") {
			r.Header.Set(settingsTabHeader, routeFixtureTab)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		if w.Code != key.status || strings.Contains(w.Body.String(), s.epfOptions.CodeFile) {
			t.Fatalf("non-owner route %s returned HTTP %d or exposed its saved code file path", key.path, w.Code)
		}
	}
	if s.epf != nil || s.source != sourceHTTP {
		t.Fatal("a legacy tab changed the live source or acquired a file bridge")
	}
	if err := s.applyEPFOptions(t.Context(), nil, profile.EPFOptions{Revision: 7}, false); !errors.Is(err, profile.ErrConflict) {
		t.Fatalf("stale edit did not conflict before mutating: %v", err)
	}
}
