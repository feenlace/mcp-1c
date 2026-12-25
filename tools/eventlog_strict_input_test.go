package tools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEventLogFilterShapeNeverDisappears(t *testing.T) {
	for _, args := range []string{
		`{"from_date":"2026-01-01T00:00:00"}`, `{"Event":["MCP.Probe"]}`, `{"event":null}`, `{"user":null}`, `{"start_date":null}`, `{"end_date":null}`, `{"level":null}`, `{"limit":null}`,
		`{"event":["MCP.Probe"],"event":["MCP.Other"]}`, `null`, `[]`,
	} {
		t.Run(args, func(t *testing.T) {
			c := onec.NewClient("http://synthetic", "", "")
			calls := 0
			c.HTTPClient.Transport = passportRoundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"events":[],"total":0}`))}, nil
			})
			result, err := drive(t, NewEventLogHandler(c), args)
			if err == nil && (result == nil || !result.IsError) {
				t.Fatal("invalid filter became successful log read")
			}
			if calls != 0 {
				t.Fatal("invalid filter reached transport, potentially reading an unfiltered log")
			}
		})
	}
}

// TestEventLogWithoutArgumentsReadsAsAnEmptyObject: every filter is optional, so
// a call that carries no arguments asks the same question as {}.
func TestEventLogWithoutArgumentsReadsAsAnEmptyObject(t *testing.T) {
	c := onec.NewClient("http://synthetic", "", "")
	var bodies []string
	c.HTTPClient.Transport = passportRoundTrip(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		bodies = append(bodies, string(body))
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"events":[],"total":0}`))}, nil
	})
	h := NewEventLogHandler(c)
	if result, err := drive(t, h, `{}`); err != nil || result.IsError {
		t.Fatalf("control failed: {} was refused: %+v %v", result, err)
	}
	result, err := h(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}})
	if err != nil || result.IsError {
		t.Fatalf("a call without arguments was refused: %+v %v", result, err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] {
		t.Fatalf("requests to 1C differ: %q", bodies)
	}
}
