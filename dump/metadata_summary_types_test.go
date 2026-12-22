package dump

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// TestMetadataSummaryReturnsTheTypeWhateverTheKind: the type an object is
// declared with is returned for every kind objectTypeToDumpDir holds, as it is
// for a constant. A chart of characteristic types declares the types of its
// values the same way.
func TestMetadataSummaryReturnsTheTypeWhateverTheKind(t *testing.T) {
	root := t.TempDir()
	write := func(rel, data string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	object := func(kind, name, typ string) string {
		return `<MetaDataObject xmlns:v8="http://v8.1c.ru/8.1/data/core"><` + kind + `><Properties><Name>` + name + `</Name><Type>` + typ + `</Type></Properties><ChildObjects/></` + kind + `></MetaDataObject>`
	}
	write("Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects/></Configuration></MetaDataObject>`)

	kinds := make([]string, 0, len(objectTypeToDumpDir))
	for kind := range objectTypeToDumpDir {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	if len(kinds) < 2 {
		t.Fatalf("objectTypeToDumpDir holds %d kinds", len(kinds))
	}
	write("ExchangePlans/Typed/Ext/Content.xml", `<ExchangePlanContent xmlns="http://v8.1c.ru/8.3/xcf/extrnprops"/>`)
	ctx := context.Background()
	for _, kind := range kinds {
		write(filepath.Join(objectTypeToDumpDir[kind], "Typed.xml"), object(kind, "Typed", `<v8:Type>cfg:CatalogRef.Currencies</v8:Type><v8:TypeSet>cfg:DefinedType.Money</v8:TypeSet>`))
		got, err := ReadMetadataSummary(ctx, root, MetadataSelection{Kind: "object", ObjectType: kind, Name: "Typed"})
		if err != nil {
			t.Errorf("%s: %v", kind, err)
			continue
		}
		if want := []string{"cfg:CatalogRef.Currencies", "cfg:DefinedType.Money"}; !reflect.DeepEqual(got.Types, want) || len(got.Warnings) != 0 {
			t.Errorf("%s: types = %v, warnings = %v, want %v and no warning", kind, got.Types, got.Warnings, want)
		}
		for _, p := range got.Properties {
			if p.Name == "Type" {
				t.Errorf("%s: the Type is returned as types and as the property %v too", kind, p)
			}
		}
	}

	// A Type that holds no type is still reported, not passed over in silence.
	write("Catalogs/Untyped.xml", object("Catalog", "Untyped", `<v8:NumberQualifiers><v8:Digits>10</v8:Digits></v8:NumberQualifiers>`))
	got, err := ReadMetadataSummary(ctx, root, MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Untyped"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"unsupported complex property: Type"}; len(got.Types) != 0 || !reflect.DeepEqual(got.Warnings, want) {
		t.Errorf("a Type without a type: types = %v, warnings = %v, want none and %v", got.Types, got.Warnings, want)
	}

	// A Type written as plain text stays a property: the kind of a style item is
	// written so, Color or Font.
	write("Catalogs/Plain.xml", `<MetaDataObject><Catalog><Properties><Name>Plain</Name><Type>Color</Type></Properties><ChildObjects/></Catalog></MetaDataObject>`)
	got, err = ReadMetadataSummary(ctx, root, MetadataSelection{Kind: "object", ObjectType: "Catalog", Name: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []MetadataProperty{{"Type", "Color"}}; !reflect.DeepEqual(got.Properties, want) || len(got.Types) != 0 || len(got.Warnings) != 0 {
		t.Errorf("a Type of plain text: properties = %v, types = %v, warnings = %v, want %v alone", got.Properties, got.Types, got.Warnings, want)
	}
}
