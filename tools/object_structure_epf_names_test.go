package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/epf"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestObjectAndFormPinnedEPFNames(t *testing.T) {
	codefile := filepath.Join(t.TempDir(), "code")
	b, err := epf.NewConnection(epf.Connection{Name: "default", Endpoint: "epf://local", Legacy: true, TokenFile: codefile}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := b.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	code, err := os.ReadFile(codefile)
	if err != nil {
		t.Fatal(err)
	}
	request := func(path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:9000"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		b.Handler("127.0.0.1:9000").ServeHTTP(w, r)
		return w
	}
	pair := request("/pair", strings.Split(strings.TrimSpace(string(code)), "\n")[1], `{"protocol":1,"identity":"synthetic"}`)
	if pair.Code != 200 {
		t.Fatalf("pair: %d", pair.Code)
	}
	var paired struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(pair.Body.Bytes(), &paired); err != nil {
		t.Fatal(err)
	}
	client := onec.NewClient("epf://local", "", "", onec.WithBaseSource(onec.BaseEPF))
	client.HTTPClient.Transport = b
	type testCase struct {
		tool, kind, name    string
		paged, explicitForm bool
	}
	var cases []testCase
	for _, name := range []string{"Root", "Продажи", "Подсистема.Продажи.Подсистема.Розница"} {
		for _, paged := range []bool{false, true} {
			cases = append(cases, testCase{tool: "get_object_structure", kind: "Subsystem", name: name, paged: paged})
		}
	}
	for _, name := range []string{"Goods", "Товары"} {
		for _, explicit := range []bool{false, true} {
			cases = append(cases, testCase{tool: "get_form_structure", kind: "Catalog", name: name, explicitForm: explicit})
		}
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/%s/page=%t/form=%t", tc.tool, tc.name, tc.paged, tc.explicitForm), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			args := map[string]any{"object_type": tc.kind, "object_name": tc.name}
			if tc.paged {
				args["subsystem_content_offset"] = 0
				args["subsystem_content_limit"] = 1
			}
			if tc.explicitForm {
				args["form_name"] = "ФормаОбъекта"
			}
			raw, _ := json.Marshal(args)
			h := NewObjectStructureHandler(client)
			wantCap := "community.object"
			body := `{"identity":"synthetic","status":200,"body":{"name":"Sales","content":["Catalog.A","Catalog.B"]}}`
			if tc.tool == "get_form_structure" {
				h = NewFormStructureHandler(client, "")
				wantCap = "community.form"
				body = `{"identity":"synthetic","status":200,"body":{"name":"Form","title":"Synthetic"}}`
			}
			type reply struct {
				result *mcp.CallToolResult
				err    error
			}
			done := make(chan reply, 1)
			go func() {
				r, e := h(ctx, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tc.tool, Arguments: raw}})
				done <- reply{r, e}
			}()
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case got := <-done:
					t.Fatalf("request ended before EPF task: %v %+v", got.err, got.result)
				case <-ctx.Done():
					t.Fatal("no EPF task")
				case <-ticker.C:
					w := request("/poll", paired.Session, `{"identity":"synthetic"}`)
					if w.Code == 204 {
						continue
					}
					if w.Code != 200 {
						t.Fatalf("poll: %d", w.Code)
					}
					var task epf.Task
					if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
						t.Fatal(err)
					}
					if task.Capability != wantCap || task.ObjectType != tc.kind || task.ObjectName != tc.name {
						t.Fatalf("task identity: %+v", task)
					}
					if out := request("/result/"+task.ID, paired.Session, body); out.Code != 204 {
						t.Fatalf("result: %d", out.Code)
					}
					got := <-done
					if got.err != nil || got.result.IsError {
						t.Fatalf("handler: %v %+v", got.err, got.result)
					}
					text := got.result.Content[0].(*mcp.TextContent).Text
					if tc.tool == "get_object_structure" && (!strings.Contains(text, "Catalog.A") || (strings.Contains(text, "Catalog.B") == tc.paged)) {
						t.Fatalf("page content: %s", text)
					}
					if tc.explicitForm && !strings.Contains(text, formNameNeedsDumpNote) {
						t.Fatalf("form_name note absent: %s", text)
					}
					return
				}
			}
		})
	}
	const objectAdvice = "Через EPF нельзя получить структуру объекта этого вида."
	const formAdvice = "Через EPF нельзя запросить форму объекта этого вида."
	const nameAdvice = "Мост EPF отклонил запрос. Проверьте object_name."
	for _, tc := range []struct {
		name, tool, kind, objectName, want, absent string
		handler                                    mcp.ToolHandler
		xml                                        bool
	}{
		{"object kind", "get_object_structure", "CommonModule", "Общий", objectAdvice, nameAdvice, NewObjectStructureHandler(client), true},
		{"form kind", "get_form_structure", "CommonModule", "Общий", formAdvice, nameAdvice, NewFormStructureHandler(client, ""), false},
		{"unsupported platform kind", "get_object_structure", "Interface", "Probe", objectAdvice, nameAdvice, NewObjectStructureHandler(client), false},
		{"unknown kind", "get_form_structure", "FutureWidget", "Probe", formAdvice, nameAdvice, NewFormStructureHandler(client, ""), false},
		{"supported English alias with refused name", "get_object_structure", "cAtAlOgS", "Two.Parts", nameAdvice, objectAdvice, NewObjectStructureHandler(client), false},
		{"supported Russian alias with refused name", "get_form_structure", "сПРАвочники", "Two.Parts", nameAdvice, formAdvice, NewFormStructureHandler(client, ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, _ := json.Marshal(map[string]string{"object_type": tc.kind, "object_name": tc.objectName})
			res, err := tc.handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tc.tool, Arguments: args}})
			if err != nil || !res.IsError {
				t.Fatalf("want a tool refusal, got %v, %v", res, err)
			}
			text := resultText(t, res)
			if !strings.Contains(text, epf.ErrCapabilityUnavailable.Error()) || !strings.Contains(text, tc.want) ||
				strings.Contains(text, remedyEPF) || strings.Contains(text, tc.absent) || strings.Contains(text, "metadata_summary") != tc.xml {
				t.Fatalf("unexpected EPF advice: %s", text)
			}
			if poll := request("/poll", paired.Session, `{"identity":"synthetic"}`); poll.Code != 204 {
				t.Fatalf("refusal queued an EPF task: %d", poll.Code)
			}
		})
	}

	t.Run("local form while EPF refuses the kind", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "Constants", "Probe", "Forms", "Local", "Ext", "Form.xml")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`<Form><ChildItems><InputField name="SyntheticLocalField"/></ChildItems></Form>`), 0600); err != nil {
			t.Fatal(err)
		}
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
			Name: "get_form_structure", Arguments: json.RawMessage(`{"object_type":"Constant","object_name":"Probe"}`),
		}}
		res, err := NewFormStructureHandler(client, root)(t.Context(), req)
		if err != nil || res.IsError {
			t.Fatalf("want local form success, got %v, %v", res, err)
		}
		text := resultText(t, res)
		if !strings.Contains(text, "SyntheticLocalField") || !strings.Contains(text, epf.ErrCapabilityUnavailable.Error()) ||
			!strings.Contains(text, formAdvice) || strings.Contains(text, remedyEPF) {
			t.Fatalf("unexpected local form advice: %s", text)
		}
	})
}

func TestObjectAndFormHTTPNames(t *testing.T) {
	paths := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/object/") {
			fmt.Fprint(w, `{"name":"Sales","content":["Catalog.A","Catalog.B"]}`)
		} else {
			fmt.Fprint(w, `{"name":"Form","title":"Synthetic"}`)
		}
	}))
	defer srv.Close()
	client := onec.NewClient(srv.URL, "", "")
	for _, tc := range []struct {
		tool, kind, name string
		paged, explicit  bool
	}{
		{"get_object_structure", "Subsystem", "Root", false, false},
		{"get_object_structure", "Subsystem", "Продажи", true, false},
		{"get_object_structure", "Subsystem", "Подсистема.Продажи.Подсистема.Розница", false, false},
		{"get_object_structure", "Subsystem", "Подсистема.Продажи.Подсистема.Розница", true, false},
		{"get_form_structure", "Catalog", "Goods", false, false},
		{"get_form_structure", "Catalog", "Товары", false, false},
		{"get_form_structure", "Catalog", "Товары", false, true},
	} {
		t.Run(fmt.Sprintf("%s/%s/page=%t/form=%t", tc.tool, tc.name, tc.paged, tc.explicit), func(t *testing.T) {
			args := map[string]any{"object_type": tc.kind, "object_name": tc.name}
			if tc.paged {
				args["subsystem_content_offset"] = 0
				args["subsystem_content_limit"] = 1
			}
			if tc.explicit {
				args["form_name"] = "ФормаОбъекта"
			}
			raw, _ := json.Marshal(args)
			h := NewObjectStructureHandler(client)
			prefix := "/object/"
			if tc.tool == "get_form_structure" {
				h = NewFormStructureHandler(client, "")
				prefix = "/form/"
			}
			result, err := h(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tc.tool, Arguments: raw}})
			if err != nil || result.IsError {
				t.Fatalf("handler: %v %+v", err, result)
			}
			if got, want := <-paths, prefix+tc.kind+"/"+tc.name; got != want {
				t.Fatalf("path=%q want %q", got, want)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			if tc.tool == "get_object_structure" && (!strings.Contains(text, "Catalog.A") || (strings.Contains(text, "Catalog.B") == tc.paged)) {
				t.Fatalf("page content: %s", text)
			}
			if tc.explicit && !strings.Contains(text, formNameNeedsDumpNote) {
				t.Fatalf("form_name note absent: %s", text)
			}
		})
	}
	for _, tool := range []string{"get_object_structure", "get_form_structure"} {
		t.Run(tool+"/controls", func(t *testing.T) {
			h := NewObjectStructureHandler(client)
			if tool == "get_form_structure" {
				h = NewFormStructureHandler(client, "")
			}
			for _, control := range []rune{0, '\n', 0x7f} {
				args := map[string]string{"object_type": "Catalog", "object_name": "Товары" + string(control)}
				raw, _ := json.Marshal(args)
				result, err := h(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tool, Arguments: raw}})
				text := failureText(t, result, err)
				if !strings.Contains(text, "object_name") {
					t.Errorf("refusal for control U+%04X does not name object_name", control)
				}
				select {
				case <-paths:
					t.Errorf("control U+%04X reached the HTTP server", control)
				default:
				}
			}
		})
	}
}
