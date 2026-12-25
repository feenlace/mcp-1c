// Package prompts registers MCP prompts that help LLMs use the server's tools
// for common 1C:Enterprise development tasks.
package prompts

import (
	"context"
	"fmt"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// promptDef bundles a prompt definition with its handler.
type promptDef struct {
	prompt  *mcp.Prompt
	handler mcp.PromptHandler
}

// allPrompts is the complete list of prompts exposed by the server.
var allPrompts = []promptDef{
	{
		prompt: &mcp.Prompt{
			Name:        "review_module",
			Description: "Ревью кода модуля 1С",
			Arguments: []*mcp.PromptArgument{
				{Name: "object_type", Description: "Тип объекта метаданных (например Document, Catalog)", Required: true},
				{Name: "object_name", Description: "Имя объекта метаданных", Required: true},
			},
		},
		handler: handleReviewModule,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "write_posting",
			Description: "Написание обработки проведения документа",
			Arguments: []*mcp.PromptArgument{
				{Name: "document_name", Description: "Имя документа", Required: true},
			},
		},
		handler: handleWritePosting,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "optimize_query",
			Description: "Оптимизация запроса 1С",
			Arguments: []*mcp.PromptArgument{
				{Name: "query", Description: "Текст запроса на языке 1С", Required: true},
			},
		},
		handler: handleOptimizeQuery,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "explain_config",
			Description: "Объяснение структуры конфигурации",
		},
		handler: handleExplainConfig,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "analyze_error",
			Description: "Анализ ошибки 1С",
			Arguments: []*mcp.PromptArgument{
				{Name: "error_text", Description: "Текст ошибки из 1С", Required: true},
			},
		},
		handler: handleAnalyzeError,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "find_duplicates",
			Description: "Поиск дублей в модуле",
			Arguments: []*mcp.PromptArgument{
				{Name: "object_type", Description: "Тип объекта метаданных (например Document, Catalog)", Required: true},
				{Name: "object_name", Description: "Имя объекта метаданных", Required: true},
			},
		},
		handler: handleFindDuplicates,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "write_report",
			Description: "Помощь с написанием отчёта",
			Arguments: []*mcp.PromptArgument{
				{Name: "description", Description: "Описание требуемого отчёта", Required: true},
			},
		},
		handler: handleWriteReport,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "explain_object",
			Description: "Объяснение назначения объекта",
			Arguments: []*mcp.PromptArgument{
				{Name: "object_type", Description: "Тип объекта метаданных (например Document, Catalog)", Required: true},
				{Name: "object_name", Description: "Имя объекта метаданных", Required: true},
			},
		},
		handler: handleExplainObject,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "1c_query_syntax",
			Description: "Синтаксис запросов 1С: таблицы, виртуальные таблицы, перечисления, типичные ошибки",
		},
		handler: handle1CQuerySyntax,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "1c_metadata_navigation",
			Description: "Навигация по метаданным конфигурации 1С: порядок исследования, маппинг категорий",
		},
		handler: handle1CMetadataNavigation,
	},
	{
		prompt: &mcp.Prompt{
			Name:        "1c_development_workflow",
			Description: "Разработка на 1С: откуда брать имена и сигнатуры, зарезервированные слова",
			Arguments: []*mcp.PromptArgument{
				{Name: "task", Description: "Описание задачи разработки", Required: true},
			},
		},
		handler: handle1CDevelopmentWorkflow,
	},
}

// RegisterAll registers all prompts on the given MCP server.
func RegisterAll(s *mcp.Server) {
	for _, p := range allPrompts {
		s.AddPrompt(p.prompt, p.handler)
	}
}

// requiredArg extracts a required argument from the prompt request,
// returning an error if it is missing or empty.
func requiredArg(req *mcp.GetPromptRequest, name string) (string, error) {
	if req.Params == nil || req.Params.Arguments == nil {
		return "", fmt.Errorf("missing required argument %q", name)
	}
	v := req.Params.Arguments[name]
	if v == "" {
		return "", fmt.Errorf("missing required argument %q", name)
	}
	return v, nil
}

// requiredObjectArgs extracts the object_type and object_name arguments common to
// several prompts (review_module, find_duplicates, explain_object).
func requiredObjectArgs(req *mcp.GetPromptRequest) (objectType, objectName string, err error) {
	objectType, err = requiredArg(req, "object_type")
	if err != nil {
		return "", "", err
	}
	objectName, err = requiredArg(req, "object_name")
	if err != nil {
		return "", "", err
	}
	return objectType, objectName, nil
}

// What to do instead when no 1C base is connected: the tools of the base refuse then,
// while metadata_summary reads the XML dump. The dump may be missing too, a server
// can serve code alone, so every advice to read it names that condition. A subsystem
// is an exception: with --dump get_object_structure reads its whole branch from XML,
// while metadata_summary gives the direct content and needs Configuration.xml.
const (
	readObject   = `metadata_summary с kind=object, object_type и именем объекта в name, если доступна XML-выгрузка`
	noBaseObject = `Без подключения к базе 1С вызови вместо него ` + readObject + `. ` + noDump
	noBaseTree   = `Без подключения к базе 1С вызови вместо него metadata_summary с kind=configuration, если доступна XML-выгрузка: он даёт только количество объектов по видам, без имён. ` + noDump
	noBaseBranch = `Без подключения к базе 1С подсистему читает get_object_structure с object_type=Subsystem, если сервер запущен с --dump: он показывает всю ветку по XML подсистем, Configuration.xml для этого не нужен. С одним --project-root вызови metadata_summary с kind=object, object_type=Subsystem и именем подсистемы в name, если доступна XML-выгрузка: он даёт только прямой состав и имена вложенных подсистем, прочитай каждую отдельно. Без XML-выгрузки запроси состав у пользователя`
	noBaseSkip   = `Без подключения к базе 1С пропусти этот шаг`
	noDump       = `Если её нет, пропусти вызов: продолжи с доступным кодом или запроси недостающие данные у пользователя`
)

// promptResult constructs a standard prompt result with a single user message.
func promptResult(description, text string) (*mcp.GetPromptResult, error) {
	return &mcp.GetPromptResult{
		Description: description,
		Messages: []*mcp.PromptMessage{
			{
				Role:    "user",
				Content: &mcp.TextContent{Text: text},
			},
		},
	}, nil
}

//garble:ignore
func handleReviewModule(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	objectType, objectName, err := requiredObjectArgs(req)
	if err != nil {
		return nil, err
	}

	return promptResult(
		fmt.Sprintf("Ревью модуля %s.%s", objectType, objectName),
		fmt.Sprintf(`Проведи ревью кода модуля объекта %s "%s".

Шаги:
1. Используй инструмент get_object_structure чтобы посмотреть структуру объекта (object_type: %s, object_name: %s). `+noBaseObject+`
2. Если доступен инструмент search_code (сервер запущен с --dump), используй его чтобы найти код модулей этого объекта; иначе пропусти этот шаг
3. Проанализируй код на:
   - Ошибки и потенциальные баги
   - Нарушения стандартов разработки 1С
   - Производительность (лишние запросы к базе данных, неоптимальные циклы, запросы в цикле)
   - Читаемость и именование переменных/процедур (убедись, что зарезервированные слова И, Или, Не, Для, Если и др. не используются как имена переменных)
   - Корректность работы с транзакциями и блокировками
4. Если нужна справка по встроенным функциям -- используй инструмент bsl_syntax_help
5. Предложи конкретные улучшения с примерами кода на языке 1С`, objectType, objectName, objectType, objectName),
	)
}

//garble:ignore
func handleWritePosting(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	documentName, err := requiredArg(req, "document_name")
	if err != nil {
		return nil, err
	}

	return promptResult(
		fmt.Sprintf("Обработка проведения документа %s", documentName),
		fmt.Sprintf(`Помоги написать обработку проведения для документа "%s".

Шаги:
1. Используй инструмент get_object_structure чтобы посмотреть структуру документа (object_type: Document, object_name: %s) -- реквизиты и табличные части. `+noBaseObject+`
2. Если доступен инструмент search_code (сервер запущен с --dump), используй его чтобы найти текущий код модуля объекта; иначе пропусти этот шаг
3. Используй инструмент get_metadata_tree чтобы увидеть доступные регистры накопления, сведений и бухгалтерии: отдельный вызов с filter РегистрыНакопления, РегистрыСведений и РегистрыБухгалтерии. `+noBaseSkip+`
4. Для каждого регистра, в который должен записывать документ, используй get_object_structure чтобы узнать его измерения, ресурсы и реквизиты. Без подключения к базе 1С возьми регистры из reference_lists.RegisterRecords сводки документа и прочитай каждый: например, AccumulationRegister.Остатки читает metadata_summary с kind=object, object_type=AccumulationRegister и name=Остатки. Если списка нет, запроси имена регистров у пользователя, а без XML-выгрузки и их состав
5. Напиши процедуру ОбработкаПроведения(Отказ, РежимПроведения) которая:
   - Формирует движения по нужным регистрам
   - Использует запрос для получения данных табличной части с соединениями
   - Контролирует остатки при необходимости (РежимПроведения = РежимПроведенияДокумента.Оперативный)
   - Очищает движения перед формированием новых
6. Если нужна справка по функциям и методам BSL -- используй статическую подборку bsl_syntax_help, сверяй её с версией и контекстом своей платформы`, documentName, documentName),
	)
}

//garble:ignore
func handleOptimizeQuery(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	query, err := requiredArg(req, "query")
	if err != nil {
		return nil, err
	}

	return promptResult(
		"Оптимизация запроса 1С",
		fmt.Sprintf(`Проанализируй и оптимизируй следующий запрос 1С:

%s

Шаги:
1. Используй инструмент execute_query чтобы выполнить запрос и оценить объём возвращаемых данных. `+noBaseSkip+`
2. Используй инструмент get_metadata_tree чтобы увидеть доступные объекты метаданных. `+noBaseSkip+`
3. При необходимости используй get_object_structure для проверки структуры таблиц, участвующих в запросе. `+noBaseObject+`
4. Проанализируй запрос на:
   - Использование соединений (LEFT JOIN vs INNER JOIN)
   - Наличие условий, не покрытых индексами
   - Использование виртуальных таблиц с параметрами вместо вложенных запросов
   - Избыточные подзапросы и временные таблицы
   - Корректность использования РАЗЛИЧНЫЕ, ПЕРВЫЕ, СГРУППИРОВАТЬ
   - Возможность использования пакетных запросов
5. Предложи оптимизированную версию запроса с пояснениями`, query),
	)
}

//garble:ignore
func handleExplainConfig(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	return promptResult(
		"Объяснение структуры конфигурации 1С",
		`Объясни структуру текущей конфигурации 1С.

Шаги:
1. Используй инструмент get_metadata_tree без filter чтобы получить сводку: категории метаданных и количество объектов в каждой. `+noBaseTree+`
2. Для категорий, которые нужно разобрать подробнее, вызови get_metadata_tree с filter (например Справочники, Документы, РегистрыНакопления) чтобы получить имена объектов. Без подключения к базе 1С запроси у пользователя имена объектов для разбора и прочитай каждый через `+readObject+`, а без XML-выгрузки запроси и их состав. `+noBaseBranch+`
3. Проанализируй состав конфигурации. Без подключения к базе 1С на шагах 3-5 пиши только то, что есть в ответах инструментов и пользователя, а о чём сведений нет, так и скажи. Разбери:
   - Какие подсистемы есть и за что они отвечают
   - Основные справочники и их назначение
   - Документы и бизнес-процессы которые они автоматизируют
   - Регистры накопления и сведений -- какие данные хранят
   - Регистры бухгалтерии и планы счетов (если есть)
   - Отчёты и обработки
   - Общие модули и их вероятная роль
   - Роли и разграничение доступа
4. Опиши общую архитектуру конфигурации: какую предметную область она автоматизирует, как связаны основные объекты между собой
5. Укажи на особенности и возможные проблемы архитектуры`,
	)
}

//garble:ignore
func handleAnalyzeError(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	errorText, err := requiredArg(req, "error_text")
	if err != nil {
		return nil, err
	}

	return promptResult(
		"Анализ ошибки 1С",
		fmt.Sprintf(`Проанализируй следующую ошибку 1С и помоги её исправить:

%s

Шаги:
1. Определи тип ошибки (синтаксическая, ошибка времени выполнения, ошибка запроса, ошибка блокировки, ошибка прав доступа)
2. Если ошибка указывает на конкретный объект метаданных -- используй get_object_structure для просмотра его структуры. `+noBaseObject+`
3. Если ошибка связана с кодом модуля и доступен инструмент search_code (сервер запущен с --dump) -- используй его для поиска исходного кода
4. Если ошибка связана с запросом -- используй validate_query: он проверяет текст запроса, не выполняя его. `+noBaseSkip+`
5. Если нужна справка по функциям -- используй bsl_syntax_help
6. Объясни:
   - Причину ошибки
   - В каких условиях она возникает
   - Как её исправить (с примером кода)
   - Как предотвратить подобные ошибки в будущем`, errorText),
	)
}

//garble:ignore
func handleFindDuplicates(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	objectType, objectName, err := requiredObjectArgs(req)
	if err != nil {
		return nil, err
	}

	return promptResult(
		fmt.Sprintf("Поиск дублей в модуле %s.%s", objectType, objectName),
		fmt.Sprintf(`Найди дублирующийся и избыточный код в модулях объекта %s "%s".

Шаги:
1. Используй инструмент get_object_structure чтобы посмотреть структуру объекта (object_type: %s, object_name: %s). `+noBaseObject+`
2. Если доступен инструмент search_code (сервер запущен с --dump), используй его чтобы найти код модулей объекта; иначе пропусти этот шаг
3. Проанализируй код на:
   - Дублирующиеся фрагменты кода (copy-paste)
   - Процедуры и функции с похожей логикой, которые можно объединить
   - Повторяющиеся запросы к базе данных
   - Одинаковые проверки условий в разных местах
   - Код, который можно вынести в общий модуль
4. Для каждого найденного дубля предложи рефакторинг:
   - Выделение общей процедуры/функции
   - Параметризация отличающихся частей
   - Примеры кода после рефакторинга`, objectType, objectName, objectType, objectName),
	)
}

//garble:ignore
func handleWriteReport(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	description, err := requiredArg(req, "description")
	if err != nil {
		return nil, err
	}

	return promptResult(
		"Помощь с написанием отчёта 1С",
		fmt.Sprintf(`Помоги написать отчёт 1С по следующему описанию:

%s

Шаги:
1. Используй инструмент get_metadata_tree чтобы увидеть доступные объекты метаданных (справочники, документы, регистры). Без подключения к базе 1С запроси имена нужных объектов у пользователя
2. Определи источники данных для отчёта и используй get_object_structure для каждого из них, чтобы узнать структуру полей. `+noBaseObject+`
3. Используй execute_query чтобы проверить пробный запрос и убедиться что данные доступны. `+noBaseSkip+`
4. Если нужна справка по функциям BSL -- используй статическую подборку bsl_syntax_help и сверяй её с версией и контекстом своей платформы
5. Напиши:
   - Текст запроса для СКД (системы компоновки данных) или прямого вывода
   - Описание структуры настроек СКД (группировки, поля, отборы, условное оформление)
   - Код модуля отчёта если нужна программная обработка данных
   - Рекомендации по оптимизации при больших объёмах данных`, description),
	)
}

//garble:ignore
func handleExplainObject(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	objectType, objectName, err := requiredObjectArgs(req)
	if err != nil {
		return nil, err
	}
	noBase := noBaseObject
	if dump.CanonicalKind(objectType) == "Subsystem" {
		noBase = noBaseBranch
	}

	return promptResult(
		fmt.Sprintf("Объяснение объекта %s.%s", objectType, objectName),
		fmt.Sprintf(`Объясни назначение и устройство объекта %s "%s".

Шаги:
1. Используй инструмент get_object_structure чтобы получить полную структуру объекта (object_type: %s, object_name: %s) -- реквизиты, табличные части, измерения, ресурсы. `+noBase+`
2. Если доступен инструмент search_code (сервер запущен с --dump), используй его чтобы найти код модулей объекта; иначе пропусти этот шаг
3. Используй инструмент get_metadata_tree чтобы увидеть другие объекты конфигурации и понять связи: без filter он показывает категории и количество объектов, с filter перечисляет объекты категории. `+noBaseTree+`
4. Объясни:
   - Для чего предназначен этот объект в конфигурации
   - Какие данные он хранит (описание каждого реквизита и табличной части)
   - С какими другими объектами связан (ссылочные типы реквизитов)
   - Какую бизнес-логику содержат его модули
   - Как он используется в бизнес-процессах предприятия`, objectType, objectName, objectType, objectName),
	)
}

//garble:ignore
func handle1CQuerySyntax(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	return promptResult(
		"Синтаксис запросов 1С",
		`# Синтаксис запросов 1С

## Именование таблиц по типам

Имена таблиц в запросах используют ЕДИНСТВЕННОЕ число:
- Справочник.X (НЕ Справочники.X)
- Документ.X (НЕ Документы.X)
- РегистрНакопления.X (НЕ РегистрыНакопления.X)
- РегистрСведений.X (НЕ РегистрыСведений.X)
- РегистрБухгалтерии.X
- ПланСчетов.X
- ПланВидовХарактеристик.X

Перечисление в запросе тоже таблица, по строке на значение: ВЫБРАТЬ Т.Ссылка ИЗ Перечисление.X КАК Т.

## Виртуальные таблицы регистров накопления

- РегистрНакопления.X.Остатки(&Период, Условия)
- РегистрНакопления.X.Обороты(&НачалоПериода, &КонецПериода, Периодичность, Условия)
- РегистрНакопления.X.ОстаткиИОбороты(&НачалоПериода, &КонецПериода, Периодичность, МетодДополнения, Условия)

## Виртуальные таблицы регистров сведений

- РегистрСведений.X.СрезПоследних(&Период, Условия)
- РегистрСведений.X.СрезПервых(&Период, Условия)

## Перечисления

Конкретное значение перечисления задаёт функция ЗНАЧЕНИЕ() в WHERE или CASE:
  ЗНАЧЕНИЕ(Перечисление.ИмяПеречисления.ИмяЗначения)

## Предопределённые элементы

Обращение к предопределённым элементам справочников:
  ЗНАЧЕНИЕ(Справочник.Валюты.USD)

## Параметры

Для &Имя в запросе передай в parameters инструмента execute_query непустой ключ Имя без & и пробелов.
  ГДЕ Дата > &ДатаНачала
  parameters: {"ДатаНачала":"2026-01-01","Код":"000123","Порог":100}

В обычном массиве строки с датами остаются строками. Для массива дат нужен MCP-1C с поддержкой date_array. В 1С используй HTTP-расширение 0.4.13 или EPF с поддержкой date_array.
  ГДЕ Дата В (&Даты)
  parameters: {"Даты":{"date_array":["2026-01-01","2026-01-02T12:30:00"]}}
Укажи только поле date_array с непустым массивом строк YYYY-MM-DD (полночь) или YYYY-MM-DDTHH:MM:SS. Без поддержки date_array передай даты отдельно.
  ГДЕ Дата В (&Дата1, &Дата2)
  parameters: {"Дата1":"2026-01-01","Дата2":"2026-01-02T12:30:00"}

Перед выполнением execute_query убирает начальные строки комментариев //, поэтому номера строк в ошибках могут сместиться. validate_query передаёт исходный текст.

Через HTTP-расширение версии 0.4.12 или новее либо совместимую внешнюю обработку EPF сначала выбери Ссылка и нужные реквизиты с include_references: true. Уточни имена объектов, реквизиты и тип сравниваемого поля через get_object_structure. Например, если объекты есть в конфигурации:
  ВЫБРАТЬ Ссылка, Наименование ИЗ Справочник.Склады
  ВЫБРАТЬ Ссылка, Номер, Дата ИЗ Документ.РеализацияТоваровУслуг
В отдельном JSON-массиве у непустой ссылки есть reference с catalog_name или document_name и uuid.
Передай этот объект целиком как параметр соответствующего типа. Для ГДЕ Склад = &Склад в parameters.Склад передай reference именно из Справочник.Склады, если поле Склад допускает этот тип.
В count_records.organization.reference передай reference справочника, тип которого допускает поле organization.field. Например, ссылку справочника Организации передай для поля, допускающего тип СправочникСсылка.Организации.
Даже корректная ссылка другого типа может дать пустую выборку.
Массивы простых значений применяй в В (&Список), ссылки передавай отдельными параметрами. Если обработчик не поддерживает ссылки, для HTTP обнови расширение, для EPF открой обновлённый MCPConnector и заново выполни штатное сопряжение.
UUID в строке и строка представления остаются строками и могут дать пустую выборку.

## Типичные ошибки

1. НЕПРАВИЛЬНО: ВЫБРАТЬ Перечисления.ВидыОпераций.Наименование
   ПРАВИЛЬНО: используй ЗНАЧЕНИЕ(Перечисление.ВидыОпераций.Приход) в условии WHERE
   Причина: имя таблицы пишется в единственном числе, а конкретное значение задаёт ЗНАЧЕНИЕ()

2. НЕПРАВИЛЬНО: ВЫБРАТЬ * ИЗ Справочники.Номенклатура
   ПРАВИЛЬНО: ВЫБРАТЬ * ИЗ Справочник.Номенклатура
   Причина: имена таблиц в единственном числе

3. НЕПРАВИЛЬНО: ИЗ РегистрНакопления.Остатки
   ПРАВИЛЬНО: ИЗ РегистрНакопления.ТоварыНаСкладах.Остатки(&Период)
   Причина: виртуальная таблица вызывается от конкретного регистра

4. НЕПРАВИЛЬНО: ГДЕ Склад = "Основной"
   ПРАВИЛЬНО: ГДЕ Склад.Наименование = &ИмяСклада (строковый параметр), либо ГДЕ Склад = &Склад (типизированный reference справочника Склады из include_references через HTTP или EPF, если Склад допускает этот тип).
   Для предопределённого элемента или пустой ссылки используй ЗНАЧЕНИЕ().
   Причина: строка не равна ссылке, а ссылка другого типа тоже может дать «Нет данных».

5. НЕПРАВИЛЬНО: Документы.Реализация
   ПРАВИЛЬНО: Документ.РеализацияТоваровУслуг (единственное число, полное имя)
   Причина: используется единственное число и полное имя объекта метаданных

## Имена полей

Точные имена заданных в конфигурации реквизитов, табличных частей, измерений и ресурсов даёт get_object_structure. validate_query проверяет текст запроса, не выполняя его. Без подключения к базе 1С отказывают и они, и execute_query, и count_records: имена полей тогда даёт `+readObject+`, а сам запрос проверить нельзя.`,
	)
}

//garble:ignore
func handle1CMetadataNavigation(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	return promptResult(
		"Навигация по метаданным конфигурации 1С",
		`# Навигация по метаданным конфигурации 1С

## Порядок исследования незнакомой конфигурации

1. get_configuration_info: общая информация (имя, версия, режим совместимости)
2. get_metadata_tree без фильтра: сводка по категориям (сколько справочников, документов, регистров)
3. get_metadata_tree с filter по нужной категории: список объектов в категории
4. get_object_structure: структура конкретного объекта (реквизиты, табличные части, типы)

Без подключения к базе 1С эти инструменты отказывают, кроме get_object_structure для подсистем с --dump. Если доступна XML-выгрузка, вместо шагов 1 и 2 вызови metadata_summary с kind=configuration, вместо шага 4 metadata_summary с kind=object, object_type и именем объекта в name. Имена объектов для шага 3 запроси у пользователя.

`+noBaseBranch+`.

## Маппинг категорий метаданных на имена таблиц запросов и object_type

- Справочники -> Справочник.X (object_type для get_object_structure: Catalog)
- Документы -> Документ.X (object_type: Document)
- РегистрыНакопления -> РегистрНакопления.X (object_type: AccumulationRegister)
- РегистрыСведений -> РегистрСведений.X (object_type: InformationRegister)
- РегистрыБухгалтерии -> РегистрБухгалтерии.X (object_type: AccountingRegister)
- ПланыСчетов -> ПланСчетов.X (object_type: ChartOfAccounts)
- ПланыВидовХарактеристик -> ПланВидовХарактеристик.X (object_type: ChartOfCharacteristicTypes)
- Перечисления -> Перечисление.X, значение через ЗНАЧЕНИЕ(Перечисление.X.Значение) (object_type: Enum)

## Элементы структуры объекта

- Реквизиты: поля объекта (для справочников, документов). В запросах доступны напрямую.
- Табличные части: вложенные таблицы. В запросах доступны через точку от основной таблицы.
- Измерения: ключевые поля регистров (определяют разрезы учёта).
- Ресурсы: значения регистров (суммы, количества, то что хранится в разрезе измерений).
- Реквизиты регистров: дополнительные поля регистров (не влияют на разрезы учёта).

## Как найти нужный объект по бизнес-задаче

- search_code (только если сервер запущен с --dump): поиск по ключевым словам в коде модулей (найти логику обработки, вычисления)
- get_metadata_tree: обзор категорий для понимания структуры конфигурации

## Когда использовать search_code vs metadata-инструменты

- search_code (только если сервер запущен с --dump): для поиска логики в коде (как что-то вычисляется, где обрабатывается)
- get_metadata_tree / get_object_structure: для структуры данных (какие поля, типы, связи между объектами)`,
	)
}

//garble:ignore
func handle1CDevelopmentWorkflow(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	task, err := requiredArg(req, "task")
	if err != nil {
		return nil, err
	}

	return promptResult(
		"Разработка на 1С",
		fmt.Sprintf(`# Разработка на 1С

Задача: %s

## Откуда брать факты

Имена в коде должны совпадать с этой конфигурацией, поэтому бери их из инструментов, а не по памяти. Список объектов даёт get_metadata_tree, заданные в конфигурации реквизиты и табличные части даёт get_object_structure, а примеры форм встроенных функций содержит статическая подборка bsl_syntax_help. Сверяй сигнатуры и контекст в синтакс-помощнике своей версии платформы. Существующий код модулей находит search_code, если сервер запущен с --dump. validate_query проверяет текст запроса, не выполняя его.

Без подключения к базе 1С get_metadata_tree, get_object_structure и validate_query отказывают, кроме get_object_structure для подсистем с --dump. Состав объекта даёт `+readObject+`. Остальное запроси у пользователя.

`+noBaseBranch+`.

## Зарезервированные слова

Следующие слова являются ключевыми в языке 1С и НЕ МОГУТ использоваться как имена переменных, параметров или функций:

Если, Тогда, Иначе, ИначеЕсли, КонецЕсли, Для, Каждого, Из, По, Цикл, КонецЦикла, Пока, Процедура, КонецПроцедуры, Функция, КонецФункции, Перем, Возврат, Продолжить, Прервать, И, Или, Не, Попытка, Исключение, КонецПопытки, Истина, Ложь, Неопределено, NULL, Новый, Экспорт, Знач, Перейти, Асинх, Ждать

If, Then, Else, ElsIf, EndIf, For, Each, In, To, Do, EndDo, While, Procedure, EndProcedure, Function, EndFunction, Var, Return, Continue, Break, And, Or, Not, Try, Except, EndTry, True, False, Undefined, NULL, New, Export, Val, Goto, Async, Await

### Частая ошибка

НЕПРАВИЛЬНО: Для Каждого И Из Коллекция Цикл
ПРАВИЛЬНО:   Для Каждого Элемент Из Коллекция Цикл

"И" является логическим оператором (AND), использовать его как переменную нельзя.`, task),
	)
}
