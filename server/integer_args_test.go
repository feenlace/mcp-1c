package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type integerRoundTrip func(*http.Request) (*http.Response, error)

func (f integerRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func integerServer(t *testing.T) (*mcp.Server, *atomic.Int64) {
	t.Helper()
	var limit atomic.Int64
	client := onec.NewClient("http://synthetic", "", "")
	client.HTTPClient.Transport = integerRoundTrip(func(r *http.Request) (*http.Response, error) {
		var request struct {
			Limit int `json:"limit"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		limit.Store(int64(request.Limit))
		body := `{"events":[],"total":0}`
		if r.URL.Path == "/query" {
			body = `{"columns":[],"rows":[],"total":0}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	return New("test", client, nil), &limit
}

func checkIntegerSession(t *testing.T, session *mcp.ClientSession, limit *atomic.Int64) {
	t.Helper()
	for _, c := range []struct {
		name    string
		args    any
		want    int64
		invalid bool
	}{
		{"execute_query", json.RawMessage(`{"query":"SELECT 1","limit":7.0}`), 7, false},
		{"execute_query", map[string]any{"query": "SELECT 1", "limit": float64(7)}, 7, false},
		{"execute_query", map[string]any{"query": "SELECT 1", "limit": json.Number("70e-1")}, 7, false},
		{"execute_query", json.RawMessage(`{"query":"SELECT 1","limit":7.00000000000000000001}`), 0, true},
		{"execute_query", json.RawMessage(`{"query":"SELECT 1","limit":1e20}`), 0, true},
		{"execute_query", map[string]any{"query": "SELECT 1"}, 100, false},
		{"execute_query", json.RawMessage(`{"query":"SELECT 1","limit":1001.0}`), 1000, false},
		{"get_event_log", json.RawMessage(`{"limit":7.0}`), 7, false},
		{"get_event_log", json.RawMessage(`{"limit":0.0}`), 50, false},
		{"get_event_log", json.RawMessage(`{"limit":501.0}`), 500, false},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: c.name, Arguments: c.args})
		if c.invalid {
			var rpc *jsonrpc.Error
			if !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams || !strings.Contains(err.Error(), "целое число") {
				t.Errorf("%s %v: expected invalid params, got %+v %v", c.name, c.args, result, err)
			}
			continue
		}
		if err != nil || result == nil || result.IsError || limit.Load() != c.want {
			t.Errorf("%s %v: result=%+v err=%v upstream limit=%d want %d", c.name, c.args, result, err, limit.Load(), c.want)
		}
	}
}

func TestIntegerSDKArguments(t *testing.T) {
	srv, limit := integerServer(t)
	session, _, cleanup := connectLoggedSession(t, srv, func() {})
	defer cleanup()
	checkIntegerSession(t, session, limit)
}

func TestIntegerHTTPArguments(t *testing.T) {
	srv, limit := integerServer(t)
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	defer httpServer.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "integer-client", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	checkIntegerSession(t, session, limit)
}
