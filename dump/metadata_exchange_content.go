package dump

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

type MetadataExchangeContent struct {
	Status string                         `json:"status"`
	Offset *int                           `json:"offset,omitempty"`
	Limit  *int                           `json:"limit,omitempty"`
	Total  *int                           `json:"total,omitempty"`
	Items  *[]MetadataExchangeContentItem `json:"items,omitempty"`
}
type MetadataExchangeContentItem struct {
	Metadata   string `json:"metadata"`
	AutoRecord string `json:"auto_record"`
}

func validateExchangeContentSelection(sel MetadataSelection) error {
	if sel.ExchangeContentOffset == nil && sel.ExchangeContentLimit == nil {
		return nil
	}
	kind, ok := summaryKindOf(sel.ObjectType)
	if sel.Kind != "object" || !ok || kind.element != "ExchangePlan" {
		return fmt.Errorf("exchange_content_offset and exchange_content_limit require kind=object and ExchangePlan")
	}
	if sel.ExchangeContentOffset != nil && (*sel.ExchangeContentOffset < 0 || *sel.ExchangeContentOffset > 2147483647) {
		return fmt.Errorf("В exchange_content_offset укажите целое число от 0 до 2147483647.")
	}
	if sel.ExchangeContentLimit != nil && (*sel.ExchangeContentLimit < 1 || *sel.ExchangeContentLimit > 500) {
		return fmt.Errorf("В exchange_content_limit укажите целое число от 1 до 500.")
	}
	return nil
}

const exchangeContentNamespace = "http://v8.1c.ru/8.3/xcf/extrnprops"

func exchangeContentRootMatches(doc *summaryXML) bool {
	return doc.name == "ExchangePlanContent" && doc.space == exchangeContentNamespace
}

func readSummaryExchangeContent(ctx context.Context, root dumpReadRoot, descriptor MetadataSource, cached *summarySidecarSource, sel MetadataSelection, result *MetadataSummary) error {
	finish := func(status, detail string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		result.ExchangeContent = &MetadataExchangeContent{Status: status}
		result.Warnings = append(result.Warnings, "exchange_content: "+detail+"; check and re-export the object's XML in hierarchical format")
		return nil
	}
	if !SameName(filepath.Base(filepath.Dir(descriptor.Path)), "ExchangePlans") {
		return finish("unsupported", "unsupported descriptor layout")
	}
	path, status := summarySidecarPath(root, descriptor.Path, "Content.xml")
	if status == "missing" && cached == nil {
		return finish(status, "Content.xml is missing")
	}
	if status == "missing" && cached != nil {
		return finish("unavailable", "Content.xml path changed during selection")
	}
	if status != "" {
		return finish("unavailable", "Content.xml path is unavailable or ambiguous")
	}
	var doc *summaryXML
	var source MetadataSource
	if cached != nil {
		if cached.source.Path != filepath.ToSlash(path) {
			return finish("unavailable", "Content.xml path changed during selection")
		}
		doc, source = cached.doc, cached.source
	} else {
		var err error
		doc, source, err = summaryRead(ctx, root, path)
		if err != nil {
			if source.SHA256 != "" {
				return finish("invalid", "malformed or excessive Content.xml")
			}
			return finish("unavailable", "Content.xml cannot be safely read")
		}
	}
	if doc.outsideText {
		return finish("invalid", "text outside Content.xml root")
	}
	if !exchangeContentRootMatches(doc) {
		return finish("unsupported", "unsupported Content.xml root")
	}
	if strings.TrimSpace(doc.text) != "" {
		return finish("invalid", "unexpected Content.xml text")
	}
	offset, limit := 0, 50
	if sel.ExchangeContentOffset != nil {
		offset = *sel.ExchangeContentOffset
	}
	if sel.ExchangeContentLimit != nil {
		limit = *sel.ExchangeContentLimit
	}
	items := []MetadataExchangeContentItem{}
	for i, node := range doc.children {
		if err := ctx.Err(); err != nil {
			return err
		}
		if node.name != "Item" || node.space != exchangeContentNamespace {
			return finish("unsupported", "unsupported Content.xml element")
		}
		if strings.TrimSpace(node.text) != "" || len(node.children) != 2 {
			return finish("invalid", "invalid Content.xml item")
		}
		fields := map[string]string{}
		for _, field := range node.children {
			if field.space != exchangeContentNamespace || (field.name != "Metadata" && field.name != "AutoRecord") || len(field.children) != 0 {
				return finish("unsupported", "unsupported Content.xml item field")
			}
			if _, exists := fields[field.name]; exists {
				return finish("invalid", "duplicate Content.xml item field")
			}
			fields[field.name] = strings.TrimSpace(field.text)
		}
		if fields["Metadata"] == "" || (fields["AutoRecord"] != "Allow" && fields["AutoRecord"] != "Deny") {
			return finish("invalid", "invalid Content.xml item fields")
		}
		if i >= offset && i-offset < limit {
			items = append(items, MetadataExchangeContentItem{Metadata: fields["Metadata"], AutoRecord: fields["AutoRecord"]})
		}
	}
	total := len(doc.children)
	result.ExchangeContent = &MetadataExchangeContent{Status: "ok", Offset: &offset, Limit: &limit, Total: &total, Items: &items}
	result.Sources = append(result.Sources, source)
	return nil
}
