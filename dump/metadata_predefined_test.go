package dump

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func predefinedFixture(t *testing.T, folder, kind, name string) (string, string, MetadataSelection) {
	t.Helper()
	root := summaryFixture(t)
	writeSummarySelectionXML(t, root, folder+"/"+name+".xml", summarySelectionObjectXML(kind, name))
	return root, folder + "/" + name + "/Ext/Predefined.xml", MetadataSelection{Kind: "object", ObjectType: kind, Name: name}
}

func predefinedJSON(t *testing.T, root string, sel MetadataSelection, status string) (MetadataSummary, map[string]any) {
	t.Helper()
	got, err := ReadMetadataSummary(t.Context(), root, sel)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	data, ok := body["predefined"].(map[string]any)
	if !ok || data["status"] != status {
		t.Fatalf("want predefined status %s, got %+v", status, data)
	}
	known := status == "ok" || status == "partial"
	if known != (len(data) == 5 && len(got.Sources) == 2) {
		t.Fatalf("incorrect completeness/source fields: %v, %v", data, got.Sources)
	}
	if !known && (len(data) != 1 || len(got.Sources) != 1) {
		t.Fatalf("unknown composition has fields/source: %v", data)
	}
	if (status != "ok" && status != "missing") != (len(got.Warnings) > 0) {
		t.Fatalf("status %s warnings %v", status, got.Warnings)
	}
	if strings.Contains(string(raw), root) {
		t.Fatal("absolute source leaked")
	}
	return got, data
}

func TestMetadataPredefinedKinds(t *testing.T) {
	for _, tc := range []struct {
		folder, kind, spelling, xtype, fields string
		want                                  string
	}{
		{"Catalogs", "Catalog", "Справочники", "CatalogPredefinedItems", "<IsFolder>1</IsFolder><Code> 00001 </Code>", `{"name":"Group","code":"00001","description":"","is_folder":true}`},
		{"ChartsOfAccounts", "ChartOfAccounts", "ПланыСчетов", "ChartOfAccountsPredefinedItems", "<Code>01   </Code><AccountType>Active</AccountType><AccountingFlags><Flag>Active</Flag></AccountingFlags>", `{"name":"Group","code":"01","description":"","is_folder":false}`},
		{"ChartsOfCharacteristicTypes", "ChartOfCharacteristicTypes", "ChartsOfCharacteristicTypes", "PlanOfCharacteristicKindPredefinedItems", "<IsFolder>true</IsFolder><Type/>", `{"name":"Group","code":"","description":"","is_folder":true,"types":[]}`},
		{"ChartsOfCalculationTypes", "ChartOfCalculationTypes", "ПланыВидовРасчета", "CalculationTypePredefinedItems", "<Code>00001</Code><ActionPeriodIsBase>false</ActionPeriodIsBase>", `{"name":"Group","code":"00001","description":"","is_folder":false}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			root, rel, sel := predefinedFixture(t, tc.folder, tc.kind, "Steps")
			xml := "\xef\xbb\xbf" + `<PredefinedData xmlns="http://v8.1c.ru/8.3/xcf/predef" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="` + tc.xtype + `" version="2.20"><Item id="synthetic"><Name> Group </Name>` + tc.fields + `</Item></PredefinedData>`
			writeSummarySelectionXML(t, root, rel, xml)
			sel.ObjectType = tc.spelling
			got, data := predefinedJSON(t, root, sel, "ok")
			var want any
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(data["items"], []any{want}) || data["total"] != float64(1) || data["limit"] != float64(50) || data["offset"] != float64(0) {
				t.Fatalf("page %v", data)
			}
			if got.Selection.PredefinedOffset != nil || got.Selection.PredefinedLimit != nil || got.Sources[1].Path != rel || got.Sources[1].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(xml))) {
				t.Fatalf("selection/source %+v", got)
			}
			xml = strings.TrimPrefix(xml, "\xef\xbb\xbf")
			writeSummarySelectionXML(t, root, rel, xml)
			changed, again := predefinedJSON(t, root, sel, "ok")
			if changed.Sources[1].SHA256 == got.Sources[1].SHA256 || !reflect.DeepEqual(data, again) ||
				changed.Sources[1].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(xml))) {
				t.Fatal("unexpected hash or logical content after BOM removal")
			}

		})
	}
}

func TestMetadataPredefinedHierarchyPagesAndTypes(t *testing.T) {
	root, rel, sel := predefinedFixture(t, "ChartsOfCharacteristicTypes", "ChartOfCharacteristicTypes", "Kinds")
	var xml strings.Builder
	xml.WriteString(`<PredefinedData version="2.4"><Item><Name>GroupA</Name><IsFolder>true</IsFolder><Type/><ChildItems><Item><Name>NestedGroup</Name><IsFolder>1</IsFolder><ChildItems>`)
	names := []string{"GroupA", "NestedGroup"}
	for i := 0; i < 503; i++ {
		name := fmt.Sprintf("Item%d", i)
		names = append(names, name)
		fmt.Fprintf(&xml, `<Item><Name>%s</Name><IsFolder>0</IsFolder><Description> inner  text </Description><Type><Type>cfg:CatalogRef.Steps</Type><Type>xs:decimal</Type><TypeSet>cfg:DefinedType.Sample</TypeSet><NumberQualifiers><Digits>8</Digits></NumberQualifiers><StringQualifiers><Length>20</Length></StringQualifiers><DateQualifiers><DateFractions>Date</DateFractions></DateQualifiers></Type></Item>`, name)
	}
	xml.WriteString(`</ChildItems></Item></ChildItems></Item><Item><Name>GroupB</Name><IsFolder>true</IsFolder></Item></PredefinedData>`)
	names = append(names, "GroupB")
	writeSummarySelectionXML(t, root, rel, xml.String())
	_, first := predefinedJSON(t, root, sel, "ok")
	if len(first["items"].([]any)) != 50 || first["total"] != float64(len(names)) {
		t.Fatal("default page", first)
	}
	for _, limit := range []int{1, 50, 500} {
		var actual []string
		for offset := 0; offset < len(names); {
			sel.PredefinedOffset, sel.PredefinedLimit = &offset, &limit
			got, _ := predefinedJSON(t, root, sel, "ok")
			items := *got.Predefined.Items
			for _, item := range items {
				actual = append(actual, item.Name)
				if strings.HasPrefix(item.Name, "Item") && (item.Parent != "NestedGroup" || item.Description != "inner  text" || !reflect.DeepEqual(*item.Types, []string{"cfg:CatalogRef.Steps", "xs:decimal", "cfg:DefinedType.Sample"})) {
					t.Fatal(item)
				}
			}
			offset += len(items)
		}
		if !reflect.DeepEqual(actual, names) {
			t.Fatalf("page size %d order mismatch", limit)
		}
	}
	limit := 500
	sel.PredefinedLimit = &limit
	for _, offset := range []int{len(names), len(names) + 1, 2147483647} {
		sel.PredefinedOffset = &offset
		_, data := predefinedJSON(t, root, sel, "ok")
		if data["total"] != float64(len(names)) || !reflect.DeepEqual(data["items"], []any{}) {
			t.Fatal(data)
		}
	}
}

func TestMetadataPredefinedStatusesRecoveryAndBounds(t *testing.T) {
	root, rel, sel := predefinedFixture(t, "Catalogs", "Catalog", "Steps")
	predefinedJSON(t, root, sel, "missing")
	limit := 1
	sel.PredefinedLimit = &limit
	good := `<PredefinedData><Item><Name>GroupA</Name><IsFolder>true</IsFolder><ChildItems><Item><Name>NestedStep</Name><IsFolder>false</IsFolder></Item></ChildItems></Item><Item><Name>PlainStep</Name><IsFolder>false</IsFolder></Item></PredefinedData>`
	for _, tc := range []struct{ status, xml string }{
		{"ok", `<PredefinedData/>`},
		{"partial", strings.Replace(good, "<IsFolder>false</IsFolder></Item></PredefinedData>", "<IsFolder>maybe</IsFolder></Item></PredefinedData>", 1)},
		{"partial", strings.Replace(good, "<IsFolder>false</IsFolder></Item></PredefinedData>", "<Unknown><X/></Unknown></Item></PredefinedData>", 1)},
		{"unsupported", `<Other/>`},
		{"unsupported", `<PredefinedData xmlns="urn:other"/>`},
		{"unsupported", `<PredefinedData xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="ChartOfAccountsPredefinedItems"/>`},
		{"unsupported", `<PredefinedData><Items><Item/></Items></PredefinedData>`},
		{"unsupported", `<PredefinedData><Item><Name>A</Name><Unknown><ChildItems/></Unknown></Item></PredefinedData>`},
		{"invalid", `<PredefinedData>`},
		{"invalid", `<PredefinedData/>extra`},
		{"invalid", `extra<PredefinedData/>`},
		{"invalid", `<PredefinedData/> <PredefinedData/>`},
		{"invalid", `<!DOCTYPE PredefinedData><PredefinedData/>`},
		{"invalid", `<PredefinedData>text<Item><Name>A</Name></Item></PredefinedData>`},
		{"invalid", `<PredefinedData><Item><Name>A</Name><Name>B</Name></Item></PredefinedData>`},
		{"invalid", `<PredefinedData><Item><Name><X/></Name></Item></PredefinedData>`},
		{"invalid", `<PredefinedData><Item><Name> </Name></Item></PredefinedData>`},
		{"invalid", strings.Replace(good, "PlainStep", "nestedstep", 1)},
		{"invalid", `<PredefinedData><Item><Name>Й</Name></Item><Item><Name>й</Name></Item></PredefinedData>`},
		{"invalid", strings.Repeat("<x>", 66) + strings.Repeat("</x>", 66)},
		{"invalid", "<PredefinedData>" + strings.Repeat("<X/>", 50001) + "</PredefinedData>"},
		{"unavailable", strings.Repeat("x", summaryMaxXML+1)},
	} {
		t.Run(tc.status+fmt.Sprint(len(tc.xml)), func(t *testing.T) {
			writeSummarySelectionXML(t, root, rel, tc.xml)
			got, _ := predefinedJSON(t, root, sel, tc.status)
			if tc.status == "partial" && *got.Predefined.Total != 3 {
				t.Fatal(got.Predefined)
			}
			if tc.xml == "<PredefinedData/>" && (*got.Predefined.Total != 0 || len(*got.Predefined.Items) != 0) {
				t.Fatal(got.Predefined)
			}
			writeSummarySelectionXML(t, root, rel, good)
			recovered, _ := predefinedJSON(t, root, sel, "ok")
			if *recovered.Predefined.Total != 3 || recovered.Sources[1].SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(good))) {
				t.Fatal("recovery")
			}
		})
	}
	path := filepath.Join(root, rel)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	predefinedJSON(t, root, sel, "unavailable")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{filepath.Join(root, "Catalogs/Steps.xml"), filepath.Join(t.TempDir(), "outside.xml")} {
		if err := os.Symlink(target, path); err != nil {
			t.Skip(err)
		}
		predefinedJSON(t, root, sel, "unavailable")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	writeSummarySelectionXML(t, root, rel, good)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err != nil {
		predefinedJSON(t, root, sel, "unavailable")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ReadMetadataSummary(ctx, root, sel); err != context.Canceled {
		t.Fatal(err)
	}

	large := "<PredefinedData><Item><Name>" + strings.Repeat("A", 100000) + "</Name><IsFolder>true</IsFolder><ChildItems>"
	for i := 0; i < 100; i++ {
		large += fmt.Sprintf("<Item><Name>N%d</Name><IsFolder>false</IsFolder></Item>", i)
	}
	large += "</ChildItems></Item></PredefinedData>"
	writeSummarySelectionXML(t, root, rel, large)
	limit = 500
	predefinedJSON(t, root, sel, "unavailable")
	limit = 50
	predefinedJSON(t, root, sel, "ok")
}

func TestMetadataPredefinedPartialTypes(t *testing.T) {
	root, rel, sel := predefinedFixture(t, "ChartsOfCharacteristicTypes", "ChartOfCharacteristicTypes", "Kinds")
	writeSummarySelectionXML(t, root, rel, `<PredefinedData><Item><Name>First</Name><IsFolder>false</IsFolder><Type><Type>xs:dateTime</Type></Type></Item><Item><Name>Known</Name><IsFolder>false</IsFolder><Type><Type>xs:string</Type><StringQualifiers><Unknown/></StringQualifiers><Future/></Type></Item><Item><Name>Unknown</Name><IsFolder>unknown</IsFolder></Item></PredefinedData>`)
	limit, offset := 1, 0
	sel.PredefinedLimit, sel.PredefinedOffset = &limit, &offset
	for _, want := range [][]string{{"xs:dateTime"}, {"xs:string"}, {}} {
		got, data := predefinedJSON(t, root, sel, "partial")
		items := *got.Predefined.Items
		if *got.Predefined.Total != 3 || len(items) != 1 || !reflect.DeepEqual(*items[0].Types, want) {
			t.Fatal(data)
		}
		if offset == 2 {
			if _, ok := data["items"].([]any)[0].(map[string]any)["is_folder"]; ok {
				t.Fatal("unknown group marker appeared in JSON")
			}
		}
		offset++
	}
}

func TestMetadataPredefinedLayoutCollisionAndNoForeignFile(t *testing.T) {
	root := t.TempDir()
	writeSummarySelectionXML(t, root, "Wrapped/Configuration.xml", summarySelectionObjectXML("Configuration", "Fixture"))
	xml := `<PredefinedData><Item><Name>Step</Name><IsFolder>false</IsFolder></Item></PredefinedData>`
	writeSummarySelectionXML(t, root, "Wrapped/Catalogs/Йод.xml", summarySelectionObjectXML("Catalog", "Йод"))
	writeSummarySelectionXML(t, root, "Wrapped/Catalogs/йОД/Ext/predefined.XML", xml)
	sel := MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "йод"}
	got, _ := predefinedJSON(t, root, sel, "ok")
	if !SameName(got.Sources[1].Path, "Wrapped/Catalogs/йОД/Ext/predefined.XML") {
		t.Fatal(got.Sources)
	}
	writeSummarySelectionXML(t, root, "Wrapped/Catalogs/Predefined.xml", summarySelectionObjectXML("Catalog", "Predefined"))
	path := "Wrapped/Catalogs/Predefined/Ext/Predefined.xml"
	writeSummarySelectionXML(t, root, path, xml)
	sel.Name = "Predefined"
	predefinedJSON(t, root, sel, "ok")
	for _, bad := range []string{summarySelectionObjectXML("Catalog", "Predefined"), xml + "extra", "<PredefinedData>"} {
		writeSummarySelectionXML(t, root, path, bad)
		if _, err := ReadMetadataSummary(t.Context(), root, sel); err == nil {
			t.Fatal("accepted ambiguous legacy descriptor")
		}
	}
	writeSummarySelectionXML(t, root, path, xml)
	if err := os.Remove(filepath.Join(root, "Wrapped/Catalogs/Predefined.xml")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMetadataSummary(t.Context(), root, sel); err == nil {
		t.Fatal("auxiliary accepted as descriptor")
	}
	writeSummarySelectionXML(t, root, "Wrapped/Catalog/Old/Ext/Old.xml", summarySelectionObjectXML("Catalog", "Old"))
	writeSummarySelectionXML(t, root, "Wrapped/Catalogs/Old/Ext/Predefined.xml", xml)
	sel.Name = "Old"
	predefinedJSON(t, root, sel, "unsupported")
}

func TestMetadataPredefinedSelectionAndRealOldPath(t *testing.T) {
	sel := MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Steps"}
	for _, tc := range []struct {
		offset, limit int
		kind, typ     string
	}{
		{-1, 1, "object", "Catalog"}, {2147483647, 0, "object", "Catalog"}, {0, 501, "object", "Catalog"}, {0, 1, "configuration", "Catalog"}, {0, 1, "object", "Document"},
	} {
		sel.Kind, sel.ObjectType, sel.PredefinedOffset, sel.PredefinedLimit = tc.kind, tc.typ, &tc.offset, &tc.limit
		if _, err := ReadMetadataSummary(t.Context(), "", sel); err == nil || !strings.Contains(err.Error(), "predefined_") {
			t.Fatal(err)
		}
	}
	got, err := ReadMetadataSummary(t.Context(), nestedRealDumpDir, MetadataSelection{Kind: "object", ObjectType: "ChartOfCalculationTypes", Name: "ВидыРасчета"})
	if err != nil || got.Predefined == nil || got.Predefined.Status != "missing" || len(got.Sources) != 1 {
		t.Fatalf("real source %+v %v", got, err)
	}
}

func TestMetadataPredefinedAmbiguousAdditionalPath(t *testing.T) {
	root, rel, sel := predefinedFixture(t, "Catalogs", "Catalog", "Steps")
	writeSummarySelectionXML(t, root, rel, `<PredefinedData/>`)
	lower := filepath.Join(filepath.Dir(rel), "predefined.xml")
	if _, err := os.Stat(filepath.Join(root, lower)); !os.IsNotExist(err) {
		t.Skip("filesystem does not distinguish case")
	}
	writeSummarySelectionXML(t, root, lower, `<PredefinedData/>`)
	predefinedJSON(t, root, sel, "unavailable")
}

func TestMetadataPredefinedAccountChildrenAreNotGroups(t *testing.T) {
	root, rel, sel := predefinedFixture(t, "ChartsOfAccounts", "ChartOfAccounts", "Accounts")
	writeSummarySelectionXML(t, root, rel, `<PredefinedData><Item><Name>Trade</Name><Code>01   </Code><ChildItems><Item><Name>Receipts</Name><Code>01.1</Code><ExtDimensionTypes><ExtDimensionType>Sample</ExtDimensionType></ExtDimensionTypes></Item></ChildItems></Item></PredefinedData>`)
	got, _ := predefinedJSON(t, root, sel, "ok")
	items := *got.Predefined.Items
	if len(items) != 2 || items[0].Code != "01" || *items[0].IsFolder || *items[1].IsFolder || items[1].Parent != "Trade" {
		t.Fatal(items)
	}
}

func TestMetadataPredefinedNotReadForDescriptorOnly(t *testing.T) {
	root, rel, _ := predefinedFixture(t, "Catalogs", "Catalog", "Steps")
	writeSummarySelectionXML(t, root, rel, "<PredefinedData>")
	confined, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer confined.Close()
	obj, source, err := readSummarySelectedObject(t.Context(), confined, "", "Catalogs", "Catalog", "Steps")
	if err != nil || obj.child("Properties").value("Name") != "Steps" || source.Path != "Catalogs/Steps.xml" || obj.predefined != nil {
		t.Fatalf("descriptor-only read: %s %v", source.Path, err)
	}
}
