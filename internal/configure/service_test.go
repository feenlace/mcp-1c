package configure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/internal/profile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOverviewCombinesOnlyMatchingSettings(t *testing.T) {
	p := profile.Connection{
		Name: "Учебная база", Base: "http://127.0.0.1:8080/1c/hs/mcp-1c",
		User: "synthetic-reader", Password: "synthetic-secret", Revision: 7,
		TimeoutSeconds: 17, MaxResponseMiB: 8, Check: profile.Check{Status: "available"},
	}
	s := &service{serve: &http.Server{}, source: sourceHTTP}
	s.live.Store(&liveProfile{settings: p})
	view := s.overview(p)
	if !view.SettingsMatch || view.CheckRevision != p.Revision {
		t.Fatalf("expected confirmed settings and check revision %d", p.Revision)
	}
	if view.SourceStatus != (sourceStatusView{"Связь с 1С по HTTP проверена", "success"}) {
		t.Fatal("the current matching check must confirm the source")
	}
	body, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), p.User) || strings.Contains(string(body), p.Password) {
		t.Fatal("overview exposed credentials")
	}

	p.Password = "different-synthetic-secret"
	if view := s.overview(p); view.SettingsMatch || view.Saved == nil || view.Applied == nil ||
		view.SourceStatus != (sourceStatusView{"Связь с 1С по HTTP не проверена", ""}) {
		t.Fatal("same revision with different credentials must show both settings")
	}
	s.recent[0] = clientActivity{passport: time.Now(), revision: p.Revision, selection: s.selection}
	if view := s.overview(p); view.SourceStatus != (sourceStatusView{"Чтение из 1С по HTTP подтверждено", "success"}) {
		t.Fatal("a completed client read must confirm the actual applied source")
	}
	if view := s.overview(profile.Defaults()); view.SettingsMatch || view.CheckRevision != 0 {
		t.Fatal("missing saved settings must not have a combined view or a check revision")
	}
	p.Password = "synthetic-secret"
	p.Check = profile.Check{Status: "denied", Time: 100}
	s.recent[0].passport = time.Unix(101, 0)
	if view := s.overview(p); view.SourceStatus.Tone != "success" {
		t.Fatal("an earlier failed probe must not mask a later successful read")
	}
	p.Check.Time = 102
	if view := s.overview(p); view.SourceStatus.Tone != "error" {
		t.Fatal("an older read must not mask a later failed probe")
	}
	s.recent[0].passport = time.Unix(102, 900_000_000)
	if view := s.overview(p); view.SourceStatus.Tone != "error" {
		t.Fatal("a read in the same second does not establish order")
	}
	s.recent[0].passport = time.Unix(103, 0)
	s.recent[0].revision = p.Revision - 1
	if view := s.overview(p); view.SourceStatus.Tone != "error" {
		t.Fatal("a later read of an older revision cannot confirm the source")
	}
}

func TestProbeSummaryKeepsDistinctOutcomesAndCoalescesTheSameCause(t *testing.T) {
	same := present(profile.Check{Status: "timeout", VersionStatus: "cancelled"})
	if same.Tone != "error" || !strings.Contains(same.Summary, "Конфигурация и версия расширения не проверены") || same.Version != "" {
		t.Fatalf("the same reason appeared twice: %+v", same)
	}
	different := present(profile.Check{Status: "denied", VersionStatus: "unsupported"})
	if different.Tone != "error" || !strings.Contains(different.Summary, "Доступ отклонён") || !strings.Contains(different.Version, "Метод не найден") {
		t.Fatalf("different causes were lost: %+v", different)
	}
	partial := present(profile.Check{Status: "available", Name: "УчебнаяКонфигурация", VersionStatus: "timeout"})
	if partial.Tone != "success" || !strings.Contains(partial.Summary, "УчебнаяКонфигурация") || !strings.Contains(partial.Version, "Версия расширения не проверена") {
		t.Fatalf("partial success was lost: %+v", partial)
	}
}

func TestProbeExtensionVersionNotice(t *testing.T) {
	for _, tc := range []struct{ version, notice string }{
		{"0.4.9", "устарело"},
		{"0.4.10", "схемы отчёта"},
		{"0.4.11", ""},
		{"0.10.0", ""},
		{"unknown", ""},
	} {
		got := present(profile.Check{Status: "available", VersionStatus: "available", Version: tc.version})
		if got.Tone != "success" || !strings.Contains(got.Version, tc.notice) || (tc.notice == "" && got.Version != "Расширение "+tc.version) {
			t.Errorf("unexpected probe result for %q: %+v", tc.version, got)
		}
	}
}

func TestPageShowsUnavailableStoredCheckBeforePolling(t *testing.T) {
	var body strings.Builder
	data := pageView{Overview: overview{SavedUnavailable: true, Check: present(profile.Check{})}}
	if err := settingsPage.Execute(&body, data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.String(), `<span data-profile-note>Состояние недоступно</span>`) ||
		!strings.Contains(body.String(), `id="check-group" hidden>`) ||
		!strings.Contains(body.String(), `id="applied-group" hidden>`) {
		t.Fatal("expected one unavailable stored state and no duplicate empty groups in the initial page")
	}
}

func TestSettingsDocumentTitle(t *testing.T) {
	const title = "<title>Настройки MCP-1C</title>"
	for _, chat := range []bool{false, true} {
		var body strings.Builder
		if err := settingsPage.Execute(&body, pageView{ChatRoute: chat}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body.String(), title) {
			t.Errorf("wrong settings title for chat=%t", chat)
		}
	}
	w := httptest.NewRecorder()
	(&editor{}).serveChatEntry(w, "start")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), title) {
		t.Error("wrong chat entry page or title")
	}
}

func TestSettingsReleaseLinks(t *testing.T) {
	const root = "https://github.com/feenlace/mcp-1c/releases"
	for _, tt := range []struct {
		version, release, downloads string
		windows                     bool
		command                     string
	}{
		{"v1.30.2", "/tag/v1.30.2", "/download/v1.30.2", true, "mcp-1c.exe"},
		{"dev-e790336f", "/latest", "/latest/download", false, "mcp-1c"},
		{"", "/latest", "/latest/download", false, "mcp-1c"},
		{"v1.30.2/../../other", "/latest", "/latest/download", false, "mcp-1c"},
	} {
		t.Run(tt.version, func(t *testing.T) {
			var body strings.Builder
			if err := settingsPage.Execute(&body, pageView{ProductVersion: tt.version, Windows: tt.windows}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(body.String(), `<code class="displayed-value">`+tt.command+` --profile default</code>`) {
				t.Error("profile command does not match the platform")
			}
			for _, path := range []string{
				tt.release, tt.downloads + "/MCP_HTTPService.cfe", tt.downloads + "/MCPConnector.epf",
			} {
				if !strings.Contains(body.String(), `href="`+root+path+`"`) {
					t.Errorf("missing release link %s", path)
				}
			}
		})
	}
}

func TestClaudeInitializationRetainsHTTPRegistrationMarker(t *testing.T) {
	s := newService(t.Context(), "fixture", false, profile.ProjectSettings{})
	marker := strings.Repeat("a", tokenLength)
	// This narrowly emulates the marker header sent by a native HTTP entry.
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(claudeConnectionHeader, marker)
		s.handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "fixture"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: httpServer.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		activity := s.sessions[session.ID()]
		marked := activity != nil && activity.claudeMarker == digest([]byte(marker)) && !activity.claudeStarted.IsZero()
		s.mu.Unlock()
		if marked {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("accepted MCP initialization dropped the registration marker")
}
