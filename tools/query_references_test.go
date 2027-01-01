package tools

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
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

	t.Run("EPF query references and old connector failures", func(t *testing.T) {
		client := onec.NewClient("http://epf.invalid", "", "", onec.WithBaseSource(onec.BaseEPF))
		client.HTTPClient.Transport = tr
		handler := NewQueryHandler(client)
		epfCall := func(args string) (*mcp.CallToolResult, error) {
			return handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: []byte(args)}})
		}
		input := `{"query":"SELECT 1","parameters":{"p":` + sampleQueryReference + `,"doc":` + sampleDocumentReference + `,"n":9007199254740993,"frac":0.12345678901234567891,"arr":[9007199254740993]}}`
		tr.status = 200
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":[]}`
		before := tr.calls
		res, err := epfCall(input)
		if err != nil || res == nil || res.IsError || tr.calls != before+1 {
			t.Errorf("valid typed EPF input did not succeed")
		}
		for _, want := range []string{"catalog_name", "document_name", `"n":9007199254740993`, `"frac":0.12345678901234567891`, `"arr":[9007199254740993]`} {
			if !strings.Contains(tr.body, want) {
				t.Errorf("EPF body lost %s", want)
			}
		}
		if strings.Contains(tr.body, "include_references") {
			t.Error("typed-input-only sent include_references")
		}
		withFlag := `{"query":"SELECT 1","include_references":true}`
		tr.response = strings.TrimSuffix(ordinary, "}") + `,"references":[{"row":1,"column":1,"reference":` + sampleQueryReference + `},{"row":1,"column":2,"reference":` + sampleDocumentReference + `}]}`
		before = tr.calls
		res, err = epfCall(withFlag)
		if err != nil || res == nil || res.IsError || tr.calls != before+1 {
			t.Errorf("EPF flag did not succeed")
		} else {
			got := res.Content[0].(*mcp.TextContent).Text
			if !strings.Contains(got, "```json") || !strings.Contains(got, "document_name") || !strings.Contains(got, "catalog_name") {
				t.Error("EPF output sidecar absent")
			}
		}
		if !strings.Contains(tr.body, `"include_references":true`) {
			t.Error("EPF flag lost")
		}
		assertRefusal := func(args string, status int, response string) {
			t.Helper()
			tr.status, tr.response = status, response
			before := tr.calls
			res, err := epfCall(args)
			text := failureText(t, res, err)
			if tr.calls != before+1 || strings.Contains(text, "| A | D |") || !strings.Contains(text, "MCPConnector") || !strings.Contains(text, "сопряжение") || strings.Contains(text, "Обновите HTTP-обработчик") {
				t.Errorf("EPF fallback must give its own upgrade advice, once: %s", text)
			}
		}
		assertRefusal(withFlag, 200, ordinary)
		assertRefusal(input, 200, strings.TrimSuffix(ordinary, "}")+`,"references":null}`)
		assertRefusal(withFlag, 200, strings.TrimSuffix(ordinary, "}")+`,"references":[{"row":0,"column":1,"reference":`+sampleQueryReference+`}]}`)
		assertRefusal(input, 400, `{"error":"native operation refused; check query syntax and native rights"}`)
		tr.status, tr.response = 200, ordinary
		res, err = epfCall(`{"query":"SELECT 1"}`)
		if err != nil || res == nil || res.IsError || strings.Contains(tr.body, "include_references") {
			t.Error("ordinary EPF recovery failed")
		}
	})
}

func TestQueryDateArrays(t *testing.T) {
	const plain = `{"columns":["Matched"],"rows":[[99123]],"total":1}`
	const dates = `{"date_array":["2026-01-02T03:04:05","2026-01-01","2026-01-01"]}`
	const query = `"SELECT \"&Dates\" AS Marker // &Dates2\nWHERE A IN (&Dates) AND B IN (&Dates2) AND C IN (&Dates)"`
	const legacy = `{"query":"SELECT 1","parameters":{"date_array":["2026-01-01",null,true,9007199254740993],"Дата_2":"2026-01-01","Empty":[]}}`
	const typed = `{"query":` + query + `,"parameters":{"Dates":` + dates + `,"Dates2":{"date_array":["0001-01-01","9999-12-31","2024-02-29"]},"date_array":["2026-01-01",null,true,9007199254740993],"Дата_2":"2026-01-01","Org":` + sampleQueryReference + `,"Doc":` + sampleDocumentReference + `},"include_references":true}`
	expected := `{"date_array_query":` + strings.ReplaceAll(query, "&", `\u0026`) + `,"limit":100,"parameters":{"Dates":` + dates + `,"Dates2":{"date_array":["0001-01-01","9999-12-31","2024-02-29"]},"Doc":` + sampleDocumentReference + `,"Org":` + sampleQueryReference + `,"date_array":["2026-01-01",null,true,9007199254740993],"Дата_2":"2026-01-01"},"include_references":true}`
	result := func(sidecars string) string { return strings.TrimSuffix(plain, "}") + sidecars + "}" }
	for _, tc := range []struct {
		name   string
		base   string
		source onec.BaseSource
		advice string
	}{
		{"HTTP", "http://example.test", onec.BaseFlag, "0.4.13"},
		{"EPF", "http://epf.invalid", onec.BaseEPF, "сопряжение"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &queryReferenceTransport{status: 200, response: plain}
			client := onec.NewClient(tc.base, "", "", onec.WithBaseSource(tc.source))
			client.HTTPClient.Transport = tr
			handler := NewQueryHandler(client)
			call := func(args string) (*mcp.CallToolResult, error) {
				return handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: []byte(args)}})
			}
			legacyCall := func() {
				t.Helper()
				before := tr.calls
				tr.status, tr.response = 200, plain
				res, err := call(legacy)
				const expectedLegacy = `{"query":"SELECT 1","limit":100,"parameters":{"Empty":[],"date_array":["2026-01-01",null,true,9007199254740993],"Дата_2":"2026-01-01"}}`
				if err != nil || res == nil || res.IsError || tr.calls != before+1 || tr.body != expectedLegacy {
					t.Fatalf("legacy HTTP body or execution changed: got %s, error %v", tr.body, err)
				}
			}
			legacyCall()

			tr.response = result(`,"date_arrays_applied":2,"references":[{"row":1,"column":1,"reference":` + sampleQueryReference + `}]`)
			res, err := call(typed)
			if err != nil || res == nil || res.IsError || tr.calls != 2 || tr.body != expected {
				t.Fatalf("typed request failed: got body %s, error %v, result %v", tr.body, err, res)
			}
			if got := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(got, "99123") || !strings.Contains(got, "3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11") {
				t.Errorf("missing rows or references: %s", got)
			}

			for _, bad := range []struct {
				status int
				body   string
				want   string
				old    bool
			}{
				{200, result(`,"references":[]`), "не подтвердил", false},
				{200, `{"columns":[],"rows":[],"total":0,"references":[]}`, "не подтвердил", false},
				{200, result(`,"date_arrays_applied":null,"references":[]`), "не подтвердил", false},
				{200, result(`,"date_arrays_applied":"2","references":[]`), "не подтвердил", false},
				{200, result(`,"date_arrays_applied":2.0,"references":[]`), "не подтвердил", false},
				{200, result(`,"date_arrays_applied":2e0,"references":[]`), "не подтвердил", false},
				{200, result(`,"date_arrays_applied":1,"references":[]`), "не подтвердил", false},
				{200, result(`,"date_arrays_applied":2`), "поддержку ссылок", false},
				{400, `{"error":"query is required"}`, tc.advice, true},
				{400, `{"error":"invalid date_array query parameters"}`, "непустой массив дат", false},
				{400, `{"error":"native operation refused; check query syntax and native rights"}`, "check query syntax and native rights", false},
				{403, `{"error":"query references are unavailable in a privileged context"}`, "query references are unavailable", false},
			} {
				tr.status, tr.response = bad.status, bad.body
				before := tr.calls
				res, err := call(typed)
				got := failureText(t, res, err)
				if tr.calls != before+1 || strings.Contains(got, "99123") || !strings.Contains(got, bad.want) ||
					strings.Contains(got, "Похоже, обработчик 1С не поддерживает date_array.") != bad.old ||
					bad.want == "не подтвердил" && !strings.Contains(got, tc.advice) ||
					bad.old && (strings.Contains(got, "прокси") || !strings.Contains(got, "query is required") || !strings.Contains(got, "В (&Дата1, &Дата2)")) {
					t.Errorf("unexpected refusal for %d %s: %s", bad.status, bad.body, got)
				}
			}
			legacyCall()
		})
	}
}

func TestQueryDateArrayInvalidInput(t *testing.T) {
	tr := &queryReferenceTransport{status: 200, response: `{"columns":[],"rows":[]}`}
	client := onec.NewClient("http://example.test", "", "")
	client.HTTPClient.Transport = tr
	handler := NewQueryHandler(client)
	const dates = `{"date_array":["2026-01-01"]}`
	for _, tc := range []struct {
		name string
		args string
		want string
		code bool
	}{
		{"unknown key", `"parameters":{"Dates":{"array_date":["2026-01-01"]}}`, "date_array", true},
		{"wrong case", `"parameters":{"Dates":{"Date_Array":["2026-01-01"]}}`, "date_array", true},
		{"extra field", `"parameters":{"Dates":{"date_array":["2026-01-01"],"extra":1}}`, "поле date_array", true},
		{"with reference", `"parameters":{"Dates":{"date_array":["2026-01-01"],"catalog_name":"Organizations","uuid":"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}}`, "поле date_array", true},
		{"inside plain list", `"parameters":{"Dates":[` + dates + `]}`, "date_array", true},
		{"duplicate marker", `"parameters":{"Dates":{"date_array":["2026-01-01"],"date\u005farray":["2026-01-02"]}}`, "поле date_array", true},
		{"duplicate parameters", `"parameters":{"Dates":` + dates + `},"par\u0061meters":null`, "parameters только один раз", true},
		{"duplicate parameters reversed", `"Parameters":null,"parameters":{"Dates":` + dates + `}`, "parameters только один раз", true},
		{"same field replaced", `"parameters":{"Dates":` + dates + `,"D\u0061tes":false}`, "повторяется", true},
		{"replaces same field", `"parameters":{"Dates":false,"D\u0061tes":` + dates + `}`, "повторяется", true},
		{"case collision", `"parameters":{"Дата":` + dates + `,"дАТА":false}`, "повторяется", true},
		{"empty", `"parameters":{"Dates":{"date_array":[]}}`, "непустой массив", false},
		{"null", `"parameters":{"Dates":{"date_array":null}}`, "непустой массив", false},
		{"scalar", `"parameters":{"Dates":{"date_array":"2026-01-01"}}`, "непустой массив", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
				Name: "execute_query", Arguments: []byte(`{"query":"SELECT 1",` + tc.args + "}"),
			}})
			if tc.code {
				var rpc *jsonrpc.Error
				if !errors.As(err, &rpc) || rpc.Code != jsonrpc.CodeInvalidParams {
					t.Errorf("wanted -32602: %v, %v", res, err)
				}
			} else if err != nil || res == nil || !res.IsError {
				t.Errorf("wanted a tool error: %v, %v", res, err)
			}
			got := ""
			if tc.code && err != nil {
				got = err.Error()
			} else if !tc.code {
				got = failureText(t, res, err)
			}
			if !strings.Contains(got, tc.want) {
				t.Errorf("wanted %q, got %s", tc.want, got)
			}
		})
	}

	for _, bad := range []string{`"2026-02-29"`, `"0000-01-01"`, `"2026-1-01"`, `"2026-01-01 "`, `"2026-01-01T24:00:00"`, `"2026-01-01T00:00:00.1"`, `"2026-01-01T00:00:00Z"`, `"2026-01-01t00:00:00"`, `null`, `12`, `true`, `[]`, `{}`} {
		res, err := handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
			Name: "execute_query", Arguments: []byte(`{"query":"SELECT 1","parameters":{"Dates":{"date_array":["2026-01-01",` + bad + `]}}}`),
		}})
		if err != nil || res == nil || !res.IsError {
			t.Errorf("wanted a tool error for %s: %v, %v", bad, res, err)
			continue
		}
		if got := failureText(t, res, err); !strings.Contains(got, "Dates") || !strings.Contains(got, "позиции 2") ||
			(strings.HasPrefix(bad, "\"") && strings.Contains(got, strings.Trim(bad, "\""))) {
			t.Errorf("missing name/position or leaked value %s: %s", bad, got)
		}
	}
	if tr.calls != 0 {
		t.Fatalf("%d invalid requests reached the handler", tr.calls)
	}
}

func TestQueryPaidTransportAdvice(t *testing.T) {
	const typed = `{"query":"SELECT 1","parameters":{"Dates":{"date_array":["2026-01-01"]}}}`
	const references = `{"query":"SELECT 1","include_references":true,"parameters":{"Ref":` + sampleQueryReference + `}}`
	const ordinary = `{"columns":["Hidden"],"rows":[["hidden_row"]],"total":1}`
	for _, source := range []struct {
		name                 string
		kind                 onec.BaseSource
		label, upgrade, hint string
	}{
		{"HTTP", onec.BasePaidHTTP, "Ответ MCP_HTTPService", "обновить MCP_HTTPService на месте", "Если запрос использует ссылки, проверьте, поддерживает ли установленный MCP_HTTPService"},
		{"polling", onec.BasePaidPolling, "Ответ через опрос 1С", "замените модуль целиком, сохранив настройки подключения и защиты", "Если запрос использует ссылки, проверьте, поддерживает ли модуль опроса"},
		{"proxy", onec.BasePaidProxy, "Ответ через прокси", "Уточните у оператора прокси, поддерживает ли подключённый обработчик 1С этот формат запроса", "Если запрос использует ссылки, уточните у оператора прокси"},
	} {
		t.Run(source.name, func(t *testing.T) {
			tr := &queryReferenceTransport{}
			client := onec.NewClient("http://example.test", "", "", onec.WithBaseSource(source.kind))
			client.HTTPClient.Transport = tr
			handler := NewQueryHandler(client)
			for _, tc := range []struct {
				name       string
				status     int
				body, args string
				want, omit []string
			}{
				{"unconfirmed reference", 200, ordinary, references, []string{source.label + " не подтвердил", source.upgrade}, nil},
				{"invalid references", 200, strings.TrimSuffix(ordinary, "}") + `,"references":{}}`, references, []string{source.label + " содержит", source.upgrade}, nil},
				{"unconfirmed dates", 200, ordinary, typed, []string{source.upgrade, queryDateArrayScalarAdvice}, nil},
				{"old handler dates", 400, `{"error":"query is required"}`, typed, []string{source.upgrade, queryDateArrayScalarAdvice}, nil},
				{"ambiguous reference rejection", 400, `{"error":"invalid syntax"}`, references, []string{source.hint}, []string{source.upgrade}},
				{"known reference rejection", 400, `{"error":"query reference unavailable"}`, references, []string{"Проверьте тип объекта и UUID"}, []string{source.upgrade, source.hint}},
				{"generic server failure", 500, `{"error":"server failure"}`, references, []string{"500"}, []string{source.upgrade, source.hint}},
				{"unexpected HTML", 200, `<html>login</html>`, typed, []string{"HTML"}, []string{source.upgrade, source.hint}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					tr.status, tr.response = tc.status, tc.body
					before := tr.calls
					res, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
						Name: "execute_query", Arguments: []byte(tc.args),
					}})
					got := failureText(t, res, err)
					if tr.calls != before+1 {
						t.Fatalf("expected one request, got %d", tr.calls-before)
					}
					for _, want := range tc.want {
						mustContain(t, got, want)
					}
					for _, omit := range append(tc.omit, "0.4.13", "hidden_row", queryReferenceUpgradeAdvice) {
						mustNotContain(t, got, omit)
					}
				})
			}
		})
	}
}
