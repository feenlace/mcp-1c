package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormFromDump_ExtensionCreditRequiresSelectedLocalXML(t *testing.T) {
	root := t.TempDir()
	writeExtensionFormFixture(t, root, "FirstAddon", "Orders", "FirstField")
	writeExtensionFormFixture(t, root, "SecondAddon", "Other", "SecondField")
	extensions := filepath.Join(root, "Расширения")
	forms := filepath.Join(extensions, "FirstAddon", "DataProcessors", "Orders", "Forms")
	linked := filepath.Join(forms, "ALinked")
	if err := os.MkdirAll(linked, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(extensions, "SecondAddon", "DataProcessors", "Other", "Forms", "Форма", "Ext")
	rel, err := filepath.Rel(linked, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, filepath.Join(linked, "Ext")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, tc := range []struct{ query, form, field, credit string }{
		{"", "ALinked", "SecondField", ""},
		{"ALinked", "ALinked", "SecondField", ""},
		{"Форма", "Форма", "FirstField", "FirstAddon"},
	} {
		got, read, _, err := formFromDump(context.Background(), root, "DataProcessor", "Orders", tc.query)
		if err != nil || got.Name != tc.form || len(got.Elements) != 1 || got.Elements[0].Name != tc.field || read.extensionName != tc.credit {
			t.Errorf("query %q: form %+v, credit %q, err %v", tc.query, got, read.extensionName, err)
		}
	}
}

func TestFormXMLRelationshipsAndCalls(t *testing.T) {
	root := t.TempDir()
	writeExtensionFormFixture(t, root, "PrintAddon", "Orders", "Unused")
	writeDumpForm(t, filepath.Join(root, "Расширения", "PrintAddon"), "DataProcessors", "Orders", "Форма", `<Form>
	<Events><Event name="OnOpen" callType="Before">Start</Event><Event name="OnOpen" callType="After">Finish</Event></Events>
	<ChildItems><UsualGroup name="Panel"><ChildItems>
	<Button name="Print"><CommandName>Form.Command.Print</CommandName>
	<ExtendedTooltip><Events><Event name="URLProcessing" callType="Override">Help</Event></Events></ExtendedTooltip></Button>
	<GanttChartField name="Chart"><Table name="Rows">
	<ChildItems><InputField name="Order"/></ChildItems>
	<Events><Event name="Selection" callType="After">Choose</Event></Events></Table></GanttChartField>
	</ChildItems></UsualGroup></ChildItems></Form>`)
	srv := formHTTPServer(t, "LiveDefault", "")
	result, err := callFormHandler(t, srv.URL, root, "DataProcessor", "Orders", "")
	if err != nil {
		t.Fatal(err)
	}
	text := resultText(t, result)
	for _, want := range []string{
		"| Имя | Тип | Заголовок | Путь к данным | Команда | Родитель |",
		"| Form.Command.Print | Panel |", "|  | Chart |", "|  | Rows |",
		"**OnOpen** → Start() (callType: `Before`)", "**OnOpen** → Finish() (callType: `After`)",
		"**Print** (`ExtendedTooltip.URLProcessing`) → Help() (callType: `Override`)",
		"**Rows** (`Selection`) → Choose() (callType: `After`)",
		"XML формы `Форма` прочитан из расширения `PrintAddon`.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, root) || strings.Contains(text, "LiveDefault") {
		t.Fatalf("wrong source: %s", text)
	}
}

func TestFormBinaryPreservesSelection(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Catalogs", "Goods", "Forms", "Ordinary", "Ext")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Form.bin"), []byte("private marker"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := formHTTPServer(t, "LiveDefault", "")
	for _, hasXML := range []bool{false, true} {
		if hasXML {
			writeDumpForm(t, root, "Catalogs", "Goods", "Managed", "<Form/>")
		}
		result, err := callFormHandler(t, srv.URL, root, "Catalog", "Goods", "Ordinary")
		if err != nil {
			t.Fatal(err)
		}
		text := resultText(t, result)
		if result.IsError != hasXML || !strings.Contains(text, "Ordinary") || !strings.Contains(text, "Form.bin") ||
			strings.Contains(text, "private marker") || strings.Contains(text, "not_found") || strings.Contains(text, root) ||
			strings.Contains(text, "LiveDefault") == hasXML || strings.Contains(text, "Managed") != hasXML {
			t.Fatalf("with XML %v: %s", hasXML, text)
		}
	}
}
