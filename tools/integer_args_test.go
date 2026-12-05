package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestIntegerToolArguments(t *testing.T) {
	idx := oneModuleIndex(t)
	root, _ := gridFixture(t, "png")
	var received struct {
		Limit      int            `json:"limit"`
		User       string         `json:"user"`
		Event      []string       `json:"event"`
		Parameters map[string]any `json:"parameters"`
	}
	client := onec.NewClient("http://synthetic", "", "")
	client.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
		received.Limit = 0
		received.User = ""
		received.Event = nil
		received.Parameters = nil
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		body := `{"events":[],"total":0}`
		if r.URL.Path == "/query" {
			body = `{"columns":[],"rows":[],"total":0}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	seq := 0
	cases := []struct {
		name      string
		field     string
		handler   mcp.ToolHandler
		args      func(string) string
		wantLimit int
	}{
		{"search", "limit", NewSearchCodeHandler(idx), func(n string) string { return `{"query":"Пример","mode":"exact","limit":` + n + `}` }, 0},
		{"query", "limit", NewQueryHandler(client), func(n string) string { return `{"query":"SELECT 1","parameters":{"value":2.5},"limit":` + n + `}` }, 7},
		{"event", "limit", NewEventLogHandler(client), func(n string) string { return `{"user":"sample","event":["MCP.Probe"],"limit":` + n + `}` }, 7},
		{"grid", "spacing", NewImageGridHandler(root), func(n string) string {
			seq++
			return fmt.Sprintf(`{"input_path":"input","output_path":"out%d.png","spacing":%s}`, seq, n)
		}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, n := range []string{"7", "7.0", "70e-1"} {
				if c.name == "grid" {
					n = map[string]string{"7": "16", "7.0": "16.0", "70e-1": "160e-1"}[n]
				}
				res, err := drive(t, c.handler, c.args(n))
				if err != nil || res == nil || res.IsError {
					t.Errorf("%s: expected success, got result=%+v err=%v", n, res, err)
					continue
				}
				if c.wantLimit != 0 && received.Limit != c.wantLimit {
					t.Errorf("%s: downstream limit=%d want %d", n, received.Limit, c.wantLimit)
				}
				if c.name == "query" && received.Parameters["value"] != float64(2.5) {
					t.Errorf("query parameters changed: %#v", received.Parameters)
				}
				if c.name == "event" && (received.User != "sample" || len(received.Event) != 1 || received.Event[0] != "MCP.Probe") {
					t.Errorf("filters changed: %+v", received)
				}
			}
			for _, n := range []string{"7.5", "1e20", `"7"`} {
				res, err := drive(t, c.handler, c.args(n))
				var rpc *jsonrpc.Error
				if res != nil || !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams || !strings.Contains(err.Error(), c.field) || !strings.Contains(err.Error(), "целое число") {
					t.Errorf("%s: expected actionable invalid-params error for %s, got result=%+v err=%v", n, c.field, res, err)
				}
				if n == "1e20" && err != nil && !strings.Contains(err.Error(), "диапазон") {
					t.Errorf("overflow lacks range guidance: %v", err)
				}
			}
			n := "7"
			if c.name == "grid" {
				n = "16"
			}
			res, err := drive(t, c.handler, c.args(n))
			if err != nil || res == nil || res.IsError {
				t.Errorf("recovery after invalid input failed: result=%+v err=%v", res, err)
			}
		})
	}
}

func TestIntegerExactBoundsAndFractions(t *testing.T) {
	max := int(^uint(0) >> 1)
	min := -max - 1
	maxText := strconv.FormatInt(int64(max), 10)
	minText := strconv.FormatInt(int64(min), 10)
	for _, c := range []struct {
		raw   string
		want  int
		valid bool
	}{
		{maxText, max, true}, {maxText + ".0", max, true}, {minText + ".0", min, true},
		{"7.00000000000000000000000001", 0, false}, {"7.00000000000000000000000000", 7, true},
		{"0.0007e4", 7, true}, {"700e-2", 7, true}, {"1.2e1", 12, true},
		{"1.2e0", 0, false}, {"1e-1", 0, false}, {"-7e+0", -7, true},
		{strconv.FormatUint(uint64(max)+1, 10) + ".0", 0, false},
		{"0e9999999999999999999999999", 0, true}, {"1e9999999999999999999999999", 0, false},
		{"-1e-9999999999999999999999999", 0, false}, {"9223372036854775808.0", 0, false},
	} {
		t.Run(c.raw, func(t *testing.T) {
			var input searchCodeInput
			err := json.Unmarshal([]byte(`{"limit":`+c.raw+`}`), &input)
			if c.valid && (err != nil || int(input.Limit) != c.want) {
				t.Fatalf("got %d, %v; want %d", input.Limit, err, c.want)
			}
			if !c.valid && err == nil {
				t.Fatalf("accepted noninteger or overflow: %s", c.raw)
			}
		})
	}
}

func TestIntegerLimitKeepsNullAndDuplicateSemantics(t *testing.T) {
	for _, c := range []struct {
		raw     string
		want    int
		invalid bool
	}{
		{`{"limit":7,"limit":null}`, 7, false},
		{`{"limit":null,"limit":7.0}`, 7, false},
		{`{"limit":7.5,"limit":7}`, 0, true},
	} {
		var input searchCodeInput
		err := json.Unmarshal([]byte(c.raw), &input)
		if c.invalid && err == nil || !c.invalid && (err != nil || int(input.Limit) != c.want) {
			t.Errorf("%s: limit=%d err=%v", c.raw, input.Limit, err)
		}
	}
}
