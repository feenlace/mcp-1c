package tools

import (
	"encoding/json"
	"github.com/feenlace/mcp-1c/onec"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRecordCountHandlerRejectsCaseAliasBeforeTransport(t *testing.T) {
	client := onec.NewClient("http://synthetic", "", "")
	var calls int
	client.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		var input onec.RecordCountRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		if input.Period == nil {
			t.Fatal("period was silently dropped")
		}
		data, _ := json.Marshal(onec.RecordCountResult{ObjectType: input.ObjectType, ObjectName: input.ObjectName, Count: 37, Period: input.Period})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})
	handler := NewRecordCountHandler(client)
	const canonical = `{"object_type":"Document","object_name":"Orders","period":{"field":"Date","start":"2024-01-01T00:00:00","end":"2025-01-01T00:00:00"}}`
	alias := strings.TrimSuffix(canonical, "}") + `,"Period":null}`
	if result, err := drive(t, handler, alias); err == nil || result != nil {
		t.Fatalf("raw MCP alias accepted: %+v %v", result, err)
	}
	if calls != 0 {
		t.Fatalf("alias request reached /count: %d", calls)
	}
	result, err := drive(t, handler, canonical)
	if err != nil || result == nil || result.IsError || calls != 1 || !strings.Contains(resultText(t, result), `"period"`) {
		t.Fatalf("canonical retry failed: %+v %v calls=%d", result, err, calls)
	}
}

func TestRecordCountNotFoundKeepsDomainDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		body    string
		status  int
		install bool
	}{
		{`{"error":"selected count object not found"}`, 400, false},
		{`{"error":"selected count object not found"}`, 404, false},
		{`{"error":"selected count table is denied"}`, 403, false},
		{`<html>not found</html>`, 404, true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			c := onec.NewClient("http://synthetic", "", "")
			c.HTTPClient.Transport = passportRoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			result, err := drive(t, NewRecordCountHandler(c), `{"object_type":"Catalog","object_name":"Missing"}`)
			if err != nil || result == nil || !result.IsError {
				t.Fatal("missing/denied table was successful")
			}
			text := resultText(t, result)
			if strings.Contains(text, "--install") != tc.install {
				t.Fatalf("wrong endpoint/domain diagnostic: %s", text)
			}
			if !tc.install && !strings.Contains(text, "selected count") {
				t.Fatal("domain diagnostic lost")
			}
		})
	}
}

// TestRecordCountHandlerSendsMetadataNamesComposed: every metadata name of the
// request reaches /count composed, whatever form it was typed in. A decomposed
// «й» (U+0438 U+0306) is not a letter pair to the identifier check, so the
// request used to be refused before it was sent.
func TestRecordCountHandlerSendsMetadataNamesComposed(t *testing.T) {
	const (
		composed   = "\u0412\u0438\u0434\u044b\u041e\u043f\u043b\u0430\u0442\u041e\u0440\u0433\u0430\u043d\u0438\u0437\u0430\u0446\u0438\u0439" // ВидыОплатОрганизаций
		decomposed = "\u0412\u0438\u0434\u044b\u041e\u043f\u043b\u0430\u0442\u041e\u0440\u0433\u0430\u043d\u0438\u0437\u0430\u0446\u0438\u0438\u0306"
	)
	if composed == decomposed {
		t.Fatal("the two forms of the name are the same string")
	}
	client := onec.NewClient("http://synthetic", "", "")
	var sent []onec.RecordCountRequest
	client.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
		var input onec.RecordCountRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		sent = append(sent, input)
		data, _ := json.Marshal(onec.RecordCountResult{ObjectType: input.ObjectType, ObjectName: input.ObjectName, Count: 5, Period: input.Period, Organization: input.Organization})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})
	args, _ := json.Marshal(map[string]any{
		"object_type":  "Document",
		"object_name":  decomposed,
		"period":       map[string]string{"field": decomposed, "start": "2024-01-01T00:00:00", "end": "2025-01-01T00:00:00"},
		"organization": map[string]any{"field": decomposed, "reference": map[string]string{"catalog_name": decomposed, "uuid": "0b6f6f5e-1c2d-4e3f-8a9b-0c1d2e3f4a5b"}},
	})
	result, err := drive(t, NewRecordCountHandler(client), string(args))
	if err != nil || result == nil || result.IsError {
		t.Fatalf("a request with decomposed names was refused: %+v %v", result, err)
	}
	if len(sent) != 1 {
		t.Fatalf("/count was called %d times", len(sent))
	}
	got := sent[0]
	for what, name := range map[string]string{
		"object_name":                         got.ObjectName,
		"period.field":                        got.Period.Field,
		"organization.field":                  got.Organization.Field,
		"organization.reference.catalog_name": got.Organization.Reference.CatalogName,
	} {
		if name != composed {
			t.Errorf("%s reached /count as %+q, want %+q", what, name, composed)
		}
	}
}
