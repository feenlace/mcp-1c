package dump

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sameFile reports whether got and want are paths of one file. The path
// FindFormFiles returns is the one the file was opened by, and a filesystem
// that does not tell spellings apart (macOS, or Windows for case) opens the
// spelling of the request; comparing the strings would test the filesystem.
func sameFile(t *testing.T, got, want string) bool {
	t.Helper()
	if got == "" {
		return false
	}
	g, err := os.Stat(got)
	if err != nil {
		return false
	}
	w, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(g, w)
}

// TestFindFormFiles_OneKeyPerFormName pins the names FindFormFiles reports for
// object forms: each form under its name as the directory lists it, as on main,
// and one key per name SameName finds equal. A dump unpacked on macOS lists a
// name with a short I or an IO decomposed; of two spellings of one name on disk
// the composed one is the form, whichever the listing puts first: a decomposed
// short I sorts before the composed letter, a decomposed capital IO after it.
func TestFindFormFiles_OneKeyPerFormName(t *testing.T) {
	const form = `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`
	formPath := func(dumpDir, name string) string {
		return filepath.Join(dumpDir, "Catalogs", "X", "Forms", name, "Ext", "Form.xml")
	}
	for _, tc := range []struct{ name, composed, other string }{
		{"short I", "Форма" + langNameNFC, "Форма" + langNameNFD},
		{"capital IO", "\u0401лка", "\u0415\u0308лка"},
		{"case", "ФормаЭлемента", "формаэлемента"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeFile(t, formPath(dumpDir, tc.other), form)
			forms, err := FindFormFiles(dumpDir, "Catalog", "X")
			if err != nil {
				t.Fatal(err)
			}
			if got := forms[tc.other]; len(forms) != 1 || !sameFile(t, got, formPath(dumpDir, tc.other)) {
				t.Errorf("forms = %v, want %+q alone, as listed", forms, tc.other)
			}

			writeFile(t, formPath(dumpDir, tc.composed), form)
			entries, err := os.ReadDir(filepath.Join(dumpDir, "Catalogs", "X", "Forms"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 2 {
				t.Skip("this filesystem keeps one directory for both spellings of a name")
			}
			forms, err = FindFormFiles(dumpDir, "Catalog", "X")
			if err != nil {
				t.Fatal(err)
			}
			if strings.ToLower(tc.composed) == tc.other {
				// Both spellings are composed: the first in listing order is the form.
				if len(forms) != 1 {
					t.Errorf("with both spellings on disk forms = %v, want one", forms)
				}
				return
			}
			if got := forms[tc.composed]; len(forms) != 1 || got != formPath(dumpDir, tc.composed) {
				t.Errorf("with both spellings on disk forms = %v, want the composed one alone", forms)
			}
		})
	}
}

// TestFindFormFiles_ObjectDirectoryInAnySpelling pins the object's own
// directory against object_name: a dump unpacked on macOS lists it decomposed,
// the name arrives composed and in the caller's case, and on a filesystem that
// tells the spellings apart the object had no forms. The path is one of the
// file on disk; a common form stays keyed by object_name as given.
func TestFindFormFiles_ObjectDirectoryInAnySpelling(t *testing.T) {
	const form = `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`
	for _, tc := range []struct{ kind, onDisk, asked string }{
		{"Catalog", langNameNFD, langNameNFC},
		{"Catalog", langNameNFC, langNameNFD},
		{"Catalog", langNameNFC, strings.ToLower(langNameNFC)},
		{"CommonForm", langNameNFD, langNameNFC},
		{"CommonForm", langNameNFC, langNameNFD},
		{"CommonForm", langNameNFC, strings.ToLower(langNameNFD)},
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
		if got := forms[key]; len(forms) != 1 || !sameFile(t, got, filepath.Join(dumpDir, rel)) {
			t.Errorf("%s %+q on disk, asked %+q: forms = %v, want %+q for that file", tc.kind, tc.onDisk, tc.asked, forms, key)
		}
	}
}
