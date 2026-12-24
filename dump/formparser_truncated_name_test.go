package dump

import (
	"reflect"
	"testing"
)

// TestParseFormXML_CutNameIsNotReported: a file that ends in the middle of a name
// holds only a part of it, and that part reads as the name of something else. What
// was read before the cut stays, and the form is marked as read in part.
func TestParseFormXML_CutNameIsNotReported(t *testing.T) {
	const (
		first    = `<Event name="OnOpen">ПриОткрытии</Event>`
		cut      = `<Event name="URLProcessing">ОткрытьСтраницу`
		whole    = cut + `Справки</Event>`
		inField  = `<Form><ChildItems><InputField name="Поле" id="1">`
		fieldEnd = `</InputField></ChildItems></Form>`
	)
	opened := FormHandlerInfo{Event: "OnOpen", Handler: "ПриОткрытии"}
	both := []FormHandlerInfo{opened, {Event: "URLProcessing", Handler: "ОткрытьСтраницуСправки"}}
	for _, tt := range []struct {
		name, xml string
		partial   bool
		want      []FormHandlerInfo
	}{
		{"cut in the name", first + cut, true, []FormHandlerInfo{opened}},
		{"cut before the closing tag", first + cut + "Справки", true, []FormHandlerInfo{opened}},
		{"cut in the closing tag", first + cut + "Справки</Eve", true, []FormHandlerInfo{opened}},
		{"closed by another tag", first + cut + "</Events>", true, []FormHandlerInfo{opened}},
		{"cut inside a nested tag", first + cut + "<x>", true, []FormHandlerInfo{opened}},
		{"cut after the closing tag", first + whole, true, both},
	} {
		t.Run(tt.name, func(t *testing.T) {
			form, err := parseFormXMLData([]byte("<Form><Events>" + tt.xml))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(form.Handlers, tt.want) || form.ParseIncomplete != tt.partial {
				t.Errorf("form: handlers %+v, incomplete %v, want %+v, %v", form.Handlers, form.ParseIncomplete, tt.want, tt.partial)
			}
			form, err = parseFormXMLData([]byte(inField + "<Events>" + tt.xml))
			if err != nil {
				t.Fatal(err)
			}
			if len(form.Elements) != 1 || !reflect.DeepEqual(form.Elements[0].Events, tt.want) || form.ParseIncomplete != tt.partial {
				t.Errorf("element: %+v, incomplete %v, want events %+v, %v", form.Elements, form.ParseIncomplete, tt.want, tt.partial)
			}
		})
	}

	form, err := parseFormXMLData([]byte(inField + "<Events>" + first + whole + "</Events>" + fieldEnd))
	if err != nil || form.ParseIncomplete || len(form.Elements) != 1 || !reflect.DeepEqual(form.Elements[0].Events, both) {
		t.Errorf("a whole file: %+v, %v", form, err)
	}

	form, err = parseFormXMLData([]byte(inField + "<DataPath>Объект.Контр"))
	if err != nil || !form.ParseIncomplete || len(form.Elements) != 1 || form.Elements[0].DataPath != "" {
		t.Errorf("a cut data path: %+v, %v", form, err)
	}
	form, err = parseFormXMLData([]byte(`<Form><Commands><Command name="Печать"><Action>ПечатьДок`))
	if err != nil || !form.ParseIncomplete || len(form.Commands) != 1 || form.Commands[0].Name != "Печать" || form.Commands[0].Action != "" {
		t.Errorf("a cut command action: %+v, %v", form, err)
	}
}
