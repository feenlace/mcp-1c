package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEventLogTool(t *testing.T) {
	tool := EventLogTool()
	if tool == nil {
		t.Fatal("expected non-nil tool")
	}
	if tool.Name != "get_event_log" {
		t.Errorf("expected tool name %q, got %q", "get_event_log", tool.Name)
	}
	if tool.Description == "" {
		t.Error("expected non-empty description")
	}
}

func TestFormatEventLog(t *testing.T) {
	result := &eventLogResult{EventLogResult: onec.EventLogResult{
		Events: []onec.EventLogEntry{
			{
				Date:     "2026-03-07T10:00:00",
				Level:    "Ошибка",
				Event:    "_$Data$_.Update",
				User:     "Администратор",
				Metadata: "Документ.РеализацияТоваровУслуг",
				Comment:  "Ошибка записи документа",
			},
			{
				Date:  "2026-03-07T09:30:00",
				Level: "Информация",
				Event: "_$Session$_.Start",
				User:  "Бухгалтер",
			},
		},
		Total: 2,
	}}

	text := formatEventLog(result, 50)

	for _, want := range []string{
		"Журнал регистрации",
		"2026-03-07T10:00:00",
		"Ошибка",
		"Администратор",
		"Документ.РеализацияТоваровУслуг",
		"Ошибка записи документа",
		"Информация",
		"Бухгалтер",
		"Всего: 2",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in output, got:\n%s", want, text)
		}
	}
}

func TestFormatEventLog_Empty(t *testing.T) {
	result := &eventLogResult{EventLogResult: onec.EventLogResult{Events: nil, Total: 0}}
	text := formatEventLog(result, 50)
	if !strings.Contains(text, "Записей не найдено") {
		t.Errorf("expected empty message, got:\n%s", text)
	}
}

func TestFormatEventLog_OptionalFields(t *testing.T) {
	result := &eventLogResult{EventLogResult: onec.EventLogResult{
		Events: []onec.EventLogEntry{
			{
				Date:        "2026-03-07T10:00:00",
				Level:       "Ошибка",
				Event:       "_$Data$_.Update",
				User:        "Администратор",
				Computer:    "SERVER01",
				Metadata:    "Документ.Тест",
				Data:        "Тестовые данные",
				Comment:     "Тестовый комментарий",
				Transaction: "abc-123",
			},
		},
		Total: 1,
	}}

	text := formatEventLog(result, 50)

	for _, want := range []string{
		"Компьютер: SERVER01",
		"Метаданные: Документ.Тест",
		"Данные: Тестовые данные",
		"Комментарий: Тестовый комментарий",
		"Транзакция: abc-123",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in output, got:\n%s", want, text)
		}
	}
}

func TestNewEventLogHandler(t *testing.T) {
	const mockResponse = `{
		"events": [
			{
				"date": "2026-03-07T10:00:00",
				"level": "Ошибка",
				"event": "_$Data$_.Update",
				"user": "Администратор",
				"metadata": "Документ.РеализацияТоваровУслуг"
			}
		],
		"total": 1,
		"start_date":"2026-03-01T10:00:00",
		"start_date_defaulted":true,
		"end_date":"",
		"truncated":true
	}`

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/eventlog" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("expected POST method, got %s", r.Method)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("failed to read request body: %v", err)
			http.Error(w, "failed to read body", http.StatusInternalServerError)
			return
		}
		defer r.Body.Close()

		var reqBody onec.EventLogRequest
		if err := json.Unmarshal(body, &reqBody); err != nil {
			t.Errorf("failed to unmarshal request body: %v", err)
			http.Error(w, "failed to unmarshal body", http.StatusBadRequest)
			return
		}
		if reqBody.Limit <= 0 {
			t.Error("expected positive limit in request body")
		}

		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(mockResponse))
	}))
	defer mockServer.Close()

	client := onec.NewClient(mockServer.URL, "", "")
	handler := NewEventLogHandler(client)

	args, _ := json.Marshal(map[string]any{
		"level": "Ошибка",
		"limit": 10,
	})
	req := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{
			Name:      "get_event_log",
			Arguments: args,
		},
	}

	result, err := handler(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", result.Content[0])
	}

	for _, want := range []string{
		"2026-03-01T10:00:00",
		"7 дней",
		"Верхняя граница не задана",
		"Показаны последние 1",
		"Журнал регистрации",
		"Ошибка",
		"Администратор",
		"РеализацияТоваровУслуг",
	} {
		if !strings.Contains(tc.Text, want) {
			t.Errorf("expected text to contain %q, got:\n%s", want, tc.Text)
		}
	}
}

func TestEventLogHandlerBoundsMetadataAndRecovery(t *testing.T) {
	entries := make([]onec.EventLogEntry, 500)
	for i := range entries {
		entries[i].Event = "synthetic-duplicate"
	}
	entries[0].Event = "first-synthetic"
	entries[499].Event = "last-synthetic"

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/eventlog" {
			t.Error("eventlog request route changed")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		want := []byte(`{"start_date":"2026-03-01","end_date":"2026-03-02","level":"Ошибка","event":["demo"],"user":"fixture","limit":500}`)
		if !bytes.Equal(raw, want) {
			t.Errorf("request changed: %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		n := calls.Add(1)
		var flag any = n == 3
		if n == 1 {
			flag = "invalid"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"events": entries, "total": len(entries),
			"start_date": "2026-03-01T00:00:00", "end_date": "2026-03-02T00:00:00",
			"start_date_defaulted": false, "truncated": flag,
		})
	}))
	defer server.Close()
	handler := NewEventLogHandler(onec.NewClient(server.URL, "", ""))
	call := func(args string) (*mcp.CallToolResult, error) {
		return handler(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "get_event_log", Arguments: json.RawMessage(args)},
		})
	}
	for _, bad := range []string{`{"limit":1.5}`, `{"event":[]}`, `{"limit":null}`, `{"unknown":true}`, `{"level":"bad"}`} {
		result, err := call(bad)
		if err == nil && (result == nil || !result.IsError) {
			t.Errorf("invalid input accepted: %s", bad)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid inputs reached HTTP")
	}
	const args = `{"start_date":"2026-03-01","end_date":"2026-03-02","level":"Ошибка","event":["demo"],"user":"fixture","limit":501}`
	for i := 1; i <= 3; i++ {
		result, err := call(args)
		if err != nil || result == nil || len(result.Content) != 1 {
			t.Fatalf("call %d failed: %v", i, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if i == 1 {
			if !result.IsError || strings.Contains(text, "Всего:") || strings.Contains(text, "Начало периода:") || strings.Contains(text, "first-synthetic") {
				t.Fatal("invalid wire flag produced a partial success")
			}
			continue
		}
		if result.IsError || !strings.HasSuffix(text, "\nВсего: 500\n") ||
			strings.Count(text, "synthetic-duplicate") != 498 ||
			strings.Index(text, "first-synthetic") >= strings.Index(text, "last-synthetic") ||
			strings.Count(text, "first-synthetic") != 1 || strings.Count(text, "last-synthetic") != 1 {
			t.Fatal("bounded reply changed records, order or total")
		}
		if i == 2 && !strings.Contains(text, "Усечения по limit в этом отборе нет") ||
			i == 3 && (!strings.Contains(text, "Показаны последние 500") || !strings.Contains(text, "Сузьте период") || strings.Contains(text, "увеличьте limit")) {
			t.Fatal("truncation note is incorrect at maximum limit")
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("expected one POST per accepted request, got %d", calls.Load())
	}
}

func TestEventLogExplicitDateOrder(t *testing.T) {
	const periodResponse = `{"events":[{"date":"2026-03-01T00:00:00","event":"fixture","user":"demo"}],"total":1}`
	tr := &queryReferenceTransport{status: 200, response: periodResponse}
	client := onec.NewClient("http://example.test", "", "")
	client.HTTPClient.Transport = tr
	handler := NewEventLogHandler(client)
	call := func(fields string) (*mcp.CallToolResult, error) {
		t.Helper()
		return handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
			Name: "get_event_log", Arguments: json.RawMessage("{" + fields + "}"),
		}})
	}
	for _, fields := range []string{
		`"start_date":"2026-03-02","end_date":"2026-03-01"`,
		`"start_date":"2026-03-01T12:00:00","end_date":"2026-03-01T00:00:00"`,
		`"start_date":"2026-03-01T00:00:01","end_date":"2026-03-01"`,
		`"start_date":"2026-03-02","end_date":"2026-03-01T23:59:59"`,
	} {
		res, err := call(fields)
		if got := failureText(t, res, err); err != nil || !strings.Contains(got, "start_date позже end_date") {
			t.Errorf("wanted a field-order tool error for %s: %s", fields, got)
		}
	}
	if tr.calls != 0 {
		t.Fatalf("%d reversed date ranges reached transport", tr.calls)
	}

	for i, fields := range []string{
		`"start_date":"2026-03-01","end_date":"2026-03-01T00:00:00","event":["fixture"],"user":"demo"`,
		`"start_date":"2026-03-01T00:00:00","end_date":"2026-03-01T00:00:00"`,
		`"start_date":"2026-03-01","end_date":"2026-03-01T23:59:59"`,
		`"start_date":"2026-03-01"`,
		`"end_date":"2026-03-01"`,
		`"start_date":"2026-03-02T00:00:00+03:00","end_date":"2026-03-01"`,
		`"start_date":"2026-03-02T00:00:00.1","end_date":"2026-03-01"`,
		`"start_date":"2026-02-31","end_date":"2026-02-01"`,
		`"start_date":"2026-3-2","end_date":"2026-03-01"`,
	} {
		res, err := call(fields)
		if err != nil || res == nil || res.IsError || tr.calls != i+1 {
			t.Fatalf("unexpected failure for %s: %v, %v, calls=%d", fields, res, err, tr.calls)
		}
		if want := "{" + fields + `,"limit":50}`; tr.body != want {
			t.Errorf("wire period or filters changed: wanted %s, got %s", want, tr.body)
		}
		if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, "fixture") {
			t.Errorf("legacy event record missing: %s", got)
		}
	}
}
