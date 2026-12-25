package dump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMetadataSubsystemPage(t *testing.T) {
	root := summaryFixture(t)
	body := `<MetaDataObject><Subsystem><Properties><Name>Main</Name><Content><Item>Catalog.Z</Item><Item>Catalog.A</Item><Item>Catalog.A</Item></Content></Properties></Subsystem></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(root, "Subsystems", "Main.xml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	base := MetadataSelection{Kind: "subsystem", Name: "Main"}
	full, err := ReadMetadataSummary(t.Context(), root, base)
	if err != nil || len(full.Content) != 3 || full.SubsystemContentTotal != nil {
		t.Fatalf("full: %+v %v", full, err)
	}
	n := 1
	limit := 1
	base.SubsystemContentOffset = &n
	base.SubsystemContentLimit = &limit
	page, err := ReadMetadataSummary(t.Context(), root, base)
	if err != nil || *page.SubsystemContentTotal != 3 || *page.SubsystemContentOffset != 1 || *page.SubsystemContentLimit != 1 || strings.Join(page.Content, ",") != "Справочник.A" {
		t.Fatalf("page: %+v %v", page, err)
	}
	n = 100
	page, err = ReadMetadataSummary(t.Context(), root, base)
	if err != nil || len(page.Content) != 0 || *page.SubsystemContentTotal != 3 {
		t.Fatalf("past end: %+v %v", page, err)
	}
	base.Kind, base.ObjectType = "object", "Subsystems"
	if _, err = ReadMetadataSummary(t.Context(), root, base); err != nil {
		t.Fatalf("object subsystem alias: %v", err)
	}
	base.ObjectType = "Catalog"
	if _, err = ReadMetadataSummary(t.Context(), root, base); err == nil {
		t.Fatal("page accepted for object")
	}
}
