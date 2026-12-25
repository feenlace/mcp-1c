package dump

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseFormXML_ElementPlacementAndEventCallType(t *testing.T) {
	const form = `<Form>
<Events><Event name="OnOpen" callType="Before">OpenBefore</Event><Event name="OnOpen" callType="After">OpenAfter</Event></Events>
<AutoCommandBar><ChildItems><Button name="Top"><CommandName>1:fbab5a5a-fb2b-4dd9-9ce6-fb8c2c3eedf4</CommandName></Button></ChildItems></AutoCommandBar>
<ChildItems>
  <UsualGroup name="Buttons"><ChildItems>
    <UsualGroup><AutoCommandBar><ChildItems><Button name="Print"><CommandName>Form.Command.Print</CommandName></Button></ChildItems></AutoCommandBar></UsualGroup>
  </ChildItems></UsualGroup>
  <GanttChartField name="Schedule">
    <Table name="ScheduleRows">
      <ChildItems><InputField name="ScheduleOrder"><DataPath>Order</DataPath></InputField></ChildItems>
      <ExtendedTooltip><Events><Event name="URLProcessing" callType="Override">OpenLink</Event></Events></ExtendedTooltip>
      <Events><Event name="Selection" callType="After">SelectSchedule</Event></Events>
    </Table>
    <ChildItems><Table name="ExistingTable"/></ChildItems>
  </GanttChartField>
  <InputField name="Other"><Table name="Unrelated"/></InputField>
</ChildItems></Form>`
	got, err := parseFormXMLData([]byte(form))
	if err != nil {
		t.Fatal(err)
	}
	var elements, parents, commands []string
	for _, el := range got.Elements {
		elements = append(elements, el.Name)
		parents = append(parents, el.ParentName)
		commands = append(commands, el.CommandName)
	}
	if !slices.Equal(elements, []string{"Top", "Buttons", "", "Print", "Schedule", "ScheduleRows", "ScheduleOrder", "ExistingTable", "Other"}) ||
		!slices.Equal(parents, []string{"", "", "Buttons", "Buttons", "", "Schedule", "ScheduleRows", "Schedule", ""}) ||
		!slices.Equal(commands, []string{"1:fbab5a5a-fb2b-4dd9-9ce6-fb8c2c3eedf4", "", "", "Form.Command.Print", "", "", "", "", ""}) {
		t.Fatalf("unexpected element names %v, parents %v, or commands %v", elements, parents, commands)
	}
	if !slices.Equal(got.Handlers, []FormHandlerInfo{
		{Event: "OnOpen", Handler: "OpenBefore", CallType: "Before"},
		{Event: "OnOpen", Handler: "OpenAfter", CallType: "After"},
	}) || !slices.Equal(got.Elements[5].Events, []FormHandlerInfo{
		{Event: "ExtendedTooltip.URLProcessing", Handler: "OpenLink", CallType: "Override"},
		{Event: "Selection", Handler: "SelectSchedule", CallType: "After"},
	}) || len(got.Elements[4].Events) != 0 || got.Elements[6].DataPath != "Order" {
		t.Fatalf("events detached from owners or table column changed: %+v", got)
	}
}

func TestParseFormXML_DoesNotReportTruncatedCommandName(t *testing.T) {
	got, err := parseFormXMLData([]byte(`<Form><ChildItems><Button name="Print"><CommandName>Form.Command.Part`))
	if err != nil {
		t.Fatal(err)
	}
	if !got.ParseIncomplete || len(got.Elements) != 1 || got.Elements[0].Name != "Print" || got.Elements[0].CommandName != "" {
		t.Fatalf("truncated command reference: %+v", got)
	}
}

func TestLookupFormFiles_SourceAndBinaryDiagnostics(t *testing.T) {
	root := t.TempDir()
	ext := filepath.Join(root, "Exports", "DirectoryName")
	mkExtensionDump(t, ext, "Configuration.xml", "ExtensionName")
	mainXML := seedExtensionForm(t, root, "Mixed", "Managed", "<Form/>")
	extXML := seedExtensionForm(t, ext, "Fallback", "Extended", "<Form/>")
	sameXML := seedExtensionForm(t, ext, "SameName", "Ordinary", "<Form/>")
	seedBinaryForm(t, root, "Mixed", "ОбычнаяЙ")
	seedBinaryForm(t, root, "Mixed", "Managed")
	seedBinaryForm(t, root, "Fallback", "BaseOrdinary")
	seedBinaryForm(t, ext, "Fallback", "ExtensionOrdinary")
	seedBinaryForm(t, root, "SameName", "Ordinary")
	seedBinaryForm(t, root, "OnlyBin", "Ordinary")
	seedBinaryForm(t, ext, "OnlyExtensionBin", "Ordinary")

	for _, tc := range []struct {
		label, dir, object, query, extension, xmlPath string
		binary                                        bool
	}{
		{"main XML wins", root, "Mixed", "Managed", "", mainXML, false},
		{"ordinary sibling normalized", root, "Mixed", "обычнаяИ\u0306", "", mainXML, true},
		{"main XML automatic", root, "Mixed", "", "", mainXML, false},
		{"extension selected automatically", root, "Fallback", "", "ExtensionName", extXML, false},
		{"base binary ignored after extension selected", root, "Fallback", "BaseOrdinary", "ExtensionName", extXML, false},
		{"selected extension binary sibling", root, "Fallback", "ExtensionOrdinary", "ExtensionName", extXML, true},
		{"same name extension XML wins", root, "SameName", "Ordinary", "ExtensionName", sameXML, false},
		{"extension selected as root", ext, "Fallback", "Extended", "ExtensionName", extXML, false},
		{"only ordinary named", root, "OnlyBin", "Ordinary", "", "", true},
		{"only ordinary with no name", root, "OnlyBin", "", "", "", true},
		{"absent name on only ordinary", root, "OnlyBin", "Absent", "", "", false},
		{"name from a different branch", root, "OnlyBin", "../Mixed/ОбычнаяЙ", "", "", false},
		{"unselected extension binary ignored", root, "OnlyExtensionBin", "Ordinary", "", "", false},
		{"ordinary in extension as root", ext, "OnlyExtensionBin", "Ordinary", "", "", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got, err := LookupFormFiles(tc.dir, "DataProcessor", tc.object, tc.query)
			if err != nil || got.HasBinaryForm != tc.binary {
				t.Fatalf("LookupFormFiles: %+v, %v", got, err)
			}
			if tc.xmlPath == "" {
				if len(got.XML) != 0 {
					t.Fatalf("unexpected XML: %v", got.XML)
				}
			} else {
				name := filepath.Base(filepath.Dir(filepath.Dir(tc.xmlPath)))
				if len(got.XML) != 1 || got.XML[name] != tc.xmlPath || got.ExtensionFor(name) != tc.extension {
					t.Fatalf("XML lookup changed: %+v, want %s with extension %q", got, tc.xmlPath, tc.extension)
				}
			}
		})
	}

	other := filepath.Join(root, "OtherExtension")
	mkExtensionDump(t, other, "Configuration.xml", "SecondExtension")
	seedExtensionForm(t, other, "Fallback", "Alternative", "<Form/>")
	got, err := LookupFormFiles(root, "DataProcessor", "Fallback", "BaseOrdinary")
	if !errors.Is(err, ErrFormExtensionUnresolved) || len(got.XML) != 0 || got.ExtensionFor("Fallback") != "" || got.HasBinaryForm {
		t.Fatalf("ambiguous sources: %+v, %v", got, err)
	}
}

func TestLookupFormFiles_CommonBinaryAndLinks(t *testing.T) {
	root := t.TempDir()
	common := filepath.Join(root, "CommonForms", "Ordinary", "Ext")
	if err := os.MkdirAll(common, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(common, "Form.bin"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "ordinary", "Missing"} {
		got, err := LookupFormFiles(root, "CommonForm", "Ordinary", query)
		if err != nil || len(got.XML) != 0 || got.HasBinaryForm != (query != "Missing") {
			t.Fatalf("common form, query %q: %+v, %v", query, got, err)
		}
	}

	probed := filepath.Join(root, "DataProcessors", "Probe", "Forms", "Ordinary")
	if err := os.MkdirAll(probed, 0755); err != nil {
		t.Fatal(err)
	}
	// This sibling is inside the dump and outside the selected object.
	if err := os.Symlink(common, filepath.Join(probed, "Ext")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, _ := LookupFormFiles(root, "DataProcessor", "Probe", "Ordinary")
	if got.HasBinaryForm {
		t.Fatal("binary form of a different object was disclosed")
	}

	managed := filepath.Dir(seedExtensionForm(t, root, "WithLink", "Managed", "<Form/>"))
	st := filepath.Join(filepath.Dir(filepath.Dir(managed)), "Linked", "Ext")
	if err := os.MkdirAll(st, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(common, "Form.bin"), filepath.Join(st, "Form.bin")); err != nil {
		t.Fatal(err)
	}
	got, err := LookupFormFiles(root, "DataProcessor", "WithLink", "Linked")
	if err != nil || len(got.XML) != 1 || got.HasBinaryForm {
		t.Fatalf("symlinked bin changed the lookup: %+v, %v", got, err)
	}
}

func TestLookupFormFiles_BinaryFormDoesNotFollowKindLink(t *testing.T) {
	root := t.TempDir()
	ext := filepath.Join(root, "Addon")
	mkExtensionDump(t, ext, "Configuration.xml", "ExtensionName")
	seedBinaryForm(t, ext, "Goods", "Ordinary")
	if err := os.Symlink(filepath.Join("Addon", "DataProcessors"), filepath.Join(root, "DataProcessors")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, query := range []string{"", "Ordinary"} {
		got, err := LookupFormFiles(root, "DataProcessor", "Goods", query)
		if err != nil || len(got.XML) != 0 || got.HasBinaryForm {
			t.Errorf("query %q: unselected binary source: %+v, %v", query, got, err)
		}
	}
	got, err := LookupFormFiles(ext, "DataProcessor", "Goods", "Ordinary")
	if err != nil || len(got.XML) != 0 || !got.HasBinaryForm {
		t.Errorf("ordinary form in its own root: %+v, %v", got, err)
	}
}

func seedBinaryForm(t *testing.T, root, object, form string) {
	t.Helper()
	dir := filepath.Join(root, "DataProcessors", object, "Forms", form, "Ext")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Form.bin"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}
