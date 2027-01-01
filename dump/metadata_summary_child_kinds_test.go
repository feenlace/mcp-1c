package dump

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	addressingXML = `<AddressingAttribute><Properties><Name>Performer</Name><Type><v8:Type>cfg:CatalogRef.Workers</v8:Type></Type><AddressingDimension>InformationRegister.Crews.Dimension.Worker</AddressingDimension></Properties></AddressingAttribute>` +
		`<AddressingAttribute><Properties><Name>Участок</Name><Type><v8:TypeSet>cfg:Characteristic.Areas</v8:TypeSet></Type><AddressingDimension/></Properties></AddressingAttribute>`
	addressingJSON = `[{"name":"Performer","types":["cfg:CatalogRef.Workers"],"addressing_dimension":"InformationRegister.Crews.Dimension.Worker"},{"name":"Участок","types":["cfg:Characteristic.Areas"]}]`

	accountingFlagXML    = `<AccountingFlag><Properties><Name>ByWeight</Name><Type><v8:Type>xs:boolean</v8:Type></Type></Properties></AccountingFlag>`
	accountingFlagJSON   = `[{"name":"ByWeight","types":["xs:boolean"]}]`
	extDimensionFlagXML  = `<ExtDimensionAccountingFlag><Properties><Name>Turnover</Name><Type><v8:Type>xs:boolean</v8:Type></Type></Properties></ExtDimensionAccountingFlag>`
	extDimensionFlagJSON = `[{"name":"Turnover","types":["xs:boolean"]}]`

	journalColumnXML = `<Column><Properties><Name>Keeper</Name><Synonym><v8:item><v8:lang>en</v8:lang><v8:content>Keeper</v8:content></v8:item><v8:item><v8:lang>ru</v8:lang><v8:content>Кладовщик</v8:content></v8:item></Synonym><Indexing>DontIndex</Indexing><References><xr:Item xsi:type="xr:MDObjectRef">Document.Intake.Attribute.Keeper</xr:Item><xr:Item xsi:type="xr:MDObjectRef">Document.Release.Attribute.Кладовщик</xr:Item></References></Properties></Column>` +
		`<Column><Properties><Name>Fallback</Name><Synonym><v8:item><v8:lang>ru</v8:lang><v8:content/></v8:item><v8:item><v8:lang>en</v8:lang><v8:content>Fallback name</v8:content></v8:item></Synonym></Properties></Column>` +
		`<Column><Properties><Name>Unbound</Name><References/></Properties></Column>`
	journalColumnJSON = `[{"name":"Keeper","references":["Document.Intake.Attribute.Keeper","Document.Release.Attribute.Кладовщик"],"synonym":"Кладовщик"},{"name":"Fallback","references":[],"synonym":"Fallback name"},{"name":"Unbound","references":[]}]`

	recalculationXML  = `<Recalculation>Again</Recalculation><Recalculation>Перерасчёт</Recalculation>`
	recalculationJSON = `["Again","Перерасчёт"]`
)

var childKindFields = []string{"addressing_attributes", "accounting_flags", "ext_dimension_accounting_flags", "columns", "recalculations"}

func checkChildKindFields(t *testing.T, label string, raw map[string]json.RawMessage, want map[string]string) {
	t.Helper()
	for _, field := range childKindFields {
		if got := string(raw[field]); got != want[field] {
			t.Errorf("%s: %s = %s, want %s", label, field, got, want[field])
		}
	}
}

// TestMetadataSummaryChildKinds pins that addressing attributes, accounting flags,
// journal columns and recalculations are listed in the order of the XML, for every accepted spelling of
// the kind and any case of the name, in a configuration and in an extension.
func TestMetadataSummaryChildKinds(t *testing.T) {
	for _, tc := range []struct {
		kind, name, xml string
		want            map[string]string
		spellings       []string
	}{
		{"Task", "Errand", addressingXML, map[string]string{"addressing_attributes": addressingJSON},
			[]string{"Task", "tasks", "Задача", "задачи"}},
		{"ChartOfAccounts", "Склад", accountingFlagXML + extDimensionFlagXML,
			map[string]string{"accounting_flags": accountingFlagJSON, "ext_dimension_accounting_flags": extDimensionFlagJSON},
			[]string{"ChartOfAccounts", "chartsofaccounts", "ПланСчетов", "планысчетов"}},
		{"DocumentJournal", "Movements", journalColumnXML, map[string]string{"columns": journalColumnJSON},
			[]string{"DocumentJournal", "documentjournals", "ЖурналДокументов", "журналыдокументов"}},
		{"CalculationRegister", "Accruals", recalculationXML, map[string]string{"recalculations": recalculationJSON},
			[]string{"CalculationRegister", "calculationregisters", "РегистрРасчета", "регистрырасчета"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			root := summaryFixture(t)
			got, raw := issue79Object(t, root, tc.kind, tc.name, "", tc.xml)
			checkChildKindFields(t, tc.kind, raw, tc.want)
			if len(got.Warnings) != 0 {
				t.Errorf("warnings: %v", got.Warnings)
			}
			for _, objectType := range tc.spellings {
				for _, name := range []string{tc.name, strings.ToUpper(tc.name)} {
					summary, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: objectType, Name: name})
					if err != nil || summary.Name != tc.name {
						t.Errorf("%s %s: name %q, error %v", objectType, name, summary.Name, err)
						continue
					}
					data, err := json.Marshal(summary)
					if err != nil {
						t.Fatal(err)
					}
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(data, &fields); err != nil {
						t.Fatal(err)
					}
					checkChildKindFields(t, objectType+" "+name, fields, tc.want)
				}
			}
			if _, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: tc.kind, Name: "Absent"}); !errors.Is(err, errMetadataMatch) {
				t.Errorf("missing object error = %v", err)
			}

			extension := t.TempDir()
			writeSummarySelectionXML(t, extension, "Configuration.xml", strings.Replace(eventConfigXML(""),
				"<Properties>", "<Properties><ObjectBelonging>Adopted</ObjectBelonging>", 1))
			got, raw = issue79Object(t, extension, tc.kind, tc.name, `<ObjectBelonging>Adopted</ObjectBelonging>`, tc.xml)
			checkChildKindFields(t, "extension", raw, tc.want)
			if len(got.Warnings) != 0 || !reflect.DeepEqual(got.Properties, []MetadataProperty{{"ObjectBelonging", "Adopted"}}) {
				t.Errorf("extension: %+v", got)
			}
		})
	}
}

// TestMetadataSummaryChildKindsEdges pins that an object without these nodes gains no
// field, that a node without a type keeps its name, that a node without a name is
// reported and not listed, and that an unknown node keeps its warning beside the values
// that were read.
func TestMetadataSummaryChildKindsEdges(t *testing.T) {
	root := summaryFixture(t)
	const addressingDetails = `<AddressingAttribute><Properties>
		<Name>Executor</Name><Synonym><item><lang>ru</lang><content>Исполнитель</content></item></Synonym>
		<AddressingDimension>InformationRegister.Crews.Dimension.Worker</AddressingDimension>
		<ChoiceParameters><item>One</item></ChoiceParameters>
	</Properties></AddressingAttribute><Attribute><Properties>
		<Name>Other</Name><ChoiceParameters><item>Two</item></ChoiceParameters>
	</Properties></Attribute>`
	for _, tc := range []struct {
		label, kind, xml string
		want             map[string]string
		warnings         []string
	}{
		{"no children", "Task", "", nil, nil},
		{"addressing details", "Task", addressingDetails,
			map[string]string{"addressing_attributes": `[{"name":"Executor","types":[],"synonym":"Исполнитель","addressing_dimension":"InformationRegister.Crews.Dimension.Worker"}]`},
			[]string{"unsupported complex property: ChoiceParameters"}},
		{"untyped flag", "ChartOfAccounts", `<AccountingFlag><Properties><Name>Plain</Name></Properties></AccountingFlag>`,
			map[string]string{"accounting_flags": `[{"name":"Plain","types":[]}]`}, nil},
		{"nameless nodes", "Task", `<AddressingAttribute/><AccountingFlag>X</AccountingFlag><ExtDimensionAccountingFlag><Properties><Name/></Properties></ExtDimensionAccountingFlag><Column><Properties/></Column><Recalculation/>`,
			nil, []string{"unsupported child node: AddressingAttribute", "unsupported child node: AccountingFlag", "unsupported child node: ExtDimensionAccountingFlag", "unsupported child node: Column", "unsupported child node: Recalculation"}},
		{"unknown sibling", "ChartOfAccounts", accountingFlagXML + `<FutureNode/>`,
			map[string]string{"accounting_flags": accountingFlagJSON}, []string{"unsupported child node: FutureNode"}},
		{"column without references", "DocumentJournal", `<Column><Properties><Name>Bare</Name></Properties></Column>`,
			map[string]string{"columns": `[{"name":"Bare","references":[]}]`}, nil},
		{"unknown reference", "DocumentJournal", `<Column><Properties><Name>Mixed</Name><References><xr:Item>Document.Intake.Attribute.Mark</xr:Item><xr:Future>value</xr:Future></References></Properties></Column>`,
			map[string]string{"columns": `[{"name":"Mixed","references":["Document.Intake.Attribute.Mark"]}]`}, []string{"unsupported Column property: References"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got, raw := issue79Object(t, root, tc.kind, "Edge", "", tc.xml)
			checkChildKindFields(t, tc.label, raw, tc.want)
			if !reflect.DeepEqual(got.Warnings, tc.warnings) {
				t.Errorf("warnings = %v, want %v", got.Warnings, tc.warnings)
			}
		})
	}
}
