package dump

import (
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
