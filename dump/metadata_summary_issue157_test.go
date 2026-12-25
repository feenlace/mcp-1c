package dump

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestMetadataSummaryNamedChildrenAndAttributeDetails(t *testing.T) {
	root := summaryFixture(t)
	writeSummarySelectionXML(t, root, "CalculationRegisters/Pay.xml", `<MetaDataObject><CalculationRegister><Properties><Name>Pay</Name></Properties><ChildObjects>
		<Recalculation>Refresh</Recalculation><Recalculation>Later</Recalculation>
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
	warnings := []string{"unsupported child node: Recalculation: Refresh", "unsupported child node: Recalculation: Later", "unsupported child node: FutureNode", "unsupported child node: OtherNode: Named", "unsupported complex property: ChoiceParameters", "unsupported complex property: DocumentMap"}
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
				if len(got.Sources) != 1 || got.Sources[0].Path != path {
					t.Fatalf("sources = %+v, want %s", got.Sources, path)
				}
				if selection.Kind == "subsystem" && !reflect.DeepEqual(got.Content, []string{"Справочник.Items"}) ||
					selection.Kind == "object" && (len(got.Content) != 0 || got.SubsystemContentTotal == nil || *got.SubsystemContentTotal != 1) {
					t.Fatalf("unexpected content page: %+v", got)
				}
			}
		})
	}
}
