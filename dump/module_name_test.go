package dump

import "testing"

// TestModuleNameRu pins the English module names the module filter accepts: the
// file names of moduleNameSuffixes without ".bsl", in any case. A Russian name,
// "Module" (a file name that stands for two types, see moduleTypesOf), a
// configuration module and anything unknown pass
// through: no module type selects a configuration module.
func TestModuleNameRu(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"ObjectModule", "МодульОбъекта"},
		{"managermodule", "МодульМенеджера"},
		{"RecordSetModule", "МодульНабораЗаписей"},
		{"CommandModule", "МодульКоманды"},
		{"ValueManagerModule", "МодульМенеджераЗначения"},
		{"SessionModule", "SessionModule"},
		{"ManagedApplicationModule", "ManagedApplicationModule"},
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
