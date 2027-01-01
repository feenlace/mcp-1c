package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/feenlace/mcp-1c/onec"
)

// Defaults are conditional. A client supplying them on every call would truncate unpaged results.
const subsystemContentPageSchema = `
	"subsystem_content_offset":{"type":"integer","minimum":0,"maximum":2147483647,"description":"Сколько ссылок в составе подсистемы пропустить. На первой странице укажи 0."},
	"subsystem_content_limit":{"type":"integer","minimum":1,"maximum":500,"description":"Размер страницы состава подсистемы. Если задано только смещение, вернётся до 50 ссылок."}`

type subsystemContentPage struct{ Offset, Limit, Total, Shown int }

func parseSubsystemPage(offsetRaw, limitRaw json.RawMessage, objectType string) (*subsystemContentPage, error) {
	if offsetRaw == nil && limitRaw == nil {
		return nil, nil
	}
	page := &subsystemContentPage{Limit: 50}
	for _, field := range []struct {
		name string
		raw  json.RawMessage
		dest *int
	}{{"subsystem_content_offset", offsetRaw, &page.Offset}, {"subsystem_content_limit", limitRaw, &page.Limit}} {
		if field.raw == nil {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(field.raw), []byte("null")) {
			return nil, InvalidParams(fmt.Errorf("%s must not be null", field.name))
		}
		var n JSONInteger
		if err := n.unmarshalJSON(field.raw, field.name); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
		*field.dest = int(n)
	}
	if objectType != "Subsystem" {
		return nil, fmt.Errorf("subsystem_content_offset and subsystem_content_limit require object_type=Subsystem")
	}
	if page.Offset < 0 || page.Offset > 2147483647 {
		return nil, fmt.Errorf("В subsystem_content_offset укажите целое число от 0 до 2147483647.")
	}
	if page.Limit < 1 || page.Limit > 500 {
		return nil, fmt.Errorf("В subsystem_content_limit укажите целое число от 1 до 500.")
	}
	return page, nil
}

func pageSubsystemObject(obj *onec.ObjectStructure, page subsystemContentPage) (onec.ObjectStructure, subsystemContentPage) {
	out := *obj
	take := func(items []string) []string {
		// nil means no direct links were read. An empty non-nil slice means they fell outside the page.
		sorted := append([]string(nil), items...)
		sort.Strings(sorted)
		start := page.Total
		page.Total += len(sorted)
		lo := int(max(0, min(int64(len(sorted)), int64(page.Offset)-int64(start))))
		hi := int(max(int64(lo), min(int64(len(sorted)), int64(page.Offset)-int64(start)+int64(page.Limit))))
		page.Shown += hi - lo
		return sorted[lo:hi]
	}
	out.Content = take(obj.Content)
	var walk func([]onec.SubsystemNode) []onec.SubsystemNode
	walk = func(nodes []onec.SubsystemNode) []onec.SubsystemNode {
		result := append([]onec.SubsystemNode(nil), nodes...)
		sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
		for i := range result {
			result[i].Content = take(result[i].Content)
			result[i].Subsystems = walk(result[i].Subsystems)
		}
		return result
	}
	out.Subsystems = walk(obj.Subsystems)
	return out, page
}

func writeSubsystemPageNote(b *strings.Builder, page subsystemContentPage) {
	fmt.Fprintf(b, "> Показано вхождений ссылок: %d из %d. Смещение: %d. Лимит: %d. ", page.Shown, page.Total, page.Offset, page.Limit)
	b.WriteString("Учтены только прочитанные ссылки во всей ветке.")
	if page.Shown == 0 {
		b.WriteString(" На этой странице ссылок нет.")
	} else if next := page.Offset + page.Shown; next < page.Total {
		fmt.Fprintf(b, " Повторите тот же запрос к get_object_structure с subsystem_content_offset=%d.", next)
	}
	b.WriteString("\n\n")
}
