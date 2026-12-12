package configure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/profile"
)

type firstChatTransport func(*http.Request) (*http.Response, error)

func (f firstChatTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFirstChatPlatformAndViewBoundary(t *testing.T) {
	for _, tc := range []struct {
		os   string
		want bool
	}{{"darwin", true}, {"linux", true}, {"windows", true}, {"freebsd", false}} {
		if firstChatPlatform(tc.os) != tc.want {
			t.Errorf("unexpected guidance support on %s", tc.os)
		}
		var body strings.Builder
		data := pageView{FirstChat: firstChatPlatform(tc.os), Overview: overview{Clients: []clientView{{Name: "Codex", Key: "codex"}}}}
		if err := settingsPage.Execute(&body, data); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body.String(), `data-first-chat`) != tc.want || strings.Contains(body.String(), `id="clients-after-check"`) != tc.want ||
			strings.Contains(body.String(), `id="start"`) != tc.want {
			t.Fatalf("incorrect client guidance markup for %s", tc.os)
		}
	}
	var body strings.Builder
	if err := settingsPage.Execute(&body, pageView{ChatClient: "Codex"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.String(), "Примени последние сохранённые настройки 1С") || strings.Contains(body.String(), `data-first-chat`) || strings.Contains(body.String(), `id="start"`) ||
		!strings.Contains(body.String(), `id="source-choices-title"`) {
		t.Fatal("the Marketplace chat path changed")
	}
}

func TestFirstDumpQueryUsesActiveCapabilities(t *testing.T) {
	for _, tc := range []struct {
		source  dump.DumpSource
		modules int
		want    string
	}{
		{dump.DumpSource{}, 0, ""},
		{dump.DumpSource{Marker: "ConfigDumpInfo.xml"}, 0, ""},
		{dump.DumpSource{Marker: "Configuration.xml"}, 0, "configuration"},
		{dump.DumpSource{Marker: "Configuration.xml", MetadataAmbiguous: true}, 0, ""},
		{dump.DumpSource{MetadataAmbiguous: true}, 1, "code"},
	} {
		if got := firstDumpQuery(tc.source, tc.modules); got != tc.want {
			t.Errorf("firstDumpQuery(%+v, %d) = %q, want %q", tc.source, tc.modules, got, tc.want)
		}
	}
}

func TestSavedCheckRequiresCurrentAppliedRevision(t *testing.T) {
	if !firstChatPlatform(runtime.GOOS) {
		t.Skip("standalone client guidance is not enabled on this platform")
	}
	store := dumpTestStore(t)
	p := profile.Connection{Name: "Учебная", Base: "http://fixture.invalid/hs/mcp-1c", TimeoutSeconds: 3, MaxResponseMiB: 1}
	var err error
	p.Revision, err = store.Save(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	s.serve, s.source = &http.Server{}, sourceHTTP
	s.live.Store(makeLive(p))
	e := &editor{store: store, service: s, role: standaloneRole}
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	fail := false
	http.DefaultTransport = firstChatTransport(func(r *http.Request) (*http.Response, error) {
		code, body := 200, `{"name":"Учебная","version":"1.0"}`
		if fail {
			code, body = 403, `{}`
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	probe := func(name string, owner bool) response {
		r := httptest.NewRequest(http.MethodPost, "/probe", nil)
		r.PostForm = url.Values{"revision": {strconv.FormatInt(p.Revision, 10)}, "base": {p.Base}, "name": {name}, "timeout": {"3"}, "max-response": {"1"}}
		chat := chatEntry{}
		if !owner {
			chat = chatEntry{ID: "fixture-chat", Client: "Codex"}
		}
		w := httptest.NewRecorder()
		e.connection(w, r, "probe", chat)
		if w.Code != http.StatusOK {
			t.Fatalf("probe returned HTTP %d", w.Code)
		}
		var got response
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := probe(p.Name, true); !got.SavedCheck || got.Overview == nil || got.Overview.CheckRevision != p.Revision {
		t.Fatal("successful check of saved and applied revision was not recorded")
	}
	if got := probe("Черновик", true); got.SavedCheck || got.Status.Tone != "success" {
		t.Fatal("successful draft must not authorize the transition")
	}
	if got := probe(p.Name, false); got.SavedCheck {
		t.Fatal("non-owner path received standalone guidance")
	}
	other := p
	other.Revision++
	s.live.Store(makeLive(other))
	if got := probe(p.Name, true); got.SavedCheck {
		t.Fatal("saved check did not match applied revision")
	}
	s.live.Store(makeLive(p))
	fail = true
	if got := probe(p.Name, true); got.SavedCheck || got.Status.Tone != "error" {
		t.Fatal("failed check authorized the transition")
	}
}
