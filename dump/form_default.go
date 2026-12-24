package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// DefaultForm selects a present object form using the metadata beside those forms.
func DefaultForm(dumpDir, objectType, objectName string, forms map[string]string) (string, string) {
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
		return "", ""
	}
	var formPath string
	for _, path := range forms {
		formPath = path
		break
	}
	if formPath == "" {
		return "", ""
	}
	objectDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(formPath))))
	folder := filepath.Base(filepath.Dir(objectDir))
	prefix, err := filepath.Rel(dumpDir, filepath.Dir(filepath.Dir(objectDir)))
	if err != nil {
		return "", ""
	}
	root, err := os.OpenRoot(dumpDir)
	if err != nil {
		return "", ""
	}
	defer root.Close()
	obj, _, err := readSummarySelectedObject(context.Background(), root, prefix, folder, kind, objectName)
	if err != nil {
		return "", ""
	}
	properties := obj.child("Properties")
	for _, prop := range []string{"DefaultObjectForm", "DefaultListForm", "DefaultChoiceForm", "DefaultForm"} {
		ref := strings.Split(strings.TrimSpace(properties.value(prop)), ".")
		if len(ref) != 4 || !SameName(ref[0], kind) || !SameName(ref[1], objectName) || !SameName(ref[2], "Form") {
			continue
		}
		if name, ok := FormNamed(forms, ref[3]); ok {
			return name, prop
		}
	}
	return "", ""
}
