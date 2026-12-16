package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func MetadataSummaryTool() *mcp.Tool {
	return &mcp.Tool{Name: "metadata_summary", Title: "Краткая сводка XML метаданных", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Сводка XML-выгрузки без подключения к базе и без индекса кода. kind=configuration даёт сведения о конфигурации и количество объектов по видам (object_counts) без списка имён. Для состава одного объекта укажи kind=object, поддерживаемый object_type и name. Для подсистемы укажи kind=subsystem и name. Имена форм, макетов и команд указаны в forms, templates и commands, списки ссылок по именам свойств XML в reference_lists, дополнительные типы в type_properties. Нераспознанные сложные свойства и дочерние узлы отмечаются в warnings. Возвращает относительный источник и SHA-256, не утверждает соответствие текущей базе. Не читает модули и не строит граф влияния.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"kind":{"type":"string","enum":["configuration","object","subsystem"]},"object_type":{"type":"string","description":"Вид объекта при kind=object: ключ object_counts из ответа на kind=configuration, например Catalog, CommonModule или DefinedType. Подходят только ключи поддерживаемых видов: часть коллекций, например Interface, object_counts только подсчитывает, и объект такого вида не открывается. Принимается и множественное число (Catalogs), и русское название вида (Справочник, Справочники)."},"name":{"type":"string"}},"required":["kind"]}`)}
}
func NewMetadataSummaryHandler(root string) mcp.ToolHandler {
	return WithToolErrors("Сводка XML метаданных не получена", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var sel dump.MetadataSelection
		decoder := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&sel); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
		if sel.Kind == "" {
			return nil, fmt.Errorf("kind must be configuration, object or subsystem")
		}
		summary, err := dump.ReadMetadataSummary(ctx, root, sel)
		if err != nil {
			return nil, err
		}
		data, _ := json.MarshalIndent(summary, "", "  ")
		return textResult("# Сводка XML метаданных\n\nИсточник: XML-выгрузка, без обращения к базе.\n\n```json\n" + string(data) + "\n```"), nil
	})
}
