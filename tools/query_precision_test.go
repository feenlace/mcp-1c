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

type queryPrecisionTransport struct{}

func (*queryPrecisionTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"columns":["A\r\nB|C","Big","Bound","Fraction","Exp","Other"],"rows":[["one\r\ntwo\rthree\nfour|five",12345678901234567,9007199254740993,0.12345678901234567891,1.2300e+40,true],[null,1,2,3,4,false]],"total":2,"truncated":true}`))}, nil
}
func TestQueryResultPrecisionAndLines(t *testing.T) {
	tr := &queryPrecisionTransport{}
	c := onec.NewClient("http://example.test", "", "")
	c.HTTPClient.Transport = tr
	result, err := NewQueryHandler(c)(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: []byte(`{"query":"SELECT 1"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	out := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{`A<br>B\|C`, `one<br>two<br>three<br>four\|five`, `12345678901234567`, `9007199254740993`, `0.12345678901234567891`, `1.2300e+40`, `true`, `false`, `Результат усечён`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "\r") {
		t.Errorf("CR remains in %q", out)
	}
}
