package dump

import (
	"reflect"
	"testing"
)

// TestParseFormXML_CommandActions: an extension may add its own actions to a command
// of the form it extends, before and after the action of the base form. Every one of
// them is reported, with the moment it is called at.
func TestParseFormXML_CommandActions(t *testing.T) {
	const (
		before   = `<Action callType="Before">ПечатьПеред</Action>`
		after    = `<Action callType="After">ПечатьПосле</Action>`
		override = `<Action callType="Override">ПечатьВместо</Action>`
	)
	print := func(action, callType string) FormCommandInfo {
		return FormCommandInfo{Name: "Печать", Action: action, CallType: callType}
	}
	for _, tt := range []struct {
		name, xml string
		partial   bool
		want      []FormCommandInfo
	}{
		{"before and after", before + after + `</Command>`, false, []FormCommandInfo{print("ПечатьПеред", "Before"), print("ПечатьПосле", "After")}},
		{"the order of the file", after + before + `</Command>`, false, []FormCommandInfo{print("ПечатьПосле", "After"), print("ПечатьПеред", "Before")}},
		{"other children between", before + `<Title><Action>Чужое</Action></Title>` + after + `</Command>`, false, []FormCommandInfo{print("ПечатьПеред", "Before"), print("ПечатьПосле", "After")}},
		{"instead", override + `</Command>`, false, []FormCommandInfo{print("ПечатьВместо", "Override")}},
		{"an ordinary command", `<Action>Печать</Action></Command>`, false, []FormCommandInfo{print("Печать", "")}},
		{"no action", `</Command>`, false, []FormCommandInfo{print("", "")}},
		{"an empty action", `<Action/></Command>`, false, []FormCommandInfo{print("", "")}},
		{"an empty action beside another", `<Action callType="Before"/>` + after + `</Command>`, false, []FormCommandInfo{print("ПечатьПосле", "After")}},
		{"cut in the second action", before + `<Action callType="After">Печать`, true, []FormCommandInfo{print("ПечатьПеред", "Before")}},
		{"cut in the only action", `<Action callType="Before">Печать`, true, []FormCommandInfo{print("", "")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, want := `<Form><Commands><Command name="Печать" id="1">`+tt.xml, tt.want
			if !tt.partial {
				data += `<Command name="Закрыть" id="2"><Action>Закрыть</Action></Command></Commands></Form>`
				want = append(want[:len(want):len(want)], FormCommandInfo{Name: "Закрыть", Action: "Закрыть"})
			}
			form, err := parseFormXMLData([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(form.Commands, want) || form.ParseIncomplete != tt.partial {
				t.Errorf("commands %+v, incomplete %v, want %+v, %v", form.Commands, form.ParseIncomplete, want, tt.partial)
			}
		})
	}
}
