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

// TestObjectDirInRoot_ListsTheKindOnlyForAnAbsentObject pins when the listing
// of the kind directory is read: only when the object directory itself is
// absent, not for an object that has a directory and no forms in it. A kind
// directory holds up to thousands of objects, and FindFormFiles is asked for
// objects without forms as often as for others.
func TestObjectDirInRoot_ListsTheKindOnlyForAnAbsentObject(t *testing.T) {
	dumpDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dumpDir, "Catalogs", "NoForms"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dumpDir, "Catalogs", langNameNFD), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	var cost extensionScanCost
	if got := objectDirInRoot(root, "Catalogs", "NoForms", &cost); got != filepath.Join("Catalogs", "NoForms") || cost.ReadDirs != 0 {
		t.Errorf("an object directory spelled as asked: path %q, %d listings read, want it as asked and none", got, cost.ReadDirs)
	}

	// POSITIVE CONTROL: an object absent as asked is looked up in the listing,
	// and the counter sees that read. It needs a filesystem that tells the two
	// normal forms apart (Windows, Linux); APFS finds the decomposed directory by
	// the composed name, and there is then nothing to look up.
	if _, err := os.Lstat(filepath.Join(dumpDir, "Catalogs", langNameNFC)); err == nil {
		t.Skip("this filesystem finds the decomposed directory by the composed name")
	}
	cost = extensionScanCost{}
	got := objectDirInRoot(root, "Catalogs", langNameNFC, &cost)
	if cost.ReadDirs != 1 {
		t.Fatalf("control failed: %d listings read for an object absent as asked, want 1", cost.ReadDirs)
	}
	if got != filepath.Join("Catalogs", langNameNFD) {
		t.Errorf("path %q, want the decomposed spelling the directory lists", got)
	}
}

// TestFindFormFiles_DumpOnlyKindNameInAnyCase pins the kinds only the dump
// reads forms of, the common form among them, against the case of their name:
// no table of the 1C service decides it, so as with an object name, case does
// not matter, in English and in Russian.
func TestFindFormFiles_DumpOnlyKindNameInAnyCase(t *testing.T) {
	const form = `<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`
	dumpDir := t.TempDir()
	writeFile(t, filepath.Join(dumpDir, "DocumentJournals", "J", "Forms", "F", "Ext", "Form.xml"), form)
	writeFile(t, filepath.Join(dumpDir, "CommonForms", "C", "Ext", "Form.xml"), form)
	for _, tc := range []struct{ kind, object string }{
		{"documentjournal", "J"},
		{"журналдокументов", "J"},
		{"commonform", "C"},
		{"общаяформа", "C"},
	} {
		forms, err := FindFormFiles(dumpDir, tc.kind, tc.object)
		if err != nil || len(forms) != 1 {
			t.Errorf("kind %q: forms = %v, err = %v, want the one form", tc.kind, forms, err)
		}
	}
}
