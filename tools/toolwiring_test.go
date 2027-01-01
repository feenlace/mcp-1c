package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolwiring_test.go IS THE CONTRACT, driven one site at a time.
//
// After this commit no tool returns a bare operational error. Each of the
// operational sites answers with (result, nil) and IsError set, under its own
// heading; each protocol site answers with (nil, error) carrying a NON-ZERO
// JSON-RPC code. Both halves are asserted, because either one alone is satisfied
// by a blanket conversion in its own direction.
//
// SITES ARE NAMED BY (file, source text), never by line number: this commit
// itself moves every line in ten constructors, so a line number written here
// would be false the moment it was written.
//
// DRIVERS BUILD THEIR OWN CONSTRUCTOR INSTANCES rather than going through one
// server. Two sites in analyze_subsystems and two in form are reachable only in
// different instances (an offline source present versus absent), so a single
// server can reach at most one of each pair.

// envelope1C answers every path with status and an extension envelope, which is
// the shape a real 1C failure has.
func envelope1C(t *testing.T, status int, detail string) *onec.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		body, _ := json.Marshal(map[string]string{"error": detail})
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return onec.NewClient(srv.URL, "", "")
}

// placeholderIndex is the fixture reload_dump and search_code fail on.
//
// Deliberately NOT closed: Index.Close waits on Done(), which only
// FinishServeOpen ever closes, and this placeholder holds no shards and starts no
// goroutine, so there is nothing to release. Closing it hangs the test binary
// instead of failing it.
func placeholderIndex(t *testing.T) *dump.Index {
	t.Helper()
	return dump.NewServePlaceholder(t.TempDir())
}

func failedIndex(t *testing.T) *dump.Index {
	t.Helper()
	index := placeholderIndex(t)
	index.FinishServeOpen("", nil, errors.New("bad cache"))
	return index
}

// drive runs one handler with raw arguments, exactly as Server.callTool does.
func drive(t *testing.T, h mcp.ToolHandler, args string) (*mcp.CallToolResult, error) {
	t.Helper()
	return h(context.Background(), &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Name: "wiring", Arguments: json.RawMessage(args)},
	})
}

// failureText asserts the contract for an operational failure and returns the
// rendered text, so every churned assertion in this package reads the failure the
// same way instead of each one deciding for itself what a failure looks like.
func failureText(t *testing.T, res *mcp.CallToolResult, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("an operational failure came back as an error, so the model never reads it: %v", err)
	}
	if res == nil {
		t.Fatal("neither a result nor an error came back")
	}
	if !res.IsError {
		t.Fatalf("the result does not carry IsError, so this was not reported as a failure at all:\n%s",
			resultText(t, res))
	}
	return resultText(t, res)
}

// operationalSite is one row of the contract: a failure the caller can act on.
type operationalSite struct {
	name       string
	site       string
	build      func(t *testing.T) mcp.ToolHandler
	args       string
	heading    string
	wants      []string
	sharedSite bool // This row exercises a second route through a counted site.
}

func operationalSites() []operationalSite {
	const oops = "Поле не найдено \"Номенклатура\""
	return []operationalSite{
		{name: "configuration missing name", site: `configuration_info.go "отсутствует имя конфигурации"`, build: func(t *testing.T) mcp.ToolHandler { return NewConfigurationInfoHandler(envelope1C(t, 200, oops)) }, args: `{}`, heading: headingConfigInfo, wants: []string{"отсутствует имя конфигурации"}},
		{name: "events missing", site: `eventlog.go "отсутствует список events"`, build: func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(envelope1C(t, 200, oops)) }, args: `{}`, heading: headingEventLog, wants: []string{"отсутствует список events"}},
		{name: "query columns missing", site: `query.go "отсутствует список columns"`, build: func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 200, oops)) }, args: `{"query":"SELECT 1"}`, heading: headingQuery, wants: []string{"отсутствует список columns"}},
		{name: "help manifest missing", site: `help_add.go "Укажите manifest_path"`, build: func(t *testing.T) mcp.ToolHandler { return NewHelpAddHandler("", nil) }, args: `{"mode":"patch","language":"ru","expected_source_sha256":"x"}`, heading: "Добавление справки не выполнено", wants: []string{"manifest_path"}},
		{name: "help digest missing", site: `help_add.go "Укажите expected_source_sha256"`, build: func(t *testing.T) mcp.ToolHandler { return NewHelpAddHandler("", nil) }, args: `{"mode":"patch","language":"ru","manifest_path":"x.xml"}`, heading: "Добавление справки не выполнено", wants: []string{"expected_source_sha256"}},
		{name: "patterns selection refusal", site: `form_patterns.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewFormPatternsHandler() }, args: `{"selection":"unknown"}`, heading: "Паттерны компоновки форм не получены", wants: []string{"В selection укажите"}},
		{name: "schema operation refusal", site: `schema_registration.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewSchemaRegistrationHandler("") }, args: `{"xsd_path":"own.xsd","version":"v1","manifest_path":"schemas.json"}`, heading: "Регистрация схемы не выполнена", wants: []string{"существующий каталог проекта"}},
		{name: "grid operation refusal", site: `image_grid.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewImageGridHandler("") }, args: `{"input_path":"own.png","output_path":"grid.png","spacing":16}`, heading: "Сетка изображения не получена", wants: []string{"существующий каталог проекта"}},
		{name: "help mode refusal", site: `help_add.go "В mode укажите"`, build: func(t *testing.T) mcp.ToolHandler { return NewHelpAddHandler("", nil) }, args: `{}`, heading: "Добавление справки не выполнено", wants: []string{"В mode укажите"}},
		{name: "help artifact refusal", site: `help_add.go "Для patch_and_check укажите"`, build: func(t *testing.T) mcp.ToolHandler { return NewHelpAddHandler("", nil) }, args: `{"mode":"patch_and_check"}`, heading: "Добавление справки не выполнено", wants: []string{"artifact_path"}},
		{name: "help source refusal", site: `help_add.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewHelpAddHandler("", nil) }, args: `{"mode":"patch","language":"ru","manifest_path":"x.xml","expected_source_sha256":"x"}`, heading: "Добавление справки не выполнено", wants: []string{"существующий каталог исходников проекта"}},
		{name: "count operation refusal", site: `record_count.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewRecordCountHandler(nil) }, args: `{}`, heading: "Количество доступных записей не получено", wants: []string{"Catalog"}},
		{name: "metadata summary kind required", site: `metadata_summary.go "В kind укажите"`, build: func(t *testing.T) mcp.ToolHandler { return NewMetadataSummaryHandler("") }, args: `{}`, heading: "Сводка XML метаданных не получена", wants: []string{"В kind укажите"}},
		{name: "metadata summary source failure", site: `metadata_summary.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewMetadataSummaryHandler("") }, args: `{"kind":"configuration"}`, heading: "Сводка XML метаданных не получена", wants: []string{"--dump", "--project-root", "Configuration.xml", "перезапустите"}},
		{name: "subscriptions source failure", site: `event_subscriptions.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler { return NewFindEventSubscriptionsHandler("") }, args: `{"name":"Orders"}`, heading: "Подписки на события не получены", wants: []string{"--dump", "--project-root"}},
		{name: "passport mode refusal", site: `environment_passport.go "return nil, err"`, build: func(t *testing.T) mcp.ToolHandler {
			return NewEnvironmentPassportHandler(nil, PassportContext{Mode: "bad"})
		}, args: `{}`, heading: "Паспорт среды не получен", wants: []string{"mode must be"}},
		{
			name: "analyze_subsystems action is required", site: `analyze_subsystems.go "Укажите action"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewAnalyzeSubsystemsHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingSubsystems, wants: []string{"Укажите action"},
		},
		{
			name: "analyze_subsystems unknown action", site: `analyze_subsystems.go "Неизвестное значение action"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewAnalyzeSubsystemsHandler(envelope1C(t, 500, oops)) },
			args:    `{"action":"bogus"}`,
			heading: headingSubsystems, wants: []string{`Неизвестное значение action "bogus"`},
		},
		{
			name: "analyze_subsystems containing requires object", site: `analyze_subsystems.go "Для action=containing укажите"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewAnalyzeSubsystemsHandler(envelope1C(t, 500, oops)) },
			args:    `{"action":"containing"}`,
			heading: headingSubsystems, wants: []string{"укажите в object"},
		},
		{
			name: "analyze_subsystems source error", site: `analyze_subsystems.go "return nil, err"`,
			build: func(t *testing.T) mcp.ToolHandler {
				src := func(context.Context) (onec.SubsystemForest, error) {
					return onec.SubsystemForest{}, errors.New("выгрузка подсистем не прочитана")
				}
				return NewAnalyzeSubsystemsHandlerWithSource(envelope1C(t, 500, oops), src)
			},
			args:    `{"action":"orphans"}`,
			heading: headingSubsystems, wants: []string{"выгрузка подсистем не прочитана"},
		},
		{
			name: "analyze_subsystems live fetch", site: `analyze_subsystems.go "return nil, err"`, sharedSite: true,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewAnalyzeSubsystemsHandlerWithSource(envelope1C(t, 500, oops), nil)
			},
			args:    `{"action":"orphans"}`,
			heading: headingSubsystems, wants: []string{oops, untrustedTextNotice},
		},
		{
			name: "configuration_info fetch", site: `configuration_info.go "fetching configuration info from 1C"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewConfigurationInfoHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingConfigInfo, wants: []string{oops},
		},
		{
			name: "storage_structure arguments required", site: `storage_structure.go "Укажите имя в object_name. Для короткого имени нужен также вид объекта в object_type."`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewStorageStructureHandler(envelope1C(t, 500, oops)) },
			args:    `{"object_type":"Catalog"}`,
			heading: headingStorage, wants: []string{"Укажите имя в object_name. Для короткого имени нужен также вид объекта в object_type."},
		},
		{
			name: "storage_structure conflicting kinds", site: `storage_structure.go "return nil, err"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewStorageStructureHandler(nil) },
			args:    `{"object_type":"Document","object_name":"Catalog.Номенклатура"}`,
			heading: headingStorage, wants: []string{"не совпадает с object_type"},
		},
		{
			name: "storage_structure fetch", site: `storage_structure.go "Ошибка при получении структуры хранения из 1С"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewStorageStructureHandler(envelope1C(t, 500, oops)) },
			args:    `{"object_type":"Catalog","object_name":"Номенклатура"}`,
			heading: headingStorage, wants: []string{oops},
		},
		{
			name: "eventlog reversed range", site: `eventlog.go "start_date позже end_date"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(nil) },
			args:    `{"start_date":"2026-03-02","end_date":"2026-03-01T23:59:59"}`,
			heading: headingEventLog, wants: []string{"start_date позже end_date"},
		},
		{
			name: "eventlog read", site: `eventlog.go "reading event log from 1C"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingEventLog, wants: []string{oops},
		},
		{
			// The 1C server this row builds would ANSWER, and that is the point:
			// the refusal has to happen before the call, because the extension
			// drops an unmapped level without a word and the log comes back
			// looking filtered.
			name: "eventlog level outside the declared enum", site: `eventlog.go "неизвестный уровень важности"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(envelope1C(t, 500, oops)) },
			args:    `{"level":"Критическая"}`,
			heading: headingEventLog, wants: []string{"Критическая", "Ошибка", "Примечание"},
		},
		{
			// Same shape as the level row above and for the same reason: the 1C
			// server this builds would ANSWER, and the refusal has to happen before
			// the call. An empty name is in no base's event list, so the round trip
			// could only end in the far side's own refusal.
			name: "eventlog empty event name", site: `eventlog.go "имя события в позиции"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(envelope1C(t, 500, oops)) },
			args:    `{"event":["_$Session$_.Start",""]}`,
			heading: headingEventLog, wants: []string{"имя события в позиции 2", "_$Session$_.Start"},
		},
		{
			// An EMPTY array, which is not the row above: that one carries a name
			// and this one carries none. It has to refuse before the call for a
			// reason the other rows do not have. omitempty erases an empty array,
			// so the 1C server this builds would never see the member and would
			// answer the whole log, and the caller could not tell that answer from
			// the one it asked for.
			name: "eventlog empty event filter", site: `eventlog.go "список имён событий"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(envelope1C(t, 500, oops)) },
			args:    `{"event":[]}`,
			heading: headingEventLog, wants: []string{"список имён событий", "без отбора по событию"},
		},
		{
			name: "form required args", site: `form.go "Укажите вид объекта в object_type и имя в object_name."`,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewFormStructureHandler(envelope1C(t, 500, oops), "")
			},
			args:    `{}`,
			heading: headingForm, wants: []string{"Укажите вид объекта в object_type и имя в object_name."},
		},
		{
			name: "form qualified object kind mismatch", site: "form.go return nil, nameErr",
			build:   func(t *testing.T) mcp.ToolHandler { return NewFormStructureHandler(nil, "") },
			args:    `{"object_type":"Document","object_name":"Справочник.Заказ"}`,
			heading: headingForm, wants: []string{"object_name", "не совпадает с object_type"},
		},
		{
			name: "form name not in dump", site: `form.go "return nil, dumpErr"`,
			build: func(t *testing.T) mcp.ToolHandler {
				srv := formHTTPServer(t, "ФормаДокумента", "Реализация")
				dumpDir := t.TempDir()
				writeDumpForm(t, dumpDir, "Documents", "РеализацияТоваровУслуг", "ФормаВыбора",
					formXMLWithTitle("Выбор", "ПолеВыбора"))
				return NewFormStructureHandler(onec.NewClient(srv.URL, "", ""), dumpDir)
			},
			args:    `{"object_type":"Document","object_name":"РеализацияТоваровУслуг","form_name":"ФормаСписка"}`,
			heading: headingForm, wants: []string{"ФормаСписка", "ФормаВыбора"},
		},
		{
			// Distinguished from the row below BY CONSTRUCTION, which is also how
			// the two sites differ in the source: a dump directory is configured
			// here and is not configured there.
			name: "form both sources fail", site: `form.go "fetching form structure from 1C: %w (dump fallback: %v)"`,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewFormStructureHandler(envelope1C(t, 500, oops), t.TempDir())
			},
			args:    `{"object_type":"Document","object_name":"НетТакого"}`,
			heading: headingForm, wants: []string{oops},
		},
		{
			name: "form http only", site: `form.go "fetching form structure from 1C: %w"`,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewFormStructureHandler(envelope1C(t, 500, oops), "")
			},
			args:    `{"object_type":"Document","object_name":"НетТакого"}`,
			heading: headingForm, wants: []string{oops},
		},
		{
			// A kind only the dump can answer, on a server without a dump. The
			// client behind it answers 500 to everything, and none of that may
			// show: the refusal is made before the service is asked.
			name: "form dump-only kind without dump", site: `form.go "&formDumpOnlyRefusal{noDump: true}"`,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewFormStructureHandler(envelope1C(t, 500, oops), "")
			},
			args:    `{"object_type":"DocumentJournal","object_name":"НетТакого"}`,
			heading: headingForm, wants: []string{"без флага `--dump`"},
		},
		{
			// Distinguished from the row above the way the two sites differ in the
			// source: here a dump is configured and holds no such object.
			name: "form dump-only kind not in dump", site: `form.go "&formDumpOnlyRefusal{reason: classifyDumpLegFailure(dumpErr)}"`,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewFormStructureHandler(envelope1C(t, 500, oops), t.TempDir())
			},
			args:    `{"object_type":"DocumentJournal","object_name":"НетТакого"}`,
			heading: headingForm, wants: []string{"`not_found`"},
		},
		{
			name: "metadata fetch", site: `metadata.go "fetching metadata from 1C"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewMetadataHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingMetadata, wants: []string{oops},
		},
		{
			name: "object_structure required args", site: `object_structure.go "Укажите вид объекта в object_type и имя в object_name."`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewObjectStructureHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingObject, wants: []string{"Укажите вид объекта в object_type и имя в object_name."},
		},
		{
			name: "object_structure source error", site: `object_structure.go "return nil, err"`,
			build: func(t *testing.T) mcp.ToolHandler {
				sub := func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
					return onec.ObjectStructure{}, true, errors.New("подсистема из выгрузки не прочитана")
				}
				return NewObjectStructureHandlerWithSource(envelope1C(t, 500, oops), sub)
			},
			args:    `{"object_type":"Subsystem","object_name":"Продажи"}`,
			heading: headingObject, wants: []string{"подсистема из выгрузки не прочитана"},
		},
		{
			name: "object_structure selected connection failure", site: `object_structure.go "return nil, err"`,
			build: func(t *testing.T) mcp.ToolHandler {
				return NewObjectStructureHandlerWithConnection(nil, func(ctx context.Context) (context.Context, *onec.Client, error) {
					return ctx, nil, errors.New("выбранный источник недоступен")
				})
			},
			args:    `{"object_type":"Catalog","object_name":"Номенклатура"}`,
			heading: headingObject, wants: []string{"выбранный источник недоступен"},
		},
		{
			name: "object_structure invalid subsystem page", site: `object_structure.go parseSubsystemPage`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewObjectStructureHandler(nil) },
			args:    `{"object_type":"Subsystem","object_name":"S","subsystem_content_limit":0}`,
			heading: headingObject, wants: []string{"subsystem_content_limit"},
		},
		{
			name: "object structure qualified kind mismatch", site: "object_structure.go return nil, err",
			build:   func(t *testing.T) mcp.ToolHandler { return NewObjectStructureHandler(nil) },
			args:    `{"object_type":"Document","object_name":"Справочник.Заказ"}`,
			heading: headingObject, wants: []string{"object_name", "не совпадает с object_type"},
		},
		{
			name: "object_structure live fetch", site: `object_structure.go "fetching object structure from 1C"`,
			build: func(t *testing.T) mcp.ToolHandler {
				sub := func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
					return onec.ObjectStructure{}, false, nil // declines every type
				}
				return NewObjectStructureHandlerWithSource(envelope1C(t, 500, oops), sub)
			},
			args:    `{"object_type":"Catalog","object_name":"Номенклатура"}`,
			heading: headingObject, wants: []string{oops},
		},
		{
			name: "object_structure missing name in response", site: `object_structure.go "В поле name ожидалось"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewObjectStructureHandler(envelope1C(t, 200, oops)) },
			args:    `{"object_type":"Catalog","object_name":"Номенклатура"}`,
			heading: headingObject, wants: []string{"В поле name ожидалось"},
		},
		{
			name: "query required", site: `query.go "Укажите в query текст запроса."`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingQuery, wants: []string{"Укажите в query текст запроса."},
		},
		{
			name: "query is not a SELECT", site: `query.go queryNotSelectMsg`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 500, oops)) },
			args:    `{"query":"УДАЛИТЬ ИЗ Справочник.Валюты"}`,
			heading: headingQuery, wants: []string{"ВЫБРАТЬ"},
		},
		{
			name: "query parameter name", site: `query.go "Недопустимое имя параметра"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			args:    `{"query":"SELECT 1","parameters":{"&Склад":1}}`,
			heading: headingQuery, wants: []string{"ключ Склад"},
		},
		{
			name: "query date array value", site: `query.go validateQueryDateArray`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			args:    `{"query":"SELECT 1","parameters":{"Dates":{"date_array":["2026-02-31"]}}}`,
			heading: headingQuery, wants: []string{"Dates", "позиции 1"},
		},
		{
			name: "query date array older handler", site: `query.go queryDateArrayUnsupported{err}`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 400, "query is required")) },
			args:    `{"query":"SELECT 1","parameters":{"Dates":{"date_array":["2026-01-01"]}}}`,
			heading: headingQuery, wants: []string{"query is required", queryDateArrayScalarAdvice},
		},
		{
			name: "query date array confirmation missing", site: `query.go "не подтвердил применение"`,
			build: func(t *testing.T) mcp.ToolHandler {
				client := onec.NewClient("http://example.test", "", "")
				client.HTTPClient.Transport = &queryReferenceTransport{status: 200, response: `{"columns":[],"rows":[],"total":0}`}
				return NewQueryHandler(client)
			},
			args:    `{"query":"SELECT 1","parameters":{"Dates":{"date_array":["2026-01-01"]}}}`,
			heading: headingQuery, wants: []string{"не подтвердил применение", queryDateArrayScalarAdvice},
		},
		{
			name: "query execution", site: `query.go "executing query in 1C"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 400, oops)) },
			args:    `{"query":"ВЫБРАТЬ Номенклатура.Ссылка ИЗ Справочник.Номенклатура КАК Номенклатура"}`,
			heading: headingQuery, wants: []string{oops, untrustedTextNotice, remedyQueryRejected},
		},
		{
			name: "query references older rejection", site: `query.go queryReferenceFailure{err}`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 400, oops)) },
			args:    `{"query":"SELECT 1","include_references":true}`,
			heading: headingQuery, wants: []string{queryReferenceUpgradeAdvice, "400", oops},
		},
		{
			name: "query references confirmation missing", site: `query.go "return nil, err"`,
			build: func(t *testing.T) mcp.ToolHandler {
				client := onec.NewClient("http://example.test", "", "")
				client.HTTPClient.Transport = &queryReferenceTransport{status: 200, response: `{"columns":["N"],"rows":[[1]],"total":1}`}
				return NewQueryHandler(client)
			},
			args:    `{"query":"SELECT 1","include_references":true}`,
			heading: headingQuery, wants: []string{queryReferenceUpgradeAdvice},
		},

		{
			name: "reload initial open", site: `reload_dump.go &indexOpening{}`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewReloadDumpHandler(placeholderIndex(t)) },
			args:    `{}`,
			heading: headingReload, wants: []string{"Повторите вызов через несколько секунд"},
		},
		{
			name: "reload_dump", site: `reload_dump.go "%w.%s"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewReloadDumpHandler(failedIndex(t)) },
			args:    `{}`,
			heading: headingReload, wants: []string{"bad cache"},
		},
		{
			name: "search empty path", site: `search.go "path: укажите непустой путь"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			args:    `{"query":"x","mode":"exact","path":""}`,
			heading: headingSearch, wants: []string{"path", "непустой путь"},
		},
		{
			name: "search page without line mode", site: `search.go "path и offset доступны"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			args:    `{"query":"x","offset":0}`,
			heading: headingSearch, wants: []string{"offset", "exact", "regex"},
		},
		{
			name: "search query required", site: `search.go "Укажите в query текст для поиска."`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			args:    `{}`,
			heading: headingSearch, wants: []string{"Укажите в query текст для поиска."},
		},
		{
			name: "search unknown mode", site: `search.go "Неизвестное значение mode"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			args:    `{"query":"x","mode":"bogus"}`,
			heading: headingSearch, wants: []string{`Неизвестное значение mode "bogus"`},
		},
		{
			name: "search unknown namespace", site: `search.go "Неизвестное значение namespace"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			args:    `{"query":"x","namespace":"bogus"}`,
			heading: headingSearch, wants: []string{`Неизвестное значение namespace "bogus"`},
		},
		{
			name: "search cancelled while opening", site: `search.go waitForInitialIndex`,
			build: func(t *testing.T) mcp.ToolHandler {
				h := NewSearchCodeHandler(placeholderIndex(t))
				return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					ctx, cancel := context.WithCancel(ctx)
					cancel()
					return h(ctx, req)
				}
			},
			args:    `{"query":"Цена"}`,
			heading: headingSearch, wants: []string{context.Canceled.Error()},
		},
		{
			name: "search engine", site: `search.go "search: %w"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(failedIndex(t)) },
			args:    `{"query":"Функция","mode":"regex"}`,
			heading: headingSearch, wants: []string{"bad cache"},
		},
		{
			name: "search cancelled while verifying an empty extension result", site: `search.go ExtensionSmartEvidence`,
			build: func(t *testing.T) mcp.ToolHandler {
				dir := t.TempDir()
				mkBSL(t, dir, "Расширения/Addon/CommonModules/Alpha/Ext/Module.bsl", "Нейтрально\n")
				index := openSearchIndex(t, dir)
				return WithToolErrors(headingSearch, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					ctx, cancel := context.WithCancel(ctx)
					defer cancel()
					result, err := ExecuteSearchCode(ctx, index, req.Params.Arguments, SearchCodeOptions{
						ExtensionSmart: true,
						DisplayQuery: func(query string) string {
							cancel()
							return query
						},
					})
					if err != nil {
						return nil, err
					}
					return textResult(result.Text), nil
				})
			},
			args:    `{"query":"ИскомогоЗдесьНет","mode":"smart","namespace":"ext"}`,
			heading: headingSearch, wants: []string{context.Canceled.Error()},
		},
		{
			name: "validate_query required", site: `validate_query.go "Укажите в query текст запроса."`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewValidateQueryHandler(envelope1C(t, 500, oops)) },
			args:    `{}`,
			heading: headingValidateQuery, wants: []string{"Укажите в query текст запроса."},
		},
		{
			name: "validate_query missing valid in response", site: `validate_query.go "В поле valid ожидалось"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewValidateQueryHandler(envelope1C(t, 200, oops)) },
			args:    `{"query":"ВЫБРАТЬ 1"}`,
			heading: headingValidateQuery, wants: []string{"В поле valid ожидалось"},
		},
		{
			name: "validate_query call", site: `validate_query.go "validating query in 1C"`,
			build:   func(t *testing.T) mcp.ToolHandler { return NewValidateQueryHandler(envelope1C(t, 500, oops)) },
			args:    `{"query":"ВЫБРАТЬ 1"}`,
			heading: headingValidateQuery, wants: []string{oops},
		},
	}
}

// TestToolWiring_OperationalSitesAreToolResults drives every operational site and
// asserts the same three things about each: no error escapes, IsError is set, and
// the text opens under that tool's own heading.
func TestToolWiring_OperationalSitesAreToolResults(t *testing.T) {
	sites := operationalSites()
	fired := 0
	for _, s := range sites {
		t.Run(s.name, func(t *testing.T) {
			res, err := drive(t, s.build(t), s.args)
			if err != nil {
				t.Fatalf("site %s still returns a bare error, so the model never reads it: %v", s.site, err)
			}
			if res == nil {
				t.Fatalf("site %s returned neither a result nor an error", s.site)
			}
			if !res.IsError {
				t.Fatalf("site %s answered without IsError, so a client renders a failure as a normal answer:\n%s",
					s.site, resultText(t, res))
			}
			text := resultText(t, res)
			if !strings.Contains(text, "## "+s.heading) {
				t.Errorf("site %s is not under its own heading %q:\n%s", s.site, s.heading, text)
			}
			for _, w := range s.wants {
				if !strings.Contains(text, w) {
					t.Errorf("site %s does not name the cause %q:\n%s", s.site, w, text)
				}
			}
			fired++
		})
	}
	if fired != len(sites) {
		t.Errorf("%d of %d operational sites fired", fired, len(sites))
	}
	t.Logf("operational sites driven: %d", fired)
}

// TestToolWiring_OperationalTextCarriesNoForbiddenDash reads the answer a
// handler builds for itself.
//
// dashViolations was driven over the remedy texts in toolerror.go and over the
// wrapped notice, and over nothing else. The text a handler writes at the
// refusal itself was read by no one, so a dash there reached the caller with
// the package green. These are the rows the test above drives, read for the
// house rule instead of for the cause, which covers every handler's operational
// refusals rather than one tool's.
func TestToolWiring_OperationalTextCarriesNoForbiddenDash(t *testing.T) {
	// CONTROL: the instrument fires. A dashViolations that reported nothing
	// would satisfy every assertion below without reading a single answer.
	if len(dashViolations("\u0442\u0438\u0440\u0435 \u2014 \u0437\u0434\u0435\u0441\u044c")) == 0 {
		t.Fatal("CONTROL: dashViolations reports nothing for a planted em dash, so the scan below cannot fail")
	}

	sites := operationalSites()
	if len(sites) == 0 {
		t.Fatal("CONTROL: there are no operational sites, so this guard reads nothing")
	}

	read := 0
	for _, s := range sites {
		t.Run(s.name, func(t *testing.T) {
			res, err := drive(t, s.build(t), s.args)
			text := failureText(t, res, err)
			if text == "" {
				t.Fatalf("site %s rendered no text, so the scan reads nothing", s.site)
			}
			if v := dashViolations(text); len(v) != 0 {
				t.Errorf("site %s answers the caller with a dash the house rule forbids: %v\n%s",
					s.site, v, text)
			}
			read++
		})
	}
	if read != len(sites) {
		t.Errorf("%d of %d operational sites were read", read, len(sites))
	}
	t.Logf("operational answers scanned for dashes: %d", read)
}

// protocolSite is one row of the other half: a request that never became a valid
// tool invocation, or a fault inside this server.
type protocolSite struct {
	name  string
	site  string
	build func(t *testing.T) mcp.ToolHandler
	args  string
	code  int64
}

func protocolSites() []protocolSite {
	const oops = "неважно"
	panicSrc := func(context.Context) (onec.SubsystemForest, error) {
		return onec.SubsystemForest{}, errDumpSubsystemPanic
	}
	panicSub := func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
		return onec.ObjectStructure{}, true, errDumpSubsystemPanic
	}
	return []protocolSite{
		{"patterns decode", `form_patterns.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewFormPatternsHandler() }, `not json`, jsonrpc.CodeInvalidParams},
		{"schema decode", `schema_registration.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewSchemaRegistrationHandler("") }, `not json`, jsonrpc.CodeInvalidParams},
		{"grid decode", `image_grid.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewImageGridHandler("") }, `not json`, jsonrpc.CodeInvalidParams},
		{"help decode", `help_add.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewHelpAddHandler("", nil) }, `not json`, jsonrpc.CodeInvalidParams},
		{"count decode", `record_count.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewRecordCountHandler(nil) }, `not json`, jsonrpc.CodeInvalidParams},
		{"subscriptions decode", `event_subscriptions.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewFindEventSubscriptionsHandler("") }, `not json`, jsonrpc.CodeInvalidParams},
		{"metadata summary decode", `metadata_summary.go "parsing input"`, func(t *testing.T) mcp.ToolHandler { return NewMetadataSummaryHandler("") }, `not json`, jsonrpc.CodeInvalidParams},
		{"configuration unknown argument", `configuration_info.go refuseRequestArguments`, func(t *testing.T) mcp.ToolHandler { return NewConfigurationInfoHandler(nil) }, `{"path":"x"}`, jsonrpc.CodeInvalidParams},
		{"environment passport unknown argument", `environment_passport.go refuseRequestArguments`, func(t *testing.T) mcp.ToolHandler { return NewEnvironmentPassportHandler(nil, PassportContext{}) }, `{"path":"x"}`, jsonrpc.CodeInvalidParams},
		{"reload_dump unknown argument", `reload_dump.go refuseRequestArguments`, func(t *testing.T) mcp.ToolHandler { return NewReloadDumpHandler(placeholderIndex(t)) }, `{"path":"x"}`, jsonrpc.CodeInvalidParams},
		{"analyze_subsystems decode", `analyze_subsystems.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewAnalyzeSubsystemsHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"eventlog decode", `eventlog.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewEventLogHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"metadata decode", `metadata.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewMetadataHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"form decode", `form.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewFormStructureHandler(envelope1C(t, 500, oops), "") },
			`not json`, jsonrpc.CodeInvalidParams},
		{"object_structure decode", `object_structure.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewObjectStructureHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"storage_structure decode", `storage_structure.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewStorageStructureHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"query decode", `query.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"query trailing JSON", `query.go "one JSON object"`, func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			`{"query":"SELECT 1"} {}`, jsonrpc.CodeInvalidParams},
		{"query date array duplicate keys", `query.go InvalidParams(keyErr)`, func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			`{"query":"SELECT 1","parameters":{"Dates":{"date_array":["2026-01-01"]},"Dates":false}}`, jsonrpc.CodeInvalidParams},
		{"query include_references type", `query.go "include_references boolean"`, func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			`{"query":"SELECT 1","include_references":null}`, jsonrpc.CodeInvalidParams},
		{"query reference shape", `query.go queryReferenceShapeAdvice`, func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			`{"query":"SELECT 1","parameters":{"p":{"catalog_name":"Organizations"}}}`, jsonrpc.CodeInvalidParams},
		{"query reference array", `query.go queryReferenceShapeAdvice (array)`, func(t *testing.T) mcp.ToolHandler { return NewQueryHandler(nil) },
			`{"query":"SELECT 1","parameters":{"p":[` + sampleQueryReference + `]}}`, jsonrpc.CodeInvalidParams},

		{"search path type", `search.go "аргумент path должен быть"`,
			func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			`{"query":"x","mode":"exact","path":null}`, jsonrpc.CodeInvalidParams},
		{"search null offset", `search.go "аргумент offset должен быть"`,
			func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			`{"query":"x","mode":"exact","offset":null}`, jsonrpc.CodeInvalidParams},
		{"search offset decode", `search.go offset.unmarshalJSON`,
			func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			`{"query":"x","mode":"exact","offset":1.5}`, jsonrpc.CodeInvalidParams},
		{"search decode", `search.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewSearchCodeHandler(placeholderIndex(t)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"validate_query decode", `validate_query.go "parsing input"`,
			func(t *testing.T) mcp.ToolHandler { return NewValidateQueryHandler(envelope1C(t, 500, oops)) },
			`not json`, jsonrpc.CodeInvalidParams},
		{"analyze_subsystems recovered panic", `analyze_subsystems.go InternalError(err)`,
			func(t *testing.T) mcp.ToolHandler {
				return NewAnalyzeSubsystemsHandlerWithSource(envelope1C(t, 500, oops), panicSrc)
			},
			`{"action":"orphans"}`, jsonrpc.CodeInternalError},
		{"object_structure recovered panic", `object_structure.go InternalError(err)`,
			func(t *testing.T) mcp.ToolHandler {
				return NewObjectStructureHandlerWithSource(envelope1C(t, 500, oops), panicSub)
			},
			`{"object_type":"Subsystem","object_name":"Продажи"}`, jsonrpc.CodeInternalError},
	}
}

// TestToolWiring_ProtocolSitesStayProtocolErrors is the positive control for the
// test above: without it, a blanket conversion of every error into a tool result
// would pass and nothing would say so.
//
// The code must be NON-ZERO as well as correct. Zero is what a plain handler
// error produces today, so "code is right" and "the mark was actually applied"
// are different statements and both are made.
func TestToolWiring_ProtocolSitesStayProtocolErrors(t *testing.T) {
	sites := protocolSites()
	fired, invalidParams, internal := 0, 0, 0
	for _, s := range sites {
		t.Run(s.name, func(t *testing.T) {
			res, err := drive(t, s.build(t), s.args)
			if err == nil {
				t.Fatalf("site %s was converted into a tool result; the protocol channel is gone", s.site)
			}
			if res != nil {
				t.Errorf("site %s returned a result alongside the error: %+v", s.site, res)
			}
			var we *jsonrpc.Error
			if !errors.As(err, &we) {
				t.Fatalf("site %s returned %T, which carries no JSON-RPC code: %v", s.site, err, err)
			}
			if we.Code == 0 {
				t.Errorf("site %s carries code 0, which is what an UNMARKED handler error produces", s.site)
			}
			if we.Code != s.code {
				t.Errorf("site %s code = %d, want %d", s.site, we.Code, s.code)
			}
			fired++
			switch we.Code {
			case jsonrpc.CodeInvalidParams:
				invalidParams++
			case jsonrpc.CodeInternalError:
				internal++
			}
		})
	}
	t.Logf("protocol sites driven: %d (invalid-params %d, internal %d)", fired, invalidParams, internal)
}

// TestToolWiring_PanicIsInternalAndAPlainSourceErrorIsNot puts both halves of the
// panic decision in ONE test per tool, so a blanket conversion of the whole branch
// breaks it.
//
// The two errors leave the SAME return site. Marking that site unconditionally
// would ship an ordinary offline-source failure as an internal error the caller
// cannot read; marking neither would ship a recovered panic as something the
// caller is invited to retry.
func TestToolWiring_PanicIsInternalAndAPlainSourceErrorIsNot(t *testing.T) {
	t.Run("analyze_subsystems", func(t *testing.T) {
		plain := errors.New("выгрузка подсистем не прочитана")
		hPanic := NewAnalyzeSubsystemsHandlerWithSource(envelope1C(t, 500, "x"),
			func(context.Context) (onec.SubsystemForest, error) {
				return onec.SubsystemForest{}, errDumpSubsystemPanic
			})
		hPlain := NewAnalyzeSubsystemsHandlerWithSource(envelope1C(t, 500, "x"),
			func(context.Context) (onec.SubsystemForest, error) { return onec.SubsystemForest{}, plain })
		assertPanicSplit(t, hPanic, hPlain, `{"action":"orphans"}`, headingSubsystems, plain.Error())
	})
	t.Run("object_structure", func(t *testing.T) {
		plain := errors.New("подсистема из выгрузки не прочитана")
		hPanic := NewObjectStructureHandlerWithSource(envelope1C(t, 500, "x"),
			func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
				return onec.ObjectStructure{}, true, errDumpSubsystemPanic
			})
		hPlain := NewObjectStructureHandlerWithSource(envelope1C(t, 500, "x"),
			func(context.Context, string, string) (onec.ObjectStructure, bool, error) {
				return onec.ObjectStructure{}, true, plain
			})
		assertPanicSplit(t, hPanic, hPlain, `{"object_type":"Subsystem","object_name":"Продажи"}`,
			headingObject, plain.Error())
	})
}

func assertPanicSplit(t *testing.T, hPanic, hPlain mcp.ToolHandler, args, heading, plainText string) {
	t.Helper()

	res, err := drive(t, hPanic, args)
	if err == nil {
		t.Fatalf("a recovered panic became a tool result the caller is invited to retry:\n%s", resultText(t, res))
	}
	var we *jsonrpc.Error
	if !errors.As(err, &we) || we.Code != jsonrpc.CodeInternalError {
		t.Fatalf("a recovered panic did not carry %d: %T %v", jsonrpc.CodeInternalError, err, err)
	}

	res, err = drive(t, hPlain, args)
	if err != nil {
		t.Fatalf("an ordinary source failure was marked as a protocol error, so the whole branch was converted: %v", err)
	}
	if res == nil || !res.IsError {
		t.Fatalf("an ordinary source failure did not answer with IsError: %+v", res)
	}
	text := resultText(t, res)
	if !strings.Contains(text, "## "+heading) || !strings.Contains(text, plainText) {
		t.Errorf("the ordinary failure is not rendered under %q with its own cause:\n%s", heading, text)
	}
}
