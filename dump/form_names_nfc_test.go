package dump

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFindFormFiles_FormNamesAreComposed pins the names FindFormFiles reports for
// forms whose directory is listed decomposed, as a dump unpacked on macOS lists
// it. The caller compares form_name with these names, and form_name arrives
// composed: reported as listed, the form was "not found" beside an "available"
// name that reads exactly the same. The path keeps the spelling on disk, and of
// two spellings of one name the composed one is the form reported, whichever of
// the two the listing puts first: a decomposed short I sorts before the
// composed letter, a decomposed capital IO after it.
func TestFindFormFiles_FormNamesAreComposed(t *testing.T) {
	const form = `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`
	formPath := func(dumpDir, name string) string {
		return filepath.Join(dumpDir, "Catalogs", "X", "Forms", name, "Ext", "Form.xml")
	}
	for _, tc := range []struct{ name, composed, decomposed string }{
		{"short I", "Форма" + langNameNFC, "Форма" + langNameNFD},
		{"capital IO", "\u0401лка", "\u0415\u0308лка"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeFile(t, formPath(dumpDir, tc.decomposed), form)
			forms, err := FindFormFiles(dumpDir, "Catalog", "X")
			if err != nil {
				t.Fatal(err)
			}
			if got, want := forms[tc.composed], formPath(dumpDir, tc.decomposed); got != want || len(forms) != 1 {
				t.Errorf("forms = %v, want the composed name alone, at %q", forms, want)
			}

			writeFile(t, formPath(dumpDir, tc.composed), form)
			entries, err := os.ReadDir(filepath.Join(dumpDir, "Catalogs", "X", "Forms"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 2 {
				t.Skip("this filesystem keeps one directory for both normal forms of a name")
			}
			forms, err = FindFormFiles(dumpDir, "Catalog", "X")
			if err != nil {
				t.Fatal(err)
			}
			if got, want := forms[tc.composed], formPath(dumpDir, tc.composed); got != want || len(forms) != 1 {
				t.Errorf("with both spellings on disk forms = %v, want the composed one alone, at %q", forms, want)
			}
		})
	}
}

// TestFindFormFiles_ObjectDirectoryInEitherNormalForm pins the object's own
// directory against object_name: a dump unpacked on macOS lists it decomposed
// while the name arrives composed, and on a filesystem that tells the two apart
// the object had no forms. The path keeps the spelling on disk; a common form
// stays keyed by object_name as given.
func TestFindFormFiles_ObjectDirectoryInEitherNormalForm(t *testing.T) {
	const form = `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`
	for _, tc := range []struct{ kind, onDisk, asked string }{
		{"Catalog", langNameNFD, langNameNFC},
		{"Catalog", langNameNFC, langNameNFD},
		{"CommonForm", langNameNFD, langNameNFC},
		{"CommonForm", langNameNFC, langNameNFD},
	} {
		dumpDir := t.TempDir()
		rel, key := filepath.Join("Catalogs", tc.onDisk, "Forms", "F", "Ext", "Form.xml"), "F"
		if tc.kind == "CommonForm" {
			rel, key = filepath.Join("CommonForms", tc.onDisk, "Ext", "Form.xml"), tc.asked
		}
		writeFile(t, filepath.Join(dumpDir, rel), form)
		forms, err := FindFormFiles(dumpDir, tc.kind, tc.asked)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := forms[key], filepath.Join(dumpDir, rel); got != want || len(forms) != 1 {
			t.Errorf("%s %+q on disk, asked %+q: forms = %v, want %q at %q", tc.kind, tc.onDisk, tc.asked, forms, key, want)
		}
	}
}
