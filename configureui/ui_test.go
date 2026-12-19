package configureui_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/feenlace/mcp-1c/configureui"
)

func TestSettingsDataUsesExplicitKeys(t *testing.T) {
	const app = `{{define "fields"}}{{index . "Edition"}}|{{.Theme}}|{{.CSRF}}|{{.Enabled}}|{{.Empty}}|
{{len .HTTP}}|{{index .HTTP "Base"}}|{{.HTTP.User}}|{{.HTTP.HasPassword}}|{{.HTTP.TimeoutSeconds}}|{{.HTTP.MaxResponseMiB}}|
{{index (checkbox "id" "name" "label" true) "Checked"}}|{{index (pathPicker "id" "label" "file") "Purpose"}}|{{index (cacheForm "id" "input" "" "" "" "" "" 17) "Revision"}}{{end}}`
	page, err := configureui.Parse(fstest.MapFS{"page.html": {Data: []byte(app)}}, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	data := configureui.Page{Edition: "<test>", Theme: "dark", CSRF: "fixture"}.Data()
	configureui.Set(data, "Enabled", false)
	configureui.Set(data, "Empty", "")
	configureui.Set(data, "HTTP", configureui.HTTPConnectionFields{
		Base: "https://example.test", User: "<reader>", HasPassword: true, TimeoutSeconds: 30, MaxResponseMiB: 8,
	})
	response := httptest.NewRecorder()
	data.Render(response, page.Option("missingkey=error"), "fields")
	const want = "&lt;test&gt;|dark|fixture|false||\n5|https://example.test|&lt;reader&gt;|true|30|8|\ntrue|file|17"
	if response.Code != http.StatusOK || response.Body.String() != want {
		t.Fatalf("unexpected projected fields: HTTP %d, %q", response.Code, response.Body.String())
	}
}

func TestRenderRejectsLateTemplateError(t *testing.T) {
	const app = `{{define "fields"}}private-prefix{{.Missing}}{{end}}`
	page, err := configureui.Parse(fstest.MapFS{"page.html": {Data: []byte(app)}}, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	configureui.Page{}.Data().Render(response, page.Option("missingkey=error"), "fields")
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "private-prefix") {
		t.Fatalf("partial template response: HTTP %d, %q", response.Code, response.Body.String())
	}
}

func TestHTTPConnectionFieldsInExternalPage(t *testing.T) {
	const app = `{{define "assets"}}{{end}}
{{define "menu"}}<a href="#connection">Подключение</a>{{end}}
{{define "screens"}}<section id="connection" aria-labelledby="title">
<h1 id="title" tabindex="-1">Подключение</h1>
<form action="/local-check"><fieldset>
{{template "http-connection-fields" .HTTP}}
{{template "http-request-limits" .HTTP}}
</fieldset></form></section>{{end}}`
	view := struct {
		configureui.Page
		HTTP configureui.HTTPConnectionFields
	}{HTTP: configureui.HTTPConnectionFields{
		Base: "https://example.test/hs/mcp-1c", User: `fixture"<reader>`,
		HasPassword: true, TimeoutSeconds: 30, MaxResponseMiB: 8,
	}}
	page, err := configureui.Parse(fstest.MapFS{"page.html": {Data: []byte(app)}}, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	var rendered strings.Builder
	if err := page.Execute(&rendered, view); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		`<form action="/local-check">`, `value="https://example.test/hs/mcp-1c"`, `value="fixture&#34;&lt;reader&gt;"`,
		`name="password" type="password"`, `aria-describedby="password-hint"`, `aria-controls="password"`,
		`name="timeout" type="number" min="1" step="1" required value="30"`,
		`name="max-response" type="number" min="1" step="1" required value="8"`,
	} {
		if !strings.Contains(rendered.String(), expected) {
			t.Errorf("missing %q", expected)
		}
	}
}

func TestSettingsFrameInExternalPage(t *testing.T) {
	const app = `{{define "assets"}}<link rel="stylesheet" href="layout.css">{{end}}
{{define "menu"}}<a href="#setup">{{template "icon-start" .}}Начать</a>{{end}}
{{define "setup-source-caption"}}Выбор источника{{end}}
{{define "shell-notices"}}{{template "action-toasts" .}}{{end}}
{{define "screens"}}{{template "source-confirmation" .}}
<section id="setup" class="b-layout" aria-labelledby="title">
<div class="b-sheet">{{template "setup-steps" .}}<div class="b-task">
<h1 id="title" tabindex="-1">Начать</h1>{{template "manual-client-entry" "sample-client"}}</div></div></section>{{end}}`
	page, err := configureui.Parse(fstest.MapFS{"page.html": {Data: []byte(app)}}, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	var rendered strings.Builder
	if err := page.Execute(&rendered, configureui.Page{}); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{`id="source-confirmation"`, `id="action-toasts"`, `class="b-progress"`, `Выбор источника`, `data-start-step="4"`, `id="mcp-entry"`, `Если sample-client уже есть`, `id="mcp-copy"`} {
		if strings.Count(rendered.String(), marker) != 1 {
			t.Errorf("expected one %q in the external page", marker)
		}
	}
	for _, name := range []string{"layout.css", "inputs.js", "select-choices.js"} {
		if data, ok := configureui.Asset(name); !ok || len(data) == 0 {
			t.Errorf("missing public asset %q", name)
		}
	}
}

func TestVersionFooter(t *testing.T) {
	const app = `{{define "assets"}}{{end}}
{{define "menu"}}<a href="#summary">Обзор</a>{{end}}
{{define "screens"}}<section id="summary" aria-labelledby="title"><h1 id="title" tabindex="-1">Обзор</h1></section>`
	type productView struct {
		configureui.Page
		ProductVersion string
	}
	for _, test := range []struct {
		name, screens string
		view          any
		want, absent  string
	}{
		{
			name: "legacy consumer", screens: app + `{{end}}`,
			view: configureui.Page{}, want: "<h1", absent: "<footer",
		},
		{
			name: "empty version without action", screens: app + `{{template "version-footer" .}}{{end}}`,
			view: productView{}, want: "Версия MCP не указана", absent: "version-action",
		},
		{
			name: "version is text", screens: app + `{{template "version-footer" .}}{{end}}`,
			view: productView{ProductVersion: "fixture-<b>7</b>"}, want: "fixture-&lt;b&gt;7&lt;/b&gt;", absent: "<b>",
		},
		{
			name: "optional shell footer", screens: app + `{{end}}{{define "shell-footer"}}{{template "version-footer" .}}{{end}}`,
			view: productView{ProductVersion: "fixture-7"}, want: "Версия MCP <code>fixture-7</code>", absent: "version-action",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			page, err := configureui.Parse(fstest.MapFS{"page.html": {Data: []byte(test.screens)}}, "page.html")
			if err != nil {
				t.Fatal(err)
			}
			var rendered strings.Builder
			if err := page.Execute(&rendered, test.view); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(rendered.String(), test.want) || strings.Contains(rendered.String(), test.absent) {
				t.Fatalf("want %q and do not want %q in rendered page", test.want, test.absent)
			}
			if test.name == "optional shell footer" {
				afterMain := strings.SplitN(rendered.String(), "</main>", 2)
				if len(afterMain) != 2 || strings.Index(afterMain[1], "<footer") < 0 || strings.Index(afterMain[1], "<footer") > strings.Index(afterMain[1], "</div>") {
					t.Fatal("shell footer must follow main inside the workspace")
				}
			}
			if test.name == "version is text" && strings.Index(rendered.String(), "<footer") > strings.Index(rendered.String(), "</main>") {
				t.Fatal("existing inline version footer moved out of main")
			}
		})
	}
}
