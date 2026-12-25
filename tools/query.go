package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultQueryLimit = 100
	maxQueryLimit     = 1000
)

// queryInput extends queryLimitInput with query parameters for execute_query.
type queryInput struct {
	queryLimitInput
	Parameters        map[string]any  `json:"parameters,omitempty"`
	IncludeReferences json.RawMessage `json:"include_references,omitempty"`
}

type queryRequest struct {
	onec.QueryRequest
	IncludeReferences bool `json:"include_references,omitempty"`
}

// queryResponse preserves JSON numbers only for execute_query.
type queryResponse struct {
	onec.QueryResult
	References json.RawMessage `json:"references"`
}

func (r *queryResponse) UnmarshalJSON(data []byte) error {
	type result queryResponse
	var value result
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*r = queryResponse(value)
	return nil
}

// QueryTool returns the MCP tool definition for execute_query.
func QueryTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "execute_query",
		Title:       "Выполнить запрос к данным",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Выполнить запрос на языке 1С (ВЫБРАТЬ/SELECT) и получить данные из базы: " +
			"список элементов справочника, документы за период, остатки, обороты, сведения из регистров. " +
			"Используй когда нужно найти, посчитать или вывести конкретные данные. Поддерживает параметры через &Имя. " +
			"Имена таблиц: Справочник.X, Документ.X, РегистрНакопления.X, РегистрСведений.X (единственное число, НЕ Справочники/Документы). " +
			"Перечисление в запросе тоже таблица (Перечисление.Имя, поле Ссылка, по строке на значение); конкретное значение задаёт ЗНАЧЕНИЕ(Перечисление.Имя.Значение) в WHERE/CASE. " +
			"Виртуальные таблицы регистров: РегистрНакопления.X.Остатки(&Период), .Обороты(&НачалоПериода, &КонецПериода), " +
			"РегистрСведений.X.СрезПоследних(&Период). " +
			"Имена полей бери из get_object_structure.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {
					"type": "string",
					"description": "Текст запроса на языке запросов 1С. Только ВЫБРАТЬ/SELECT, перед ними допустимы строки комментариев //. Параметры указывай через &ИмяПараметра."
				},
				"limit": {
					"type": "integer",
					"description": "Максимальное количество строк выдачи (по умолчанию 100, максимум 1000). Запрос может выполниться целиком. Для явного ограничения числа строк результата указывай ПЕРВЫЕ N или TOP N в тексте запроса."
				},
				"parameters": {
					"type": "object",
					"description": "Параметры без амперсанда: для &Склад в тексте запроса передай {\"Склад\":\"Основной\"}. В имени допустимы буквы, цифры и подчёркивание, первой не может быть цифра. Регистр букв в имени не различается. Значения: строки, числа, bool, null, ISO-даты и массивы простых значений для В (&Список). Ссылка передаётся отдельным параметром: {\"catalog_name\":\"Organizations\",\"uuid\":\"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11\"} или {\"document_name\":\"CountDocs\",\"uuid\":\"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11\"}. UUID берите из reference в результате include_references. Строка UUID или представления остаётся строкой, сравнение со ссылкой может дать пустую выборку. Уточните тип сравниваемого поля в get_object_structure. Даже корректная ссылка другого типа может дать пустую выборку. Если поле Склад допускает ссылку справочника Склады, передавайте reference из этого справочника. Для поиска склада по имени сравнивайте его реквизит, например Склад.Наименование = &ИмяСклада. Для предопределённых и пустых ссылок используйте ЗНАЧЕНИЕ(). Типизированные ссылки доступны через HTTP-расширение 0.4.12 и совместимую внешнюю обработку EPF."
				},
				"include_references": {
					"type": "boolean",
					"description": "Получить отдельный JSON-массив reference с типом и UUID непустых ссылок справочников и документов. Используйте объект reference как параметр запроса соответствующего типа или reference справочника, допустимого для поля organization.field, в count_records.organization.reference. По умолчанию false. Доступно через HTTP-расширение 0.4.12 и совместимую внешнюю обработку EPF."
				}
			},
			"required": ["query"]
		}`),
	}
}

// queryNotSelectMsg names both keywords, which is also what keeps the existing
// assertion in query_test.go green.
//
// Customer-facing RU: no тире.
const queryNotSelectMsg = "разрешены только запросы, начинающиеся с ВЫБРАТЬ или SELECT. " +
	"Этот инструмент только читает данные, изменяющий запрос 1С не выполнит"

// NewQueryHandler returns a ToolHandler that executes a read-only query in 1C.
func NewQueryHandler(client *onec.Client) mcp.ToolHandler {
	return WithToolErrors(headingQuery, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input queryInput
		decoder := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
		decoder.UseNumber()
		if err := decoder.Decode(&input); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, InvalidParams(fmt.Errorf("ожидался один JSON-объект аргументов"))
		}
		if input.Query == "" {
			return nil, fmt.Errorf("query is required")
		}

		// Client-side read-only check (hint for LLM callers).
		// Server-side 1C extension enforces read-only execution.
		//
		// The trimmed text is what gets sent, because the extension applies the
		// same rule in the opposite order: it truncates to ten characters and
		// trims afterwards (ЗапросPOST in
		// extension/src/HTTPServices/MCPService/Ext/Module.bsl). ВЫБРАТЬ is
		// seven characters, so leading whitespace eats the keyword and the
		// extension answers 400 for a query that visibly starts with it.
		// Sending the trimmed text removes the divergence at the source.
		queryText := commentsAfterKeyword(input.Query)
		prefix := queryText
		if len(prefix) > 30 {
			prefix = prefix[:30]
		}
		upper := strings.ToUpper(prefix)
		if !strings.HasPrefix(upper, "ВЫБРАТЬ") && !strings.HasPrefix(upper, "SELECT") {
			return nil, errors.New(queryNotSelectMsg)
		}

		limit := clampLimit(int(input.Limit), defaultQueryLimit, maxQueryLimit)

		includeReferences := false
		if len(input.IncludeReferences) != 0 {
			switch string(input.IncludeReferences) {
			case "true":
				includeReferences = true
			case "false":
			default:
				return nil, InvalidParams(fmt.Errorf("include_references должен быть булевым значением"))
			}
		}

		hasReferences := false
		parameters := make(map[string]any, len(input.Parameters))
		names := make(map[string]string, len(input.Parameters)) // lower case to the name sent
		for given, value := range input.Parameters {
			// 1C has no structure key with a decomposed «й», so the name goes composed.
			name := dump.NFC(given)
			if !onec.ValidIdentifier(name) {
				return nil, InvalidParams(fmt.Errorf("параметр %q: "+queryParameterNameAdvice, given))
			}
			if other, twice := names[strings.ToLower(name)]; twice {
				return nil, InvalidParams(fmt.Errorf("параметр %q передан дважды: "+queryParameterCaseAdvice, min(name, other)))
			}
			names[strings.ToLower(name)] = name
			parameters[name] = value
			if object, ok := value.(map[string]any); ok {
				reference, valid := parseQueryReference(object)
				if !valid {
					return nil, InvalidParams(errors.New(queryReferenceShapeAdvice))
				}
				parameters[name] = reference
				hasReferences = true
			} else if queryArrayContainsObject(value) {
				return nil, InvalidParams(errors.New(queryReferenceShapeAdvice))
			}
		}
		needsReferences := includeReferences || hasReferences
		body := queryRequest{
			QueryRequest:      onec.QueryRequest{Query: queryText, Limit: limit, Parameters: parameters},
			IncludeReferences: includeReferences,
		}
		var result queryResponse
		if err := client.Post(ctx, "/query", body, &result); err != nil {
			var status *onec.StatusError
			if needsReferences && errors.As(err, &status) && status.StatusCode == 400 && queryReferenceRemedy(status.Detail) == "" {
				return nil, queryReferenceFailure{err}
			}
			return nil, fmt.Errorf("executing query in 1C: %w", err)
		}

		text := formatQueryResult(&result.QueryResult)
		if needsReferences {
			refs, err := validateQueryReferences(&result, includeReferences, client.BaseSource())
			if err != nil {
				return nil, err
			}
			if len(refs) != 0 {
				data, _ := json.MarshalIndent(refs, "", "  ") // positions contain only checked strings and integers
				text += "\n```json\n" + string(data) + "\n```\n"
			}
		}
		return textResult(text), nil
	})
}

// commentsAfterKeyword trims the query and moves the comment lines above it behind the
// keyword, where the language allows them too: the extension looks for the keyword in
// the first ten characters. Spaces stand in for the moved word, so an error of 1C names
// the line and the column the caller sees. A first word that only begins with the keyword,
// such as SELECT_field, stays where it is, and the query is refused.
func commentsAfterKeyword(query string) string {
	query = strings.TrimRightFunc(query, unicode.IsSpace)
	text := strings.TrimSpace(query)
	for strings.HasPrefix(text, "//") {
		_, text, _ = strings.Cut(text, "\n")
		text = strings.TrimSpace(text)
	}
	above := strings.TrimSuffix(query, text)
	if !strings.Contains(above, "//") {
		return text
	}
	word := text
	if end := strings.IndexFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }); end >= 0 {
		word = text[:end]
	}
	if upper := strings.ToUpper(word); upper != "ВЫБРАТЬ" && upper != "SELECT" {
		return strings.TrimSpace(query)
	}
	return word + " " + above + strings.Repeat(" ", utf8.RuneCountInString(word)) + text[len(word):]
}

// queryParameterNameAdvice is given before the call: the extension reads the body into
// a structure, which has no such key, and would call the whole body invalid JSON.
const queryParameterNameAdvice = "имя передаётся без амперсанда, он нужен только в тексте запроса. Допустимы буквы, цифры и подчёркивание, первой не может быть цифра"

const queryParameterCaseAdvice = "регистр букв в имени не различается, а «й» и «ё» из двух символов приводятся к одному"

const queryReferenceShapeAdvice = "ссылка должна иметь ровно catalog_name или document_name и ненулевой UUID. Передавайте её отдельным параметром, массив ссылок не поддерживается"

const queryReferenceUpgradeAdvice = "Проверьте поддержку типизированных ссылок и include_references. Обновите HTTP-обработчик целиком до версии из этой сборки, включая его вспомогательные функции."
const queryReferenceEPFUpgradeAdvice = "Проверьте соответствие внешней обработки этой сборке. Откройте обновлённый MCPConnector.epf и заново выполните штатное сопряжение."

func queryReferenceAdvice(source onec.BaseSource) string {
	if source == onec.BaseEPF {
		return queryReferenceEPFUpgradeAdvice
	}
	return queryReferenceUpgradeAdvice
}

// queryReferenceFailure preserves the transport classification while adding advice for older handlers.
type queryReferenceFailure struct{ error }

func (e queryReferenceFailure) Unwrap() error { return e.error }

func parseQueryReference(object map[string]any) (map[string]string, bool) {
	if len(object) != 2 {
		return nil, false
	}
	uuid, ok := object["uuid"].(string)
	if !ok {
		return nil, false
	}
	for _, key := range []string{"catalog_name", "document_name"} {
		if name, ok := object[key].(string); ok {
			name = dump.NFC(name)
			if onec.ValidReferenceIdentity(name, uuid) {
				return map[string]string{key: name, "uuid": uuid}, true
			}
		}
	}
	return nil, false
}

func queryArrayContainsObject(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		return true
	case []any:
		for _, element := range value {
			if queryArrayContainsObject(element) {
				return true
			}
		}
	}
	return false
}

type queryReferencePosition struct {
	Row       int               `json:"row"`
	Column    int               `json:"column"`
	Reference map[string]string `json:"reference"`
}

func validateQueryReferences(result *queryResponse, include bool, source onec.BaseSource) ([]queryReferencePosition, error) {
	response := "HTTP-ответ"
	if source == onec.BaseEPF {
		response = "Ответ внешней обработки EPF"
	}
	advice := queryReferenceAdvice(source)
	if len(result.References) == 0 || bytes.Equal(result.References, []byte("null")) {
		return nil, errors.New(response + " не подтвердил поддержку ссылок. " + advice)
	}
	invalid := errors.New(response + " содержит некорректный массив references. " + advice)
	decoder := json.NewDecoder(bytes.NewReader(result.References))
	decoder.UseNumber()
	var entries []map[string]any
	if err := decoder.Decode(&entries); err != nil || entries == nil || (!include && len(entries) != 0) {
		return nil, invalid
	}
	positions := make([]queryReferencePosition, 0, len(entries))
	seen := make(map[[2]int64]bool)
	for _, entry := range entries {
		rowNumber, rowOK := entry["row"].(json.Number)
		columnNumber, columnOK := entry["column"].(json.Number)
		object, refOK := entry["reference"].(map[string]any)
		row, rowErr := rowNumber.Int64()
		column, columnErr := columnNumber.Int64()
		ref, valid := parseQueryReference(object)
		if len(entry) != 3 || !rowOK || !columnOK || !refOK || rowErr != nil || columnErr != nil || !valid ||
			row < 1 || row > int64(len(result.Rows)) || column < 1 || column > int64(len(result.Columns)) || column > int64(len(result.Rows[row-1])) {
			return nil, invalid
		}
		coordinate := [2]int64{row, column}
		if seen[coordinate] {
			return nil, invalid
		}
		seen[coordinate] = true
		positions = append(positions, queryReferencePosition{Row: int(row), Column: int(column), Reference: ref})
	}
	return positions, nil
}

// formatQueryResult formats the query result as a markdown table.
func formatQueryResult(r *onec.QueryResult) string {
	var b strings.Builder
	b.Grow(len(r.Columns) * len(r.Rows) * 50)

	fmt.Fprintf(&b, "## Результат запроса (показано строк: %d)\n\n", len(r.Rows))

	if len(r.Columns) == 0 || len(r.Rows) == 0 {
		b.WriteString("Нет данных.\n")
		return b.String()
	}

	// Header (escape pipes in column names)
	b.WriteString("| ")
	for i, col := range r.Columns {
		if i > 0 {
			b.WriteString(" | ")
		}
		b.WriteString(escapeQueryCell(col))
	}
	b.WriteString(" |\n")

	// Separator
	b.WriteString("|")
	for range r.Columns {
		b.WriteString("---|")
	}
	b.WriteByte('\n')

	// Rows
	for _, row := range r.Rows {
		b.WriteString("| ")
		for i, cell := range row {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(formatCell(cell))
		}
		b.WriteString(" |\n")
	}

	if r.Truncated {
		b.WriteString("\n> Результат усечён. Показаны первые записи. Параметр `limit` ограничивает число показанных строк (максимум 1000).\n")
	}

	return b.String()
}

// formatCell converts a JSON-deserialized cell value to string without reflection.
// Pipe characters are escaped so they do not break markdown table formatting.
func formatCell(v any) string {
	var s string
	switch c := v.(type) {
	case string:
		s = c
	case float64:
		if c == float64(int64(c)) {
			s = strconv.FormatInt(int64(c), 10)
		} else {
			s = strconv.FormatFloat(c, 'f', -1, 64)
		}
	case bool:
		s = strconv.FormatBool(c)
	case nil:
		return ""
	default:
		s = fmt.Sprint(v)
	}
	return escapeQueryCell(s)
}

var queryCellReplacer = strings.NewReplacer("|", `\|`, "\r\n", "<br>", "\r", "<br>", "\n", "<br>")

func escapeQueryCell(s string) string {
	return queryCellReplacer.Replace(s)
}
