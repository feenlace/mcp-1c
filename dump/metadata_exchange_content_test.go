package dump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExchangeContent(t *testing.T) {
	root := t.TempDir()
	put := func(path, data string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><ExchangePlan>Shops</ExchangePlan></ChildObjects></Configuration></MetaDataObject>`)
	put("ExchangePlans/Shops.xml", `<MetaDataObject><ExchangePlan><Properties><Name>Shops</Name></Properties></ExchangePlan></MetaDataObject>`)
	path := "ExchangePlans/Shops/Ext/Content.xml"
	xml := `<ExchangePlanContent xmlns="http://v8.1c.ru/8.3/xcf/extrnprops"><Item><Metadata>Catalog.Goods</Metadata><AutoRecord>Deny</AutoRecord></Item><Item><Metadata>Document.Order</Metadata><AutoRecord>Allow</AutoRecord></Item></ExchangePlanContent>`
	sel := MetadataSelection{Kind: "object", ObjectType: "ExchangePlan", Name: "Shops"}
	read := func(status string) MetadataSummary {
		t.Helper()
		got, err := ReadMetadataSummary(t.Context(), root, sel)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "Shops" || got.ExchangeContent == nil || got.ExchangeContent.Status != status {
			t.Fatalf("got %+v", got)
		}
		return got
	}
	got := read("missing")
	if len(got.Warnings) == 0 {
		t.Fatal("missing warning")
	}
	put(path, xml)
	got = read("ok")
	if *got.ExchangeContent.Total != 2 || len(*got.ExchangeContent.Items) != 2 || (*got.ExchangeContent.Items)[0].Metadata != "Catalog.Goods" || (*got.ExchangeContent.Items)[0].AutoRecord != "Deny" || len(got.Sources) != 2 || got.Sources[1].SHA256 == "" {
		t.Fatalf("got %+v", got)
	}
	offset, limit := 1, 1
	sel.ExchangeContentOffset = &offset
	sel.ExchangeContentLimit = &limit
	got = read("ok")
	if len(*got.ExchangeContent.Items) != 1 || (*got.ExchangeContent.Items)[0].Metadata != "Document.Order" {
		t.Fatalf("page %+v", got.ExchangeContent)
	}
	put(path, `<ExchangePlanContent xmlns="http://v8.1c.ru/8.3/xcf/extrnprops"/>`)
	got = read("ok")
	if *got.ExchangeContent.Total != 0 || len(*got.ExchangeContent.Items) != 0 {
		t.Fatal("empty")
	}
	put(path, `<broken`)
	got = read("invalid")
	if len(got.Warnings) == 0 {
		t.Fatal("invalid warning")
	}
	put(path, strings.Replace(xml, "Deny", "unknown", 1))
	read("invalid")
	if err := os.Remove(filepath.Join(root, path)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(root, path)); err != nil {
		t.Fatal(err)
	}
	read("unavailable")
	if err := os.Remove(filepath.Join(root, path)); err != nil {
		t.Fatal(err)
	}
	put(path, xml)
	read("ok")
}

func TestExchangePlanNamedContent(t *testing.T) {
	root := summaryFixture(t)
	primary := "ExchangePlans/Content.xml"
	sidecar := "ExchangePlans/Content/Ext/Content.xml"
	descriptor := summarySelectionObjectXML("ExchangePlan", "Content")
	content := `<ExchangePlanContent xmlns="http://v8.1c.ru/8.3/xcf/extrnprops"><Item><Metadata>Catalog.Goods</Metadata><AutoRecord>Deny</AutoRecord></Item></ExchangePlanContent>`
	writeSummarySelectionXML(t, root, primary, descriptor)
	writeSummarySelectionXML(t, root, sidecar, content)
	sel := MetadataSelection{Kind: "object", ObjectType: "ExchangePlan", Name: "Content"}
	got, err := ReadMetadataSummary(t.Context(), root, sel)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Content" || len(got.Sources) != 2 || got.Sources[1].Path != sidecar || got.Sources[1].SHA256 == "" || got.ExchangeContent == nil || got.ExchangeContent.Status != "ok" || len(*got.ExchangeContent.Items) != 1 || (*got.ExchangeContent.Items)[0].Metadata != "Catalog.Goods" {
		t.Fatalf("got %+v", got)
	}
	writeSummarySelectionXML(t, root, sidecar, descriptor)
	if _, err := ReadMetadataSummary(t.Context(), root, sel); err == nil {
		t.Fatal("duplicate descriptor accepted")
	}
	if err := os.Remove(filepath.Join(root, primary)); err != nil {
		t.Fatal(err)
	}
	writeSummarySelectionXML(t, root, sidecar, content)
	if _, err := ReadMetadataSummary(t.Context(), root, sel); err == nil {
		t.Fatal("sidecar accepted as descriptor")
	}
}
