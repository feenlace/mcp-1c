package dump

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MetadataPredefined reports completeness for the selected object's predefined data.
type MetadataPredefined struct {
	Status string                    `json:"status"`
	Offset *int                      `json:"offset,omitempty"`
	Limit  *int                      `json:"limit,omitempty"`
	Total  *int                      `json:"total,omitempty"`
	Items  *[]MetadataPredefinedItem `json:"items,omitempty"`
}

type MetadataPredefinedItem struct {
	Name        string    `json:"name"`
	Code        string    `json:"code"`
	Description string    `json:"description"`
	IsFolder    *bool     `json:"is_folder,omitempty"`
	Parent      string    `json:"parent,omitempty"`
	Types       *[]string `json:"types,omitempty"`
}

type summarySidecarSource struct {
	doc    *summaryXML
	source MetadataSource
}

func predefinedType(kind string) string {
	switch kind {
	case "Catalog":
		return "CatalogPredefinedItems"
	case "ChartOfAccounts":
		return "ChartOfAccountsPredefinedItems"
	case "ChartOfCharacteristicTypes":
		return "PlanOfCharacteristicKindPredefinedItems"
	case "ChartOfCalculationTypes":
		return "CalculationTypePredefinedItems"
	}
	return ""
}

func validatePredefinedSelection(sel MetadataSelection) error {
	if sel.PredefinedOffset == nil && sel.PredefinedLimit == nil {
		return nil
	}
	kind, ok := summaryKindOf(sel.ObjectType)
	if sel.Kind != "object" || !ok || predefinedType(kind.element) == "" {
		return fmt.Errorf("predefined_offset and predefined_limit require kind=object and Catalog, ChartOfAccounts, ChartOfCharacteristicTypes or ChartOfCalculationTypes")
	}
	if sel.PredefinedOffset != nil && (*sel.PredefinedOffset < 0 || *sel.PredefinedOffset > 2147483647) {
		return fmt.Errorf("В predefined_offset укажите целое число от 0 до 2147483647.")
	}
	if sel.PredefinedLimit != nil && (*sel.PredefinedLimit < 1 || *sel.PredefinedLimit > 500) {
		return fmt.Errorf("В predefined_limit укажите целое число от 1 до 500.")
	}
	return nil
}

func predefinedRootMatches(doc *summaryXML, kind string) bool {
	return doc.name == "PredefinedData" &&
		(doc.space == "" || doc.space == "http://v8.1c.ru/8.3/xcf/predef") &&
		(doc.xsiType == nil || *doc.xsiType == predefinedType(kind))
}

// Find the additional file only beside the actual selected descriptor.
func summarySidecarPath(root dumpReadRoot, descriptor, filename string) (string, string) {
	parent := filepath.Dir(descriptor)
	name := strings.TrimSuffix(filepath.Base(descriptor), filepath.Ext(descriptor))
	entries, err := readDirInRoot(root, parent)
	if err != nil {
		return "", "unavailable"
	}
	match := func(entries []os.DirEntry, name string) (os.DirEntry, bool) {
		var found os.DirEntry
		for _, entry := range entries {
			if SameName(entry.Name(), name) {
				if found != nil {
					return nil, false
				}
				found = entry
			}
		}
		return found, true
	}
	object, unique := match(entries, name)
	if !unique || object != nil && !object.IsDir() {
		return "", "unavailable"
	}
	if object == nil {
		return "", "missing"
	}
	objectDir := filepath.Join(parent, object.Name())
	entries, err = readDirInRoot(root, objectDir)
	if err != nil {
		return "", "unavailable"
	}
	extEntry, unique := match(entries, "Ext")
	if !unique || extEntry != nil && !extEntry.IsDir() {
		return "", "unavailable"
	}
	ext, err := summaryFixedDir(root, objectDir, "Ext", entries)
	if err != nil {
		return "", "unavailable"
	}
	if ext == "" {
		return "", "missing"
	}
	entries, err = readDirInRoot(root, ext)
	if err != nil {
		return "", "unavailable"
	}
	file, unique := match(entries, filename)
	if !unique {
		return "", "unavailable"
	}
	if file == nil {
		return "", "missing"
	}
	return filepath.Join(ext, file.Name()), ""
}

func readSummaryPredefined(ctx context.Context, root dumpReadRoot, folder, kind string, descriptor MetadataSource, cached *summarySidecarSource, sel MetadataSelection, result *MetadataSummary) error {
	finish := func(status, warning string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		result.Predefined = &MetadataPredefined{Status: status}
		if warning != "" {
			result.Warnings = append(result.Warnings, warning)
		}
		return nil
	}
	const retry = "; check and re-export the object's XML in hierarchical format"
	if !SameName(filepath.Base(filepath.Dir(descriptor.Path)), folder) {
		return finish("unsupported", "predefined: unsupported descriptor layout"+retry)
	}
	path, status := summarySidecarPath(root, descriptor.Path, "Predefined.xml")
	if status == "unavailable" || status == "missing" && cached != nil {
		return finish("unavailable", "predefined: additional XML path is unavailable or ambiguous"+retry)
	}
	if status == "missing" {
		return finish(status, "")
	}
	var doc *summaryXML
	var source MetadataSource
	if cached != nil {
		if cached.source.Path != filepath.ToSlash(path) {
			return finish("unavailable", "predefined: additional XML path changed during selection"+retry)
		}
		doc, source = cached.doc, cached.source
	} else {
		var err error
		doc, source, err = summaryRead(ctx, root, path)
		if err != nil {
			if source.SHA256 != "" {
				return finish("invalid", "predefined: malformed or excessive XML"+retry)
			}
			return finish("unavailable", "predefined: additional XML cannot be safely read"+retry)
		}
	}
	if doc.outsideText {
		return finish("invalid", "predefined: text outside the XML root"+retry)
	}
	if !predefinedRootMatches(doc, kind) {
		return finish("unsupported", "predefined: unsupported document root or type"+retry)
	}
	offset, limit := 0, 50
	if sel.PredefinedOffset != nil {
		offset = *sel.PredefinedOffset
	}
	if sel.PredefinedLimit != nil {
		limit = *sel.PredefinedLimit
	}
	page, status := predefinedPage(ctx, doc, kind, offset, limit)
	if err := ctx.Err(); err != nil {
		return err
	}
	switch status {
	case "invalid":
		return finish(status, "predefined: inconsistent item structure or identity"+retry)
	case "unsupported":
		return finish(status, "predefined: unsupported item hierarchy"+retry)
	case "unavailable":
		return finish(status, "predefined: page exceeds the parent text size limit; reduce predefined_limit")
	case "partial":
		result.Warnings = append(result.Warnings, "predefined: some item fields could not be read"+retry)
	}
	result.Predefined = page
	result.Sources = append(result.Sources, source)
	return nil
}

func predefinedPage(ctx context.Context, doc *summaryXML, kind string, offset, limit int) (*MetadataPredefined, string) {
	items := []MetadataPredefinedItem{}
	seen := map[string]bool{}
	total, parentBytes := 0, 0
	partial := false
	var hiddenHierarchy func(*summaryXML) bool
	hiddenHierarchy = func(n *summaryXML) bool {
		for _, child := range n.children {
			if child.name == "Item" || child.name == "ChildItems" || hiddenHierarchy(child) {
				return true
			}
		}
		return false
	}
	var walk func(*summaryXML, string) string
	walk = func(list *summaryXML, parent string) string {
		if strings.TrimSpace(list.text) != "" {
			return "invalid"
		}
		for _, node := range list.children {
			if ctx.Err() != nil {
				return "invalid"
			}
			if node.name != "Item" {
				return "unsupported"
			}
			if strings.TrimSpace(node.text) != "" {
				return "invalid"
			}
			fields := map[string]*summaryXML{}
			for _, field := range node.children {
				if fields[field.name] != nil {
					return "invalid"
				}
				fields[field.name] = field
				if field.name == "Item" || field.name != "ChildItems" && hiddenHierarchy(field) {
					return "unsupported"
				}
			}
			name := fields["Name"]
			if name == nil || len(name.children) != 0 || strings.TrimSpace(name.text) == "" {
				return "invalid"
			}
			item := MetadataPredefinedItem{Name: strings.TrimSpace(name.text), Parent: parent}
			key := eventSourceNameKey(item.Name)
			if seen[key] {
				return "invalid"
			}
			seen[key] = true
			for _, field := range node.children {
				switch field.name {
				case "Code", "Description":
					if len(field.children) != 0 {
						partial = true
					} else if field.name == "Code" {
						item.Code = strings.TrimSpace(field.text)
					} else {
						item.Description = strings.TrimSpace(field.text)
					}
				case "Name", "IsFolder", "ChildItems":
				case "Type":
					partial = partial || kind != "ChartOfCharacteristicTypes" && len(field.children) != 0
				case "AccountType", "AccountingFlags", "ExtDimensionTypes", "Order", "OffBalance":
					partial = partial || kind != "ChartOfAccounts" && len(field.children) != 0
				case "ActionPeriodIsBase":
					partial = partial || kind != "ChartOfCalculationTypes" && len(field.children) != 0
				default:
					if len(field.children) != 0 {
						partial = true
					}
				}
			}
			folder := false
			if field := fields["IsFolder"]; field != nil {
				switch strings.TrimSpace(field.text) {
				case "true", "1":
					folder = true
					fallthrough
				case "false", "0":
					if len(field.children) == 0 {
						item.IsFolder = &folder
					}
				}
			} else if kind == "ChartOfAccounts" || kind == "ChartOfCalculationTypes" {
				item.IsFolder = &folder
			}
			if item.IsFolder == nil {
				partial = true
			}
			if kind == "ChartOfCharacteristicTypes" {
				types := []string{}
				if typ := fields["Type"]; typ != nil {
					values, unsupported := summaryList(typ, "Type", "TypeSet", "NumberQualifiers", "StringQualifiers", "DateQualifiers")
					types = append(types, values...)
					partial = partial || unsupported
				}
				if len(types) == 0 && (item.IsFolder == nil || !*item.IsFolder) {
					partial = true
				}
				item.Types = &types
			}
			if total >= offset && len(items) < limit {
				parentBytes += len(parent)
				if parentBytes > summaryMaxXML {
					return "unavailable"
				}
				items = append(items, item)
			}
			total++
			if children := fields["ChildItems"]; children != nil {
				if status := walk(children, item.Name); status != "" {
					return status
				}
			}
		}
		return ""
	}
	if status := walk(doc, ""); status != "" {
		return nil, status
	}
	status := "ok"
	if partial {
		status = "partial"
	}
	return &MetadataPredefined{Status: status, Offset: &offset, Limit: &limit, Total: &total, Items: &items}, status
}
