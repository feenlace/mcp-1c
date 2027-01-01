package dump

import (
	"context"
	"fmt"
	"strings"
)

// MetadataCommonContent is one page of the composition of a common attribute.
// Total counts the items that could be read.
type MetadataCommonContent struct {
	Status string                       `json:"status"`
	Offset *int                         `json:"offset,omitempty"`
	Limit  *int                         `json:"limit,omitempty"`
	Total  *int                         `json:"total,omitempty"`
	Items  *[]MetadataCommonContentItem `json:"items,omitempty"`
}

// MetadataCommonContentItem keeps Use beside the object: an object may be listed
// as an excluded one.
type MetadataCommonContentItem struct {
	Metadata              string `json:"metadata"`
	Use                   string `json:"use"`
	ConditionalSeparation string `json:"conditional_separation,omitempty"`
}

func validateCommonContentSelection(sel MetadataSelection) error {
	if sel.CommonContentOffset == nil && sel.CommonContentLimit == nil {
		return nil
	}
	kind, ok := summaryKindOf(sel.ObjectType)
	if sel.Kind != "object" || !ok || kind.element != "CommonAttribute" {
		return fmt.Errorf("common_content_offset and common_content_limit require kind=object and CommonAttribute")
	}
	if sel.CommonContentOffset != nil && (*sel.CommonContentOffset < 0 || *sel.CommonContentOffset > 2147483647) {
		return fmt.Errorf("В common_content_offset укажите целое число от 0 до 2147483647.")
	}
	if sel.CommonContentLimit != nil && (*sel.CommonContentLimit < 1 || *sel.CommonContentLimit > 500) {
		return fmt.Errorf("В common_content_limit укажите целое число от 1 до 500.")
	}
	return nil
}

func readSummaryCommonContent(ctx context.Context, content *summaryXML, sel MetadataSelection, result *MetadataSummary) error {
	offset, limit := 0, 50
	if sel.CommonContentOffset != nil {
		offset = *sel.CommonContentOffset
	}
	if sel.CommonContentLimit != nil {
		limit = *sel.CommonContentLimit
	}
	items := []MetadataCommonContentItem{}
	total := 0
	partial := strings.TrimSpace(content.text) != ""
	for _, node := range content.children {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, complete := summaryCommonContentItem(node)
		partial = partial || !complete
		if item.Metadata == "" {
			continue
		}
		if total >= offset && len(items) < limit {
			items = append(items, item)
		}
		total++
	}
	status := "ok"
	if partial {
		status = "partial"
		result.Warnings = append(result.Warnings, "unsupported complex property: "+content.name)
		if total == 0 {
			result.CommonContent = &MetadataCommonContent{Status: "unsupported"}
			return nil
		}
	}
	result.CommonContent = &MetadataCommonContent{Status: status, Offset: &offset, Limit: &limit, Total: &total, Items: &items}
	return nil
}

// summaryCommonContentItem returns the known fields of an item and whether the item
// holds nothing else. An item without its object is returned empty.
func summaryCommonContentItem(node *summaryXML) (MetadataCommonContentItem, bool) {
	var item MetadataCommonContentItem
	if node.name != "Item" {
		return item, false
	}
	complete := strings.TrimSpace(node.text) == ""
	seen := map[string]bool{}
	for _, field := range node.children {
		if len(field.children) != 0 || seen[field.name] {
			complete = false
			continue
		}
		seen[field.name] = true
		value := strings.TrimSpace(field.text)
		switch field.name {
		case "Metadata":
			item.Metadata = value
		case "Use":
			item.Use = value
		case "ConditionalSeparation":
			item.ConditionalSeparation = value
		default:
			complete = false
		}
	}
	return item, complete && item.Metadata != "" && item.Use != ""
}
