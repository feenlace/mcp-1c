package dump

import (
	"strings"
	"testing"
)

func summarySynonymFixtureXML(kind, name, synonyms string) string {
	return `<MetaDataObject xmlns:v8="http://v8.1c.ru/8.1/data/core"><` + kind + `><Properties><Name>` + name + `</Name><Synonym>` + synonyms + `</Synonym></Properties></` + kind + `></MetaDataObject>`
}

func summarySynonymItem(lang, text string) string {
	return `<v8:item><v8:lang>` + lang + `</v8:lang><v8:content>` + text + `</v8:content></v8:item>`
}

func TestMetadataSummaryObjectSynonymHints(t *testing.T) {
	root := summaryFixture(t)
	label := summarySynonymItem("ru", "Заказ покупателя")
	writeSummarySelectionXML(t, root, "Documents/IncomingOrder.xml", summarySynonymFixtureXML("Document", "IncomingOrder", label+summarySynonymItem("en", "SalesOrder")+summarySynonymItem("fr", "Résumé")))
	writeSummarySelectionXML(t, root, "Document/LegacyOrder/Ext/LegacyOrder.xml", summarySynonymFixtureXML("Document", "LegacyOrder", label+summarySynonymItem("ru", "Крайний")))
	writeSummarySelectionXML(t, root, "Catalogs/OtherKind.xml", summarySynonymFixtureXML("Catalog", "OtherKind", label))
	writeSummarySelectionXML(t, root, "Documents/RealName.xml", summarySynonymFixtureXML("Document", "RealName", ""))
	writeSummarySelectionXML(t, root, "Documents/Ambiguous.xml", summarySynonymFixtureXML("Document", "Ambiguous", label))
	writeSummarySelectionXML(t, root, "Document/Ambiguous/Ext/Ambiguous.xml", summarySynonymFixtureXML("Document", "Ambiguous", label))
	writeSummarySelectionXML(t, root, "Documents/WrongName.xml", summarySynonymFixtureXML("Document", "Different", label))
	writeSummarySelectionXML(t, root, "Documents/Unreadable.xml", `<MetaDataObject><Document>`)
	writeSummarySelectionXML(t, root, "Documents/AnotherOrder.xml", summarySynonymFixtureXML("Document", "AnotherOrder", summarySynonymItem("en", "RealName")+summarySynonymItem("en", "Ambiguous")+summarySynonymItem("en", "Unreadable")))
	for _, tc := range []struct {
		name, reason string
		want, reject []string
	}{
		{"  заКаЗ покупателя  ", "В name укажите техническое имя", []string{"IncomingOrder", "LegacyOrder"}, []string{"OtherKind", "Ambiguous", "WrongName", "Different"}},
		{"salesorder", "не удалось однозначно определить объект", []string{"IncomingOrder"}, []string{"LegacyOrder"}},
		{"RE\u0301SUME\u0301", "В name укажите техническое имя", []string{"IncomingOrder"}, []string{"LegacyOrder"}},
		{"Краи\u0306нии\u0306", "не удалось однозначно определить объект", []string{"LegacyOrder"}, []string{"IncomingOrder"}},
		{"Заказ", "не удалось однозначно определить объект", nil, []string{"IncomingOrder", "LegacyOrder"}},
		{"Заказ  покупателя", "В name укажите техническое имя", nil, []string{"IncomingOrder", "LegacyOrder"}},
		{"Ambiguous", "не удалось однозначно определить объект", nil, []string{"AnotherOrder"}},
		{"Unreadable", "malformed metadata XML", nil, []string{"AnotherOrder"}},
		{"../IncomingOrder", "В name укажите техническое имя", nil, []string{"IncomingOrder"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := MetadataSelection{Kind: "object", ObjectType: "Document", Name: tc.name}
			got, err := ReadMetadataSummary(t.Context(), root, selection)
			if err == nil || got.Name != "" || len(got.Sources) != 0 || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("got summary %+v and error %v, want refusal with %q", got, err, tc.reason)
			}
			for _, name := range tc.want {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("missing actionable name %q in %v", name, err)
				}
			}
			for _, name := range tc.reject {
				if strings.Contains(err.Error(), name) {
					t.Errorf("unexpected name %q in %v", name, err)
				}
			}
		})
	}
	for _, name := range []string{"RealName", "IncomingOrder", "LegacyOrder"} {
		got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "Document", Name: name})
		if err != nil || got.Name != name {
			t.Errorf("exact %s returned %+v, %v", name, got, err)
		}
	}
}

func TestMetadataSummarySynonymsUseSelectedExtensionRoot(t *testing.T) {
	root := summaryFixture(t)
	ext := mkExtensionDump(t, root+"/export", extManifestClassic, "Discounts")
	label := summarySynonymItem("en", "SalesOrder")
	writeSummarySelectionXML(t, root, "Documents/BaseOrder.xml", summarySynonymFixtureXML("Document", "BaseOrder", label))
	writeSummarySelectionXML(t, ext, "Documents/ExtensionOrder.xml", summarySynonymFixtureXML("Document", "ExtensionOrder", label))
	selection := MetadataSelection{Kind: "object", ObjectType: "Document", Name: "SalesOrder"}
	_, err := ReadMetadataSummary(t.Context(), root, selection)
	if err == nil || !strings.Contains(err.Error(), "BaseOrder") || !strings.Contains(err.Error(), "Discounts") || strings.Contains(err.Error(), "ExtensionOrder") {
		t.Fatalf("base matched the wrong root or dropped the extension warning: %v", err)
	}
	_, err = ReadMetadataSummary(t.Context(), ext, selection)
	if err == nil || !strings.Contains(err.Error(), "ExtensionOrder") || strings.Contains(err.Error(), "BaseOrder") {
		t.Fatalf("extension matched the wrong root: %v", err)
	}
}

func TestMetadataSummarySubsystemSynonymHints(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		root := t.TempDir()
		writeSummarySelectionXML(t, root, "Configuration.xml", summarySelectionObjectXML("Configuration", "Fixture"))
		label := summarySynonymItem("ru", "Управление заказами") + summarySynonymItem("en", "OrderControl")
		child := strings.TrimSuffix(strings.TrimPrefix(summarySynonymFixtureXML("Subsystem", "Orders", label), `<MetaDataObject xmlns:v8="http://v8.1c.ru/8.1/data/core">`), `</MetaDataObject>`)
		for _, name := range []string{"Sales", "Supplies"} {
			xml := summarySynonymFixtureXML("Subsystem", name, "")
			if legacy {
				xml = strings.Replace(xml, `</Subsystem></MetaDataObject>`, `<ChildObjects>`+child+`</ChildObjects></Subsystem></MetaDataObject>`, 1)
				writeSummarySelectionXML(t, root, "Subsystems/"+name+"/Ext/Subsystem.xml", xml)
			} else {
				writeSummarySelectionXML(t, root, "Subsystems/"+name+".xml", xml)
				writeSummarySelectionXML(t, root, "Subsystems/"+name+"/Subsystems/Orders.xml", summarySynonymFixtureXML("Subsystem", "Orders", label))
			}
		}
		for _, selection := range []MetadataSelection{
			{Kind: "subsystem", Name: "Управление заказами"},
			{Kind: "object", ObjectType: "Subsystem", Name: "ordercontrol"},
		} {
			got, err := ReadMetadataSummary(t.Context(), root, selection)
			if err == nil || got.Name != "" || len(got.Sources) != 0 || !strings.Contains(err.Error(), "Подсистема не найдена в XML-выгрузке") {
				t.Fatalf("legacy=%t: got summary %+v and error %v, want missing subsystem refusal", legacy, got, err)
			}
			for _, name := range []string{"Подсистема.Sales.Orders", "Подсистема.Supplies.Orders"} {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("legacy=%t: missing actionable path %q in %v", legacy, name, err)
				}
				selection.Name = name
				got, err := ReadMetadataSummary(t.Context(), root, selection)
				if err != nil || got.Name != "Orders" {
					t.Errorf("legacy=%t: exact path %q returned %+v, %v", legacy, name, got, err)
				}
			}
		}
	}
}

func TestMetadataSummarySubsystemSynonymMissingDeclarations(t *testing.T) {
	label := summarySynonymItem("en", "OrderControl")
	const expected = "Подсистема.Sales"
	for _, tc := range []struct{ name, descriptor, missingTop, missingChild string }{
		{"hierarchical top level", "Subsystems/Sales.xml", "<Subsystem>Purchases</Subsystem>", ""},
		{"legacy top level", "Subsystems/Sales/Ext/Subsystem.xml", "<Subsystem>Purchases</Subsystem>", ""},
		{"hierarchical child", "Subsystems/Sales.xml", "", "<ChildObjects><Subsystem>Purchases</Subsystem></ChildObjects>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			config := strings.Replace(summarySelectionObjectXML("Configuration", "Fixture"), "</Configuration>", "<ChildObjects><Subsystem>Sales</Subsystem>"+tc.missingTop+"</ChildObjects></Configuration>", 1)
			writeSummarySelectionXML(t, root, "Configuration.xml", config)
			sub := strings.Replace(summarySynonymFixtureXML("Subsystem", "Sales", label), "</Subsystem>", tc.missingChild+"</Subsystem>", 1)
			writeSummarySelectionXML(t, root, tc.descriptor, sub)
			got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "subsystem", Name: "OrderControl"})
			if err == nil || got.Name != "" || !strings.Contains(err.Error(), expected) || !strings.Contains(err.Error(), "Проверены не все объекты") || strings.Contains(err.Error(), "Purchases") {
				t.Fatalf("got summary %+v and error %v, want the verified path and a completeness notice", got, err)
			}
			got, err = ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "Subsystem", Name: expected})
			if err != nil || got.Name != "Sales" || len(got.Children) != 0 {
				t.Fatalf("exact subsystem request returned %+v, %v", got, err)
			}
		})
	}
}
