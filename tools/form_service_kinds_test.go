package tools

import "testing"

// TestFormFromDump_ReadsServiceKindForms pins the kinds that carry object forms
// without being in dump.metadataTypes: a document journal list form or a
// settings storage form used to be refused as an unknown object type.
func TestFormFromDump_ReadsServiceKindForms(t *testing.T) {
	const formXML = `<?xml version="1.0" encoding="UTF-8"?>
<Form xmlns="http://v8.1c.ru/8.3/xcf/logform">
	<ChildItems>
		<Table name="List" id="1"><DataPath>List</DataPath></Table>
	</ChildItems>
</Form>`
	for _, tc := range []struct{ kind, dir string }{
		{"DocumentJournal", "DocumentJournals"},
		{"SettingsStorage", "SettingsStorages"},
		{"FilterCriterion", "FilterCriteria"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dumpDir := t.TempDir()
			writeDumpForm(t, dumpDir, tc.dir, "Interactions", "ListForm", formXML)

			form, _, _, err := formFromDump(dumpDir, tc.kind, "Interactions", "ListForm")
			if err != nil {
				t.Fatal(err)
			}
			if form.Name != "ListForm" || len(form.Elements) != 1 || form.Elements[0].Name != "List" {
				t.Errorf("form = %+v, want ListForm with the List table", form)
			}
		})
	}
}
