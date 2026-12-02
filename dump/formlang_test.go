package dump

import (
	"os"
	"path/filepath"
	"strings"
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
	langNameNFC = "Русски\u0439"
	langNameNFD = "Русски\u0438\u0306"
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

// TestFormLanguage_ReadsOnlyARealPropertiesElement pins WHERE the two elements
// are read from: the <Properties> of the document, read by an XML decoder, to
// which a comment is no element and a CDATA section is character data. A reference
// that is commented out, quoted in a CDATA section or sits outside
// <Properties> names no language, and the real one after it does.
func TestFormLanguage_ReadsOnlyARealPropertiesElement(t *testing.T) {
	const real = `<Properties><DefaultLanguage>Language.Russian</DefaultLanguage></Properties>`
	language := func(code string) string {
		return `<MetaDataObject><Language><Properties><LanguageCode>` + code +
			`</LanguageCode></Properties></Language></MetaDataObject>`
	}
	for _, tc := range []struct{ name, conf, russian string }{
		{"no noise", `<MetaDataObject><Configuration>` + real + `</Configuration></MetaDataObject>`, language("ru")},
		{"commented out before the real one",
			`<MetaDataObject><Configuration><!-- <Properties><DefaultLanguage>Language.English</DefaultLanguage></Properties> -->` +
				real + `</Configuration></MetaDataObject>`, language("ru")},
		{"commented out inside Properties",
			`<MetaDataObject><Configuration><Properties><!-- <DefaultLanguage>Language.English</DefaultLanguage> -->` +
				`<DefaultLanguage>Language.Russian</DefaultLanguage></Properties></Configuration></MetaDataObject>`, language("ru")},
		{"quoted in a CDATA section",
			`<MetaDataObject><Configuration><Properties><Comment><![CDATA[<DefaultLanguage>Language.English</DefaultLanguage>]]></Comment>` +
				`<DefaultLanguage>Language.Russian</DefaultLanguage></Properties></Configuration></MetaDataObject>`, language("ru")},
		{"outside Properties",
			`<MetaDataObject><Configuration><DefaultLanguage>Language.English</DefaultLanguage>` +
				real + `</Configuration></MetaDataObject>`, language("ru")},
		{"language code commented out", `<MetaDataObject><Configuration>` + real + `</Configuration></MetaDataObject>`,
			`<MetaDataObject><Language><Properties><!-- <LanguageCode>en</LanguageCode> --><LanguageCode>ru</LanguageCode></Properties></Language></MetaDataObject>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeFile(t, filepath.Join(dumpDir, "Configuration.xml"), tc.conf)
			writeFile(t, filepath.Join(dumpDir, "Languages", "Russian.xml"), tc.russian)
			writeFile(t, filepath.Join(dumpDir, "Languages", "English.xml"), language("en"))
			form := filepath.Join(dumpDir, "Catalogs", "X", "Forms", "F", "Ext", "Form.xml")
			if got := FormLanguage(dumpDir, form); got != "ru" {
				t.Errorf("FormLanguage = %q, want ru", got)
			}
		})
	}
}

// TestDecomposedSpellingsOfOneNameAreChosenAlike pins the one rule the language
// file and the form directories share for a name the listing holds in several
// decomposed spellings and never composed: the first in listing order is the
// one read, for both. A filesystem that keeps one entry for all spellings of a
// name cannot hold the fixture, and the test skips there.
func TestDecomposedSpellingsOfOneNameAreChosenAlike(t *testing.T) {
	// Two decomposable letters, each spelling decomposing a different one.
	const first, second = "A\u0418\u0306\u0439", "A\u0419\u0438\u0306"
	const composed = "A\u0419\u0439"
	dumpDir := t.TempDir()
	writeFile(t, filepath.Join(dumpDir, "Configuration.xml"),
		`<MetaDataObject><Configuration><Properties><DefaultLanguage>Language.`+composed+
			`</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
	for name, code := range map[string]string{first: "ru", second: "en"} {
		writeFile(t, filepath.Join(dumpDir, "Languages", name+".xml"),
			`<MetaDataObject><Language><Properties><LanguageCode>`+code+`</LanguageCode></Properties></Language></MetaDataObject>`)
		writeFile(t, filepath.Join(dumpDir, "Catalogs", "X", "Forms", name, "Ext", "Form.xml"),
			`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`)
	}
	entries, err := os.ReadDir(filepath.Join(dumpDir, "Languages"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Skip("this filesystem keeps one entry for every spelling of a name")
	}
	if first > second {
		t.Fatal("control failed: the fixture expects the first spelling to sort first")
	}

	forms, err := FindFormFiles(dumpDir, "Catalog", "X")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dumpDir, "Catalogs", "X", "Forms", first, "Ext", "Form.xml")
	if len(forms) != 1 || forms[first] != want {
		t.Errorf("forms = %v, want the first spelling alone, as listed", forms)
	}
	if got := FormLanguage(dumpDir, want); got != "ru" {
		t.Errorf("FormLanguage = %q, want the language of the first spelling (ru)", got)
	}
}

// TestFormLanguage_ReadsValuesNotMarkup pins that DefaultLanguage and
// LanguageCode are compared by the value they hold, not by how the XML spells
// it: a character reference, a CDATA section and plain text that read alike
// select the same language. Read as markup, a referenced letter left the
// language file unfound and a spelled-out code matched no title, so the form
// answered with its first title.
func TestFormLanguage_ReadsValuesNotMarkup(t *testing.T) {
	for _, tc := range []struct{ name, ref, code, want string }{
		{"plain", "Language." + langNameNFC, "ru", "ru"},
		{"reference, decimal character reference", "Language.&#1056;усски\u0439", "ru", "ru"},
		{"reference, hexadecimal character reference", "Language.&#x420;усски\u0439", "ru", "ru"},
		{"reference, the short I as a character reference", "Language.Русски&#1081;", "ru", "ru"},
		{"reference, CDATA section", "<![CDATA[Language." + langNameNFC + "]]>", "ru", "ru"},
		{"code, plain", "Language." + langNameNFC, "en", "en"},
		{"code, character reference", "Language." + langNameNFC, "e&#110;", "en"},
		{"code, CDATA section", "Language." + langNameNFC, "<![CDATA[en]]>", "en"},
		{"code, split by a comment", "Language." + langNameNFC, "e<!-- -->n", "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeFile(t, filepath.Join(dumpDir, "Configuration.xml"),
				`<MetaDataObject><Configuration><Properties><DefaultLanguage>`+tc.ref+
					`</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
			writeFile(t, filepath.Join(dumpDir, "Languages", langNameNFC+".xml"),
				`<MetaDataObject><Language><Properties><LanguageCode>`+tc.code+
					`</LanguageCode></Properties></Language></MetaDataObject>`)
			form := filepath.Join(dumpDir, "Catalogs", "X", "Forms", "F", "Ext", "Form.xml")
			if got := FormLanguage(dumpDir, form); got != tc.want {
				t.Errorf("FormLanguage = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestFormLanguage_ReadsTheObjectsOwnProperties pins WHICH <Properties> the
// language is read from: the one of the object the file describes, a child of
// the object element. A <Properties> nested deeper, here inside InternalInfo,
// is not the configuration's, and the real one after it decides.
func TestFormLanguage_ReadsTheObjectsOwnProperties(t *testing.T) {
	dumpDir := t.TempDir()
	writeFile(t, filepath.Join(dumpDir, "Configuration.xml"),
		`<MetaDataObject><Configuration><InternalInfo><Properties><DefaultLanguage>Language.English</DefaultLanguage></Properties></InternalInfo>`+
			`<Properties><DefaultLanguage>Language.Russian</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
	for name, code := range map[string]string{"English": "en", "Russian": "ru"} {
		writeFile(t, filepath.Join(dumpDir, "Languages", name+".xml"),
			`<MetaDataObject><Language><Properties><LanguageCode>`+code+`</LanguageCode></Properties></Language></MetaDataObject>`)
	}
	form := filepath.Join(dumpDir, "Catalogs", "X", "Forms", "F", "Ext", "Form.xml")
	if got := FormLanguage(dumpDir, form); got != "ru" {
		t.Errorf("FormLanguage = %q, want ru", got)
	}
}

// TestFormLanguage_LanguageFileNameInAnotherCase pins the language file against
// a reference that differs from its name in case only: 1C names are compared
// without regard to case, so Language.Russian names Languages/russian.xml. The
// listing is searched by SameName and the file is read under its listed name.
func TestFormLanguage_LanguageFileNameInAnotherCase(t *testing.T) {
	dumpDir := t.TempDir()
	writeFile(t, filepath.Join(dumpDir, "Configuration.xml"),
		`<MetaDataObject><Configuration><Properties><DefaultLanguage>Language.Russian</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
	writeFile(t, filepath.Join(dumpDir, "Languages", "russian.xml"),
		`<MetaDataObject><Language><Properties><LanguageCode>ru</LanguageCode></Properties></Language></MetaDataObject>`)
	form := filepath.Join(dumpDir, "Catalogs", "X", "Forms", "F", "Ext", "Form.xml")
	if got := FormLanguage(dumpDir, form); got != "ru" {
		t.Errorf("FormLanguage = %q, want ru", got)
	}
}

// TestOneSpellingRuleForLanguageAndForms pins the one rule the language file and
// the form directories share among spellings SameName finds equal: the one
// spelled exactly as asked, else the first composed one, else the first. Here
// nothing is spelled as the composed reference: the decomposed spelling in the
// reference's case sorts first, and the composed one in another case is read
// for both, the language and the form.
func TestOneSpellingRuleForLanguageAndForms(t *testing.T) {
	decomposed, otherCase := langNameNFD, strings.ToLower(langNameNFC)
	dumpDir := t.TempDir()
	writeFile(t, filepath.Join(dumpDir, "Configuration.xml"),
		`<MetaDataObject><Configuration><Properties><DefaultLanguage>Language.`+langNameNFC+
			`</DefaultLanguage></Properties></Configuration></MetaDataObject>`)
	for name, code := range map[string]string{decomposed: "en", otherCase: "ru"} {
		writeFile(t, filepath.Join(dumpDir, "Languages", name+".xml"),
			`<MetaDataObject><Language><Properties><LanguageCode>`+code+`</LanguageCode></Properties></Language></MetaDataObject>`)
		writeFile(t, filepath.Join(dumpDir, "Catalogs", "X", "Forms", name, "Ext", "Form.xml"),
			`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform"/>`)
	}
	entries, err := os.ReadDir(filepath.Join(dumpDir, "Languages"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Skip("this filesystem keeps one entry for both spellings of the name")
	}
	if entries[0].Name() != decomposed+".xml" {
		t.Fatal("control failed: the fixture expects the decomposed spelling to be listed first")
	}

	forms, err := FindFormFiles(dumpDir, "Catalog", "X")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dumpDir, "Catalogs", "X", "Forms", otherCase, "Ext", "Form.xml")
	if len(forms) != 1 || forms[otherCase] != want {
		t.Errorf("forms = %v, want the composed spelling alone", forms)
	}
	if got := FormLanguage(dumpDir, want); got != "ru" {
		t.Errorf("FormLanguage = %q, want the language of the composed spelling (ru)", got)
	}
}
