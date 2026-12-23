package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIssue115AttributesOnlyKeepsFormIdentity(t *testing.T) {
	for _, httpName := range []string{"PriceForm", "OtherForm"} {
		t.Run(httpName, func(t *testing.T) {
			srv := formHTTPServerWithStructure(t, httpName, "HTTP title")
			dir := t.TempDir()
			writeDumpForm(t, dir, "Catalogs", "Goods", "PriceForm", `<Form xmlns:v8="urn:v8"><Attributes><Attribute name="JobID"><Type><v8:Type>v8:UUID</v8:Type><v8:TypeSet>cfg:DefinedType.Test</v8:TypeSet><v8:Qualifier><v8:Type>wrong</v8:Type></v8:Qualifier><v8:Type>xs:string</v8:Type></Type><MainAttribute>true</MainAttribute><Columns><Column name="Amount"/><Column name="Price"/></Columns></Attribute></Attributes></Form>`)
			result, err := callFormHandler(t, srv.URL, dir, "Catalog", "Goods", "PriceForm")
			if err != nil {
				t.Fatal(err)
			}
			text := resultText(t, result)
			for _, want := range []string{"# Форма: PriceForm", "JobID", "v8:UUID, cfg:DefinedType.Test, xs:string", "да", "Amount, Price"} {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in %s", want, text)
				}
			}
			if httpName == "OtherForm" && strings.Contains(text, "HTTP title") {
				t.Errorf("foreign HTTP form was included: %s", text)
			}
			if strings.Contains(text, "Параметр `form_name` не дал состава формы") {
				t.Errorf("false missing-structure note: %s", text)
			}
		})
	}
}

// TestFormAttributesAdditionalColumns pins that the columns a form adds to a
// table are listed with the path of that table, or by name alone when the
// attribute is the table, that ordinary columns stay as they were, and that columns
// of one short name in different tables are told apart.
func TestFormAttributesAdditionalColumns(t *testing.T) {
	srv := formHTTPServerWithStructure(t, "PriceForm", "HTTP title")
	dir := t.TempDir()
	writeDumpForm(t, dir, "Catalogs", "Goods", "PriceForm", `<Form><Attributes>
		<Attribute name="Object"><Columns><AdditionalColumns table="Object.Services"/><AdditionalColumns table="Object.Items"><Column name="Total"/><Column name="Key"/></AdditionalColumns><AdditionalColumns table="Object.Letter.Parties"><Column name="Total"/></AdditionalColumns></Columns></Attribute>
		<Attribute name="RecordSet"><Columns><AdditionalColumns table="RecordSet"><Column name="Period"/></AdditionalColumns></Columns></Attribute>
		<Attribute name="Список"><Columns><Column name="Ссылка"/><AdditionalColumns table="Список.СвязанныеОбъекты"><Column name="Ссылка"/></AdditionalColumns></Columns></Attribute>
		<Attribute name="Totals"><Columns><Column name="Amount"/><Column name="Price"/></Columns></Attribute>
	</Attributes></Form>`)
	res, err := callFormHandler(t, srv.URL, dir, "Catalog", "Goods", "PriceForm")
	if err != nil {
		t.Fatal(err)
	}
	text := resultText(t, res)
	for _, want := range []string{
		"| Object |  | нет | Items.Total, Items.Key, Letter.Parties.Total |\n",
		"| RecordSet |  | нет | Period |\n",
		"| Список |  | нет | Ссылка, СвязанныеОбъекты.Ссылка |\n",
		"| Totals |  | нет | Amount, Price |\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
}

func TestIssue115AttributesClearStaticWarning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "PriceForm", "title": "HTTP title", "elements": []map[string]string{{"name": "HTTP element"}}, "warnings": []string{"EPF прочитал только статические имя и заголовок формы. Запустите MCP-сервер с --dump."}})
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name, xml   string
		wantWarning bool
	}{
		{"attributes", `<Form><Attributes><Attribute name="JobID"><Type><Type>xs:string</Type></Type></Attribute></Attributes></Form>`, false},
		{"empty", `<Form/>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeDumpForm(t, dir, "Catalogs", "Goods", "PriceForm", tc.xml)
			res, err := callFormHandler(t, srv.URL, dir, "Catalog", "Goods", "PriceForm")
			if err != nil {
				t.Fatal(err)
			}
			text := resultText(t, res)
			if strings.Contains(text, "EPF прочитал только") != tc.wantWarning {
				t.Errorf("warning state: %s", text)
			}
			if !strings.Contains(text, "HTTP title") || !strings.Contains(text, "HTTP element") {
				t.Errorf("lost HTTP data: %s", text)
			}
		})
	}
}
