package dump

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestMetadataSummarySubsystemUnicodeSources(t *testing.T) {
	const top, topNFD = "Район", "Раи\u0306он"
	const parent, parentNFD = "Семей", "Семеи\u0306"
	const child, childNFD = "Край", "Краи\u0306"
	write := func(t *testing.T, root, rel, xml string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
			t.Fatal(err)
		}
	}
	xml := func(name, children string) string {
		return "<Subsystem><Properties><Name>" + name + "</Name></Properties><ChildObjects>" + children + "</ChildObjects></Subsystem>"
	}
	selectSource := func(t *testing.T, root, rel, body, name, fullName string) {
		t.Helper()
		for _, kind := range []string{"subsystem", "object"} {
			for _, input := range []string{name, fullName} {
				got, err := ReadMetadataSummary(context.Background(), root,
					MetadataSelection{Kind: kind, ObjectType: "Subsystem", Name: input})
				wantSHA := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
				if err != nil || len(got.Sources) != 1 || got.Sources[0].Path != filepath.ToSlash(rel) || got.Sources[0].SHA256 != wantSHA {
					t.Errorf("%s %q: source %+v, error %v; want %q and %s", kind, input, got.Sources, err, rel, wantSHA)
				}
			}
		}
	}
	for _, names := range []struct {
		label, xmlStem, dirStem string
	}{
		{label: "NFC parent XML, NFD directory", xmlStem: parent, dirStem: parentNFD},
		{label: "NFD parent XML, NFC directory", xmlStem: parentNFD, dirStem: parent},
	} {
		t.Run(names.label, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "Configuration.xml", "<MetaDataObject><Configuration><Properties><Name>UnicodeFixture</Name></Properties></Configuration></MetaDataObject>")
			topRel := filepath.Join("Subsystems", topNFD+".xml")
			topXML := "<MetaDataObject>" + xml(top, "") + "</MetaDataObject>"
			write(t, root, topRel, topXML)
			childRel := filepath.Join("Subsystems", names.dirStem, "Subsystems", childNFD+".xml")
			childXML := "<MetaDataObject>" + xml(child, "") + "</MetaDataObject>"
			write(t, root, filepath.Join("Subsystems", names.xmlStem+".xml"), "<MetaDataObject>"+xml(parent, "")+"</MetaDataObject>")
			write(t, root, childRel, childXML)
			selectSource(t, root, topRel, topXML, top, "Подсистема."+top)
			selectSource(t, root, childRel, childXML, child, "Подсистема."+parent+"."+child)
		})
	}
	t.Run("legacy and decomposed XML", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "Configuration.xml", "<MetaDataObject><Configuration><Properties><Name>UnicodeFixture</Name></Properties></Configuration></MetaDataObject>")
		rel := filepath.Join("Subsystems", parentNFD, "Ext", "Subsystem.xml")
		body := "<MetaDataObject>" + xml(parent, xml(childNFD, "")) + "</MetaDataObject>"
		write(t, root, rel, body)
		selectSource(t, root, rel, body, childNFD, "Подсистема."+parent+"."+childNFD)
		_, err := ReadMetadataSummary(context.Background(), root, MetadataSelection{Kind: "subsystem", Name: strings.ToLower(child)})
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Errorf("selection should retain exact case, got %v", err)
		}
	})
	t.Run("separate aliases are ambiguous", func(t *testing.T) {
		root := t.TempDir()
		write(t, root, "Configuration.xml", "<MetaDataObject><Configuration><Properties><Name>UnicodeFixture</Name></Properties></Configuration></MetaDataObject>")
		rel := filepath.Join("Subsystems", topNFD+".xml")
		alternate := filepath.Join("Subsystems", top+".xml")
		body := "<MetaDataObject>" + xml(top, "") + "</MetaDataObject>"
		write(t, root, rel, body)
		if _, err := os.Lstat(filepath.Join(root, alternate)); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				t.Fatal(err)
			}
			t.Skip("filesystem treats the aliases as one entry")
		}
		// The second alias has a different XML identity. Tree matching alone sees only one Район.
		write(t, root, alternate, "<MetaDataObject>"+xml("Другой", "")+"</MetaDataObject>")
		_, err := ReadMetadataSummary(context.Background(), root, MetadataSelection{Kind: "subsystem", Name: top})
		if err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Errorf("both physical aliases must make the chosen source ambiguous, got %v", err)
		}
		if err := os.Remove(filepath.Join(root, alternate)); err != nil {
			t.Fatal(err)
		}
		selectSource(t, root, rel, body, top, "Подсистема."+top)
	})
}
