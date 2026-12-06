package dump

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestMetadataSummarySelectsANameTypedDecomposed: an object and a subsystem are
// selected by a name typed with a decomposed «й» (U+0438 U+0306) as by the
// composed name the dump spells them with.
func TestMetadataSummarySelectsANameTypedDecomposed(t *testing.T) {
	const (
		composed   = "\u0412\u0438\u0434\u044b\u041e\u043f\u043b\u0430\u0442\u041e\u0440\u0433\u0430\u043d\u0438\u0437\u0430\u0446\u0438\u0439" // ВидыОплатОрганизаций
		decomposed = "\u0412\u0438\u0434\u044b\u041e\u043f\u043b\u0430\u0442\u041e\u0440\u0433\u0430\u043d\u0438\u0437\u0430\u0446\u0438\u0438\u0306"
	)
	if composed == decomposed {
		t.Fatal("the two forms of the name are the same string")
	}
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
	write("Configuration.xml", "<MetaDataObject><Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects><Catalog>"+composed+"</Catalog><Subsystem>"+composed+"</Subsystem></ChildObjects></Configuration></MetaDataObject>")
	for dir, element := range map[string]string{"Catalogs": "Catalog", "Subsystems": "Subsystem"} {
		write(filepath.Join(dir, composed+".xml"), "<MetaDataObject><"+element+"><Properties><Name>"+composed+"</Name></Properties><ChildObjects/></"+element+"></MetaDataObject>")
	}
	ctx := context.Background()
	for _, sel := range []MetadataSelection{
		{Kind: "object", ObjectType: "Catalog", Name: decomposed},
		{Kind: "subsystem", Name: decomposed},
		{Kind: "subsystem", Name: "Подсистема." + decomposed},
	} {
		got, err := ReadMetadataSummary(ctx, root, sel)
		if err != nil {
			t.Errorf("%s %+q: the name typed decomposed is refused: %v", sel.Kind, sel.Name, err)
			continue
		}
		if got.Name != composed {
			t.Errorf("%s %+q: read %q, want %q", sel.Kind, sel.Name, got.Name, composed)
		}
	}
}
