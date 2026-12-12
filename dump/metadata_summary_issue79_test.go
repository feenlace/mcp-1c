package dump

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type issue79Summary struct {
	Forms          []string            `json:"forms"`
	Templates      []string            `json:"templates"`
	Commands       []string            `json:"commands"`
	ReferenceLists map[string][]string `json:"reference_lists"`
	TypeProperties map[string][]string `json:"type_properties"`
	Properties     []MetadataProperty  `json:"properties"`
	Types          []string            `json:"types"`
	Content        []string            `json:"content"`
	Warnings       []string            `json:"warnings"`
}

func issue79Object(t *testing.T, root, kind, name, properties, children string) (issue79Summary, map[string]json.RawMessage) {
	t.Helper()
	resolved, ok := summaryKindOf(kind)
	if !ok {
		t.Fatalf("unsupported test kind %s", kind)
	}
	path := filepath.Join(root, resolved.folder, name+".xml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	doc := fmt.Sprintf(`<MetaDataObject xmlns:xr="urn:xr" xmlns:v8="urn:v8" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><%s><Properties><Name>%s</Name>%s</Properties><ChildObjects>%s</ChildObjects></%s></MetaDataObject>`, kind, name, properties, children, kind)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadMetadataSummary(context.Background(), root, MetadataSelection{Kind: "object", ObjectType: kind, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var response issue79Summary
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return response, raw
}

func TestMetadataSummaryIssue79ObjectDetails(t *testing.T) {
	root := summaryFixture(t)
	got, _ := issue79Object(t, root, "Document", "Orders", `
		<Synonym><v8:item><v8:lang>ru</v8:lang><v8:content>Заказы</v8:content></v8:item></Synonym>
		<Type><v8:Type>xs:string</v8:Type></Type>
		<RegisterRecords><xr:Item xsi:type="xr:MDObjectRef">AccumulationRegister.Sales</xr:Item><xr:Item>InformationRegister.Prices</xr:Item></RegisterRecords>
		<BasedOn><xr:Item>Document.Offer</xr:Item></BasedOn>
		<InputByString><xr:Field>Document.Orders.StandardAttribute.Number</xr:Field><xr:Field>Document.Orders.Attribute.Number</xr:Field></InputByString>
		<DataLockFields><xr:Field>Document.Orders.Attribute.Store</xr:Field></DataLockFields>
		<ObjectPresentation><v8:item><v8:lang>ru</v8:lang><v8:content>Заказ</v8:content></v8:item><v8:item><v8:lang>en</v8:lang><v8:content>Order</v8:content></v8:item></ObjectPresentation>
		<Explanation><v8:item><v8:lang>ru</v8:lang><v8:content>Пояснение</v8:content></v8:item></Explanation>
		<StandardAttributes><Setting>value</Setting></StandardAttributes>`, `
		<Form>ObjectForm</Form><Form>ListForm</Form><Template>Invoice</Template>
		<Command><Properties><Name>Post</Name><Comment>test</Comment></Properties></Command>
		<FutureNode>First</FutureNode><OtherNode>Other</OtherNode><FutureNode>Second</FutureNode>`)
	if !reflect.DeepEqual(got.Forms, []string{"ObjectForm", "ListForm"}) || !reflect.DeepEqual(got.Templates, []string{"Invoice"}) || !reflect.DeepEqual(got.Commands, []string{"Post"}) {
		t.Errorf("children: forms %v, templates %v, commands %v", got.Forms, got.Templates, got.Commands)
	}
	wantLists := map[string][]string{
		"RegisterRecords": {"AccumulationRegister.Sales", "InformationRegister.Prices"},
		"BasedOn":         {"Document.Offer"},
		"InputByString":   {"Document.Orders.StandardAttribute.Number", "Document.Orders.Attribute.Number"},
		"DataLockFields":  {"Document.Orders.Attribute.Store"},
	}
	if !reflect.DeepEqual(got.ReferenceLists, wantLists) {
		t.Errorf("reference lists: got %v, want %v", got.ReferenceLists, wantLists)
	}
	wantProperties := []MetadataProperty{{"Synonym.ru", "Заказы"}, {"ObjectPresentation.ru", "Заказ"}, {"ObjectPresentation.en", "Order"}, {"Explanation.ru", "Пояснение"}}
	if !reflect.DeepEqual(got.Properties, wantProperties) || !reflect.DeepEqual(got.Types, []string{"xs:string"}) {
		t.Errorf("existing and localized values: properties %v, types %v", got.Properties, got.Types)
	}
	wantWarnings := []string{"unsupported complex property: StandardAttributes", "unsupported child node: FutureNode", "unsupported child node: OtherNode"}
	if !reflect.DeepEqual(got.Warnings, wantWarnings) {
		t.Errorf("warnings: got %v, want %v", got.Warnings, wantWarnings)
	}
}

func TestMetadataSummaryIssue79OtherProperties(t *testing.T) {
	root := summaryFixture(t)
	for _, tc := range []struct {
		kind, name, property, xml string
		want                      []string
	}{
		{"Catalog", "Items2", "Owners", `<Owners><xr:Item>Catalog.Companies</xr:Item></Owners>`, []string{"Catalog.Companies"}},
		{"DocumentJournal", "Journal", "RegisteredDocuments", `<RegisteredDocuments><xr:Item>Document.Orders</xr:Item></RegisteredDocuments>`, []string{"Document.Orders"}},
		{"FunctionalOption", "Option", "Content", `<Content><xr:Object>Catalog.Items</xr:Object><xr:Item>Document.Orders</xr:Item></Content>`, []string{"Catalog.Items", "Document.Orders"}},
	} {
		t.Run(tc.property, func(t *testing.T) {
			got, _ := issue79Object(t, root, tc.kind, tc.name, tc.xml, "")
			if !reflect.DeepEqual(got.ReferenceLists, map[string][]string{tc.property: tc.want}) || len(got.Warnings) != 0 {
				t.Errorf("%s: lists %v, warnings %v", tc.property, got.ReferenceLists, got.Warnings)
			}
		})
	}
	for _, tc := range []struct{ kind, name, property string }{
		{"EventSubscription", "Subscription", "Source"},
		{"CommonCommand", "Open", "CommandParameterType"},
	} {
		t.Run(tc.property, func(t *testing.T) {
			properties := `<Type><v8:Type>xs:string</v8:Type></Type><` + tc.property + `><v8:Type>cfg:DocumentObject.Orders</v8:Type><v8:TypeSet>cfg:DefinedType.Documents</v8:TypeSet></` + tc.property + `>`
			got, _ := issue79Object(t, root, tc.kind, tc.name, properties, "")
			if !reflect.DeepEqual(got.TypeProperties, map[string][]string{tc.property: {"cfg:DocumentObject.Orders", "cfg:DefinedType.Documents"}}) || !reflect.DeepEqual(got.Types, []string{"xs:string"}) || len(got.Warnings) != 0 {
				t.Errorf("%s: type properties %v, types %v, warnings %v", tc.property, got.TypeProperties, got.Types, got.Warnings)
			}
		})
	}
	for _, name := range []string{"ObjectPresentation", "ExtendedObjectPresentation", "ListPresentation", "ExtendedListPresentation", "RecordPresentation", "ExtendedRecordPresentation", "ExtendedPresentation", "Explanation", "ToolTip"} {
		t.Run(name, func(t *testing.T) {
			property := `<` + name + `><v8:item><v8:lang>en</v8:lang><v8:content>Text</v8:content></v8:item></` + name + `>`
			got, _ := issue79Object(t, root, "CommonCommand", "Localized", property, "")
			if !reflect.DeepEqual(got.Properties, []MetadataProperty{{name + ".en", "Text"}}) || len(got.Warnings) != 0 {
				t.Errorf("%s: properties %v, warnings %v", name, got.Properties, got.Warnings)
			}
		})
	}
}

func TestMetadataSummaryIssue79TopLevelTypePreservesKnownValues(t *testing.T) {
	const types = `<v8:Type>xs:string</v8:Type><v8:TypeSet>cfg:DefinedType.Documents</v8:TypeSet><v8:StringQualifiers><v8:Length>10</v8:Length></v8:StringQualifiers>`
	root := summaryFixture(t)
	for _, tc := range []struct {
		name, extra string
		warnings    []string
	}{
		{name: "KnownChildren"},
		{name: "UnknownChild", extra: `<v8:Future>value</v8:Future>`, warnings: []string{"unsupported complex property: Type"}},
		{name: "EmptyChild", extra: `<v8:Type/>`, warnings: []string{"unsupported complex property: Type"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := issue79Object(t, root, "DefinedType", tc.name, "<Type>"+types+tc.extra+"</Type>", "")
			if !reflect.DeepEqual(got.Types, []string{"xs:string", "cfg:DefinedType.Documents"}) || !reflect.DeepEqual(got.Warnings, tc.warnings) {
				t.Fatalf("types %v, warnings %v; want both known types and warnings %v", got.Types, got.Warnings, tc.warnings)
			}
		})
	}
}

func TestMetadataSummaryIssue79TypeQualifiers(t *testing.T) {
	root := summaryFixture(t)
	for _, tc := range []struct{ name, typ, qualifier string }{
		{"number", "xs:decimal", `<v8:NumberQualifiers><v8:Digits>10</v8:Digits><v8:FractionDigits>0</v8:FractionDigits><v8:AllowedSign>Any</v8:AllowedSign></v8:NumberQualifiers>`},
		{"string", "xs:string", `<v8:StringQualifiers><v8:Length>10</v8:Length><v8:AllowedLength>Variable</v8:AllowedLength></v8:StringQualifiers>`},
		{"date", "xs:dateTime", `<v8:DateQualifiers><v8:DateFractions>DateTime</v8:DateFractions></v8:DateQualifiers>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typ := `<v8:Type>` + tc.typ + `</v8:Type>` + tc.qualifier
			properties := `<Type>` + typ + `</Type><CommandParameterType>` + typ + `</CommandParameterType>`
			got, _ := issue79Object(t, root, "CommonCommand", "Qualified", properties, "")
			if !reflect.DeepEqual(got.Types, []string{tc.typ}) || !reflect.DeepEqual(got.TypeProperties, map[string][]string{"CommandParameterType": {tc.typ}}) || len(got.Warnings) != 0 {
				t.Errorf("qualified type: types %v, type properties %v, warnings %v", got.Types, got.TypeProperties, got.Warnings)
			}
		})
	}
	got, _ := issue79Object(t, root, "CommonCommand", "UnknownQualifier", `<CommandParameterType><v8:Type>xs:string</v8:Type><v8:StringQualifiers><v8:Length>10</v8:Length><v8:AllowedLength>Variable</v8:AllowedLength></v8:StringQualifiers><v8:FutureQualifier>unknown</v8:FutureQualifier></CommandParameterType>`, "")
	if !reflect.DeepEqual(got.TypeProperties, map[string][]string{"CommandParameterType": {"xs:string"}}) || !reflect.DeepEqual(got.Warnings, []string{"unsupported complex property: CommandParameterType"}) {
		t.Errorf("unknown qualifier: type properties %v, warnings %v", got.TypeProperties, got.Warnings)
	}
	got, _ = issue79Object(t, root, "CommonCommand", "UnknownQualifierField", `<CommandParameterType><v8:Type>xs:string</v8:Type><v8:StringQualifiers><v8:Length>10</v8:Length><v8:FutureField>unknown</v8:FutureField></v8:StringQualifiers></CommandParameterType>`, "")
	if !reflect.DeepEqual(got.TypeProperties, map[string][]string{"CommandParameterType": {"xs:string"}}) || !reflect.DeepEqual(got.Warnings, []string{"unsupported complex property: CommandParameterType"}) {
		t.Errorf("unknown qualifier field: type properties %v, warnings %v", got.TypeProperties, got.Warnings)
	}
	got, _ = issue79Object(t, root, "CommonCommand", "MissingType", `<CommandParameterType><v8:NumberQualifiers><v8:Digits>10</v8:Digits></v8:NumberQualifiers></CommandParameterType>`, "")
	if len(got.TypeProperties) != 0 || !reflect.DeepEqual(got.Warnings, []string{"unsupported complex property: CommandParameterType"}) {
		t.Errorf("missing type: type properties %v, warnings %v", got.TypeProperties, got.Warnings)
	}
}

func TestMetadataSummaryIssue79UnsupportedAndCompatibility(t *testing.T) {
	root := summaryFixture(t)
	got, raw := issue79Object(t, root, "Catalog", "Plain", `<BasedOn/><DataLockFields/><ObjectPresentation/><Type>Color</Type>`, "")
	want := []MetadataProperty{{"BasedOn", ""}, {"DataLockFields", ""}, {"ObjectPresentation", ""}, {"Type", "Color"}}
	if !reflect.DeepEqual(got.Properties, want) {
		t.Errorf("empty or scalar properties changed: got %v, want %v", got.Properties, want)
	}
	for _, key := range []string{"forms", "templates", "commands", "reference_lists", "type_properties", "warnings"} {
		if _, present := raw[key]; present {
			t.Errorf("unaffected object gained %s", key)
		}
	}
	got, _ = issue79Object(t, root, "EventSubscription", "Mixed", `<Source><v8:Type>cfg:DocumentObject.Orders</v8:Type><Unexpected>unknown</Unexpected></Source><Content><xr:Object>Catalog.Items</xr:Object><xr:Unknown>unknown</xr:Unknown></Content><ToolTip><v8:item><v8:lang>en</v8:lang><v8:content>Tip</v8:content></v8:item><Unknown>unknown</Unknown></ToolTip>`, `<Form><Unexpected>unknown</Unexpected></Form><Command><Unexpected>unknown</Unexpected></Command>`)
	if !reflect.DeepEqual(got.TypeProperties, map[string][]string{"Source": {"cfg:DocumentObject.Orders"}}) || !reflect.DeepEqual(got.ReferenceLists, map[string][]string{"Content": {"Catalog.Items"}}) || !reflect.DeepEqual(got.Properties, []MetadataProperty{{"ToolTip.en", "Tip"}}) {
		t.Errorf("recognized values were lost: %+v", got)
	}
	wantWarnings := []string{"unsupported complex property: Source", "unsupported complex property: Content", "unsupported complex property: ToolTip", "unsupported child node: Form", "unsupported child node: Command"}
	if !reflect.DeepEqual(got.Warnings, wantWarnings) {
		t.Errorf("unsupported data must remain visible: got %v, want %v", got.Warnings, wantWarnings)
	}
	got, _ = issue79Object(t, root, "Catalog", "OtherSource", `<Source><Unknown>value</Unknown></Source>`, "")
	if len(got.TypeProperties) != 0 || !reflect.DeepEqual(got.Warnings, []string{"unsupported complex property: Source"}) {
		t.Errorf("unrelated Source was interpreted: %+v", got)
	}
	for _, tc := range []struct{ kind, name, property string }{
		{"EventSubscription", "UnsupportedSource", "Source"},
		{"CommonCommand", "UnsupportedParameter", "CommandParameterType"},
		{"FunctionalOption", "UnsupportedContent", "Content"},
		{"Catalog", "UnsupportedField", "InputByString"},
		{"Catalog", "UnsupportedText", "ObjectPresentation"},
	} {
		t.Run(tc.property, func(t *testing.T) {
			xml := `<` + tc.property + `><Unknown>value</Unknown></` + tc.property + `>`
			got, raw := issue79Object(t, root, tc.kind, tc.name, xml, "")
			if !reflect.DeepEqual(got.Warnings, []string{"unsupported complex property: " + tc.property}) || len(got.ReferenceLists) != 0 || len(got.TypeProperties) != 0 || len(got.Properties) != 0 {
				t.Errorf("unsupported %s: %+v", tc.property, got)
			}
			if _, present := raw["reference_lists"]; present {
				t.Error("unsupported reference list appeared as an empty result")
			}
		})
	}
}

func TestMetadataSummaryIssue79NativeDocument(t *testing.T) {
	got, err := ReadMetadataSummary(context.Background(), nestedRealDumpDir, MetadataSelection{Kind: "object", ObjectType: "Document", Name: "Док1"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var result issue79Summary
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.ReferenceLists["RegisterRecords"], []string{"CalculationRegister.Начисления"}) || !reflect.DeepEqual(result.ReferenceLists["InputByString"], []string{"Document.Док1.StandardAttribute.Number"}) {
		t.Errorf("native fixture lists: %v", result.ReferenceLists)
	}
	for _, empty := range []MetadataProperty{{"BasedOn", ""}, {"DataLockFields", ""}, {"ObjectPresentation", ""}} {
		found := false
		for _, p := range result.Properties {
			found = found || p == empty
		}
		if !found {
			t.Errorf("empty property %v changed", empty)
		}
	}
}
