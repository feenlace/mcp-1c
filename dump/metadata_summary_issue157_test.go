package dump

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMetadataSummaryNamedChildrenAndAttributeDetails(t *testing.T) {
	root := summaryFixture(t)
	writeSummarySelectionXML(t, root, "CalculationRegisters/Pay.xml", `<MetaDataObject><CalculationRegister><Properties><Name>Pay</Name></Properties><ChildObjects>
		<Recalculation>Refresh</Recalculation><Recalculation>Later</Recalculation>
		<Recalculation><Properties><Name>Nested</Name></Properties></Recalculation>
		<FutureNode>First</FutureNode><FutureNode>Second</FutureNode><OtherNode><Properties><Name>Named</Name></Properties></OtherNode>
		<Dimension><Properties><Name>Staff</Name><Type><Type>xs:string</Type></Type><Synonym><item><lang>en</lang><content>Staff</content></item><item><lang>ru</lang><content>Сотрудник</content></item></Synonym><ChoiceParameters><item>One</item></ChoiceParameters><DocumentMap/></Properties></Dimension>
		<Resource><Properties><Name>Total</Name><Synonym><item><lang>en</lang><content>Sum</content></item></Synonym><ChoiceParameters><item>Two</item></ChoiceParameters></Properties></Resource>
		<Attribute><Properties><Name>Note</Name><Synonym/></Properties></Attribute>
		<TabularSection><Properties><Name>Lines</Name><Synonym><item><lang>ru</lang><content>Строки</content></item></Synonym></Properties><ChildObjects><Attribute><Properties><Name>Item</Name><Synonym><item><lang>ru</lang><content>Товар</content></item></Synonym><DocumentMap><Item>Document.Order</Item></DocumentMap></Properties></Attribute></ChildObjects></TabularSection>
	</ChildObjects></CalculationRegister></MetaDataObject>`)
	got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "CalculationRegister", Name: "Pay"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Recalculations, []string{"Refresh", "Later"}) {
		t.Fatalf("recalculations = %v", got.Recalculations)
	}
	warnings := []string{"unsupported child node: Recalculation: Nested", "unsupported child node: FutureNode", "unsupported child node: OtherNode: Named", "unsupported complex property: ChoiceParameters", "unsupported complex property: DocumentMap"}
	if !reflect.DeepEqual(got.Warnings, warnings) {
		t.Fatalf("warnings = %v, want %v", got.Warnings, warnings)
	}
	if !reflect.DeepEqual(got.Dimensions, []MetadataAttribute{{Name: "Staff", Types: []string{"xs:string"}, Synonym: "Сотрудник"}}) ||
		!reflect.DeepEqual(got.Resources, []MetadataAttribute{{Name: "Total", Types: []string{}, Synonym: "Sum"}}) ||
		!reflect.DeepEqual(got.TableParts, []MetadataTablePart{{Name: "Lines", Synonym: "Строки", Attributes: []MetadataAttribute{{Name: "Item", Types: []string{}, Synonym: "Товар"}}}}) {
		t.Fatalf("dimension/resource/table details = %+v / %+v / %+v", got.Dimensions, got.Resources, got.TableParts)
	}
	data, err := json.Marshal(got.Attributes)
	if err != nil || string(data) != `[{"name":"Note","types":[]}]` {
		t.Fatalf("attribute with no synonym = %s, error %v", data, err)
	}
}

func TestMetadataSummaryStyleFontProperties(t *testing.T) {
	root := summaryFixture(t)
	for _, tc := range []struct {
		name, value string
		properties  []MetadataProperty
		warnings    []string
	}{
		{"Font", `<Value xsi:type="ui:Font" faceName="Arial &amp; Sans" height="12.5" bold="false"/>`, []MetadataProperty{{"Value.faceName", "Arial & Sans"}, {"Value.height", "12.5"}, {"Value.bold", "false"}}, nil},
		{"Partial", `<Value xmlns:alias="http://v8.1c.ru/8.1/data/ui" xsi:type="alias:Font" bold="true" other="1">style:Large<ref/></Value>`, []MetadataProperty{{"Value", "style:Large"}, {"Value.bold", "true"}}, []string{"unsupported complex property: Value"}},
		{"OtherNamespace", `<Value xmlns:ui="urn:other" xsi:type="ui:Font" faceName="X">style:Other</Value>`, []MetadataProperty{{"Value", "style:Other"}}, nil},
		{"Color", `<Value xsi:type="ui:Color">style:FormBackColor</Value>`, []MetadataProperty{{"Value", "style:FormBackColor"}}, nil},
		{"Border", `<Value xsi:type="ui:Border"><ui:Width>1</ui:Width></Value>`, nil, []string{"unsupported complex property: Value"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeSummarySelectionXML(t, root, "StyleItems/"+tc.name+".xml", `<MetaDataObject xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:ui="http://v8.1c.ru/8.1/data/ui"><StyleItem><Properties><Name>`+tc.name+`</Name>`+tc.value+`</Properties></StyleItem></MetaDataObject>`)
			got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "StyleItem", Name: tc.name})
			if err != nil || !reflect.DeepEqual(got.Properties, tc.properties) || !reflect.DeepEqual(got.Warnings, tc.warnings) {
				t.Fatalf("properties = %v, warnings = %v, error %v", got.Properties, got.Warnings, err)
			}
		})
	}
}

func TestMetadataSummarySelectedSubsystemProperties(t *testing.T) {
	const child = `<Subsystem><Properties><Name>Orders</Name><Synonym><item><lang>ru</lang><content>Заказы</content></item><item><lang>en</lang><content>Orders</content></item></Synonym><Comment>West orders</Comment><Explanation><item><lang>ru</lang><content>Текст</content></item></Explanation><IncludeInCommandInterface>false</IncludeInCommandInterface><Content><Item>Catalog.Items</Item></Content></Properties></Subsystem>`
	const expectedPath = "Подсистема.West.Orders"
	for _, layout := range []string{"hierarchical", "legacy"} {
		t.Run(layout, func(t *testing.T) {
			root := t.TempDir()
			writeSummarySelectionXML(t, root, "Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects><Subsystem>West</Subsystem><Subsystem>East</Subsystem></ChildObjects></Configuration></MetaDataObject>`)
			for _, region := range []string{"West", "East"} {
				descriptor := strings.Replace(child, "West orders", region+" orders", 1)
				declaration := `<Subsystem>Orders</Subsystem>`
				path := "Subsystems/" + region + ".xml"
				if layout == "legacy" {
					declaration = descriptor
					path = "Subsystems/" + region + "/Ext/Subsystem.xml"
				} else {
					writeSummarySelectionXML(t, root, "Subsystems/"+region+"/Subsystems/Orders.xml", `<MetaDataObject>`+descriptor+`</MetaDataObject>`)
				}
				writeSummarySelectionXML(t, root, path, `<MetaDataObject><Subsystem><Properties><Name>`+region+`</Name><Comment>Parent</Comment></Properties><ChildObjects>`+declaration+`</ChildObjects></Subsystem></MetaDataObject>`)
			}
			if _, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "subsystem", Name: "Orders"}); err == nil {
				t.Fatal("an ambiguous short name was accepted")
			}
			offset := 1
			for _, selection := range []MetadataSelection{
				{Kind: "subsystem", Name: expectedPath},
				{Kind: "subsystem", Name: "Подсистема.West.Подсистема.Orders"},
				{Kind: "object", ObjectType: "Subsystem", Name: expectedPath, SubsystemContentOffset: &offset},
			} {
				got, err := ReadMetadataSummary(t.Context(), root, selection)
				want := []MetadataProperty{{"Synonym.ru", "Заказы"}, {"Synonym.en", "Orders"}, {"Comment", "West orders"}, {"Explanation.ru", "Текст"}, {"IncludeInCommandInterface", "false"}}
				if err != nil || got.Name != "Orders" || !reflect.DeepEqual(got.Properties, want) {
					t.Fatalf("%+v: properties = %v, error %v", selection, got.Properties, err)
				}
				path := "Subsystems/West/Subsystems/Orders.xml"
				if layout == "legacy" {
					path = "Subsystems/West/Ext/Subsystem.xml"
				}
				body, err := os.ReadFile(filepath.Join(root, path))
				if err != nil {
					t.Fatal(err)
				}
				assertSummarySelectionSource(t, got, "Orders", path, string(body))
				if selection.Kind == "subsystem" && !reflect.DeepEqual(got.Content, []string{"Справочник.Items"}) ||
					selection.Kind == "object" && (len(got.Content) != 0 || got.SubsystemContentTotal == nil || *got.SubsystemContentTotal != 1) {
					t.Fatalf("unexpected content page: %+v", got)
				}
			}
		})
	}
}

func TestMetadataSummarySubsystemDescriptorIdentity(t *testing.T) {
	const selectionName = "Подсистема.West.Orders"
	const configuration = `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties></Configuration></MetaDataObject>`
	const westFile = "Subsystems/West/Subsystems/Orders.xml"
	const westBody = `<MetaDataObject><Subsystem><Properties><Name>Orders</Name><Comment>FromWest</Comment><Content><Item>Catalog.FromWest</Item></Content></Properties></Subsystem></MetaDataObject>`
	const eastBody = `<MetaDataObject><Subsystem><Properties><Name>Orders</Name><Comment>FromEast</Comment><Synonym><item><lang>en</lang><content>EastOrdersLabel</content></item></Synonym><Content><Item>Catalog.FromEast</Item></Content></Properties></Subsystem></MetaDataObject>`
	selections := []MetadataSelection{
		{Kind: "subsystem", Name: selectionName},
		{Kind: "object", ObjectType: "Subsystem", Name: selectionName},
	}
	for _, scenario := range []string{"swapped parents", "flat dotted name", "legacy duplicate names"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			writeSummarySelectionXML(t, root, "Configuration.xml", configuration)
			want := errSubsystemSummaryIdentity
			switch scenario {
			case "swapped parents":
				writeSummarySelectionXML(t, root, westFile, westBody)
				writeSummarySelectionXML(t, root, "Subsystems/East/Subsystems/Orders.xml", eastBody)
				for _, region := range []string{"West", "East"} {
					writeSummarySelectionXML(t, root, "Subsystems/"+region+".xml", summarySelectionObjectXML("Subsystem", region))
				}
				for _, sel := range selections {
					got, err := ReadMetadataSummary(t.Context(), root, sel)
					if err != nil || !reflect.DeepEqual(got.Content, []string{"Справочник.FromWest"}) || !reflect.DeepEqual(got.Properties, []MetadataProperty{{"Comment", "FromWest"}}) || len(got.Sources) != 1 || got.Sources[0].Path != westFile {
						t.Fatalf("ordinary source: got %+v, error %v", got, err)
					}
				}
				writeSummarySelectionXML(t, root, "Subsystems/West.xml", summarySelectionObjectXML("Subsystem", "East"))
				writeSummarySelectionXML(t, root, "Subsystems/East.xml", summarySelectionObjectXML("Subsystem", "West"))
				_, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "subsystem", Name: "EastOrdersLabel"})
				if !errors.Is(err, errSubsystemNotFound) || strings.Contains(err.Error(), selectionName) {
					t.Fatalf("synonym advertised a mismatched descriptor: %v", err)
				}
			case "flat dotted name":
				writeSummarySelectionXML(t, root, westFile, westBody)
				writeSummarySelectionXML(t, root, "Subsystems/Flat.xml", summarySelectionObjectXML("Subsystem", "West.Orders"))
			case "legacy duplicate names":
				writeSummarySelectionXML(t, root, "Subsystems/West/Ext/Subsystem.xml", `<MetaDataObject><Subsystem><Properties><Name>West</Name></Properties><ChildObjects>
					<Subsystem><Properties><Name>Orders</Name><Name>Other</Name><Comment>First</Comment><Content><Item>Catalog.First</Item></Content></Properties></Subsystem>
					<Subsystem><Properties><Name>Other</Name><Name>Orders</Name><Comment>Second</Comment><Content><Item>Catalog.Second</Item></Content></Properties></Subsystem>
				</ChildObjects></Subsystem></MetaDataObject>`)
				want = nil
			}
			for _, sel := range selections {
				got, err := ReadMetadataSummary(t.Context(), root, sel)
				if err == nil || want != nil && !errors.Is(err, want) || want == nil && !strings.Contains(err.Error(), "duplicate metadata property") {
					t.Fatalf("expected identity refusal, got %+v, error %v", got, err)
				}
				if len(got.Sources) != 0 || len(got.Properties) != 0 || len(got.Content) != 0 {
					t.Fatalf("identity refusal exposed partial data: %+v", got)
				}
			}
		})
	}
	t.Run("directory case alias", func(t *testing.T) {
		root := t.TempDir()
		const actual = "Subsystems/west/Subsystems/Orders.xml"
		writeSummarySelectionXML(t, root, "Configuration.xml", configuration)
		writeSummarySelectionXML(t, root, "Subsystems/West.xml", summarySelectionObjectXML("Subsystem", "West"))
		writeSummarySelectionXML(t, root, actual, westBody)
		if _, err := os.Stat(filepath.Join(root, westFile)); errors.Is(err, os.ErrNotExist) {
			t.Skip("filesystem is case-sensitive")
		} else if err != nil {
			t.Fatal(err)
		}
		got, err := ReadMetadataSummary(t.Context(), root, selections[0])
		if err != nil {
			t.Fatal(err)
		}
		assertSummarySelectionSource(t, got, "Orders", actual, westBody)
	})
}
