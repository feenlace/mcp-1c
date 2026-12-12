package configureui_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/feenlace/mcp-1c/configureui"
)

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
