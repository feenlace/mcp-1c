package tools

import (
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
)

// TestFormatFormStructure_TitleLineBreaksStayOnTheirLine pins that a title
// carrying line breaks (a multi-line label or decoration, as in
// Catalog.AccessGroupProfiles.ItemForm) neither ends the «**Заголовок:**» line
// nor splits a row of the element table. U+2028 is one of the breaks
// strings.Split(s, "\n") cannot see.
func TestFormatFormStructure_TitleLineBreaksStayOnTheirLine(t *testing.T) {
	text := formatFormStructure(&onec.FormStructure{
		Name:  "ItemForm",
		Title: "Profile\n# not a heading # nor this",
		Elements: []onec.FormElement{
			{Name: "Note", Type: "LabelDecoration", Title: "First line\r\nsecond\rthird\nfourth"},
		},
	}, nil)

	if !strings.Contains(text, "**Заголовок:** Profile # not a heading # nor this\n") {
		t.Errorf("form title is not on one line:\n%s", text)
	}
	if !strings.Contains(text, "| Note | LabelDecoration | First line  second third fourth |  |\n") {
		t.Errorf("element row is split:\n%s", text)
	}
}
