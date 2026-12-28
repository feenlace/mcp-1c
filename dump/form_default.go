package dump

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// ConfirmsNoOwnForms reports whether the selected dump explicitly describes a
// matching object without own forms. Empty form search results alone are inconclusive.
func (f FormFiles) ConfirmsNoOwnForms(ctx context.Context, objectType, objectName string) bool {
	kind, known := summaryKindOf(objectType)
	if !f.singleSource || f.HasBinaryForm || !known || kind.element == "CommonForm" || !summaryIdentifier(NFC(objectName)) || dumpDirIsNonDir(f.dumpDir) {
		return false
	}
	root, err := os.OpenRoot(f.dumpDir)
	if err != nil {
		return false
	}
	defer root.Close()
	primary, legacy, objectDirs, err := summaryObjectPaths(ctx, root, "", kind.folder, kind.element, objectName, func(dir string) ([]os.DirEntry, error) {
		return readDirInRoot(root, dir)
	})
	if err != nil {
		return false
	}
	object, _, err := readSummarySelectedObjectPaths(ctx, root, kind.element, objectName, primary, legacy)
	if err != nil || object.outsideText || strings.TrimSpace(object.text) != "" {
		return false
	}
	var childLists int
	for _, element := range object.children {
		if element.name != "ChildObjects" {
			continue
		}
		childLists++
		if strings.TrimSpace(element.text) != "" {
			return false
		}
		for _, child := range element.children {
			if strings.EqualFold(child.name, "Form") {
				return false
			}
		}
	}
	if childLists != 1 {
		return false
	}
	props := object.child("Properties")
	if len(props.child("Name").children) != 0 {
		return false
	}
	belonging := props.child("ObjectBelonging")
	if belonging != nil {
		if len(belonging.children) != 0 || strings.TrimSpace(belonging.text) != "Own" {
			return false
		}
	} else if f.extensionName != "" {
		return false
	}
	for _, property := range props.children {
		name := strings.ToLower(property.name)
		if strings.HasPrefix(name, "default") && strings.HasSuffix(name, "form") &&
			(len(property.children) != 0 || strings.TrimSpace(property.text) != "") {
			return false
		}
	}

	// A descriptor may be in a different supported directory than the object XML.
	for _, dir := range objectDirs {
		entries, err := readDirInRoot(root, dir)
		if err != nil {
			return false
		}
		for _, entry := range entries {
			if !SameName(entry.Name(), "Forms") {
				continue
			}
			forms, err := readDirInRoot(root, filepath.Join(dir, entry.Name()))
			if err != nil || len(forms) != 0 {
				return false
			}
		}
	}
	return true
}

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
