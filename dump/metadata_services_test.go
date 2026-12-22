package dump

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func serviceTestObject(t *testing.T, root, kind, name, properties, children string) (MetadataSummary, error) {
	t.Helper()
	resolved, _ := summaryKindOf(kind)
	doc := fmt.Sprintf(`<MetaDataObject><%s><Properties><Name>%s</Name>%s</Properties><ChildObjects>%s</ChildObjects></%s></MetaDataObject>`, kind, name, properties, children, kind)
	writeSummarySelectionXML(t, root, filepath.Join(resolved.folder, name+".xml"), doc)
	got, err := ReadMetadataSummary(t.Context(), root, MetadataSelection{Kind: "object", ObjectType: kind, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return got, err
}

func TestMetadataSummaryServiceChildren(t *testing.T) {
	root := summaryFixture(t)
	httpChildren := `<URLTemplate><Properties><Name>Item</Name><Template>/goods/{ID}</Template></Properties><ChildObjects><Method><Properties><Name>GET</Name><HTTPMethod>GET</HTTPMethod><Handler>GetPrice</Handler></Properties></Method><Method><Properties><Name>POST</Name><HTTPMethod>POST</HTTPMethod><Handler>SetPrice</Handler></Properties></Method></ChildObjects></URLTemplate><URLTemplate><Properties><Name>Other</Name><Template>/other</Template></Properties><ChildObjects/></URLTemplate>`
	got, _ := serviceTestObject(t, root, "HTTPService", "Prices", `<RootURL>prices</RootURL>`, httpChildren)
	want := []MetadataURLTemplate{{Name: "Item", Template: "/goods/{ID}", Methods: []MetadataHTTPMethod{{"GET", "GET", "GetPrice"}, {"POST", "POST", "SetPrice"}}}, {Name: "Other", Template: "/other", Methods: []MetadataHTTPMethod{}}}
	if !reflect.DeepEqual(got.URLTemplates, want) || len(got.Warnings) != 0 || len(got.Sources) != 1 || got.Properties[0].Value != "prices" {
		t.Fatalf("http %+v", got)
	}
	ops := `<Operation><Properties><Name>GetBalance</Name><ProcedureName>GetGoodsBalance</ProcedureName></Properties></Operation><Operation><Properties><Name>Other</Name><ProcedureName>DoOther</ProcedureName></Properties></Operation>`
	got, _ = serviceTestObject(t, root, "WebService", "Stock", `<Namespace>urn:stock</Namespace>`, ops)
	if !reflect.DeepEqual(got.Operations, []MetadataOperation{{"GetBalance", "GetGoodsBalance"}, {"Other", "DoOther"}}) || len(got.Warnings) != 0 || got.Properties[0].Value != "urn:stock" {
		t.Fatalf("web %+v", got)
	}
	partial := `<URLTemplate><Properties><Name>Item</Name><Template>/x</Template></Properties><ChildObjects><Method><Properties><Name>GET</Name><HTTPMethod>GET</HTTPMethod></Properties></Method><Future/></ChildObjects></URLTemplate><Future/>`
	got, _ = serviceTestObject(t, root, "HTTPService", "Partial", "", partial)
	if len(got.URLTemplates) != 1 || got.URLTemplates[0].Methods[0].Handler != "" || !strings.Contains(strings.Join(got.Warnings, "|"), "Handler") || !strings.Contains(strings.Join(got.Warnings, "|"), "Future") {
		t.Fatalf("partial %+v", got)
	}
	got, _ = serviceTestObject(t, root, "WebService", "PartialWeb", "", `<Operation><Properties><Name>One</Name></Properties><ChildObjects><Parameter/></ChildObjects></Operation>`)
	if len(got.Operations) != 1 || !strings.Contains(strings.Join(got.Warnings, "|"), "ProcedureName") || !strings.Contains(strings.Join(got.Warnings, "|"), "Parameter") {
		t.Fatalf("partial web %+v", got)
	}
}
