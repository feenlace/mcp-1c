package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mock1CHandler simulates the 1C HTTP service endpoints.
func mock1CHandler() http.Handler {
	metadata := map[string][]string{
		"Справочники":             {"Контрагенты", "Номенклатура"},
		"Документы":               {"РеализацияТоваровУслуг"},
		"Перечисления":            {"СтавкиНДС", "ВидыНоменклатуры"},
		"Обработки":               {"ЗагрузкаДанныхИзФайла"},
		"Отчеты":                  {"ОборотноСальдоваяВедомость"},
		"РегистрыСведений":        {"КурсыВалют"},
		"РегистрыНакопления":      {"ТоварыНаСкладах"},
		"РегистрыБухгалтерии":     {},
		"ПланыСчетов":             {"Хозрасчетный"},
		"ПланыВидовХарактеристик": {"ВидыСубконтоХозрасчетные"},
		"ОпределяемыеТипы":        {"ЗначениеДоступа"},
		"ПланыОбмена":             {"ОбменБухгалтерия"},
		"ЖурналыДокументов":       {"ЖурналОпераций"},
		"Константы":               {"ОсновнаяОрганизация"},
		"ОбщиеМодули":             {"ОбщийМодуль1"},
		"Роли":                    {"Администратор", "Бухгалтер"},
		"Подсистемы":              {"Бухгалтерия"},
		"HTTPСервисы":             {"MCPService"},
	}

	objects := map[string]onec.ObjectStructure{
		"Document/РеализацияТоваровУслуг": {
			Name:    "РеализацияТоваровУслуг",
			Synonym: "Реализация (акты, накладные, УПД)",
			StandardAttributes: []onec.Attribute{
				{Name: "Номер", Type: "Строка"},
				{Name: "Дата", Type: "Дата"},
			},
			Attributes: []onec.Attribute{
				{Name: "Контрагент", Synonym: "Контрагент", Type: "СправочникСсылка.Контрагенты"},
				{Name: "СуммаДокумента", Synonym: "Сумма", Type: "Число"},
			},
			TabularParts: []onec.TabularPart{
				{
					Name: "Товары",
					StandardAttributes: []onec.Attribute{
						{Name: "НомерСтроки", Type: "Число"},
						{Name: "Ссылка", Type: "Документ.РеализацияТоваровУслуг"},
					},
					Attributes: []onec.Attribute{
						{Name: "Номенклатура", Synonym: "Номенклатура", Type: "СправочникСсылка.Номенклатура"},
						{Name: "Количество", Synonym: "Количество", Type: "Число"},
					},
				},
			},
		},
		"AccumulationRegister/ТоварыНаСкладах": {
			Name:    "ТоварыНаСкладах",
			Synonym: "Товары на складах",
			Dimensions: []onec.Attribute{
				{Name: "Номенклатура", Synonym: "Номенклатура", Type: "СправочникСсылка.Номенклатура"},
				{Name: "Склад", Synonym: "Склад", Type: "СправочникСсылка.Склады"},
			},
			Resources: []onec.Attribute{
				{Name: "Количество", Synonym: "Количество", Type: "Число"},
			},
		},
		"DefinedType/ЗначениеДоступа": {
			Name:    "ЗначениеДоступа",
			Synonym: "Значение доступа",
			Types:   []string{"Справочник.Пользователи", "Справочник.ВнешниеПользователи"},
		},
		"Subsystem/Продажи": {
			Name:    "Продажи",
			Synonym: "Продажи",
			Content: []string{"Справочник.Контрагенты", "Документ.РеализацияТоваровУслуг"},
			Subsystems: []onec.SubsystemNode{
				{
					Name:     "Розница",
					FullName: "Подсистема.Продажи.Подсистема.Розница",
					Synonym:  "Розница",
					Content:  []string{"Справочник.Склады"},
					Subsystems: []onec.SubsystemNode{
						{
							Name:     "Касса",
							FullName: "Подсистема.Продажи.Подсистема.Розница.Подсистема.Касса",
							Synonym:  "Рабочее место кассира",
							Content:  []string{"Документ.КассовыйОрдер"},
						},
					},
				},
			},
		},
	}

	// Subsystem forest for the analyze_subsystems tool. Контрагенты sits in
	// Продажи and its child Розница (same root); РеализацияТоваровУслуг sits in
	// Продажи and Финансы (different roots, a cross-branch intersection);
	// Номенклатура and КурсыВалют are applied but orphaned.
	forest := onec.SubsystemForest{
		Subsystems: []onec.SubsystemNode{
			{
				Name:     "Продажи",
				FullName: "Подсистема.Продажи",
				Content:  []string{"Справочник.Контрагенты", "Документ.РеализацияТоваровУслуг"},
				Subsystems: []onec.SubsystemNode{
					{
						Name:     "Розница",
						FullName: "Подсистема.Продажи.Подсистема.Розница",
						Content:  []string{"Справочник.Контрагенты", "Справочник.Склады"},
					},
				},
			},
			{
				Name:     "Финансы",
				FullName: "Подсистема.Финансы",
				Content:  []string{"Документ.РеализацияТоваровУслуг"},
			},
		},
		AllObjects: []string{
			"Справочник.Контрагенты",
			"Справочник.Номенклатура",
			"Справочник.Склады",
			"Документ.РеализацияТоваровУслуг",
			"РегистрСведений.КурсыВалют",
		},
	}

	mux := http.NewServeMux()

	mux.HandleFunc("/metadata", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(metadata)
	})

	mux.HandleFunc("/subsystems", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(forest)
	})

	mux.HandleFunc("/object/", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/object/")
		obj, ok := objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"Object not found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(obj)
	})

	mux.HandleFunc("/query", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{
			"columns":   []string{"Наименование"},
			"rows":      [][]any{{"ООО Ромашка"}, {"ИП Иванов"}},
			"total":     2,
			"truncated": false,
		})
	})

	mux.HandleFunc("/form/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{
			"name":  "ФормаДокумента",
			"title": "Реализация товаров и услуг",
			"elements": []map[string]any{
				{"name": "Контрагент", "type": "ПолеВвода", "title": "Контрагент", "dataPath": "Объект.Контрагент"},
				{"name": "СуммаДокумента", "type": "ПолеВвода", "title": "Сумма", "dataPath": "Объект.СуммаДокумента"},
			},
			"commands": []map[string]any{
				{"name": "Провести", "action": "ПровестиИЗакрыть"},
			},
			"handlers": []map[string]any{
				{"event": "ПриОткрытии", "handler": "ПриОткрытии"},
			},
		})
	})

	mux.HandleFunc("/eventlog", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// The event filter is APPLIED here rather than ignored, because a fixture
		// that answers the same records whatever it is asked cannot tell a filter
		// that arrived from one that was dropped on the way.
		//
		// The one representation here is the platform's own: the standard library
		// pairs _$Session$_.Start with «Сеанс. Начало» in the common module
		// ЗащитаПерсональныхДанных, next to Аутентификация and Завершение. The
		// other record carries none, which is what a record whose representation
		// the base does not supply looks like.
		var req struct {
			Event []string `json:"event"`
		}
		json.NewDecoder(r.Body).Decode(&req)

		events := []map[string]any{
			{
				"date":     "2026-03-07T10:00:00",
				"level":    "Ошибка",
				"event":    "_$Data$_.Update",
				"user":     "Администратор",
				"metadata": "Документ.РеализацияТоваровУслуг",
				"comment":  "Ошибка при записи документа",
			},
			{
				"date":               "2026-03-07T09:30:00",
				"level":              "Информация",
				"event":              "_$Session$_.Start",
				"event_presentation": "Сеанс. Начало",
				"user":               "Бухгалтер",
			},
		}
		if len(req.Event) > 0 {
			var kept []map[string]any
			for _, e := range events {
				for _, want := range req.Event {
					if e["event"] == want {
						kept = append(kept, e)
						break
					}
				}
			}
			events = kept
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{
			"events": events,
			"total":  len(events),
		})
	})

	mux.HandleFunc("/configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{
			"name":             "БухгалтерияПредприятия",
			"version":          "3.0.150.1",
			"vendor":           "Фирма \"1С\"",
			"platform_version": "8.3.25.1000",
			"mode":             "file",
		})
	})

	mux.HandleFunc("/validate-query", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Query string `json:"query"`
		}
		json.NewDecoder(r.Body).Decode(&req)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		upper := strings.ToUpper(strings.TrimSpace(req.Query))
		if strings.HasPrefix(upper, "ВЫБРАТЬ") || strings.HasPrefix(upper, "SELECT") {
			json.NewEncoder(w).Encode(map[string]any{"valid": true})
		} else {
			json.NewEncoder(w).Encode(map[string]any{
				"valid":  false,
				"errors": []string{"Ожидается ключевое слово ВЫБРАТЬ"},
			})
		}
	})

	return mux
}

// setupIntegration creates a mock 1C server and connected MCP client session.
func setupIntegration(t *testing.T) (*mcp.ClientSession, func()) {
	t.Helper()

	mock := httptest.NewServer(mock1CHandler())
	client := onec.NewClient(mock.URL, "", "")

	// Create a temp dump directory for search_code tests.
	dumpDir := t.TempDir()
	mkBSL(t, dumpDir, "Documents/РеализацияТоваровУслуг/Ext/ObjectModule.bsl",
		"Процедура ОбработкаПроведения(Отказ, РежимПроведения)\n\t// Код проведения\nКонецПроцедуры\n")
	mkBSL(t, dumpDir, "Documents/ПоступлениеТоваровУслуг/Ext/ObjectModule.bsl",
		"Процедура ОбработкаПроведения(Отказ)\n\t// Проведение поступления\nКонецПроцедуры\n")

	dumpIndex, err := dump.NewIndex(dumpDir, t.TempDir(), false)
	if err != nil {
		mock.Close()
		t.Fatalf("NewIndex: %v", err)
	}

	deadline := time.After(30 * time.Second)
	for !dumpIndex.Ready() {
		select {
		case <-deadline:
			dumpIndex.Close()
			mock.Close()
			t.Fatal("timed out waiting for dump index to become ready")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	srv := New("test", client, dumpIndex)

	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()

	_, err = srv.Connect(ctx, st, nil)
	if err != nil {
		mock.Close()
		t.Fatalf("server connect: %v", err)
	}

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	session, err := mcpClient.Connect(ctx, ct, nil)
	if err != nil {
		mock.Close()
		t.Fatalf("client connect: %v", err)
	}

	cleanup := func() {
		session.Close()
		dumpIndex.Close()
		mock.Close()
	}
	return session, cleanup
}

// connectSession wires an already-built server to an in-memory MCP client session.
// extraCleanup releases whatever the caller built before the server (mock, dump).
func connectSession(t *testing.T, srv *mcp.Server, extraCleanup func()) (*mcp.ClientSession, func()) {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		extraCleanup()
		t.Fatalf("server connect: %v", err)
	}
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	session, err := mcpClient.Connect(ctx, ct, nil)
	if err != nil {
		extraCleanup()
		t.Fatalf("client connect: %v", err)
	}
	return session, func() { session.Close(); extraCleanup() }
}

// setupIntegrationNoDump builds a server with NO offline dump, so analyze_subsystems
// and object_structure(Subsystem) take the live 1C HTTP path (nil offline source).
// This is the "without a dump, behavior unchanged (nil == live)" scenario.
func setupIntegrationNoDump(t *testing.T) (*mcp.ClientSession, func()) {
	t.Helper()
	mock := httptest.NewServer(mock1CHandler())
	client := onec.NewClient(mock.URL, "", "")
	srv := New("test", client, nil)
	return connectSession(t, srv, mock.Close)
}

// setupIntegrationSubsystemDump builds a server whose dump has a real Subsystems/
// tree plus applied object XMLs, so analyze_subsystems and object_structure(Subsystem)
// answer OFFLINE from the dump. The dump carries a unique marker object
// (Справочник.МаркерТолькоВДампе) absent from the mock, and deliberately OMITS the
// mock-only objects (Номенклатура, КурсыВалют, Касса), so an accidental live call is
// detectable in the output.
func setupIntegrationSubsystemDump(t *testing.T) (*mcp.ClientSession, func()) {
	t.Helper()
	mock := httptest.NewServer(mock1CHandler())
	client := onec.NewClient(mock.URL, "", "")

	dumpDir := t.TempDir()
	mkBSL(t, dumpDir, "Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Контрагенты</Catalog><Catalog>Склады</Catalog><Catalog>МаркерТолькоВДампе</Catalog><Document>РеализацияТоваров</Document></ChildObjects></Configuration></MetaDataObject>`)
	// Subsystem tree (Hierarchical / Root layout).
	mkBSL(t, dumpDir, "Subsystems/Продажи.xml", subsystemFileBody("Продажи", "Document.РеализацияТоваров", "Catalog.Контрагенты"))
	mkBSL(t, dumpDir, "Subsystems/Продажи/Subsystems/Розница.xml", subsystemFileBody("Розница", "Catalog.Склады"))
	mkBSL(t, dumpDir, "Subsystems/Финансы.xml", subsystemFileBody("Финансы", "Document.РеализацияТоваров"))
	// Applied object universe (Root layout).
	mkBSL(t, dumpDir, "Documents/РеализацияТоваров.xml", metaObjectBody("РеализацияТоваров"))
	mkBSL(t, dumpDir, "Catalogs/Контрагенты.xml", metaObjectBody("Контрагенты"))
	mkBSL(t, dumpDir, "Catalogs/Склады.xml", metaObjectBody("Склады"))
	mkBSL(t, dumpDir, "Catalogs/МаркерТолькоВДампе.xml", metaObjectBody("МаркерТолькоВДампе"))
	// A common module so the dump index has a .bsl module to index.
	mkBSL(t, dumpDir, "CommonModules/ОбщегоНазначения/Ext/Module.bsl", "Процедура Пример() Экспорт\nКонецПроцедуры\n")

	dumpIndex, err := dump.NewIndex(dumpDir, t.TempDir(), false)
	if err != nil {
		mock.Close()
		t.Fatalf("NewIndex: %v", err)
	}
	deadline := time.After(30 * time.Second)
	for !dumpIndex.Ready() {
		select {
		case <-deadline:
			dumpIndex.Close()
			mock.Close()
			t.Fatal("timed out waiting for dump index to become ready")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	srv := New("test", client, dumpIndex)
	return connectSession(t, srv, func() { dumpIndex.Close(); mock.Close() })
}

// subsystemFileBody is a Subsystem XML file with a Name and optional Content members.
func subsystemFileBody(name string, content ...string) string {
	items := ""
	for _, c := range content {
		items += "      <Item>" + c + "</Item>\n"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses">
  <Subsystem>
    <Properties>
      <Name>` + name + `</Name>
      <Content>
` + items + `      </Content>
    </Properties>
  </Subsystem>
</MetaDataObject>
`
}

// metaObjectBody is a minimal applied-object XML file (only existence matters to the
// universe enumerator, which never parses it).
func metaObjectBody(name string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses">
  <Properties><Name>` + name + `</Name></Properties>
</MetaDataObject>
`
}

// TestIntegration_AnalyzeSubsystems_FromDump proves analyze_subsystems answers
// entirely from the offline dump (tree / orphans / containing / intersections) and
// never contacts the live extension when a dump is present.
func TestIntegration_AnalyzeSubsystems_FromDump(t *testing.T) {
	session, cleanup := setupIntegrationSubsystemDump(t)
	defer cleanup()
	ctx := context.Background()

	// orphans: the dump-only marker is applied but in no subsystem, so it appears;
	// distributed objects do not; mock-only objects prove the live path was NOT used.
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "orphans"},
	})
	if err != nil {
		t.Fatalf("orphans CallTool error: %v", err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "Справочник.МаркерТолькоВДампе") {
		t.Errorf("orphans: expected the dump-only marker object, got:\n%s", text)
	}
	for _, distributed := range []string{"Справочник.Контрагенты", "Документ.РеализацияТоваров", "Справочник.Склады"} {
		if strings.Contains(text, distributed) {
			t.Errorf("orphans: distributed object %q wrongly listed:\n%s", distributed, text)
		}
	}
	for _, mockOnly := range []string{"Номенклатура", "КурсыВалют"} {
		if strings.Contains(text, mockOnly) {
			t.Errorf("orphans leaked mock-only %q -> the live path was used, not the dump:\n%s", mockOnly, text)
		}
	}

	// containing: РеализацияТоваров is in Продажи and Финансы (two distinct roots).
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "containing", "object": "РеализацияТоваров"},
	})
	if err != nil {
		t.Fatalf("containing CallTool error: %v", err)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Документ.РеализацияТоваров", "Продажи", "Финансы"} {
		if !strings.Contains(text, want) {
			t.Errorf("containing: expected %q, got:\n%s", want, text)
		}
	}

	for _, tc := range []struct{ object, want, reject string }{
		{"Catalog.МаркерТолькоВДампе", "Объект найден в конфигурации", "Существование объекта в конфигурации не проверено"},
		{"Catalog.Опечатка", "Объекта с таким именем в конфигурации нет", "Существование объекта в конфигурации не проверено"},
		{"Unknown.Опечатка", "Существование объекта в конфигурации не проверено", "Объекта с таким именем в конфигурации нет"},
	} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_subsystems", Arguments: map[string]any{"action": "containing", "object": tc.object}})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v, %v", tc.object, res, err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, tc.want) || strings.Contains(text, tc.reject) {
			t.Errorf("%s: %s", tc.object, text)
		}
	}

	// intersections cross-branch: only РеализацияТоваров spans distinct roots;
	// Контрагенты (single root) is excluded.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "intersections", "cross_branch_only": true},
	})
	if err != nil {
		t.Fatalf("intersections CallTool error: %v", err)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "Документ.РеализацияТоваров") {
		t.Errorf("intersections: expected РеализацияТоваров, got:\n%s", text)
	}
	if strings.Contains(text, "## Справочник.Контрагенты") {
		t.Errorf("intersections cross-branch must exclude same-root Контрагенты, got:\n%s", text)
	}
}

func TestIntegration_AnalyzeSubsystems_UsesCurrentDump(t *testing.T) {
	project := t.TempDir()
	mkBSL(t, project, "Subsystems/Project.xml", subsystemFileBody("Project", "Catalog.Goods"))
	var snapshots []DumpSource
	for _, name := range []string{"First", "Second"} {
		root := t.TempDir()
		mkBSL(t, root, "Subsystems/"+name+".xml", subsystemFileBody(name, "Catalog.Goods"))
		snapshots = append(snapshots, DumpSource{Root: root, MetadataRoot: project})
	}
	snapshots = append(snapshots, DumpSource{MetadataRoot: project, Offline: true})

	var released int
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("analyze_subsystems contacted live while a dump was selected or offline")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer mock.Close()
	server := NewWithOptions("test", onec.NewClient(mock.URL, "", ""), nil, Options{
		SourceRoot: project, ProjectRoot: project,
		AcquireDump: func(ctx context.Context) (context.Context, DumpSource, func()) {
			return ctx, snapshots[released], func() { released++ }
		},
	})
	session, cleanup := connectSession(t, server, func() {})
	defer cleanup()
	for _, tc := range []struct {
		want, reject string
		isError      bool
	}{
		{"First", "Second", false},
		{"Second", "First", false},
		{ErrOffline.Error(), "First", true},
	} {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "analyze_subsystems", Arguments: map[string]any{"action": "containing", "object": "Catalog.Goods"},
		})
		if err != nil || result.IsError != tc.isError {
			t.Fatalf("analyze_subsystems: %+v, %v", result, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, tc.want) || strings.Contains(text, tc.reject) || strings.Contains(text, "Project") {
			t.Errorf("analyze_subsystems: want %q, got %s", tc.want, text)
		}
	}
	if released != len(snapshots) {
		t.Errorf("released %d snapshots, want %d", released, len(snapshots))
	}
}

// TestIntegration_ObjectStructure_Subsystem_FromDump proves object_structure serves
// object_type=Subsystem from the dump (Состав + nested tree) and not from the mock.
func TestIntegration_ObjectStructure_Subsystem_FromDump(t *testing.T) {
	session, cleanup := setupIntegrationSubsystemDump(t)
	defer cleanup()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_object_structure",
		Arguments: map[string]any{"object_type": "Subsystem", "object_name": "Продажи"},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Продажи", "## Состав", "Справочник.Контрагенты", "Документ.РеализацияТоваров", "## Подсистемы", "Розница", "Справочник.Склады"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in dump-served structure, got:\n%s", want, text)
		}
	}
	for _, mockOnly := range []string{"Касса", "КассовыйОрдер"} {
		if strings.Contains(text, mockOnly) {
			t.Errorf("structure leaked mock-only %q -> live path used, not the dump:\n%s", mockOnly, text)
		}
	}
}

// TestIntegration_ObjectStructure_NonSubsystem_StaysLiveWithDump proves that even
// with a dump present, a NON-Subsystem object_structure request falls through to the
// live extension (the dump owns only the Subsystem type).
func TestIntegration_ObjectStructure_NonSubsystem_StaysLiveWithDump(t *testing.T) {
	session, cleanup := setupIntegrationSubsystemDump(t)
	defer cleanup()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_object_structure",
		Arguments: map[string]any{"object_type": "Document", "object_name": "РеализацияТоваровУслуг"},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	// These come only from the mock's Document structure (the dump has no attribute
	// reader), so their presence proves the live path served this type.
	for _, want := range []string{"Контрагент", "СуммаДокумента", "Товары"} {
		if !strings.Contains(text, want) {
			t.Errorf("non-Subsystem type must be served live; expected %q, got:\n%s", want, text)
		}
	}
}

func TestIntegration_ListTools(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools error: %v", err)
	}

	toolNames := make(map[string]bool)
	for _, tool := range result.Tools {
		toolNames[tool.Name] = true
	}

	expected := []string{
		"get_metadata_tree", "get_object_structure", "execute_query",
		"search_code", "reload_dump", "get_form_structure", "validate_query",
		"get_event_log", "get_configuration_info", "bsl_syntax_help",
		"analyze_subsystems", "get_storage_structure", "count_records", "metadata_summary", "find_event_subscriptions", "environment_passport",
		"form_patterns", "register_schema", "image_grid", "help_add",
	}
	for _, want := range expected {
		if !toolNames[want] {
			t.Errorf("expected tool %q in list, got: %v", want, toolNames)
		}
	}

	if len(result.Tools) != len(expected) {
		t.Errorf("expected %d tools, got %d: %v", len(expected), len(result.Tools), toolNames)
	}
}

func TestIntegration_FindEventSubscriptions(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"Configuration.xml":            `<Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects><Document>Orders</Document><EventSubscription>Write</EventSubscription></ChildObjects></Configuration>`,
		"Documents/Orders.xml":         `<Document><Properties><Name>Orders</Name></Properties></Document>`,
		"EventSubscriptions/Write.xml": `<EventSubscription xmlns:v8="urn:v8"><Properties><Name>Write</Name><Event>OnWrite</Event><Handler>CommonModule.Events.OnWrite</Handler><Source><v8:Type>cfg:DocumentObject.Orders</v8:Type></Source></Properties></EventSubscription>`,
	}
	for rel, data := range fixtures {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := NewWithOptions("test", nil, nil, Options{SourceRoot: root})
	session, _, cleanup := connectLoggedSession(t, server, func() {})
	defer cleanup()
	call := func() (*mcp.CallToolResult, error) {
		return session.CallTool(t.Context(), &mcp.CallToolParams{
			Name: "find_event_subscriptions", Arguments: map[string]string{"name": "Orders"},
		})
	}
	wantKind := "direct"
	checkSuccess := func(complete bool) {
		t.Helper()
		got, err := call()
		if err != nil || got.IsError || len(got.Content) != 1 {
			t.Fatalf("tool result: %+v, %v", got, err)
		}
		text, ok := got.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("unexpected result content %T", got.Content[0])
		}
		heading, data, ok := strings.Cut(text.Text, "```json\n")
		if !ok {
			t.Fatalf("missing JSON: %s", text.Text)
		}
		data, _, _ = strings.Cut(data, "\n```")
		if strings.Contains(heading, "результат неполный") == complete || !complete && (!strings.Contains(heading, "count") || !strings.Contains(heading, "warnings") || !strings.Contains(heading, "повторите вызов")) {
			t.Fatalf("unexpected heading: %s", heading)
		}
		var result struct {
			dump.EventSubscriptions
			Complete *bool `json:"complete"`
		}
		if err := json.Unmarshal([]byte(data), &result); err != nil {
			t.Fatal(err)
		}
		if result.Complete == nil || *result.Complete != complete || result.Count != 1 || len(result.Subscriptions) != 1 || result.Selection.Name != "Orders" || len(result.Sources) != 2 || result.Sources[0].Path != "Configuration.xml" || result.Sources[1].Path != "Documents/Orders.xml" {
			t.Fatalf("subscription response: %+v", result)
		}
		sub := result.Subscriptions[0]
		if sub.Name != "Write" || sub.CommonModule != "Events" || sub.Procedure != "OnWrite" || sub.Event != "OnWrite" || sub.Handler != "CommonModule.Events.OnWrite" || sub.Source.Path != "EventSubscriptions/Write.xml" || len(sub.Matches) != 1 || sub.Matches[0].Kind != wantKind || strings.Contains(text.Text, root) || strings.Contains(text.Text, "ControlMarker") {
			t.Fatalf("subscription response: %+v", sub)
		}
		if complete && (len(result.Warnings) != 0 || strings.Contains(data, `"warnings"`)) || !complete && (len(result.Warnings) != 1 || result.Warnings[0].Name != "Bad" || result.Warnings[0].Code != "subscription_xml" || result.Warnings[0].Message == "") {
			t.Fatalf("unexpected warnings: %+v", result.Warnings)
		}
	}
	checkSuccess(true)
	config := filepath.Join(root, "Configuration.xml")
	subPath := filepath.Join(root, "EventSubscriptions", "Write.xml")
	badPath := filepath.Join(root, "EventSubscriptions", "Bad.xml")
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config, strings.Replace(fixtures["Configuration.xml"], "</ChildObjects>", "<EventSubscription>Bad</EventSubscription></ChildObjects>", 1))
	write(badPath, "<ControlMarker")
	checkSuccess(false)
	write(subPath, "<ControlMarker")
	got, err := call()
	if err != nil || !got.IsError || len(got.Content) != 1 {
		t.Fatalf("all failed: %+v, %v", got, err)
	}
	if content, ok := got.Content[0].(*mcp.TextContent); !ok || strings.Contains(content.Text, "```json") || strings.Contains(content.Text, root) || strings.Contains(content.Text, "ControlMarker") || got.StructuredContent != nil {
		t.Fatalf("error exposed result data: %+v", got)
	}
	write(subPath, fixtures["EventSubscriptions/Write.xml"])
	checkSuccess(false)
	write(badPath, strings.ReplaceAll(strings.ReplaceAll(fixtures["EventSubscriptions/Write.xml"], "<Name>Write</Name>", "<Name>Bad</Name>"), "cfg:DocumentObject.Orders", "cfg:DocumentJournalManager"))
	checkSuccess(true)
	wantKind = "manager"
	write(subPath, strings.Replace(fixtures["EventSubscriptions/Write.xml"], "cfg:DocumentObject.Orders", "cfg:DocumentManager.Orders", 1))
	checkSuccess(true)
}

func TestIntegration_FindEventSubscriptionsExternalDescriptorRecovery(t *testing.T) {
	root := t.TempDir()
	mkBSL(t, root, "Configuration.xml", `<Configuration><Properties><Name>Fixture</Name></Properties><ChildObjects><Report>Watering</Report></ChildObjects></Configuration>`)
	const descriptor = "Reports/Watering.xml"
	mkBSL(t, root, descriptor, `<ExternalReport><Properties><Name>Watering</Name></Properties></ExternalReport>`)
	session, cleanup := connectSession(t, NewWithOptions("test", nil, nil, Options{SourceRoot: root}), func() {})
	defer cleanup()
	call := func(wantError bool) string {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "find_event_subscriptions",
			Arguments: map[string]string{"object_type": "Report", "name": "Watering"},
		})
		if err != nil || result == nil || result.IsError != wantError || len(result.Content) != 1 {
			t.Fatalf("expected IsError=%v, got %+v, %v", wantError, result, err)
		}
		return result.Content[0].(*mcp.TextContent).Text
	}
	refusal := call(true)
	if !strings.Contains(refusal, "В XML указан вид ExternalReport, запрошен Report.") ||
		!strings.Contains(refusal, "Проверьте, что XML-файл соответствует выбранному объекту конфигурации.") ||
		strings.Contains(refusal, "Сводка") || strings.Contains(refusal, "В name укажите") {
		t.Fatalf("expected a shared reason identifying the mismatched XML, got %q", refusal)
	}
	mkBSL(t, root, descriptor, `<Report><Properties><Name>Watering</Name></Properties></Report>`)
	recovered := call(false)
	if !strings.Contains(recovered, `"complete": true`) || !strings.Contains(recovered, `"count": 0`) || !strings.Contains(recovered, descriptor) {
		t.Fatalf("expected a complete result after replacing the descriptor, got %q", recovered)
	}
}

func TestIntegration_MetadataTree(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	// Without filter -- summary with category names and counts.
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_metadata_tree",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{
		"Справочники", "Документы", "Регистры сведений",
		"Регистры накопления", "Общие модули",
		"Перечисления", "Планы счетов", "Роли",
		"Подсистемы", "HTTP-сервисы", "Планы обмена", "Константы",
		"Определяемые типы",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in summary, got:\n%s", want, text)
		}
	}

	// With filter -- detailed list of objects in category.
	result, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_metadata_tree",
		Arguments: map[string]any{"filter": "Справочники"},
	})
	if err != nil {
		t.Fatalf("CallTool with filter error: %v", err)
	}
	text = result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Контрагенты", "Номенклатура"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in filtered response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_ObjectStructure(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_object_structure",
		Arguments: map[string]any{
			"object_type": "Document",
			"object_name": "РеализацияТоваровУслуг",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"РеализацияТоваровУслуг", "Контрагент", "СуммаДокумента", "Товары", "Номенклатура", "## Стандартные реквизиты", "**Номер** () — Строка", "**Дата** () — Дата", "#### Стандартные реквизиты", "**НомерСтроки** () — Число", "**Ссылка** () — Документ.РеализацияТоваровУслуг"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_ObjectStructure_Register(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_object_structure",
		Arguments: map[string]any{
			"object_type": "AccumulationRegister",
			"object_name": "ТоварыНаСкладах",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"ТоварыНаСкладах", "Измерения", "Номенклатура", "Склад", "Ресурсы", "Количество"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_ObjectStructure_DefinedType(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_object_structure",
		Arguments: map[string]any{
			"object_type": "DefinedType",
			"object_name": "ЗначениеДоступа",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{
		"ЗначениеДоступа",
		"Состав типа",
		"Справочник.Пользователи",
		"Справочник.ВнешниеПользователи",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

// object_structure(Subsystem) via the LIVE path (no dump present): a nil offline
// source must be byte-identical to the legacy live-only handler.
func TestIntegration_ObjectStructure_Subsystem(t *testing.T) {
	session, cleanup := setupIntegrationNoDump(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_object_structure",
		Arguments: map[string]any{
			"object_type": "Subsystem",
			"object_name": "Продажи",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{
		"Продажи",
		"## Состав",
		"Справочник.Контрагенты",
		"Документ.РеализацияТоваровУслуг",
		"## Подсистемы",
		"Розница",
		"Касса",
		"Документ.КассовыйОрдер",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_ObjectStructure_NotFound(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_object_structure",
		Arguments: map[string]any{
			"object_type": "Document",
			"object_name": "НесуществующийДокумент",
		},
	})
	// A 404 from 1C is something the caller can act on, so it arrives as a tool
	// result with IsError rather than as a protocol error it never sees. The
	// status still has to be in the text: without it the caller cannot tell a
	// missing object from an unreachable server.
	text := toolFailureText(t, res, err)
	if !strings.Contains(text, "404") {
		t.Errorf("expected 404 in the failure, got:\n%s", text)
	}
}

// toolFailureText asserts the operational contract over a real session and
// returns the rendered text.
func toolFailureText(t *testing.T, res *mcp.CallToolResult, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("an operational failure came back as a protocol error: %v", err)
	}
	if res == nil {
		t.Fatal("neither a result nor an error came back")
	}
	if !res.IsError {
		t.Fatal("the result does not carry IsError, so this was not reported as a failure at all")
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if b.Len() == 0 {
		t.Fatal("the failure carries no text content")
	}
	return b.String()
}

func TestIntegration_FormStructure(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_form_structure",
		Arguments: map[string]any{
			"object_type": "Document",
			"object_name": "РеализацияТоваровУслуг",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"ФормаДокумента", "Контрагент", "ПолеВвода", "Провести", "ПриОткрытии"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_ConfigInfo(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_configuration_info",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{
		"БухгалтерияПредприятия",
		"3.0.150.1",
		"8.3.25.1000",
		"Файловый",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_SearchCode(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "search_code",
		Arguments: map[string]any{
			"query": "ОбработкаПроведения",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	if result.IsError {
		t.Fatal(text)
	}
	for _, want := range []string{
		"ОбработкаПроведения",
		"Документ.РеализацияТоваровУслуг.МодульОбъекта",
		"Документ.ПоступлениеТоваровУслуг.МодульОбъекта",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_BSLSyntaxHelp(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "bsl_syntax_help",
		Arguments: map[string]any{
			"query": "СтрНайти",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "СтрНайти") {
		t.Errorf("expected СтрНайти in response, got:\n%s", text)
	}
	if !strings.Contains(text, "StrFind") {
		t.Errorf("expected StrFind in response, got:\n%s", text)
	}
}

func TestIntegration_ExecuteQuery(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "execute_query",
		Arguments: map[string]any{
			"query": "ВЫБРАТЬ Наименование ИЗ Справочник.Контрагенты",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Наименование", "ООО Ромашка", "ИП Иванов"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

func TestIntegration_QueryReferences(t *testing.T) {
	const uuid = "3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Parameters        map[string]json.RawMessage `json:"parameters"`
			IncludeReferences bool                       `json:"include_references"`
		}
		if r.URL.Path != "/query" || r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil || !request.IncludeReferences || string(request.Parameters["n"]) != "9007199254740993" {
			t.Error("new query request was not preserved")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"columns":["Org"],"rows":[["A"]],"total":1,"truncated":false,"references":[{"row":1,"column":1,"reference":{"catalog_name":"Organizations","uuid":"`+uuid+`"}}]}`)
	}))
	session, cleanup := connectSession(t, New("test", onec.NewClient(mock.URL, "", ""), nil), mock.Close)
	defer cleanup()
	ctx := context.Background()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range list.Tools {
		if tool.Name != "execute_query" {
			continue
		}
		schema, _ := json.Marshal(tool.InputSchema)
		for _, want := range []string{"include_references", "catalog_name", "document_name", "Склад.Наименование", "Даже корректная ссылка другого типа может дать пустую выборку.", "тип сравниваемого поля в get_object_structure", "справочника, допустимого для поля organization.field", "HTTP-расширение 0.4.12", "EPF"} {
			if !strings.Contains(string(schema), want) {
				t.Errorf("missing %s from tool schema", want)
			}
		}
		props := schemaProperties(t, tool)
		for name, hints := range map[string][]string{
			"query":      {"//", "номера строк", "validate_query"},
			"parameters": {"&Склад", "остаются строками", `{"Даты":{"date_array":["2026-01-01","2026-01-02T12:30:00"]}}`, "непустым", "YYYY-MM-DDTHH:MM:SS", "HTTP-расширение 0.4.13", "EPF с поддержкой date_array", "В (&Дата1, &Дата2)"},
		} {
			var prop struct{ Description string }
			if err := json.Unmarshal(props[name], &prop); err != nil {
				t.Fatal(err)
			}
			for _, hint := range hints {
				if !strings.Contains(prop.Description, hint) {
					t.Errorf("execute_query.%s missing %q", name, hint)
				}
			}
		}
		found = true
	}
	if !found {
		t.Fatal("execute_query not registered")
	}
	prompt, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "1c_query_syntax"})
	if err != nil {
		t.Fatal(err)
	}
	text := prompt.Messages[0].Content.(*mcp.TextContent).Text
	for _, want := range []string{
		"include_references", "Склад.Наименование", "organization.reference", "ЗНАЧЕНИЕ()",
		"date_array", "В (&Даты)", "В (&Дата1, &Дата2)", "validate_query",
		"ВЫБРАТЬ Ссылка, Наименование ИЗ Справочник.Склады",
		"ВЫБРАТЬ Ссылка, Номер, Дата ИЗ Документ.РеализацияТоваровУслуг",
		"reference именно из Справочник.Склады",
		"тип которого допускает поле organization.field",
		"Даже корректная ссылка другого типа может дать пустую выборку.",
		"совместимую внешнюю обработку EPF", "открой обновлённый MCPConnector", "штатное сопряжение",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt missing %s", want)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "execute_query", Arguments: map[string]any{"query": "SELECT 1", "include_references": true, "parameters": map[string]any{"n": json.Number("9007199254740993")}}})
	if err != nil || result.IsError {
		t.Fatalf("query failed: %v", err)
	}
	got := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(got, "| A |") || !strings.Contains(got, uuid) || !strings.Contains(got, "catalog_name") {
		t.Error("table or sidecar missing")
	}
}

func TestIntegration_ValidateQuery_Valid(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "validate_query",
		Arguments: map[string]any{
			"query": "ВЫБРАТЬ Наименование ИЗ Справочник.Контрагенты",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "корректен") {
		t.Errorf("expected 'корректен' in response for valid query, got:\n%s", text)
	}
}

func TestIntegration_ValidateQuery_Invalid(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "validate_query",
		Arguments: map[string]any{
			"query": "ОБНОВИТЬ Справочник.Контрагенты",
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "ошибки") {
		t.Errorf("expected 'ошибки' in response for invalid query, got:\n%s", text)
	}
}

func TestIntegration_EventLog(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_event_log",
		Arguments: map[string]any{
			"level": "Ошибка",
			"limit": 10,
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	text := result.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{
		"Журнал регистрации",
		"Начало периода неизвестно",
		"Конец периода неизвестен",
		"Усечение по limit неизвестно",
		"Ошибка",
		"Администратор",
		"РеализацияТоваровУслуг",
		"Информация",
		"Бухгалтер",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in response, got:\n%s", want, text)
		}
	}
}

// TestIntegration_EventLogByEvent drives the event filter end to end.
//
// Two properties, and the second is the one the whole filter exists for: the
// names the caller asked for have to REACH 1С, and the phrase 1С prints for an
// event has to reach the caller. A filter this side drops arrives as no filter at
// all, and the log that comes back then reads exactly like the answer.
func TestIntegration_EventLogByEvent(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_event_log",
		Arguments: map[string]any{
			"event": []string{"_$Session$_.Start"},
			"limit": 10,
		},
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}
	text := result.Content[0].(*mcp.TextContent).Text

	// The record that was asked for, with the identifier AND the phrase.
	for _, want := range []string{"_$Session$_.Start", "Сеанс. Начало"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in the answer, got:\n%s", want, text)
		}
	}
	// And nothing else. The fixture holds a second record under another event; if
	// it comes back, the filter never reached 1С.
	if strings.Contains(text, "_$Data$_.Update") {
		t.Errorf("the answer carries a record the filter excluded, so the filter did not reach "+
			"1С and the whole log came back:\n%s", text)
	}

	// CONTROL: that second record IS reachable, so its absence above is the filter
	// working and not the fixture being empty.
	all, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_event_log",
		Arguments: map[string]any{"limit": 10},
	})
	if err != nil {
		t.Fatalf("CallTool error on the unfiltered control: %v", err)
	}
	if !strings.Contains(all.Content[0].(*mcp.TextContent).Text, "_$Data$_.Update") {
		t.Error("CONTROL: the unfiltered call does not carry _$Data$_.Update either, so the " +
			"filtered call proved nothing")
	}
}

// analyze_subsystems via the LIVE path (no dump present): a nil offline source
// must be byte-identical to the legacy live-only handler.
func TestIntegration_AnalyzeSubsystems(t *testing.T) {
	session, cleanup := setupIntegrationNoDump(t)
	defer cleanup()

	ctx := context.Background()

	// orphans: applied objects in no subsystem.
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "orphans"},
	})
	if err != nil {
		t.Fatalf("orphans CallTool error: %v", err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Объекты вне подсистем", "Справочник.Номенклатура", "РегистрСведений.КурсыВалют"} {
		if !strings.Contains(text, want) {
			t.Errorf("orphans: expected %q, got:\n%s", want, text)
		}
	}

	// containing: which subsystems hold РеализацияТоваровУслуг (short name).
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "containing", "object": "РеализацияТоваровУслуг"},
	})
	if err != nil {
		t.Fatalf("containing CallTool error: %v", err)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"Документ.РеализацияТоваровУслуг", "Продажи", "Финансы"} {
		if !strings.Contains(text, want) {
			t.Errorf("containing: expected %q, got:\n%s", want, text)
		}
	}

	// intersections cross-branch: only the object spanning distinct roots.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "intersections", "cross_branch_only": true},
	})
	if err != nil {
		t.Fatalf("intersections CallTool error: %v", err)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "Документ.РеализацияТоваровУслуг") {
		t.Errorf("intersections: expected РеализацияТоваровУслуг, got:\n%s", text)
	}
	if strings.Contains(text, "## Справочник.Контрагенты") {
		t.Errorf("intersections cross-branch must exclude same-root Контрагенты, got:\n%s", text)
	}

	// An unknown action returns a clean failure the caller can read.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "analyze_subsystems",
		Arguments: map[string]any{"action": "nope"},
	})
	if failText := toolFailureText(t, res, err); !strings.Contains(failText, "Неизвестное значение action") {
		t.Errorf("the failure does not name the rejected action:\n%s", failText)
	}
}

func TestIntegration_ListPrompts(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListPrompts error: %v", err)
	}

	expected := map[string]bool{
		"review_module":           false,
		"write_posting":           false,
		"optimize_query":          false,
		"explain_config":          false,
		"analyze_error":           false,
		"find_duplicates":         false,
		"write_report":            false,
		"explain_object":          false,
		"1c_query_syntax":         false,
		"1c_metadata_navigation":  false,
		"1c_development_workflow": false,
	}

	for _, p := range result.Prompts {
		if _, ok := expected[p.Name]; ok {
			expected[p.Name] = true
		}
	}

	for name, found := range expected {
		if !found {
			t.Errorf("expected prompt %q not found in ListPrompts result", name)
		}
	}

	if len(result.Prompts) != len(expected) {
		t.Errorf("expected %d prompts, got %d", len(expected), len(result.Prompts))
	}
}

func TestIntegration_GetPrompt_ReviewModule(t *testing.T) {
	session, cleanup := setupIntegration(t)
	defer cleanup()

	result, err := session.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name: "review_module",
		Arguments: map[string]string{
			"object_type": "Document",
			"object_name": "РеализацияТоваровУслуг",
		},
	})
	if err != nil {
		t.Fatalf("GetPrompt error: %v", err)
	}

	if result.Description == "" {
		t.Error("expected non-empty description")
	}

	if len(result.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(result.Messages))
	}

	msg := result.Messages[0]
	if msg.Role != "user" {
		t.Errorf("expected role \"user\", got %q", msg.Role)
	}

	tc, ok := msg.Content.(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected *mcp.TextContent, got %T", msg.Content)
	}

	for _, keyword := range []string{
		"Document",
		"РеализацияТоваровУслуг",
		"get_object_structure",
		"search_code",
	} {
		if !strings.Contains(tc.Text, keyword) {
			t.Errorf("expected %q in prompt text, got:\n%s", keyword, tc.Text)
		}
	}
}

func mkBSL(t *testing.T, base, relPath, content string) {
	t.Helper()
	full := filepath.Join(base, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
