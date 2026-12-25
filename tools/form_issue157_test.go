package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
