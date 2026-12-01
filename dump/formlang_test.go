package dump

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFormLanguage_ReadsTheOwningConfiguration checks that the language is read
// from the configuration that holds the form's kind directory: the dump root
// for an object or common form there, the extension directory for a form
// inside a nested extension.
func TestFormLanguage_ReadsTheOwningConfiguration(t *testing.T) {
	dumpDir := t.TempDir()
	write := func(rel, data string) {
		writeFile(t, filepath.Join(dumpDir, filepath.FromSlash(rel)), data)
	}
	declare := func(prefix, name, code string) {
		write(prefix+"Configuration.xml", `<MetaDataObject><Configuration><Properties><DefaultLanguage>Language.`+
			name+`</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
		write(prefix+"Languages/"+name+".xml", `<MetaDataObject><Language><Properties><LanguageCode>`+
			code+`</LanguageCode></Properties></Language></MetaDataObject>`)
	}
	declare("", "Русский", "ru")
	declare("Ext1/", "English", "en")

	cases := map[string]string{
		"Catalogs/X/Forms/F/Ext/Form.xml":      "ru",
		"CommonForms/F/Ext/Form.xml":           "ru",
		"Ext1/Catalogs/X/Forms/F/Ext/Form.xml": "en",
		"Ext1/CommonForms/F/Ext/Form.xml":      "en",
		"Ext2/CommonForms/F/Ext/Form.xml":      "", // no Configuration.xml
		"Catalogs/X/Ext/Form.xml":              "", // not a form path
	}
	for rel, want := range cases {
		if got := FormLanguage(dumpDir, filepath.Join(dumpDir, filepath.FromSlash(rel))); got != want {
			t.Errorf("FormLanguage(%s) = %q, want %q", rel, got, want)
		}
	}
}

// The language name with its last letter composed (NFC) and decomposed (NFD).
// Spelled by code point, as nfc.go spells them: the two render alike, and a glyph
// typed here could be stored in either form.
const (
	langNameNFC = "Русский"
	langNameNFD = "Русский"
)

// TestFormLanguage_LanguageFileNameInEitherNormalForm pins the lookup of
// Languages/<Name>.xml against the name DefaultLanguage refers to. A dump
// unpacked on macOS carries the file name decomposed while the reference inside
// Configuration.xml stays composed, and the language was then not read at all:
// the form answered with its first title instead of the Russian one.
func TestFormLanguage_LanguageFileNameInEitherNormalForm(t *testing.T) {
	for _, tc := range []struct{ name, ref, file string }{
		{"file NFC, reference NFC", langNameNFC, langNameNFC},
		{"file NFD, reference NFC", langNameNFC, langNameNFD},
		{"file NFC, reference NFD", langNameNFD, langNameNFC},
		{"file NFD, reference NFD", langNameNFD, langNameNFD},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeFile(t, filepath.Join(dumpDir, "Configuration.xml"),
				`<MetaDataObject><Configuration><Properties><DefaultLanguage>Language.`+tc.ref+
					`</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
			writeFile(t, filepath.Join(dumpDir, "Languages", tc.file+".xml"),
				`<MetaDataObject><Language><Properties><LanguageCode>ru</LanguageCode></Properties></Language></MetaDataObject>`)

			form := filepath.Join(dumpDir, "Catalogs", "X", "Forms", "F", "Ext", "Form.xml")
			if got := FormLanguage(dumpDir, form); got != "ru" {
				t.Errorf("FormLanguage = %q, want ru", got)
			}
		})
	}
}

// TestFormLanguage_LanguageFileChecksSurviveTheNameLookup pins that finding the
// language file by a normalised name skips none of the checks its read goes
// through: an entry that is not a regular file, a directory or a symlink, is
// not read, and of two entries that differ only in normal form the one spelled
// as the reference is taken.
func TestFormLanguage_LanguageFileChecksSurviveTheNameLookup(t *testing.T) {
	const conf = `<MetaDataObject><Configuration><Properties><DefaultLanguage>Language.` + langNameNFC +
		`</DefaultLanguage></Properties></Configuration></MetaDataObject>`
	language := func(code string) string {
		return `<MetaDataObject><Language><Properties><LanguageCode>` + code +
			`</LanguageCode></Properties></Language></MetaDataObject>`
	}
	formIn := func(dumpDir string) string {
		return filepath.Join(dumpDir, "Catalogs", "X", "Forms", "F", "Ext", "Form.xml")
	}

	t.Run("a directory in place of the file", func(t *testing.T) {
		dumpDir := t.TempDir()
		writeFile(t, filepath.Join(dumpDir, "Configuration.xml"), conf)
		writeFile(t, filepath.Join(dumpDir, "Languages", langNameNFD+".xml", "inner.xml"), language("ru"))
		if got := FormLanguage(dumpDir, formIn(dumpDir)); got != "" {
			t.Errorf("FormLanguage = %q, want no language from a directory", got)
		}
	})

	t.Run("a symlink in place of the file", func(t *testing.T) {
		dumpDir := t.TempDir()
		writeFile(t, filepath.Join(dumpDir, "Configuration.xml"), conf)
		target := filepath.Join(dumpDir, "Languages", "target.xml")
		writeFile(t, target, language("ru"))
		symlinkOrSkip(t, target, filepath.Join(dumpDir, "Languages", langNameNFD+".xml"))
		if got := FormLanguage(dumpDir, formIn(dumpDir)); got != "" {
			t.Errorf("FormLanguage = %q, want no language read through a symlink", got)
		}
	})

	t.Run("both normal forms present", func(t *testing.T) {
		dumpDir := t.TempDir()
		writeFile(t, filepath.Join(dumpDir, "Configuration.xml"), conf)
		writeFile(t, filepath.Join(dumpDir, "Languages", langNameNFD+".xml"), language("en"))
		writeFile(t, filepath.Join(dumpDir, "Languages", langNameNFC+".xml"), language("ru"))
		entries, err := os.ReadDir(filepath.Join(dumpDir, "Languages"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 {
			t.Skip("this filesystem keeps one file for both normal forms of a name")
		}
		if got := FormLanguage(dumpDir, formIn(dumpDir)); got != "ru" {
			t.Errorf("FormLanguage = %q, want the file spelled as the reference (ru)", got)
		}
	})
}
