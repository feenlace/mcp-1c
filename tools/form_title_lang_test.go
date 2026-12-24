package tools

import (
	"os"
	"path/filepath"
	"testing"
)

// multilingualTitleFormXML carries its titles in the order a real extension
// dump does (DataProcessor RegisterChangesForDataExchange, form
// ExchangePlanNodeMessageNumbers): the configuration's own language is neither
// first nor last.
const multilingualTitleFormXML = `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" xmlns:v8="http://v8.1c.ru/8.1/data/core">
	<Title>
		<v8:item><v8:lang>vi</v8:lang><v8:content>Số thông báo của nút</v8:content></v8:item>
		<v8:item><v8:lang>en</v8:lang><v8:content>Node message numeration</v8:content></v8:item>
		<v8:item><v8:lang>ru</v8:lang><v8:content>Номера сообщений узла</v8:content></v8:item>
	</Title>
	<ChildItems>
		<UsualGroup name="MessagesNumbers" id="6">
			<Title>
				<v8:item><v8:lang>vi</v8:lang><v8:content>Số thông điệp</v8:content></v8:item>
				<v8:item><v8:lang>en</v8:lang><v8:content>Message numeration</v8:content></v8:item>
				<v8:item><v8:lang>ru</v8:lang><v8:content>Номера сообщений</v8:content></v8:item>
			</Title>
		</UsualGroup>
	</ChildItems>
</Form>`

// vietnameseLastFormXML puts the configuration's item after the Russian one, so
// neither the Russian fallback nor the first-item fallback can produce it: only
// a language actually read from the dump can.
const vietnameseLastFormXML = `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" xmlns:v8="http://v8.1c.ru/8.1/data/core">
	<Title>
		<v8:item><v8:lang>en</v8:lang><v8:content>Node message numeration</v8:content></v8:item>
		<v8:item><v8:lang>ru</v8:lang><v8:content>Номера сообщений узла</v8:content></v8:item>
		<v8:item><v8:lang>vi</v8:lang><v8:content>Số thông báo của nút</v8:content></v8:item>
	</Title>
	<ChildItems>
		<UsualGroup name="MessagesNumbers" id="6">
			<Title>
				<v8:item><v8:lang>en</v8:lang><v8:content>Message numeration</v8:content></v8:item>
				<v8:item><v8:lang>ru</v8:lang><v8:content>Номера сообщений</v8:content></v8:item>
				<v8:item><v8:lang>vi</v8:lang><v8:content>Số thông điệp</v8:content></v8:item>
			</Title>
		</UsualGroup>
	</ChildItems>
</Form>`

// writeDumpLanguage declares the dump's default language the way
// DumpConfigToFiles does: a Language.<Name> reference in Configuration.xml and
// the code in Languages/<Name>.xml.
func writeDumpLanguage(t *testing.T, dumpDir, name, code string) {
	t.Helper()
	conf := `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses"><Configuration><Properties>
<Name>Test</Name><DefaultLanguage>Language.` + name + `</DefaultLanguage>
</Properties></Configuration></MetaDataObject>`
	lang := `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses"><Language><Properties>
<Name>` + name + `</Name><LanguageCode>` + code + `</LanguageCode>
</Properties></Language></MetaDataObject>`
	if err := os.MkdirAll(filepath.Join(dumpDir, "Languages"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dumpDir, "Configuration.xml"), []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dumpDir, "Languages", name+".xml"), []byte(lang), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestFormFromDump_TitlesFollowTheConfigurationLanguage pins the language a
// localized title is shown in: the dump's default language, else Russian, else
// the first item; with no language read from the dump, the first item as before. It used to be the first item whatever its language, which on
// a multilingual extension printed Vietnamese titles in an English
// configuration.
func TestFormFromDump_TitlesFollowTheConfigurationLanguage(t *testing.T) {
	cases := []struct {
		name, langName, langCode string
		wantForm, wantElem       string
		formXML                  string
	}{
		{"english configuration", "English", "en", "Node message numeration", "Message numeration", ""},
		{"russian configuration", "Русский", "ru", "Номера сообщений узла", "Номера сообщений", ""},
		{"no declared language", "", "", "Số thông báo của nút", "Số thông điệp", ""},
		{"language absent from the title", "Deutsch", "de", "Номера сообщений узла", "Номера сообщений", ""},
		{"vietnamese configuration, item after ru", "Vietnamese", "vi", "Số thông báo của nút", "Số thông điệp", vietnameseLastFormXML},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dumpDir := t.TempDir()
			if tc.langName != "" {
				writeDumpLanguage(t, dumpDir, tc.langName, tc.langCode)
			}
			formXML := tc.formXML
			if formXML == "" {
				formXML = multilingualTitleFormXML
			}
			writeDumpForm(t, dumpDir, "DataProcessors", "RegisterChanges", "NodeMessageNumbers", formXML)

			form, _, _, err := formFromDump(t.Context(), dumpDir, "DataProcessor", "RegisterChanges", "")
			if err != nil {
				t.Fatal(err)
			}
			if form.Title != tc.wantForm {
				t.Errorf("form title = %q, want %q", form.Title, tc.wantForm)
			}
			if len(form.Elements) != 1 || form.Elements[0].Title != tc.wantElem {
				t.Errorf("element titles = %+v, want one titled %q", form.Elements, tc.wantElem)
			}
		})
	}
}

// TestFormFromDump_LanguageFileNameDecomposed pins the dump unpacked on macOS:
// Configuration.xml refers to Language.Русский with the name composed, and the
// file Languages/Русский.xml carries it decomposed. The language is ru all the
// same, so the Russian title is shown and not the English one that stands first.
// The names are spelled by code point, as dump/nfc.go spells them.
func TestFormFromDump_LanguageFileNameDecomposed(t *testing.T) {
	const composed, decomposed = "Русски\u0439", "Русски\u0438\u0306"
	dumpDir := t.TempDir()
	writeDumpLanguage(t, dumpDir, composed, "ru")
	languages := filepath.Join(dumpDir, "Languages")
	if err := os.Rename(filepath.Join(languages, composed+".xml"), filepath.Join(languages, decomposed+".xml")); err != nil {
		t.Fatal(err)
	}
	writeDumpForm(t, dumpDir, "DataProcessors", "RegisterChanges", "NodeMessageNumbers", vietnameseLastFormXML)

	form, _, _, err := formFromDump(t.Context(), dumpDir, "DataProcessor", "RegisterChanges", "")
	if err != nil {
		t.Fatal(err)
	}
	if form.Title != "Номера сообщений узла" {
		t.Errorf("form title = %q, want the Russian one", form.Title)
	}
	if len(form.Elements) != 1 || form.Elements[0].Title != "Номера сообщений" {
		t.Errorf("element titles = %+v, want the Russian one", form.Elements)
	}
}

// TestFormFromDump_LanguageCodeInAnotherCase pins the language code against the
// <v8:lang> of the titles: LanguageCode EN and en are one language, so the
// English title is shown and not the Vietnamese one that stands first.
func TestFormFromDump_LanguageCodeInAnotherCase(t *testing.T) {
	dumpDir := t.TempDir()
	writeDumpLanguage(t, dumpDir, "English", "EN")
	writeDumpForm(t, dumpDir, "DataProcessors", "RegisterChanges", "NodeMessageNumbers", multilingualTitleFormXML)

	form, _, _, err := formFromDump(t.Context(), dumpDir, "DataProcessor", "RegisterChanges", "")
	if err != nil {
		t.Fatal(err)
	}
	if form.Title != "Node message numeration" {
		t.Errorf("form title = %q, want the English one", form.Title)
	}
}
