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
		Title: "Profile\n# not a heading\u2028# nor this",
		Elements: []onec.FormElement{
			{Name: "Note", Type: "LabelDecoration", Title: "First line\r\nsecond\rthird\nfourth"},
		},
	}, nil)

	if !strings.Contains(text, "**Заголовок:** Profile # not a heading # nor this\n") {
		t.Errorf("form title is not on one line:\n%s", text)
	}
	if !strings.Contains(text, "| Note | LabelDecoration | First line second third fourth |  |\n") {
		t.Errorf("element row is split:\n%s", text)
	}
}

// TestFormatFormStructure_ElementTitleBreaksMatchTheFormTitle pins that the
// title cell of an element and the form's title line treat one set of line
// breaks alike: every break a markdown renderer honours becomes one space in
// both, CRLF counting as one break.
func TestFormatFormStructure_ElementTitleBreaksMatchTheFormTitle(t *testing.T) {
	for _, br := range []string{"\r\n", "\r", "\n", "\v", "\f", "\u0085", "\u2028", "\u2029"} {
		title := "First" + br + "second|third"
		out := formatFormStructure(&onec.FormStructure{
			Name:     "Form",
			Title:    title,
			Elements: []onec.FormElement{{Name: "Field", Type: "Input", Title: title}},
		}, nil)
		if !strings.Contains(out, "**Заголовок:** First second|third\n") {
			t.Errorf("break %q: the form title is not on one line:\n%s", br, out)
		}
		if !strings.Contains(out, "| Field | Input | First second\\|third |") {
			t.Errorf("break %q: the element title cell is not on one line:\n%s", br, out)
		}
	}
}
