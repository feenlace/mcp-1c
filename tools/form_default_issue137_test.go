package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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
			form, _, _, err := formFromDump(t.Context(), dir, "Catalog", "Goods", tc.explicit)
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
			got, read, _, err := formFromDump(t.Context(), root, tc.kind, "Demo", "")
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
	got, read, _, err := formFromDump(t.Context(), root, "DataProcessor", "Demo", "")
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
		got, read, _, err := formFromDump(t.Context(), root, "Catalog", "Goods", "")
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
	got, read, _, err := formFromDump(t.Context(), root, "Справочники", "товарИ\u0306", "")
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
	got, read, _, err := formFromDump(t.Context(), root, "Catalog", "Goods", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "A" || read.defaultFormProperty != "" {
		t.Fatalf("got %s, %+v", got.Name, read)
	}
}

func TestFormFromDump_AutomaticReadFallback(t *testing.T) {
	for _, tc := range []struct {
		name, xml string
		oversize  bool
	}{
		{name: "unreadable size", xml: "<Form/>", oversize: true},
		{name: "no form root", xml: "<Other/>"},
		{name: "partial without data", xml: "<Form><"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.oversize {
				writeOversizedDumpForm(t, dir, "Catalogs", "Goods", "Z")
			} else {
				writeDumpForm(t, dir, "Catalogs", "Goods", "Z", tc.xml)
			}
			writeDumpForm(t, dir, "Catalogs", "Goods", "A", "<Form/>")
			writeDumpForm(t, dir, "Catalogs", "Goods", "B", "<Form/>")
			xml := `<MetaDataObject><Catalog><Properties><Name>Goods</Name>
				<DefaultObjectForm>Catalog.Goods.Form.Z</DefaultObjectForm>
				<DefaultListForm>Catalog.Goods.Form.Z</DefaultListForm>
				<DefaultForm>Catalog.Goods.Form.B</DefaultForm>
				</Properties></Catalog></MetaDataObject>`
			if err := os.WriteFile(filepath.Join(dir, "Catalogs", "Goods.xml"), []byte(xml), 0600); err != nil {
				t.Fatal(err)
			}
			form, read, _, err := formFromDump(t.Context(), dir, "Catalog", "Goods", "")
			if err != nil || form == nil || form.Name != "B" || read.defaultFormProperty != "DefaultForm" || read.partial || read.noFormRoot ||
				read.skippedForms != 1 || read.firstSkippedForm.name != "Z" || read.autoExhausted {
				t.Fatalf("form=%+v read=%+v err=%v, want the valid DefaultForm B", form, read, err)
			}
		})
	}
}

func TestFormFromDump_AutomaticReadStopsAtUsableForm(t *testing.T) {
	for _, tc := range []struct {
		name, xml, title string
		partial, attr    bool
	}{
		{name: "clean empty", xml: "<Form/>"},
		{name: "partial title", xml: "<Form><Title>TitleB</Title>", title: "TitleB", partial: true},
		{name: "partial attribute", xml: "<Form><Attributes><Attribute name=\"OnlyAttribute\"/></Attributes>", partial: true, attr: true},
		{name: "partial element", xml: "<Form><ChildItems><InputField name=\"OnlyElement\"/></ChildItems>", partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeDumpForm(t, dir, "Catalogs", "Goods", "A", "<Other/>")
			writeDumpForm(t, dir, "Catalogs", "Goods", "B", tc.xml)
			writeDumpForm(t, dir, "Catalogs", "Goods", "C", "<Form><Title>Third</Title></Form>")
			for _, name := range []string{"", "A"} {
				form, read, _, err := formFromDump(t.Context(), dir, "Catalog", "Goods", name)
				if err != nil || form == nil {
					t.Fatalf("name=%q form=%+v err=%v", name, form, err)
				}
				if name != "" {
					if form.Name != "A" || !read.noFormRoot || read.skippedForms != 0 {
						t.Fatalf("the named form was replaced: form=%+v read=%+v", form, read)
					}
				} else if form.Name != "B" || form.Title != tc.title || read.partial != tc.partial || (len(read.attributes) > 0) != tc.attr ||
					read.autoChosenForm != "B" || read.defaultFormProperty != "" || read.noFormRoot || read.autoExhausted ||
					read.skippedForms != 1 || !read.firstSkippedForm.noFormRoot || strings.Join(read.otherForms, ",") != "A,C" {
					t.Fatalf("unexpected automatic selection: form=%+v read=%+v", form, read)
				}
			}
		})
	}
}

func TestFormFromDump_AutomaticReadKeepsFirstFailure(t *testing.T) {
	for _, tc := range []struct {
		name, first, last                      string
		firstTooLarge, wantPartial, wantNoRoot bool
	}{
		{name: "too large then no root", firstTooLarge: true, last: "<Other/>"},
		{name: "no root then too large", first: "<Other/>", wantNoRoot: true},
		{name: "partial then no root", first: "<Form><", last: "<Other/>", wantPartial: true},
		{name: "no root then partial", first: "<Other/>", last: "<Form><", wantNoRoot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, entry := range []struct{ name, xml string }{{"Z", tc.first}, {"A", tc.last}} {
				if entry.xml == "" {
					writeOversizedDumpForm(t, dir, "Catalogs", "Goods", entry.name)
				} else {
					writeDumpForm(t, dir, "Catalogs", "Goods", entry.name, entry.xml)
				}
			}
			xml := `<MetaDataObject><Catalog><Properties><Name>Goods</Name>
				<DefaultObjectForm>Catalog.Goods.Form.Z</DefaultObjectForm>
				</Properties></Catalog></MetaDataObject>`
			if err := os.WriteFile(filepath.Join(dir, "Catalogs", "Goods.xml"), []byte(xml), 0600); err != nil {
				t.Fatal(err)
			}
			form, read, _, err := formFromDump(t.Context(), dir, "Catalog", "Goods", "")
			if !read.autoExhausted || read.skippedForms != 2 || read.firstSkippedForm.name != "Z" {
				t.Fatalf("incorrect exhaustion: %+v", read)
			}
			if tc.firstTooLarge {
				if form != nil || !errors.Is(err, dump.ErrFormXMLTooLarge) || read.firstSkippedForm.reason != dumpReasonTooLarge {
					t.Fatalf("lost first error: form=%+v read=%+v err=%v", form, read, err)
				}
			} else if err != nil || form == nil || form.Name != "Z" || read.defaultFormProperty != "DefaultObjectForm" ||
				read.partial != tc.wantPartial || read.noFormRoot != tc.wantNoRoot {
				t.Fatalf("lost first parse state: form=%+v read=%+v err=%v", form, read, err)
			}
		})
	}
}

type cancelOnNextFormAttempt struct {
	context.Context
	cancel func()
	checks int
}

func (ctx *cancelOnNextFormAttempt) Err() error {
	ctx.checks++
	if ctx.checks == 2 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestFormFromDump_AutomaticReadStopsOnCancellation(t *testing.T) {
	dir := t.TempDir()
	writeDumpForm(t, dir, "Catalogs", "Goods", "A", "<Other/>")
	writeDumpForm(t, dir, "Catalogs", "Goods", "B", "<Form/>")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	form, _, _, err := formFromDump(&cancelOnNextFormAttempt{Context: ctx, cancel: cancel}, dir, "Catalog", "Goods", "")
	if form != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("automatic search continued after cancellation: form=%+v err=%v", form, err)
	}
}

func TestNewFormStructureHandler_AutomaticPartialTitleMatchesResponseForm(t *testing.T) {
	dir := t.TempDir()
	writeOversizedDumpForm(t, dir, "Catalogs", "Goods", "A")
	writeDumpForm(t, dir, "Catalogs", "Goods", "B", "<Form><Title>TitleB</Title>")
	writeDumpForm(t, dir, "Catalogs", "Goods", "C", "<Form><ChildItems><InputField name=\"ThirdField\"/></ChildItems></Form>")
	xml := `<MetaDataObject><Catalog><Properties><Name>Goods</Name>
		<DefaultObjectForm>Catalog.Goods.Form.A</DefaultObjectForm>
		<DefaultListForm>Catalog.Goods.Form.B</DefaultListForm>
		</Properties></Catalog></MetaDataObject>`
	if err := os.WriteFile(filepath.Join(dir, "Catalogs", "Goods.xml"), []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, serviceName, expectedName string }{
		{"different service form", "A", "A"},
		{"same service form", "b", "b"},
		{"offline", "", "B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result *mcp.CallToolResult
			var err error
			if tc.serviceName == "" {
				request := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: []byte(`{"object_type":"Catalog","object_name":"Goods"}`)}}
				result, err = NewOfflineFormStructureHandler(dir)(t.Context(), request)
			} else {
				srv := formHTTPServerWithStructure(t, tc.serviceName, "")
				result, err = callFormHandler(t, srv.URL, dir, "Catalog", "Goods", "")
			}
			if err != nil || result == nil || result.IsError {
				t.Fatalf("unexpected result=%+v err=%v", result, err)
			}
			body := resultText(t, result)
			if !strings.HasPrefix(body, "# Форма: "+tc.expectedName+"\n") || strings.Contains(body, "ThirdField") ||
				strings.Contains(body, "**Заголовок:** TitleB") != (tc.serviceName != "A") ||
				strings.Contains(body, "| ЭлементОтСервиса |") != (tc.serviceName != "") {
				t.Fatalf("form identity or contents are wrong: %s", body)
			}
			for _, want := range []string{"Пропущена форма `A`", "`too_large`", "выбрана форма `B`", "`DefaultListForm`", partialNoteMarker} {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q in selection diagnostics", want)
				}
			}
			if strings.Contains(body, "имя в заголовке и сведения о составе") != (tc.serviceName == "A") ||
				strings.Contains(body, "HTTP-сервис") || strings.Contains(body, dir) || strings.Contains(body, "из их XML не читался") {
				t.Errorf("incorrect source or diagnostic: %s", body)
			}
		})
	}
}
