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
