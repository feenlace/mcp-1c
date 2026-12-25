package dump

import (
	"slices"
	"testing"
)

// TestParseFormXML_ExtendedTooltipEvents: the handlers of an extended tooltip
// are listed on the element it belongs to, under a prefixed event name, and the
// tooltip itself still does not become an element.
func TestParseFormXML_ExtendedTooltipEvents(t *testing.T) {
	const tooltip = `<ExtendedTooltip name="Подсказка" id="10"><Events><Event name="URLProcessing">ПоСсылке</Event></Events></ExtendedTooltip>`
	fromTooltip := FormHandlerInfo{Event: "ExtendedTooltip.URLProcessing", Handler: "ПоСсылке"}
	onChange := FormHandlerInfo{Event: "OnChange", Handler: "ПриИзменении"}

	for _, tc := range []struct {
		name, body string
		want       []FormHandlerInfo
	}{
		{"tooltip only", tooltip, []FormHandlerInfo{fromTooltip}},
		{"tooltip before own events",
			tooltip + `<Events><Event name="OnChange">ПриИзменении</Event></Events>`,
			[]FormHandlerInfo{fromTooltip, onChange}},
		{"tooltip after own events",
			`<Events><Event name="OnChange">ПриИзменении</Event></Events>` + tooltip,
			[]FormHandlerInfo{onChange, fromTooltip}},
		{"same event and handler on both",
			tooltip + `<Events><Event name="URLProcessing">ПоСсылке</Event></Events>`,
			[]FormHandlerInfo{fromTooltip, {Event: "URLProcessing", Handler: "ПоСсылке"}}},
		{"tooltip with other children",
			`<ExtendedTooltip name="Подсказка" id="10"><Title><v8:item><v8:lang>ru</v8:lang><v8:content>Текст</v8:content></v8:item></Title>` +
				`<ContextMenu name="Меню" id="11"><Events><Event name="Click">Чужой</Event></Events></ContextMenu>` +
				`<Events><Event name="URLProcessing">ПоСсылке</Event><Event name="Click">ПоНажатию</Event></Events></ExtendedTooltip>`,
			[]FormHandlerInfo{fromTooltip, {Event: "ExtendedTooltip.Click", Handler: "ПоНажатию"}}},
		{"other service elements",
			`<ContextMenu name="Меню" id="12"><Events><Event name="Click">Чужой</Event></Events></ContextMenu>` +
				`<SearchStringAddition name="Поиск" id="13"><Events><Event name="OnChange">Чужой</Event></Events></SearchStringAddition>` + tooltip,
			[]FormHandlerInfo{fromTooltip}},
		{"empty tooltip", `<ExtendedTooltip name="Подсказка" id="10"/>`, nil},
		{"empty events", `<ExtendedTooltip name="Подсказка" id="10"><Events/></ExtendedTooltip>`, nil},
		{"empty handler", `<ExtendedTooltip name="Подсказка" id="10"><Events><Event name="URLProcessing"/></Events></ExtendedTooltip>`, nil},
		{"no tooltip", `<Events><Event name="OnChange">ПриИзменении</Event></Events>`, []FormHandlerInfo{onChange}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form, err := parseFormXMLData(elementTagForm(
				`<InputField name="Поле" id="1">` + tc.body + `<DataPath>Объект.Поле</DataPath></InputField><InputField name="Соседнее" id="2"/>`))
			if err != nil {
				t.Fatal(err)
			}
			if len(form.Elements) != 2 || form.Elements[0].Name != "Поле" || form.Elements[1].Name != "Соседнее" {
				t.Fatalf("elements = %+v, want Поле and Соседнее only", form.Elements)
			}
			if !slices.Equal(form.Elements[0].Events, tc.want) {
				t.Errorf("events = %+v, want %+v", form.Elements[0].Events, tc.want)
			}
			// Both would be wrong if the reader lost its place after the tooltip.
			if form.Elements[0].DataPath != "Объект.Поле" || len(form.Elements[1].Events) != 0 {
				t.Errorf("content after the tooltip was misread: %+v", form.Elements)
			}
			if form.Elements[0].Title != "" || len(form.Handlers) != 0 || form.ParseIncomplete {
				t.Errorf("tooltip content leaked: %+v", form)
			}
		})
	}
}

// TestParseFormXML_ExtendedTooltipEventsStayWithTheirOwner: a group, an element
// nested in it and a command bar button each keep their own tooltip's handler.
func TestParseFormXML_ExtendedTooltipEventsStayWithTheirOwner(t *testing.T) {
	tooltip := func(handler string) string {
		return `<ExtendedTooltip name="Подсказка" id="10"><Events><Event name="URLProcessing">` + handler + `</Event></Events></ExtendedTooltip>`
	}
	form, err := parseFormXMLData(elementTagForm(`
<UsualGroup name="Группа" id="1">` + tooltip("Группы") + `
  <ChildItems>
    <Table name="Таблица" id="2">` + tooltip("Таблицы") + `
      <AutoCommandBar name="Панель" id="3">
        <ChildItems><Button name="Кнопка" id="4">` + tooltip("Кнопки") + `</Button></ChildItems>
      </AutoCommandBar>
      <ChildItems><InputField name="Колонка" id="5">` + tooltip("Колонки") + `</InputField></ChildItems>
    </Table>
  </ChildItems>
</UsualGroup>`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Группа": "Группы", "Таблица": "Таблицы", "Кнопка": "Кнопки", "Колонка": "Колонки"}
	if len(form.Elements) != len(want) {
		t.Fatalf("elements = %+v, want %d", form.Elements, len(want))
	}
	for _, e := range form.Elements {
		if !slices.Equal(e.Events, []FormHandlerInfo{{Event: "ExtendedTooltip.URLProcessing", Handler: want[e.Name]}}) {
			t.Errorf("%s: events = %+v, want the handler %q", e.Name, e.Events, want[e.Name])
		}
	}
}
