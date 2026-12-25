package tools

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
)

// TestPrintedSubsystemNameIsAccepted: the name analyze_subsystems prints, and the
// two full spellings of it, select the same subsystem in get_object_structure and
// metadata_summary, from the dump and from the base.
func TestPrintedSubsystemNameIsAccepted(t *testing.T) {
	dir := t.TempDir()
	dumpWrite(t, dir, `<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses"><Configuration><Properties><Name>Торговля</Name></Properties></Configuration></MetaDataObject>`, "Configuration.xml")
	dumpWrite(t, dir, applObj("Товары"), "Catalogs", "Товары.xml")
	dumpWrite(t, dir, subBody("Продажи"), "Subsystems", "Продажи.xml")
	dumpWrite(t, dir, subBody("Розница", "Catalog.Товары"), "Subsystems", "Продажи", "Subsystems", "Розница.xml")
	dumpWrite(t, dir, subBody("Закупки"), "Subsystems", "Закупки.xml")
	dumpWrite(t, dir, subBody("Розница"), "Subsystems", "Закупки", "Subsystems", "Розница.xml")

	printed, err := runHandlerText(t, NewAnalyzeSubsystemsHandlerWithSources(nil, nil, dir), "analyze_subsystems", map[string]any{"action": "containing", "object": "Товары"})
	if err != nil {
		t.Fatal(err)
	}
	name := regexp.MustCompile(`(?m)^- (\S+) \(корень`).FindStringSubmatch(printed)
	if name == nil {
		t.Fatalf("no subsystem is printed:\n%s", printed)
	}

	const full = "Подсистема.Продажи.Подсистема.Розница"
	var asked string
	base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = strings.TrimPrefix(r.URL.Path, "/object/Subsystem/")
		_, _ = w.Write([]byte(`{"name":"Розница","content":["Справочник.Товары"]}`))
	}))
	defer base.Close()

	for _, spelling := range []string{name[1], "Подсистема.Продажи.Розница", full} {
		for source, h := range map[string]func() (string, error){
			"get_object_structure, dump": func() (string, error) {
				return runHandlerText(t, NewObjectStructureHandlerWithSource(nil, DumpObjectStructFunc(dir)), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": spelling})
			},
			"get_object_structure, base": func() (string, error) {
				return runHandlerText(t, NewObjectStructureHandler(onec.NewClient(base.URL, "", "")), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": spelling})
			},
			"metadata_summary": func() (string, error) {
				return runHandlerText(t, NewMetadataSummaryHandler(dir), "metadata_summary", map[string]any{"kind": "subsystem", "name": spelling})
			},
		} {
			if got, err := h(); err != nil || !strings.Contains(got, "Справочник.Товары") {
				t.Errorf("%s, name %q: %s (%v)", source, spelling, got, err)
			}
		}
		if asked != full {
			t.Errorf("name %q goes to the base as %q, want %q", spelling, asked, full)
		}
	}
}

// TestSubsystemNamedLikeTheKind: a subsystem may be named Подсистема or Subsystem, at
// the root or between two others. Every spelling of its real path is accepted, and a
// path without that name is refused.
func TestSubsystemNamedLikeTheKind(t *testing.T) {
	for _, tt := range []struct {
		branch  []string
		missing string
	}{
		{[]string{"Продажи", "Подсистема", "Розница"}, "Продажи.Розница"},
		{[]string{"Подсистема", "Розница"}, "Розница.Подсистема"},
		{[]string{"Subsystem", "Розница"}, "Розница.Subsystem"},
	} {
		printed, full := strings.Join(tt.branch, "."), "Подсистема."+strings.Join(tt.branch, ".Подсистема.")
		t.Run(printed, func(t *testing.T) {
			dir := t.TempDir()
			dumpWrite(t, dir, `<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses"><Configuration><Properties><Name>Торговля</Name></Properties></Configuration></MetaDataObject>`, "Configuration.xml")
			dumpWrite(t, dir, applObj("Товары"), "Catalogs", "Товары.xml")
			at := []string{}
			for i, name := range tt.branch {
				var content []string
				if i == len(tt.branch)-1 {
					content = []string{"Catalog.Товары"}
				}
				dumpWrite(t, dir, subBody(name, content...), append(append([]string{}, at...), "Subsystems", name+".xml")...)
				at = append(at, "Subsystems", name)
			}
			base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path != "/object/Subsystem/"+full {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"Object not found"}`))
					return
				}
				_, _ = w.Write([]byte(`{"name":"Розница","content":["Справочник.Товары"]}`))
			}))
			defer base.Close()

			listed, err := runHandlerText(t, NewAnalyzeSubsystemsHandlerWithSources(nil, nil, dir), "analyze_subsystems", map[string]any{"action": "containing", "object": "Товары"})
			if err != nil || !strings.Contains(listed, "- "+printed+" (") {
				t.Fatalf("analyze_subsystems does not print %q: %v\n%s", printed, err, listed)
			}
			for source, ask := range map[string]func(name string) (string, error){
				"get_object_structure, dump": func(name string) (string, error) {
					return runHandlerText(t, NewObjectStructureHandlerWithSource(nil, DumpObjectStructFunc(dir)), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": name})
				},
				"get_object_structure, base": func(name string) (string, error) {
					return runHandlerText(t, NewObjectStructureHandler(onec.NewClient(base.URL, "", "")), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": name})
				},
				"metadata_summary": func(name string) (string, error) {
					return runHandlerText(t, NewMetadataSummaryHandler(dir), "metadata_summary", map[string]any{"kind": "subsystem", "name": name})
				},
			} {
				for _, name := range []string{printed, "Подсистема." + printed, full} {
					if got, err := ask(name); err != nil || !strings.Contains(got, "Справочник.Товары") {
						t.Errorf("%s, name %q: %s (%v)", source, name, got, err)
					}
				}
				if got, err := ask(tt.missing); err == nil && strings.Contains(got, "Справочник.Товары") {
					t.Errorf("%s accepts %q, there is no such path:\n%s", source, tt.missing, got)
				}
			}
		})
	}
}
