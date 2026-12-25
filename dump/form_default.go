package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// DefaultFormChoice associates a discovered form with its first metadata default.
type DefaultFormChoice struct {
	Name     string
	Property string
}

// DefaultForms reads present defaults in priority order from the metadata beside the forms.
func DefaultForms(dumpDir, objectType, objectName string, forms map[string]string) []DefaultFormChoice {
	kind, ok := appliedKind(objectType)
	if !ok {
		for en, ru := range serviceKindEnToRu {
			if SameName(CategoryNameRu(objectType), ru) {
				kind = en
				break
			}
		}
	}
	if kind == "" {
		return nil
	}
	var formPath string
	for _, path := range forms {
		formPath = path
		break
	}
	if formPath == "" {
		return nil
	}
	objectDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(formPath))))
	folder := filepath.Base(filepath.Dir(objectDir))
	prefix, err := filepath.Rel(dumpDir, filepath.Dir(filepath.Dir(objectDir)))
	if err != nil {
		return nil
	}
	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	obj, _, err := readSummarySelectedObject(context.Background(), root, prefix, folder, kind, objectName)
	if err != nil {
		return nil
	}
	properties := obj.child("Properties")
	var choices []DefaultFormChoice
	seen := make(map[string]bool)
	for _, prop := range []string{"DefaultObjectForm", "DefaultListForm", "DefaultChoiceForm", "DefaultForm"} {
		ref := strings.Split(strings.TrimSpace(properties.value(prop)), ".")
		if len(ref) != 4 || !SameName(ref[0], kind) || !SameName(ref[1], objectName) || !SameName(ref[2], "Form") {
			continue
		}
		if name, ok := FormNamed(forms, ref[3]); ok && !seen[name] {
			choices = append(choices, DefaultFormChoice{Name: name, Property: prop})
			seen[name] = true
		}
	}
	return choices
}
