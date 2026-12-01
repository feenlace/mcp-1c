package dump

import "testing"

// TestModuleNameRu pins the English module names the module filter accepts: the
// file names of moduleNameSuffixes and configModuleNames without ".bsl", in any
// case. A Russian name, the ambiguous "Module" and anything unknown pass through.
func TestModuleNameRu(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"ObjectModule", "МодульОбъекта"},
		{"managermodule", "МодульМенеджера"},
		{"RecordSetModule", "МодульНабораЗаписей"},
		{"CommandModule", "МодульКоманды"},
		{"ValueManagerModule", "МодульМенеджераЗначения"},
		{"SessionModule", "МодульСеанса"},
		{"МодульМенеджера", "МодульМенеджера"},
		{"Module", "Module"},
		{"FormModule", "FormModule"},
		{"", ""},
	} {
		if got := ModuleNameRu(tt.in); got != tt.want {
			t.Errorf("ModuleNameRu(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
