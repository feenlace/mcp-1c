package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const sampleQueryReference = `{"catalog_name":"Organizations","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}`
const sampleDocumentReference = `{"document_name":"CountDocs","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e12"}`

type queryReferenceTransport struct {
	body     string
	response string
	status   int
	calls    int
}

func (tr *queryReferenceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.calls++
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	tr.body = string(b)
	return &http.Response{StatusCode: tr.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tr.response))}, nil
}

func TestQueryReferenceContract(t *testing.T) {
	const ordinary = `{"columns":["Org","Doc"],"rows":[["A","D"]],"total":1,"truncated":false}`
	tr := &queryReferenceTransport{status: 200, response: ordinary}
	client := onec.NewClient("http://example.test", "", "")
	client.HTTPClient.Transport = tr
	handler := NewQueryHandler(client)
	call := func(args string) (*mcp.CallToolResult, error) {
		return handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: []byte(args)}})
	}
	output := func(args string) string {
		t.Helper()
		res, err := call(args)
		if err != nil || res == nil || res.IsError {
			t.Fatalf("expected success: %v %v", res, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	t.Run("precision and legacy", func(t *testing.T) {
		output(`{"query":"SELECT 1","limit":2,"parameters":{"big":9007199254740993,"frac":0.12345678901234567891,"exp":1.2300e+40,"arr":[9007199254740993],"code":"000123","date":"2026-01-01","flag":true,"null":null}}`)
		for _, want := range []string{`"big":9007199254740993`, `"frac":0.12345678901234567891`, `"exp":1.2300e+40`, `"arr":[9007199254740993]`, `"code":"000123"`, `"date":"2026-01-01"`, `"flag":true`, `"null":null`, `"limit":2`} {
			if !strings.Contains(tr.body, want) {
				t.Errorf("missing %s in %s", want, tr.body)
			}
		}
		if strings.Contains(tr.body, "include_references") {
			t.Error("legacy body has feature flag")
		}
	})
	t.Run("input and output references", func(t *testing.T) {
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":[{"row":1,"column":1,"reference":` + sampleQueryReference + `},{"row":1,"column":2,"reference":` + sampleDocumentReference + `}]}`
		got := output(`{"query":"SELECT 1","include_references":true,"parameters":{"org":` + sampleQueryReference + `,"doc":` + sampleDocumentReference + `}}`)
		for _, want := range []string{"catalog_name", "document_name", "3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11", "3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e12"} {
			if !strings.Contains(got, want) || !strings.Contains(tr.body, want) {
				t.Errorf("missing %s in input/output", want)
			}
		}
		if !strings.Contains(got, "| A | D |") || !strings.Contains(got, "```json") || !strings.Contains(tr.body, `"include_references":true`) {
			t.Errorf("missing table/sidecar/flag: %s", got)
		}
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":[]}`
		output(`{"query":"SELECT 1","parameters":{"org":` + sampleQueryReference + `}}`)
		if strings.Contains(tr.body, "include_references") {
			t.Error("sent flag for reference-only")
		}
	})
	t.Run("NFC and uppercase UUID", func(t *testing.T) {
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":[]}`
		output(`{"query":"SELECT 1","parameters":{"p":{"catalog_name":"Ймя","uuid":"3F2C1A4E-0B7D-4C55-9A1E-2D6F8B9C0E11"}}}`)
		if !strings.Contains(tr.body, `"catalog_name":"Ймя"`) || !strings.Contains(tr.body, `"uuid":"3F2C1A4E-0B7D-4C55-9A1E-2D6F8B9C0E11"`) {
			t.Errorf("reference name/UUID lost: %s", tr.body)
		}
	})

	t.Run("invalid input before HTTP", func(t *testing.T) {
		for _, tail := range []string{
			`"include_references":null`, `"include_references":"true"`, `"parameters":{"p":{"catalog_name":"Org","uuid":"invalid"}}`,
			`"parameters":{"p":{"catalog_name":"X.Y","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}}`,
			`"parameters":{"p":{"catalog_name":"Org","uuid":"00000000-0000-0000-0000-000000000000"}}`,
			`"parameters":{"p":{"catalog_name":"Org","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11","extra":"x"}}`,
			`"parameters":{"p":{"Catalog_name":"Org","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}}`,
			`"parameters":{"p":[` + sampleQueryReference + `]}`,
			`"parameters":{"p":{"catalog_name":false,"uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}}`,
			`"parameters":{"p":{"catalog_name":"Org","document_name":"Doc","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}}`,
		} {
			t.Run(tail, func(t *testing.T) {
				before := tr.calls
				res, err := call(`{"query":"SELECT 1",` + tail + `}`)
				if (err == nil && (res == nil || !res.IsError)) || tr.calls != before {
					t.Errorf("invalid request reached HTTP or succeeded")
				}
			})
		}
	})
	t.Run("reject unsupported or invalid response", func(t *testing.T) {
		entry := `{"row":1,"column":1,"reference":` + sampleQueryReference + `}`
		for _, sidecar := range []string{"", `,"references":null`, `,"references":{}`, `,"references":[` + entry + `,` + entry + `]`, `,"references":[{"row":2,"column":1,"reference":` + sampleQueryReference + `}]`, `,"references":[{"row":1,"column":3,"reference":` + sampleQueryReference + `}]`, `,"references":[{"row":1,"reference":` + sampleQueryReference + `}]`, `,"references":[{"row":1,"column":1,"reference":{"catalog_name":"Org","uuid":"bad"}}]`} {
			tr.response = strings.TrimSuffix(ordinary, "}") + sidecar + "}"
			res, err := call(`{"query":"SELECT 1","include_references":true}`)
			if err == nil && (res == nil || !res.IsError) {
				t.Errorf("accepted %q", sidecar)
			}
		}
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":[` + entry + `]}`
		res, err := call(`{"query":"SELECT 1","parameters":{"p":` + sampleQueryReference + `}}`)
		if err == nil && (res == nil || !res.IsError) {
			t.Error("unrequested sidecar accepted")
		}
		tr.response = ordinary
		output(`{"query":"SELECT 1"}`)
	})
	t.Run("empty sidecar and legacy unknown response fields", func(t *testing.T) {
		tr.response = `{"columns":["Org"],"rows":[],"total":0,"truncated":false,"references":[]}`
		got := output(`{"query":"SELECT 1","include_references":true}`)
		if !strings.Contains(got, "Нет данных.") || strings.Contains(got, "```json") {
			t.Error("empty result changed")
		}
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":{"unknown":true}}`
		got = output(`{"query":"SELECT 1","include_references":false}`)
		if !strings.Contains(got, "| A | D |") || strings.Contains(tr.body, "include_references") || strings.Contains(got, "```json") {
			t.Error("legacy call changed")
		}
	})

	t.Run("EPF refuses before transport", func(t *testing.T) {
		epf := onec.NewClient("http://example.test", "", "", onec.WithBaseSource(onec.BaseEPF))
		epf.HTTPClient.Transport = tr
		for i, tail := range []string{`"parameters":{"p":` + sampleQueryReference + `}`, `"include_references":true`} {
			before := tr.calls
			res, err := NewQueryHandler(epf)(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(fmt.Sprintf(`{"query":"SELECT 1",%s}`, tail))}})
			if (err == nil && (res == nil || !res.IsError)) || tr.calls != before {
				t.Errorf("EPF case %d reached HTTP or succeeded", i)
			}
		}
	})
}
