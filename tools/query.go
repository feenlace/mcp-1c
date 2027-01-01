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
	Query             string         `json:"query,omitempty"`
	DateArrayQuery    string         `json:"date_array_query,omitempty"`
	Limit             int            `json:"limit"`
	Parameters        map[string]any `json:"parameters,omitempty"`
	IncludeReferences bool           `json:"include_references,omitempty"`
}

// queryResponse preserves JSON numbers only for execute_query.
type queryResponse struct {
	onec.QueryResult
	References        json.RawMessage `json:"references"`
	DateArraysApplied json.RawMessage `json:"date_arrays_applied"`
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
			"Указывай &Имя в запросе и Имя в parameters. Для В (&Даты) используй date_array, если обработчик его поддерживает. " +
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
					"description": "Только ВЫБРАТЬ/SELECT. Перед выполнением MCP убирает начальные строки комментариев // и окружающие пробелы, поэтому номера строк в ошибках могут сместиться. validate_query передаёт исходный текст."
				},
				"limit": {
					"type": "integer",
					"description": "Максимальное количество строк выдачи (по умолчанию 100, максимум 1000). Запрос может выполниться целиком. Для явного ограничения числа строк результата указывай ПЕРВЫЕ N или TOP N в тексте запроса."
				},
				"parameters": {
					"type": "object",
					"description": "Для &Склад в запросе укажи ключ Склад. Имя должно быть непустым, без & и пробельных символов. Допустимы строки, числа, bool, null, ISO-даты и массивы простых значений для В (&Список). В обычном массиве строки с датами остаются строками.\nДля В (&Даты) передай {\"Даты\":{\"date_array\":[\"2026-01-01\",\"2026-01-02T12:30:00\"]}}. В объекте должно быть только поле date_array с непустым массивом строк YYYY-MM-DD (полночь) или YYYY-MM-DDTHH:MM:SS без часового пояса и долей секунды. Передай parameters один раз, имена параметров должны различаться без учёта регистра. Нужен MCP-1C с поддержкой date_array. В 1С используй HTTP-расширение 0.4.13 или EPF с поддержкой date_array. Без поддержки date_array передай даты отдельно, например В (&Дата1, &Дата2).\nСсылка передаётся отдельным параметром: {\"catalog_name\":\"Organizations\",\"uuid\":\"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11\"} или {\"document_name\":\"CountDocs\",\"uuid\":\"3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11\"}. UUID берите из reference в результате include_references. Строка UUID или представления остаётся строкой, сравнение со ссылкой может дать пустую выборку. Уточните тип сравниваемого поля в get_object_structure. Даже корректная ссылка другого типа может дать пустую выборку. Если поле Склад допускает ссылку справочника Склады, передавайте reference из этого справочника. Для поиска склада по имени сравнивайте его реквизит, например Склад.Наименование = &ИмяСклада. Для предопределённых и пустых ссылок используйте ЗНАЧЕНИЕ(). Типизированные ссылки доступны через HTTP-расширение 0.4.12 и новее или совместимую внешнюю обработку EPF."
				},
				"include_references": {
					"type": "boolean",
					"description": "Получить отдельный JSON-массив reference с типом и UUID непустых ссылок справочников и документов. Используйте объект reference как параметр запроса соответствующего типа или reference справочника, допустимого для поля organization.field, в count_records.organization.reference. По умолчанию false. Доступно через HTTP-расширение 0.4.12 и новее или совместимую внешнюю обработку EPF."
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
		keyErr := validateQueryDateArrayKeys(req.Params.Arguments)
		var input queryInput
		decoder := newToolArgumentDecoder(req.Params.Arguments)
		if err := decoder.Decode(&input); err != nil {
			return nil, InvalidParams(argumentDecodeError(err))
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, InvalidParams(errors.New(extraToolArgumentValue))
		}
		if keyErr != nil {
			return nil, InvalidParams(keyErr)
		}
		if input.Query == "" {
			return nil, fmt.Errorf("query is required")
		}

		// 1C checks the first ten characters of the text it receives.
		queryText := strings.TrimSpace(input.Query)
		for strings.HasPrefix(queryText, "//") {
			_, rest, _ := strings.Cut(queryText, "\n")
			queryText = strings.TrimSpace(rest)
		}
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
		dateArrays := 0
		for name, value := range input.Parameters {
			if name == "" || strings.ContainsRune(name, '&') || strings.IndexFunc(name, unicode.IsSpace) >= 0 {
				return nil, fmt.Errorf("Недопустимое имя параметра %q. В parameters укажите непустое имя без & и пробельных символов. Например, для &Склад в запросе укажите в JSON ключ Склад.", name)
			}
			if object, ok := value.(map[string]any); ok {
				if dates, present := object["date_array"]; present {
					if err := validateQueryDateArray(name, dates); err != nil {
						return nil, err
					}
					dateArrays++
					continue
				}
				reference, valid := parseQueryReference(object)
				if !valid {
					return nil, InvalidParams(errors.New(queryReferenceShapeAdvice))
				}
				input.Parameters[name] = reference
				hasReferences = true
			} else if queryArrayContainsObject(value) {
				return nil, InvalidParams(errors.New(queryReferenceShapeAdvice))
			}
		}
		needsReferences := includeReferences || hasReferences
		body := queryRequest{Limit: limit, Parameters: input.Parameters, IncludeReferences: includeReferences}
		if dateArrays > 0 {
			body.DateArrayQuery = queryText
		} else {
			body.Query = queryText
		}
		var result queryResponse
		if err := client.Post(ctx, "/query", body, &result); err != nil {
			var status *onec.StatusError
			if errors.As(err, &status) && status.StatusCode == 400 {
				if dateArrays > 0 && status.BodyKind == onec.BodyKindExtension && status.Detail == "query is required" {
					return nil, queryDateArrayUnsupported{err}
				}
				if dateArrays == 0 && needsReferences && queryReferenceRemedy(status.Detail) == "" {
					return nil, queryReferenceFailure{err}
				}
			}
			return nil, fmt.Errorf("executing query in 1C: %w", err)
		}

		if result.Columns == nil {
			return nil, errors.New("Ответ 1С неполный: отсутствует список columns. Повторите вызов. Если ошибка повторится, проверьте настройки подключения к 1С.")
		}

		if dateArrays > 0 && !bytes.Equal(bytes.TrimSpace(result.DateArraysApplied), strconv.AppendInt(nil, int64(dateArrays), 10)) {
			return nil, errors.New("Обработчик 1С не подтвердил применение всех массивов дат date_array. Результат запроса не показан. " +
				queryDateArrayAdvice(client.BaseSource()))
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

const queryReferenceShapeAdvice = "ссылка должна иметь ровно catalog_name или document_name и ненулевой UUID. Передавайте её отдельным параметром, массив ссылок не поддерживается. Для массива дат передайте отдельный объект с единственным полем date_array."

const queryReferenceUpgradeAdvice = "Проверьте поддержку типизированных ссылок и include_references. Обновите HTTP-обработчик целиком до версии из этой сборки, включая его вспомогательные функции."
const queryReferenceEPFUpgradeAdvice = "Проверьте соответствие внешней обработки этой сборке. Откройте обновлённый MCPConnector.epf и заново выполните штатное сопряжение."

type paidQueryAdvice struct {
	response    string
	upgrade     string
	conditional string
}

func paidQueryAdviceFor(source onec.BaseSource) paidQueryAdvice {
	switch source {
	case onec.BasePaidHTTP:
		return paidQueryAdvice{
			response:    "Ответ MCP_HTTPService",
			upgrade:     "Попросите администратора 1С обновить MCP_HTTPService на месте из этой сборки, сохранив данные и настройки защиты.",
			conditional: "Если запрос использует ссылки, проверьте, поддерживает ли установленный MCP_HTTPService типизированные ссылки и include_references.",
		}
	case onec.BasePaidPolling:
		return paidQueryAdvice{
			response:    "Ответ через опрос 1С",
			upgrade:     "Обновите MCP_Polling на месте. Если опрос настроен вручную, заново выполните --export-polling и замените модуль целиком, сохранив настройки подключения и защиты.",
			conditional: "Если запрос использует ссылки, проверьте, поддерживает ли модуль опроса типизированные ссылки и include_references.",
		}
	case onec.BasePaidProxy:
		return paidQueryAdvice{
			response:    "Ответ через прокси",
			upgrade:     "Уточните у оператора прокси, поддерживает ли подключённый обработчик 1С этот формат запроса.",
			conditional: "Если запрос использует ссылки, уточните у оператора прокси, поддерживает ли обработчик 1С типизированные ссылки и include_references.",
		}
	default:
		return paidQueryAdvice{}
	}
}

func queryReferenceAdvice(source onec.BaseSource) string {
	if source == onec.BaseEPF {
		return queryReferenceEPFUpgradeAdvice
	}
	if paid := paidQueryAdviceFor(source); paid.upgrade != "" {
		return paid.upgrade
	}
	return queryReferenceUpgradeAdvice
}

// queryReferenceFailure preserves the transport classification while adding advice for older handlers.
type queryReferenceFailure struct{ error }

func (e queryReferenceFailure) Unwrap() error { return e.error }

const queryDateArrayScalarAdvice = "Пока обработчик не обновлён, передайте даты отдельными параметрами, например В (&Дата1, &Дата2)."

func queryDateArrayAdvice(source onec.BaseSource) string {
	upgrade := "Проверьте, что установлено HTTP-расширение 0.4.13 с поддержкой date_array. При ручной установке обновите HTTP-обработчик целиком, включая общие функции и /version."
	if source == onec.BaseEPF {
		upgrade = queryReferenceEPFUpgradeAdvice
	} else if paid := paidQueryAdviceFor(source); paid.upgrade != "" {
		upgrade = paid.upgrade
	}
	return upgrade + " " + queryDateArrayScalarAdvice
}

type queryDateArrayUnsupported struct{ error }

func (e queryDateArrayUnsupported) Unwrap() error { return e.error }

func validateQueryDateArray(name string, value any) error {
	dates, ok := value.([]any)
	if !ok || len(dates) == 0 {
		return fmt.Errorf("В параметре %q передайте в date_array непустой массив дат в формате YYYY-MM-DD или YYYY-MM-DDTHH:MM:SS.", name)
	}
	for i, value := range dates {
		date, ok := value.(string)
		if !ok || civilSecond(date) == "" {
			return fmt.Errorf("В параметре %q элемент date_array в позиции %d должен быть строкой с существующей датой в формате YYYY-MM-DD или YYYY-MM-DDTHH:MM:SS.", name, i+1)
		}
	}
	return nil
}

// Check raw keys before the decoded maps can hide a marked parameter.
func validateQueryDateArrayKeys(data []byte) error {
	root, err := queryObjectFields(data)
	if err != nil {
		return err
	}
	parameters := 0
	seen := make(map[string]bool)
	var marked bool
	var collision, badObject *string
	for _, field := range root {
		if !strings.EqualFold(field.name, "parameters") {
			continue
		}
		parameters++
		members, err := queryObjectFields(field.value)
		if err != nil {
			return err
		}
		for _, member := range members {
			name := foldQueryParameterName(member.name)
			if seen[name] {
				collision = &member.name
			}
			seen[name] = true
			properties, err := queryObjectFields(member.value)
			if err != nil {
				return err
			}
			for _, property := range properties {
				if property.name == "date_array" {
					marked = true
					if len(properties) != 1 {
						badObject = &member.name
					}
					break
				}
			}
		}
	}
	if !marked {
		return nil
	}
	if parameters != 1 {
		return errors.New("Передайте поле parameters только один раз.")
	}
	if collision != nil {
		return fmt.Errorf("Имя параметра %q повторяется. В parameters укажите каждое имя один раз. В 1С регистр имён параметров не учитывается.", *collision)
	}
	if badObject != nil {
		return fmt.Errorf("В параметре %q для массива дат укажите только одно поле date_array в нижнем регистре.", *badObject)
	}
	return nil
}

type queryObjectField struct {
	name  string
	value json.RawMessage
}

// Walk only object members. The standard decoder resolves escaped key names.
func queryObjectFields(data []byte) ([]queryObjectField, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	var fields []queryObjectField
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		field := queryObjectField{name: name.(string)}
		if err := decoder.Decode(&field.value); err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}
	_, err := decoder.Token()
	return fields, err
}

func foldQueryParameterName(name string) string {
	return strings.Map(func(r rune) rune {
		smallest := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			smallest = min(smallest, next)
		}
		return smallest
	}, name)
}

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
	} else if paid := paidQueryAdviceFor(source); paid.response != "" {
		response = paid.response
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
