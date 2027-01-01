package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// StorageStructureTool returns the MCP tool definition for get_storage_structure.
func StorageStructureTool() *mcp.Tool {
	return &mcp.Tool{
		Name:  "get_storage_structure",
		Title: "Таблицы СУБД объекта",
		Description: "Получить таблицы, колонки и индексы СУБД, в которых платформа 1С хранит выбранный объект метаданных: " +
			"какой таблице вида _Reference123 соответствует справочник, какой колонке вида _Fld456 соответствует реквизит, где лежат табличные части, итоги и регистрация изменений. " +
			"Ответ приходит от самой платформы (ПолучитьСтруктуруХраненияБазыДанных), поэтому имена точные для этой базы. " +
			"Используй, когда нужно сопоставить объект 1С с физическими именами из журнала или плана запроса СУБД. Размеры таблиц и выполнение SQL не предоставляются. " +
			"Для состава реквизитов и типов полей вызывай get_object_structure, этот инструмент показывает только хранение.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"object_type": {
					"type": "string",
					"description": "Тип объекта метаданных, как у get_object_structure: Catalog, Document, InformationRegister, AccumulationRegister, AccountingRegister, CalculationRegister, ChartOfAccounts, ChartOfCharacteristicTypes, ChartOfCalculationTypes, ExchangePlan, BusinessProcess, Task, Enum. У обработок, отчётов, определяемых типов и подсистем таблиц хранения нет. Для поддерживаемых видов принимаются английские и русские названия в единственном и множественном числе, например Catalog, Catalogs, Справочник, Справочники."
				},
				"object_name": {
					"type": "string",
					"description": "Имя объекта метаданных, например Номенклатура или Справочник.Номенклатура. Для короткого имени укажите object_type."
				}
			},
			"required": ["object_name"]
		}`),
	}
}

// NewStorageStructureHandler returns a ToolHandler that fetches the DBMS storage
// structure of one metadata object from the live 1C extension
// (GET /storage/<type>/<name>). There is no offline path: the table numbers are
// assigned by the platform per infobase and are not in a configuration dump.
func NewStorageStructureHandler(client *onec.Client) mcp.ToolHandler {
	return NewStorageStructureHandlerWithErrorMapper(client, nil)
}

// NewStorageStructureHandlerWithErrorMapper can translate a typed live error
// before the common MCP error wrapper renders it.
func NewStorageStructureHandlerWithErrorMapper(client *onec.Client, mapError func(error) error) mcp.ToolHandler {
	if mapError == nil {
		mapError = func(err error) error {
			return fmt.Errorf("Ошибка при получении структуры хранения из 1С. %w", err)
		}
	}
	return WithToolErrors(headingStorage, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input objectInput
		if err := decodeToolArguments(req.Params.Arguments, &input); err != nil {
			return nil, InvalidParams(err)
		}
		kind, name, err := dump.ResolveQualifiedMetadataName(input.ObjectType, input.ObjectName, "object_name")
		if err != nil {
			return nil, err
		}
		if kind == "" || name == "" {
			return nil, fmt.Errorf("Укажите имя в object_name. Для короткого имени нужен также вид объекта в object_type.")
		}
		// The kind and the name go as get_object_structure sends them.
		st, err := client.GetStorageStructure(ctx, dump.CanonicalKind(kind), dump.NFC(name))
		if err != nil {
			return nil, mapError(err)
		}

		return textResult(FormatStorageStructure(st)), nil
	})
}

// FormatStorageStructure renders a storage structure as markdown for composition
// by callers that fetch typed data through onec.Client.GetStorageStructure.
// Every name on the page comes from 1C and is contained with inlineCode where it stands
// alone on a heading line (the same containment formatObjectStructure uses).
// Customer-facing RU: no em/en dash.
func FormatStorageStructure(st *onec.StorageStructure) string {
	var b strings.Builder

	title := st.FullName
	if title == "" {
		title = st.Name
	}
	fmt.Fprintf(&b, "# Хранение %s в СУБД\n\n", inlineCode(title))

	if len(st.Tables) == 0 {
		b.WriteString("Платформа не вернула ни одной таблицы хранения для этого объекта: у него нет собственных таблиц в СУБД.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "Таблиц: %d. Имена колонок даны так, как их видит СУБД; в PostgreSQL они хранятся в нижнем регистре.\n\n", len(st.Tables))
	b.WriteString("Пустые метаданные означают, что платформа не вернула сопоставление с реквизитом; у служебных полей его может не быть.\n\n")

	for _, t := range st.Tables {
		fmt.Fprintf(&b, "## %s (%s)\n", inlineCode(t.StorageName), t.Purpose)
		if t.TableName != "" {
			fmt.Fprintf(&b, "- Имя в языке запросов: %s\n", inlineCode(t.TableName))
		}
		if t.Metadata != "" {
			fmt.Fprintf(&b, "- Метаданные: %s\n", inlineCode(t.Metadata))
		}
		b.WriteByte('\n')

		if len(t.Fields) > 0 {
			b.WriteString("| Поле | Колонка СУБД | Метаданные |\n")
			b.WriteString("|---|---|---|\n")
			for _, f := range t.Fields {
				fmt.Fprintf(&b, "| %s | %s | %s |\n", cell(f.Name), cell(f.StorageName), cell(f.Metadata))
			}
			b.WriteByte('\n')
		}

		if len(t.Indexes) > 0 {
			b.WriteString("Индексы:\n")
			for _, ix := range t.Indexes {
				cols := make([]string, 0, len(ix.Fields))
				for _, f := range ix.Fields {
					cols = append(cols, f.StorageName)
				}
				if ix.Name != "" {
					fmt.Fprintf(&b, "- %s (%s): %s\n", inlineCode(ix.StorageName), ix.Name, strings.Join(cols, ", "))
				} else {
					fmt.Fprintf(&b, "- %s: %s\n", inlineCode(ix.StorageName), strings.Join(cols, ", "))
				}
			}
			b.WriteByte('\n')
		}
	}

	return b.String()
}

// cell makes one table cell out of a datum from 1C: a pipe or a line break
// inside it would otherwise redraw the table.
func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
