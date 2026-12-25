package dump

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const commonContentXML = `<Content>` +
	`<xr:Item><xr:Metadata>Catalog.Shelves</xr:Metadata><xr:Use>Use</xr:Use><xr:ConditionalSeparation/></xr:Item>` +
	`<xr:Item><xr:Metadata>Document.Приёмка</xr:Metadata><xr:Use>DontUse</xr:Use><xr:ConditionalSeparation>Constant.SplitShelves</xr:ConditionalSeparation></xr:Item>` +
	`<xr:Item><xr:Metadata>Catalog.Bins</xr:Metadata><xr:Use>Auto</xr:Use><xr:ConditionalSeparation/></xr:Item>` +
	`</Content><AutoUse>Use</AutoUse>`

var commonContentItems = []MetadataCommonContentItem{
	{Metadata: "Catalog.Shelves", Use: "Use"},
	{Metadata: "Document.Приёмка", Use: "DontUse", ConditionalSeparation: "Constant.SplitShelves"},
	{Metadata: "Catalog.Bins", Use: "Auto"}, // as in the XML: AutoUse stays in properties
}

func checkCommonContent(t *testing.T, label string, got MetadataSummary, status string, total int, items []MetadataCommonContentItem) {
	t.Helper()
	content := got.CommonContent
	if content == nil || content.Status != status || content.Total == nil || *content.Total != total || content.Items == nil || !reflect.DeepEqual(*content.Items, items) {
		t.Errorf("%s: common content %+v, warnings %v", label, content, got.Warnings)
	}
}

// TestMetadataSummaryCommonContent pins that every object of a common attribute is
// listed with its use, in the order of the XML, for every accepted spelling of the kind
// and any case of the name, in a configuration and in an extension.
func TestMetadataSummaryCommonContent(t *testing.T) {
	for _, belonging := range []string{"", "<ObjectBelonging>Adopted</ObjectBelonging>"} {
		root := t.TempDir()
		writeSummarySelectionXML(t, root, "Configuration.xml", strings.Replace(eventConfigXML(`<CommonAttribute>Метка</CommonAttribute>`),
			"<Properties>", "<Properties>"+belonging, 1))
		issue79Object(t, root, "CommonAttribute", "Метка", belonging+commonContentXML, "")
		for _, objectType := range []string{"CommonAttribute", "commonattributes", "ОбщийРеквизит", "общиереквизиты"} {
			for _, name := range []string{"Метка", "МЕТКА"} {
				label := belonging + objectType + " " + name
				got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: objectType, Name: name})
				if err != nil {
					t.Errorf("%s: %v", label, err)
					continue
				}
				checkCommonContent(t, label, got, "ok", 3, commonContentItems)
				if len(got.Warnings) != 0 || len(got.ReferenceLists) != 0 {
					t.Errorf("%s: warnings %v, reference lists %v", label, got.Warnings, got.ReferenceLists)
				}
				if last := got.Properties[len(got.Properties)-1]; last != (MetadataProperty{"AutoUse", "Use"}) {
					t.Errorf("%s: properties %v", label, got.Properties)
				}
			}
		}
		if _, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "CommonAttribute", Name: "Absent"}); !errors.Is(err, errMetadataMatch) {
			t.Errorf("missing object error = %v", err)
		}
	}
}

func TestMetadataSummaryCommonContentPages(t *testing.T) {
	root := summaryFixture(t)
	var xml strings.Builder
	var all []MetadataCommonContentItem
	for i := range 120 {
		name := fmt.Sprintf("Catalog.Part%d", i)
		xml.WriteString("<xr:Item><xr:Metadata>" + name + "</xr:Metadata><xr:Use>Use</xr:Use><xr:ConditionalSeparation/></xr:Item>")
		all = append(all, MetadataCommonContentItem{Metadata: name, Use: "Use"})
	}
	issue79Object(t, root, "CommonAttribute", "Area", "<Content>"+xml.String()+"</Content>", "")
	sel := MetadataSelection{Kind: "object", ObjectType: "CommonAttribute", Name: "Area"}
	page := func(offset, limit *int) MetadataSummary {
		t.Helper()
		sel.CommonContentOffset, sel.CommonContentLimit = offset, limit
		got, err := ReadMetadataSummary(t.Context(), root, sel)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	number := func(n int) *int { return &n }
	checkCommonContent(t, "default page", page(nil, nil), "ok", 120, all[:50])
	checkCommonContent(t, "last page", page(number(100), nil), "ok", 120, all[100:])
	checkCommonContent(t, "whole list", page(nil, number(500)), "ok", 120, all)
	checkCommonContent(t, "past the end", page(number(120), number(1)), "ok", 120, []MetadataCommonContentItem{})

	for _, bad := range []MetadataSelection{
		{Kind: "object", ObjectType: "CommonAttribute", Name: "Area", CommonContentOffset: number(-1)},
		{Kind: "object", ObjectType: "CommonAttribute", Name: "Area", CommonContentLimit: number(0)},
		{Kind: "object", ObjectType: "CommonAttribute", Name: "Area", CommonContentLimit: number(501)},
		{Kind: "object", ObjectType: "Catalog", Name: "Items", CommonContentLimit: number(1)},
		{Kind: "configuration", CommonContentOffset: number(0)},
	} {
		if _, err := ReadMetadataSummary(t.Context(), root, bad); err == nil || !strings.Contains(err.Error(), "common_content_") {
			t.Errorf("%+v: error %v", bad, err)
		}
	}
}

// TestMetadataSummaryCommonContentEdges pins that an empty composition is a complete
// answer, that anything unread is reported beside the items that were read, and that
// Content of the other kinds is still a reference list.
func TestMetadataSummaryCommonContentEdges(t *testing.T) {
	const known = `<xr:Item><xr:Metadata>Catalog.Shelves</xr:Metadata><xr:Use>Use</xr:Use><xr:ConditionalSeparation/></xr:Item>`
	shelves := []MetadataCommonContentItem{{Metadata: "Catalog.Shelves", Use: "Use"}}
	root := summaryFixture(t)
	read := func(t *testing.T, content string) MetadataSummary {
		t.Helper()
		issue79Object(t, root, "CommonAttribute", "Edge", content, "")
		got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: "CommonAttribute", Name: "Edge"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read(t, `<Content/>`)
	checkCommonContent(t, "empty", got, "ok", 0, []MetadataCommonContentItem{})
	if len(got.Warnings) != 0 {
		t.Errorf("empty: warnings %v", got.Warnings)
	}
	if got := read(t, ""); got.CommonContent != nil || len(got.Warnings) != 0 {
		t.Errorf("absent: %+v", got)
	}
	warning := []string{"unsupported complex property: Content"}
	for _, tc := range []struct {
		label, xml string
		items      []MetadataCommonContentItem
	}{
		{"unknown node", known + `<xr:Future>value</xr:Future>`, shelves},
		{"unknown field", strings.Replace(known, `</xr:Item>`, `<xr:Future>value</xr:Future></xr:Item>`, 1), shelves},
		{"item without object", known + `<xr:Item><xr:Use>Use</xr:Use></xr:Item>`, shelves},
		{"item without use", `<xr:Item><xr:Metadata>Catalog.Shelves</xr:Metadata></xr:Item>`, []MetadataCommonContentItem{{Metadata: "Catalog.Shelves"}}},
		{"repeated field", strings.Replace(known, `</xr:Item>`, `<xr:Metadata>Catalog.Crates</xr:Metadata></xr:Item>`, 1), shelves},
		{"text in content", known + `text`, shelves},
		{"text in item", strings.Replace(known, `</xr:Item>`, `text</xr:Item>`, 1), shelves},
		{"nested separation", strings.Replace(known, `<xr:ConditionalSeparation/>`, `<xr:ConditionalSeparation><xr:Future/></xr:ConditionalSeparation>`, 1), shelves},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got := read(t, "<Content>"+tc.xml+"</Content>")
			checkCommonContent(t, tc.label, got, "partial", 1, tc.items)
			if !reflect.DeepEqual(got.Warnings, warning) {
				t.Errorf("warnings %v", got.Warnings)
			}
		})
	}
	got = read(t, `<Content><xr:Future>value</xr:Future></Content>`)
	if got.CommonContent == nil || got.CommonContent.Status != "unsupported" || got.CommonContent.Total != nil || got.CommonContent.Items != nil || !reflect.DeepEqual(got.Warnings, warning) {
		t.Errorf("unknown only: %+v, warnings %v", got.CommonContent, got.Warnings)
	}
	option, raw := issue79Object(t, root, "FunctionalOption", "Racks", `<Content><xr:Object>Catalog.Shelves</xr:Object></Content>`, "")
	if _, present := raw["common_content"]; present || !reflect.DeepEqual(option.ReferenceLists, map[string][]string{"Content": {"Catalog.Shelves"}}) {
		t.Errorf("functional option: %+v", option)
	}
}
