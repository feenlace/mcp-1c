package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/epf"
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

// TestSubsystemNameRetryNeedsObjectNotFound: another reading of a subsystem name is
// asked only after 1C itself has not found the object, whatever the connection, and any
// other failure of either request reaches the user. A profile never shows the error body.
func TestSubsystemNameRetryNeedsObjectNotFound(t *testing.T) {
	type reply struct {
		status int // 0 is a lost connection
		body   string
	}
	const noAnswer = "Ответ от 1С не получен"
	const root, nested = "Подсистема.Розница", "Подсистема.Подсистема.Подсистема.Розница"
	notFound := reply{404, `{"error":"Object not found"}`}
	found := reply{200, `{"name":"Розница","content":["Справочник.Товары"]}`}
	connections := map[string]func(*testing.T, func(string) (int, string)) *onec.Client{
		"base": func(t *testing.T, answer func(string) (int, string)) *onec.Client {
			return onec.NewClient(subsystemServer(t, answer), "", "")
		},
		"profile": func(t *testing.T, answer func(string) (int, string)) *onec.Client {
			return onec.NewClient(subsystemServer(t, answer), "reader", "synthetic", onec.WithPublicationScope())
		},
		"EPF": subsystemEPF,
	}
	for _, tt := range []struct {
		name, ask string
		replies   []reply
		asked     []string
		want      string
	}{
		{"found by the second request", root, []reply{notFound, found}, []string{root, nested}, "Справочник.Товары"},
		{"not found in any reading", "Подсистема.Продажи.Подсистема.Розница", []reply{notFound, notFound, notFound, found}, []string{
			"Подсистема.Продажи.Подсистема.Розница",
			"Подсистема.Продажи.Подсистема.Подсистема.Подсистема.Розница",
			"Подсистема.Подсистема.Подсистема.Продажи.Подсистема.Подсистема.Подсистема.Розница",
		}, "HTTP 404"},
		{"another 404", root, []reply{{404, `{"error":"Route not found"}`}, found}, []string{root}, "HTTP 404"},
		{"404 of a gateway", root, []reply{{404, `{"error":{"message":"Object not found"}}`}, found}, []string{root}, "HTTP 404"},
		{"401", root, []reply{{401, notFound.body}, found}, []string{root}, "HTTP 401"},
		{"503", root, []reply{{503, notFound.body}, found}, []string{root}, "HTTP 503"},
		{"503 to the second request", root, []reply{notFound, {503, `{"error":"Route not found"}`}}, []string{root, nested}, "HTTP 503"},
		{"no answer to the second request", root, []reply{notFound, {}}, []string{root, nested}, noAnswer},
	} {
		for connection, connect := range connections {
			t.Run(tt.name+"/"+connection, func(t *testing.T) {
				var mu sync.Mutex
				var asked []string
				client := connect(t, func(name string) (int, string) {
					mu.Lock()
					defer mu.Unlock()
					asked = append(asked, name)
					r := tt.replies[len(asked)-1]
					return r.status, r.body
				})
				got, err := runHandlerText(t, NewObjectStructureHandler(client), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": tt.ask})
				if err != nil {
					got = err.Error()
				}
				mu.Lock()
				defer mu.Unlock()
				if !slices.Equal(asked, tt.asked) {
					t.Errorf("asked %q, want %q", asked, tt.asked)
				}
				want := tt.want
				if connection == "profile" && want == noAnswer {
					want = "Подключение к публикации 1С не удалось"
				}
				if !strings.Contains(got, want) {
					t.Errorf("no %q in the answer:\n%s", want, got)
				}
				if connection == "profile" && strings.Contains(got, " not found") {
					t.Errorf("the error body is shown:\n%s", got)
				}
			})
		}
	}
}

// TestSubsystemReadingTooLongForEPF: a reading the EPF route does not accept is not a
// failed request, so the answer 1C has already given stays.
func TestSubsystemReadingTooLongForEPF(t *testing.T) {
	var names []string
	for i := range 7 {
		names = append(names, fmt.Sprintf("Раздел%d%s", i+1, strings.Repeat("я", 49)))
	}
	path := "Подсистема." + strings.Join(names, ".Подсистема.")
	var asked []string
	client := subsystemEPF(t, func(name string) (int, string) {
		asked = append(asked, name)
		return 404, `{"error":"Object not found"}`
	})
	_, err := runHandlerText(t, NewObjectStructureHandler(client), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": path})
	if err == nil || !strings.Contains(err.Error(), "Object not found") {
		t.Errorf("the refusal of 1C is lost: %v", err)
	}
	if !slices.Equal(asked, []string{path}) {
		t.Errorf("asked %q, want only the name given", asked)
	}
}

// subsystemServer publishes answer as the subsystems of a base. Status 0 drops the connection.
func subsystemServer(t *testing.T, answer func(name string) (status int, body string)) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, body := answer(strings.TrimPrefix(r.URL.Path, "/object/Subsystem/"))
		if status == 0 {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A 404 with an incomplete or malformed body cannot authorize another lookup.
func TestSubsystemNameRetryNeedsWholeBody(t *testing.T) {
	const body = `{"error":"Object not found"}`
	for name, payload := range map[string]string{"lost connection": body, "invalid suffix": body + "\xd0"} {
		for connection, opts := range map[string][]onec.Option{"base": nil, "profile": {onec.WithPublicationScope()}} {
			t.Run(name+"/"+connection, func(t *testing.T) {
				var asked atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if asked.Add(1) > 1 {
						_, _ = w.Write([]byte(`{"name":"Розница","content":["Справочник.ДругаяВетка"]}`))
						return
					}
					w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(payload))
				}))
				defer srv.Close()
				got, err := runHandlerText(t, NewObjectStructureHandler(onec.NewClient(srv.URL, "", "", opts...)), "get_object_structure", map[string]any{"object_type": "Subsystem", "object_name": "Подсистема.Розница"})
				if err != nil {
					got = err.Error()
				}
				if asked.Load() != 1 || !strings.Contains(got, "HTTP 404") || strings.Contains(got, "ДругаяВетка") {
					t.Errorf("%d requests, want 1 and HTTP 404 in the answer:\n%s", asked.Load(), got)
				}
			})
		}
	}
}

// subsystemEPF is subsystemServer for a client connected through EPF.
func subsystemEPF(t *testing.T, answer func(name string) (status int, body string)) *onec.Client {
	token := strings.Repeat("0", 64)
	bridge, err := epf.New(token, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Close)
	send := func(path, bearer, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:9000"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		bridge.Handler("127.0.0.1:9000").ServeHTTP(w, r)
		return w
	}
	var paired struct {
		Session string `json:"session"`
	}
	if w := send("/pair", token, `{"protocol":1,"identity":"synthetic"}`); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &paired) != nil {
		t.Fatalf("pair: %d", w.Code)
	}
	go func() {
		for {
			w := send("/poll", paired.Session, `{"identity":"synthetic"}`)
			if w.Code == 204 {
				time.Sleep(time.Millisecond)
				continue
			}
			var task epf.Task
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &task) != nil {
				return // the bridge is closed
			}
			status, body := answer(task.ObjectName)
			if status == 0 {
				bridge.Close()
				return
			}
			send("/result/"+task.ID, paired.Session, fmt.Sprintf(`{"identity":"synthetic","status":%d,"body":%s}`, status, body))
		}
	}()
	client := onec.NewClient("epf://local", "", "", onec.WithBaseSource(onec.BaseEPF))
	client.HTTPClient.Transport = bridge
	return client
}
