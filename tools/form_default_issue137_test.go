package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormFromDump_DefaultSelection(t *testing.T) {
	for _, tc := range []struct{ name, properties, explicit, want string }{
		{"object first", `<DefaultObjectForm>Catalog.Goods.Form.Z</DefaultObjectForm><DefaultListForm>Catalog.Goods.Form.B</DefaultListForm>`, "", "Z"},
		{"missing object uses list", `<DefaultObjectForm>Catalog.Goods.Form.Missing</DefaultObjectForm><DefaultListForm>Catalog.Goods.Form.B</DefaultListForm>`, "", "B"},
		{"choice", `<DefaultChoiceForm>Catalog.Goods.Form.Z</DefaultChoiceForm>`, "", "Z"},
		{"default", `<DefaultForm>Catalog.Goods.Form.Z</DefaultForm>`, "", "Z"},
		{"explicit", `<DefaultObjectForm>Catalog.Goods.Form.Z</DefaultObjectForm>`, "B", "B"},
		{"missing defaults", `<DefaultForm>Catalog.Goods.Form.Missing</DefaultForm>`, "", "A"},
		{"empty defaults", ``, "", "A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"A", "B", "Z"} {
				writeDumpForm(t, dir, "Catalogs", "Goods", name, `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"><Events><Event name="OnOpen">Handler</Event></Events></Form>`)
			}
			xml := `<MetaDataObject><Catalog><Properties><Name>Goods</Name>` + tc.properties + `</Properties></Catalog></MetaDataObject>`
			if err := os.WriteFile(filepath.Join(dir, "Catalogs", "Goods.xml"), []byte(xml), 0600); err != nil {
				t.Fatal(err)
			}
			form, _, _, err := formFromDump(dir, "Catalog", "Goods", tc.explicit)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.EqualFold(form.Name, tc.want) {
				t.Fatalf("got %q, want %q", form.Name, tc.want)
			}
		})
	}
}

func TestFormFromDump_DefaultSources(t *testing.T) {
	for _, tc := range []struct{ kind, dir, property string }{
		{"DataProcessor", "DataProcessors", "DefaultForm"},
		{"DocumentJournal", "DocumentJournals", "DefaultListForm"},
		{"InformationRegister", "InformationRegisters", "DefaultListForm"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			root := t.TempDir()
			for _, name := range []string{"A", "Z"} {
				writeDumpForm(t, root, tc.dir, "Demo", name, `<Form/>`)
			}
			xml := `<MetaDataObject><` + tc.kind + `><Properties><Name>Demo</Name><` + tc.property + `>` + tc.kind + `.Demo.Form.Z</` + tc.property + `></Properties></` + tc.kind + `></MetaDataObject>`
			if err := os.WriteFile(filepath.Join(root, tc.dir, "Demo.xml"), []byte(xml), 0600); err != nil {
				t.Fatal(err)
			}
			got, read, _, err := formFromDump(root, tc.kind, "Demo", "")
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != "Z" || read.defaultFormProperty != tc.property || len(read.otherForms) != 1 || read.otherForms[0] != "A" {
				t.Fatalf("got %s, %+v", got.Name, read)
			}
		})
	}
}

func TestFormFromDump_DefaultUsesSelectedExtension(t *testing.T) {
	root := t.TempDir()
	writeExtensionFormFixture(t, root, "Addon", "Demo", "Element")
	ext := filepath.Join(root, "Расширения", "Addon")
	writeDumpForm(t, ext, "DataProcessors", "Demo", "A", `<Form/>`)
	xml := `<MetaDataObject><DataProcessor><Properties><Name>Demo</Name><DefaultForm>DataProcessor.Demo.Form.Форма</DefaultForm></Properties></DataProcessor></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(ext, "DataProcessors", "Demo.xml"), []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	got, read, _, err := formFromDump(root, "DataProcessor", "Demo", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Форма" || read.defaultFormProperty != "DefaultForm" {
		t.Fatalf("got %s, %+v", got.Name, read)
	}
}

func TestFormFromDump_InvalidMetadataFallsBack(t *testing.T) {
	for _, xml := range []string{
		`<MetaDataObject><Catalog><Properties><Name>Other</Name><DefaultForm>Catalog.Goods.Form.Z</DefaultForm></Properties></Catalog></MetaDataObject>`,
		`<MetaDataObject><Catalog><Properties><Name>Goods</Name><DefaultForm>Catalog.Other.Form.Z</DefaultForm></Properties></Catalog></MetaDataObject>`,
		`<MetaDataObject><Catalog><Properties><Name>Goods</Name><DefaultForm>Catalog.Goods.Form.Z</DefaultForm>`,
	} {
		root := t.TempDir()
		for _, name := range []string{"A", "Z"} {
			writeDumpForm(t, root, "Catalogs", "Goods", name, `<Form/>`)
		}
		if err := os.WriteFile(filepath.Join(root, "Catalogs", "Goods.xml"), []byte(xml), 0600); err != nil {
			t.Fatal(err)
		}
		got, read, _, err := formFromDump(root, "Catalog", "Goods", "")
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "A" || read.defaultFormProperty != "" {
			t.Fatalf("got %s, %+v", got.Name, read)
		}
	}
}

func TestFormFromDump_DefaultNormalizedNames(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"A", "ФормаЙ"} {
		writeDumpForm(t, root, "Catalogs", "ТоварЙ", name, `<Form/>`)
	}
	xml := `<MetaDataObject><Catalog><Properties><Name>ТоварЙ</Name><DefaultObjectForm>Catalog.ТоварЙ.Form.ФормаЙ</DefaultObjectForm></Properties></Catalog></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(root, "Catalogs", "ТоварЙ.xml"), []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	got, read, _, err := formFromDump(root, "Справочники", "товарИ\u0306", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "ФормаЙ" || read.defaultFormProperty != "DefaultObjectForm" {
		t.Fatalf("got %s, %+v", got.Name, read)
	}
}

func TestFormFromDump_DefaultMetadataSymlinkFallsBack(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"A", "Z"} {
		writeDumpForm(t, root, "Catalogs", "Goods", name, `<Form/>`)
	}
	outside := filepath.Join(t.TempDir(), "Goods.xml")
	xml := `<MetaDataObject><Catalog><Properties><Name>Goods</Name><DefaultForm>Catalog.Goods.Form.Z</DefaultForm></Properties></Catalog></MetaDataObject>`
	if err := os.WriteFile(outside, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "Catalogs", "Goods.xml")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got, read, _, err := formFromDump(root, "Catalog", "Goods", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "A" || read.defaultFormProperty != "" {
		t.Fatalf("got %s, %+v", got.Name, read)
	}
}
