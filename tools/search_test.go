package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// waitReady blocks until idx.Ready() returns true or timeout expires.
func waitReady(t *testing.T, idx *dump.Index, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for !idx.Ready() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for index to become ready")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestSearchCodeTool(t *testing.T) {
	tool := SearchCodeTool()
	if tool == nil {
		t.Fatal("expected non-nil tool")
	}
	if tool.Name != "search_code" {
		t.Errorf("expected tool name %q, got %q", "search_code", tool.Name)
	}
	if tool.Description == "" {
		t.Error("expected non-empty description")
	}

	// Verify schema contains all expected properties.
	schemaBytes, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("marshaling input schema: %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		t.Fatalf("parsing input schema: %v", err)
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatal("expected properties in schema")
	}
	for _, field := range []string{"query", "limit", "namespace", "category", "module", "mode", "path", "offset"} {
		if _, ok := props[field]; !ok {
			t.Errorf("missing property %q in schema", field)
		}
	}
	query, ok := props["query"].(map[string]any)
	if !ok {
		t.Fatal("query schema is not an object")
	}
	description, ok := query["description"].(string)
	if !ok {
		t.Fatal("query description is not a string")
	}
	for _, want := range []string{
		"В режиме regex", "^ и $ означают начало и конец строки",
		"В режиме exact", "^ и $ ищутся как обычные символы",
		"совпадение не может переходить на соседнюю строку",
	} {
		if !strings.Contains(description, want) {
			t.Errorf("query description does not explain %q: %s", want, description)
		}
	}
	if strings.Contains(description, "запрос с переводом строки ничего не найдёт") {
		t.Errorf("query description incorrectly excludes a matching regex alternative: %s", description)
	}
}

func TestFormatSearchResult(t *testing.T) {
	matches := []dump.Match{
		{
			Module:  "Справочник.Контрагенты.МодульОбъекта",
			Line:    42,
			Context: "Процедура ПередЗаписью(Отказ)\n    // проверка заполнения\nКонецПроцедуры",
			Score:   0.847,
		},
		{
			Module:  "Документ.РеализацияТоваров.МодульОбъекта",
			Line:    15,
			Context: "Функция ПолучитьКонтрагента()\n    Возврат Контрагент;\nКонецФункции",
			Score:   0.512,
		},
	}

	text := FormatSearchResult(matches, 2, "Контрагент", dump.SearchModeSmart, nil)

	for _, want := range []string{
		"Результаты поиска",
		"Контрагент",
		"модулей с совпадениями: 2",
		"Справочник.Контрагенты.МодульОбъекта",
		"строка 42",
		"```bsl",
		"ПередЗаписью",
		"Документ.РеализацияТоваров.МодульОбъекта",
		"строка 15",
		"ПолучитьКонтрагента",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected text to contain %q, got:\n%s", want, text)
		}
	}
}

// TestFormatSearchResult_ExactMode.
//
// THE CONTROL THIS TEST USED TO CARRY IS GONE, and it was removed rather than
// weakened. It asserted that exact mode prints no «score:» and then proved the
// assertion non-vacuous by showing the SAME match printing one in smart mode. No
// mode prints a score any more — the label was removed because it made the row
// shape depend on which retrieval path filled Match.Score — so the old control
// asserts something false and could only have been made to pass by deleting it and
// leaving the first half standing on nothing.
//
// What replaces it is a control that still fires: the renderer produced a row, so
// the silence is the label being absent and not the answer being empty. The
// stronger statement, that the row is now byte-identical across all three modes,
// is TestTheRowShapeDoesNotDependOnTheMode in search_row_shape_test.go.
func TestFormatSearchResult_ExactMode(t *testing.T) {
	matches := []dump.Match{
		{
			Module:  "Модуль.Тест",
			Line:    1,
			Context: "Тест",
			// A NON-ZERO score, deliberately. With Score left at its zero value a
			// renderer that still gated on `m.Score > 0` would fall silent for that
			// reason alone and this test would pass without touching the mode.
			Score: 0.847,
		},
	}

	text := FormatSearchResult(matches, 1, "Тест", dump.SearchModeExact, nil)

	if strings.Contains(text, "score") {
		t.Errorf("exact mode still mentions a score, got:\n%s", text)
	}

	// CONTROL: a row really was rendered.
	if !strings.Contains(text, "### ") || !strings.Contains(text, "Модуль.Тест") {
		t.Fatalf("control failed: no row was rendered, so the absence above measures nothing:\n%s", text)
	}
}

// TestFormatSearchResult_LineNotLocated covers a match the search could not
// pin to a line (Line == 0). The rendered result must neither claim "строка 0"
// nor open a code block, because an empty or borrowed block reads as the matched
// source. Modules that do carry a line keep rendering as before.
func TestFormatSearchResult_LineNotLocated(t *testing.T) {
	matches := []dump.Match{
		{
			Module: "Справочник.Контрагенты.МодульОбъекта",
			Line:   0,
			Score:  0.731,
		},
		{
			Module:  "Документ.РеализацияТоваров.МодульОбъекта",
			Line:    15,
			Context: "Функция ПолучитьКонтрагента()\n    Возврат Контрагент;\nКонецФункции",
			Score:   0.512,
		},
	}

	text := FormatSearchResult(matches, 2, "ПолучитьКонтрагента()", dump.SearchModeSmart, nil)

	if strings.Contains(text, "строка 0") {
		t.Errorf("a match with no located line must not be rendered as 'строка 0', got:\n%s", text)
	}
	if !strings.Contains(text, "строка не определена") {
		t.Errorf("expected the unlocated match to say 'строка не определена', got:\n%s", text)
	}
	if !strings.Contains(text, "Справочник.Контрагенты.МодульОбъекта") {
		t.Errorf("the unlocated match must still be listed, got:\n%s", text)
	}

	// Exactly one code block: the one belonging to the match that has a line.
	if got := strings.Count(text, "```bsl"); got != 1 {
		t.Errorf("expected exactly 1 bsl block (only the located match), got %d:\n%s", got, text)
	}
	if !strings.Contains(text, "строка 15") || !strings.Contains(text, "ПолучитьКонтрагента") {
		t.Errorf("the located match must render unchanged, got:\n%s", text)
	}
}

func TestFormatSearchResult_Empty(t *testing.T) {
	text := FormatSearchResult(nil, 0, "НесуществующаяФункция", dump.SearchModeSmart, nil)

	if !strings.Contains(text, "Ничего не найдено") {
		t.Errorf("expected 'Ничего не найдено' in text, got:\n%s", text)
	}
	if !strings.Contains(text, "модулей с совпадениями: 0") {
		t.Errorf("expected 'модулей с совпадениями: 0' in text, got:\n%s", text)
	}
}

func TestFormatSearchResult_Truncated(t *testing.T) {
	matches := []dump.Match{
		{
			Module:  "Модуль.Тест",
			Line:    1,
			Context: "Тест",
		},
	}

	text := FormatSearchResult(matches, 150, "Тест", dump.SearchModeSmart, nil)

	if !strings.Contains(text, "Показано 1 из 150 модулей") {
		t.Errorf("expected truncation message, got:\n%s", text)
	}
	if !strings.Contains(text, "увеличьте limit") {
		t.Errorf("expected limit hint in text, got:\n%s", text)
	}
}

func TestNewSearchCodeHandler(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Catalogs/Номенклатура/Ext/ObjectModule.bsl",
		"Строка1\nСтрока2\nПроцедура ОбновитьЦены()\n    // обновление цен\nКонецПроцедуры\n")

	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	handler := NewSearchCodeHandler(index)

	args, _ := json.Marshal(map[string]any{
		"query": "ОбновитьЦены",
	})
	req := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{
			Name:      "search_code",
			Arguments: args,
		},
	}

	result, err := handler(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if len(result.Content) == 0 {
		t.Fatal("expected non-empty content")
	}

	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", result.Content[0])
	}
	if tc.Text == "" {
		t.Fatal("expected non-empty text")
	}

	for _, want := range []string{
		"Справочник.Номенклатура.МодульОбъекта",
		"ОбновитьЦены",
	} {
		if !strings.Contains(tc.Text, want) {
			t.Errorf("expected text to contain %q, got:\n%s", want, tc.Text)
		}
	}
}

func TestNewSearchCodeHandler_WithFilters(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Catalogs/Тест/Ext/ObjectModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")
	mkBSL(t, dir, "Documents/Тест/Ext/ObjectModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")

	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	handler := NewSearchCodeHandler(index)

	args, _ := json.Marshal(map[string]any{
		"query":    "ОбщаяЛогика",
		"category": "Справочник",
		"mode":     "exact",
	})
	req := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{
			Name:      "search_code",
			Arguments: args,
		},
	}

	result, err := handler(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	tc := result.Content[0].(*mcp.TextContent)
	// The call above asked for mode exact, whose total counts LINES.
	if !strings.Contains(tc.Text, "строк с совпадениями: 1") {
		t.Errorf("expected 1 match with category filter, got:\n%s", tc.Text)
	}
	if !strings.Contains(tc.Text, "Справочник") {
		t.Errorf("expected Справочник in result, got:\n%s", tc.Text)
	}
}

// TestNewSearchCodeHandler_EnglishCategory checks that an English kind name in
// category selects the same modules as its Russian spelling instead of nothing.
func TestNewSearchCodeHandler_EnglishCategory(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Catalogs/Тест/Ext/ObjectModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")
	mkBSL(t, dir, "Documents/Тест/Ext/ObjectModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")
	mkBSL(t, dir, "CommonModules/Тест/Ext/Module.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")

	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	handler := NewSearchCodeHandler(index)

	for _, tt := range []struct {
		category, mode, want string
	}{
		{"Document", "exact", "Документ.Тест.МодульОбъекта"},
		{"document", "smart", "Документ.Тест.МодульОбъекта"},
		{"Catalogs", "regex", "Справочник.Тест.МодульОбъекта"},
		{"CommonModule", "exact", "ОбщийМодуль.Тест.Модуль"},
	} {
		args, _ := json.Marshal(map[string]any{
			"query":    "ОбщаяЛогика",
			"category": tt.category,
			"mode":     tt.mode,
		})
		result, err := handler(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: args},
		})
		if err != nil {
			t.Fatalf("category %q: unexpected error: %v", tt.category, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, tt.want) {
			t.Errorf("category %q: expected %q in result, got:\n%s", tt.category, tt.want, text)
		}
		for _, other := range []string{"Документ.Тест.", "Справочник.Тест.", "ОбщийМодуль.Тест."} {
			if !strings.HasPrefix(tt.want, other) && strings.Contains(text, other) {
				t.Errorf("category %q: module of category %q in result, got:\n%s", tt.category, other, text)
			}
		}
	}
}

// TestNewSearchCodeHandler_EnglishModule checks that an English module name in
// module selects the same modules as its Russian spelling instead of nothing.
func TestNewSearchCodeHandler_EnglishModule(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Catalogs/Тест/Ext/ObjectModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")
	mkBSL(t, dir, "Catalogs/Тест/Ext/ManagerModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")

	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	handler := NewSearchCodeHandler(index)

	for _, tt := range []struct {
		module, want, other string
	}{
		{"ManagerModule", "Справочник.Тест.МодульМенеджера", "Справочник.Тест.МодульОбъекта"},
		{"objectmodule", "Справочник.Тест.МодульОбъекта", "Справочник.Тест.МодульМенеджера"},
	} {
		args, _ := json.Marshal(map[string]any{
			"query":  "ОбщаяЛогика",
			"module": tt.module,
			"mode":   "exact",
		})
		result, err := handler(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: args},
		})
		if err != nil {
			t.Fatalf("module %q: unexpected error: %v", tt.module, err)
		}
		text := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(text, tt.want) || strings.Contains(text, tt.other) {
			t.Errorf("module %q: expected only %q in result, got:\n%s", tt.module, tt.want, text)
		}
	}
}

// TestNewSearchCodeHandler_OldLayoutCategory pins a dump of the older layout,
// Document/<Имя>/Ext/ObjectModule.bsl: its modules are keyed by the directory name
// as is, so category "Document" must select them, and that from an index
// reopened from its cache too.
// A configuration module is selected by category Конфигурация, as the module
// filter's description tells.
func TestNewSearchCodeHandler_OldLayoutCategory(t *testing.T) {
	dir := t.TempDir()
	cacheDir := t.TempDir()
	mkBSL(t, dir, "Document/Тест/Ext/ObjectModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")
	mkBSL(t, dir, "Ext/SessionModule.bsl",
		"Процедура ОбщаяЛогика()\nКонецПроцедуры\n")

	search := func(index *dump.Index, args map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(args)
		result, err := NewSearchCodeHandler(index)(context.Background(), &mcp.CallToolRequest{
			Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: raw},
		})
		if err != nil {
			t.Fatalf("%v: unexpected error: %v", args, err)
		}
		return result.Content[0].(*mcp.TextContent).Text
	}

	for _, pass := range []string{"fresh", "from cache"} {
		index, err := dump.NewIndex(dir, cacheDir, false)
		if err != nil {
			t.Fatalf("%s: NewIndex: %v", pass, err)
		}
		waitReady(t, index, 30*time.Second)

		for _, mode := range []string{"smart", "exact", "regex"} {
			text := search(index, map[string]any{"query": "ОбщаяЛогика", "category": "Document", "mode": mode})
			if !strings.Contains(text, "Document.Тест.МодульОбъекта") {
				t.Errorf("%s, %s: category Document lost the old-layout module:\n%s", pass, mode, text)
			}
		}
		text := search(index, map[string]any{"query": "ОбщаяЛогика", "category": "Конфигурация", "mode": "exact"})
		if !strings.Contains(text, "Конфигурация.МодульСеанса.Модуль") || strings.Contains(text, "Document.Тест") {
			t.Errorf("%s: category Конфигурация must select the session module only:\n%s", pass, text)
		}
		index.Close()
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

func TestSearchCodeIssue99FilePaths(t *testing.T) {
	root := t.TempDir()
	mkBSL(t, root, "Configuration.xml", `<MetaDataObject><Configuration><Properties><ScriptVariant>English</ScriptVariant></Properties></Configuration></MetaDataObject>`)
	const formPath = "BusinessProcesses/Job/Forms/BusinessProcessForm/Ext/Form/Module.bsl"
	const formID = "БизнесПроцесс.Job.Форма.BusinessProcessForm.МодульФормы"
	mkBSL(t, root, formPath, strings.Repeat("\n", 47)+"Procedure Refresh()\nEndProcedure\n")
	const basePath = "Папка ` проекта/CommonModules/Основная/Ext/Module.bsl"
	const peerPath = "peer/CommonModules/Основная/Ext/Module.bsl"
	const extPath = "addon/CommonModules/Основная/Ext/Module.bsl"
	const mixedCasePath = "CommonModules/Маркер/Ext/mOdUlE.bSl"
	const needle = "Issue99SharedNeedle"
	mkBSL(t, root, "addon/Configuration.xml", `<MetaDataObject><Configuration><Properties><ObjectBelonging>Adopted</ObjectBelonging><Name>Issue99Extension</Name></Properties></Configuration></MetaDataObject>`)
	mkBSL(t, root, basePath, "// "+needle+" BaseMarker\n// "+needle+" SecondLine\n")
	mkBSL(t, root, peerPath, "// "+needle+" PeerMarker\n")
	mkBSL(t, root, extPath, "// "+needle+" ExtMarker\n")
	mkBSL(t, root, mixedCasePath, "// Issue99MixedCase\n")

	eachIndexAndMode(t, root, func(t *testing.T, index *dump.Index, mode string) {
		text := searchCodeText(t, index, map[string]any{"query": "Refresh", "mode": mode})
		heading := "### `" + formID + "` (строка 48)\n"
		if !strings.Contains(text, heading) || !strings.Contains(text, "Procedure Refresh()") {
			t.Fatalf("expected the original module, line and context:\n%s", text)
		}
		if !strings.Contains(text, heading+"Файл в выгрузке `"+formPath+"`\n") {
			t.Errorf("missing the exact path under the original heading:\n%s", text)
		}
		mixed := searchCodeText(t, index, map[string]any{"query": "Issue99MixedCase", "mode": mode})
		if searchRenderedMatches(mixed) != 1 || !strings.Contains(mixed, "Файл в выгрузке `"+mixedCasePath+"`\n") || !strings.Contains(mixed, "// Issue99MixedCase") {
			t.Fatalf("result did not preserve the file name's case:\n%s", mixed)
		}

		text = searchCodeText(t, index, map[string]any{"query": needle, "mode": mode})
		matches, stats, err := index.SearchWithStats(dump.SearchParams{Query: needle, Mode: dump.SearchMode(mode)})
		if err != nil {
			t.Fatal(err)
		}
		wantPaths := map[string]string{"BaseMarker": basePath, "PeerMarker": peerPath, "ExtMarker": extPath}
		wantCount := 4
		if mode == "smart" {
			wantCount = 3
		}
		if len(matches) != wantCount || searchRenderedMatches(text) != wantCount || !strings.Contains(text, wrappedMarker) {
			t.Fatalf("expected %d matches with the wrapped-path notice:\n%s", wantCount, text)
		}
		if mode == "smart" && !strings.Contains(text, "строк с совпадениями в модуле: 2") {
			t.Fatalf("missing smart line count:\n%s", text)
		}
		var withoutPaths strings.Builder
		for i, row := range strings.Split(text, "\n### ") {
			if i == 0 {
				withoutPaths.WriteString(row)
				continue
			}
			match := matches[i-1]
			heading, body, _ := strings.Cut(row, "\n")
			pathLine, source, _ := strings.Cut(body, "\n")
			wantPath := ""
			for marker, path := range wantPaths {
				if strings.Contains(match.Context, marker) && strings.Contains(source, marker) {
					wantPath = path
					break
				}
			}
			if wantPath == "" || pathLine != "Файл в выгрузке "+inlineCode(wantPath) {
				t.Fatalf("wrong path for %s / line %d, want %q:\n%s", match.Module, match.Line, wantPath, row)
			}
			if wantPath == basePath && pathLine != "Файл в выгрузке ``"+basePath+"``" {
				t.Fatalf("backtick in file name escaped its code span: %q", pathLine)
			}
			if wantPath == extPath && !strings.HasPrefix(match.Module, "ext.Issue99Extension.") {
				t.Fatalf("extension key changed: %q", match.Module)
			}
			if wantPath != extPath && !strings.Contains(match.Module, "@/") {
				t.Fatalf("base module lost its collision qualifier: %q", match.Module)
			}
			withoutPaths.WriteString("\n### " + heading + "\n" + source)
		}
		original := FormatSearchResultWithStats(matches, stats, needle, dump.SearchMode(mode), nil)
		if !strings.HasSuffix(withoutPaths.String(), original) {
			t.Fatalf("paths changed the original answer:\n%s", text)
		}

		filtered := searchCodeText(t, index, map[string]any{
			"query": needle, "mode": mode, "namespace": "ext", "category": "CommonModule", "module": "Module",
		})
		if searchRenderedMatches(filtered) != 1 || !strings.Contains(filtered, "Файл в выгрузке `"+extPath+"`\n") || strings.Contains(filtered, "BaseMarker") || strings.Contains(filtered, "PeerMarker") {
			t.Fatalf("filter did not keep just the extension and its path:\n%s", filtered)
		}
	})

	t.Run("UnlocatedLine", func(t *testing.T) {
		matches := []dump.Match{{Module: formID}}
		stats := dump.SearchStats{Total: 1}
		decorate := func(id string) MatchDisplay { return MatchDisplay{Prefix: "[Тест] ", DisplayName: id} }
		plain := FormatSearchResultWithStats(matches, stats, "Refresh", dump.SearchModeSmart, decorate)
		if plain != FormatSearchResult(matches, 1, "Refresh", dump.SearchModeSmart, decorate) || strings.Contains(plain, "Файл в выгрузке") {
			t.Fatalf("direct formatting changed:\n%s", plain)
		}
		withPath := formatSearchResultWithPaths(matches, stats, "Refresh", dump.SearchModeSmart, decorate, map[string]string{formID: formPath}, nil)
		line := "Файл в выгрузке `" + formPath + "`\n"
		if !strings.Contains(withPath, "(строка не определена)\n"+line) || strings.Replace(withPath, line, "", 1) != plain || strings.Contains(withPath, "```bsl") {
			t.Fatalf("path changed the unlocated-line result:\n%s", withPath)
		}
	})
}

// searchCodeText runs search_code over index and returns the rendered answer.
func searchCodeText(t *testing.T, index *dump.Index, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	result, err := NewSearchCodeHandler(index)(context.Background(), &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: raw},
	})
	if err != nil {
		t.Fatalf("%v: unexpected error: %v", args, err)
	}
	return result.Content[0].(*mcp.TextContent).Text
}

// eachIndexAndMode runs check over a freshly built index and over the same index
// reopened from its cache, in all three search modes: a filter must select the
// same modules whichever path answers.
func eachIndexAndMode(t *testing.T, dir string, check func(t *testing.T, index *dump.Index, mode string)) {
	t.Helper()
	cacheDir := t.TempDir()
	for _, pass := range []string{"fresh", "from cache"} {
		index, err := dump.NewIndex(dir, cacheDir, false)
		if err != nil {
			t.Fatalf("%s: NewIndex: %v", pass, err)
		}
		waitReady(t, index, 30*time.Second)
		for _, mode := range []string{"smart", "exact", "regex"} {
			t.Run(pass+"/"+mode, func(t *testing.T) { check(t, index, mode) })
		}
		index.Close()
	}
}

// filterTestBody is the module text the filter tests search for.
const filterTestBody = "Процедура ОбщаяЛогика()\nКонецПроцедуры\n"

// TestNewSearchCodeHandler_LowercaseModuleFileName pins a module whose file name is not
// the platform's spelling: Documents/Literal/Ext/objectmodule.bsl keeps its key
// Документ.Literal.objectmodule and holds the object module all the same. The
// filter must select it together with the other object modules, whichever
// spelling of that type the caller used.
func TestNewSearchCodeHandler_LowercaseModuleFileName(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Documents/Literal/Ext/objectmodule.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Standard/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Standard/Ext/ManagerModule.bsl", filterTestBody)

	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		var first string
		for _, module := range []string{"objectmodule", "ObjectModule", "OBJECTMODULE", "МодульОбъекта"} {
			text := searchCodeText(t, index, map[string]any{"query": "ОбщаяЛогика", "module": module, "mode": mode})
			if first == "" {
				first = text
			}
			if text != first {
				t.Errorf("module %q is answered differently from another spelling of it:\n%s\n--- the other:\n%s", module, text, first)
			}
			for _, want := range []string{"Документ.Literal.objectmodule", "Документ.Standard.МодульОбъекта"} {
				if !strings.Contains(text, want) {
					t.Errorf("module %q lost %s:\n%s", module, want, text)
				}
			}
			if strings.Contains(text, "МодульМенеджера") {
				t.Errorf("module %q selected a manager module:\n%s", module, text)
			}
		}
	})
}

// TestNewSearchCodeHandler_MixedLayoutCategory pins a dump that holds one kind
// under three spellings of its category: the current layout (Documents, stored
// as Документ), the older one (Document, stored as given) and an extension.
// Every spelling of the kind must select all three documents, the namespace
// filter must narrow that set rather than empty it, and the filter must apply
// before the limit does.
func TestNewSearchCodeHandler_MixedLayoutCategory(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Documents/Новый/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Document/Старый/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Расширения/Расш/Documents/Свой/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Catalogs/Прочее/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Расширения/Расш/Catalogs/Прочее/Ext/ObjectModule.bsl", filterTestBody)

	all := []string{
		"Документ.Новый.МодульОбъекта",
		"Document.Старый.МодульОбъекта",
		"ext.Расш.Документ.Свой.МодульОбъекта",
	}
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		var first string
		for _, category := range []string{"Document", "document", "Documents", "DOCUMENT", "Документ"} {
			text := searchCodeText(t, index, map[string]any{"query": "ОбщаяЛогика", "category": category, "mode": mode})
			if first == "" {
				first = text
			}
			if text != first {
				t.Errorf("category %q is answered differently from another spelling of it:\n%s\n--- the other:\n%s", category, text, first)
			}
			for _, want := range all {
				if !strings.Contains(text, want) {
					t.Errorf("category %q lost %s:\n%s", category, want, text)
				}
			}
			if strings.Contains(text, "Прочее") {
				t.Errorf("category %q selected a catalog:\n%s", category, text)
			}

			text = searchCodeText(t, index, map[string]any{
				"query": "ОбщаяЛогика", "category": category, "namespace": "ext", "mode": mode, "limit": 1,
			})
			if !strings.Contains(text, all[2]) {
				t.Errorf("category %q with namespace ext lost the extension module:\n%s", category, text)
			}
			if strings.Contains(text, all[0]) || strings.Contains(text, all[1]) || strings.Contains(text, "Прочее") {
				t.Errorf("category %q with namespace ext selected a module outside it:\n%s", category, text)
			}
		}
	})
}

// TestNewSearchCodeHandler_CategoryFilterKeepsContentRanking pins that a
// category filter only selects. With two stored spellings of one kind in play
// the rarer one must not lift its module above a better content match, or the
// limit would cut the better match off.
func TestNewSearchCodeHandler_CategoryFilterKeepsContentRanking(t *testing.T) {
	dir := t.TempDir()
	strong := strings.Repeat("ОбщаяЛогика();\n", 20)
	weak := "ОбщаяЛогика();\n" + strings.Repeat("Прочее = Прочее + 1;\n", 200)
	for _, name := range []string{"Сильный1", "Сильный2", "Сильный3", "Сильный4"} {
		mkBSL(t, dir, "Documents/"+name+"/Ext/ObjectModule.bsl", strong)
	}
	mkBSL(t, dir, "Document/Слабый/Ext/ObjectModule.bsl", weak)

	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	for _, category := range []string{"", "Document", "Документ"} {
		text := searchCodeText(t, index, map[string]any{"query": "ОбщаяЛогика", "category": category, "limit": 4})
		if strings.Contains(text, "Слабый") || !strings.Contains(text, "Сильный4") {
			t.Errorf("category %q: the weakest match took a place among the first four:\n%s", category, text)
		}
	}
}

// TestNewSearchCodeHandler_ModuleFileName pins the English name "Module". It is
// the name of the file Module.bsl, which holds a form module or an object's own
// module depending on its place in the dump, so in any case it selects both
// types. The Russian names keep telling the two types apart, and the type is the
// one the place gives, however the file name is spelled and whatever the key
// reads: module.bsl is a form module in a form and the object's own module in a
// common module, Module.bsl of a common module in the older layout's singular
// CommonModule directory is its own module too, and so is that of a common
// module named Forms, which is no form, though both keys read МодульФормы. A
// recognised name with spaces around it is the same name.
func TestNewSearchCodeHandler_ModuleFileName(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Общий/Ext/Module.bsl", filterTestBody)
	mkBSL(t, dir, "CommonModules/ОбщийСтрочный/Ext/module.bsl", filterTestBody)
	mkBSL(t, dir, "CommonModules/Forms/Ext/Module.bsl", filterTestBody)
	mkBSL(t, dir, "CommonModule/СтарыйОбщий/Ext/Module.bsl", filterTestBody)
	mkBSL(t, dir, "CommonModule/СтарыйСтрочный/Ext/module.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Док/Forms/Ф/Ext/Form/Module.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/ДокСтрочный/Forms/Ф/Ext/Form/module.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Док/Ext/ObjectModule.bsl", filterTestBody)

	const (
		common      = "ОбщийМодуль.Общий.Модуль"
		commonLower = "ОбщийМодуль.ОбщийСтрочный.module"
		commonForms = "ОбщийМодуль.Forms.МодульФормы"
		commonOld   = "CommonModule.СтарыйОбщий.МодульФормы"
		commonOldLc = "CommonModule.СтарыйСтрочный.module"
		form        = "Документ.Док.Форма.Ф.МодульФормы"
		formLower   = "Документ.ДокСтрочный.Форма.Ф.module"
		object      = "Документ.Док.МодульОбъекта"
	)
	commons := []string{common, commonLower, commonForms, commonOld, commonOldLc}
	forms := []string{form, formLower}
	all := slices.Concat(commons, forms, []string{object})
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		for _, tt := range []struct {
			category, module string
			want             []string
		}{
			{"", "Module", slices.Concat(commons, forms)},
			{"", "module", slices.Concat(commons, forms)},
			{"", " MODULE ", slices.Concat(commons, forms)},
			{"", "Модуль", commons},
			{"", "МодульФормы", forms},
			{"CommonModule", "Module", commons},
			{" commonmodules ", "Модуль", commons},
			{"CommonModule", "МодульФормы", nil},
		} {
			text := searchCodeText(t, index, map[string]any{
				"query": "ОбщаяЛогика", "category": tt.category, "module": tt.module, "mode": mode,
			})
			for _, name := range all {
				if got, want := strings.Contains(text, "`"+name+"`"), slices.Contains(tt.want, name); got != want {
					t.Errorf("category %q, module %q: %s in the answer = %v, want %v:\n%s",
						tt.category, tt.module, name, got, want, text)
				}
			}
		}
	})
}

// TestNewSearchCodeHandler_ModuleTypeFromPath pins that a module is filtered by
// what its file makes it, not by how the file name is spelled or what its key
// reads, and that no key changes: an object module file in capitals and a form
// module in lowercase are the modules their platform spelling holds, a form
// module keyed as a standalone form is a form module, and a file that is no
// module file, МодульОбъекта.bsl, is found by its name as entered and by no
// module type.
func TestNewSearchCodeHandler_ModuleTypeFromPath(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Documents/Заглавный/Ext/OBJECTMODULE.BSL", filterTestBody)
	mkBSL(t, dir, "Documents/Custom/Ext/МодульОбъекта.bsl", filterTestBody)
	mkBSL(t, dir, "MyEPF/Forms/Форма2/Ext/Form/module.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Ext/Forms/Ф/Ext/Form/Module.bsl", filterTestBody)

	const (
		capitals = "Документ.Заглавный.OBJECTMODULE.BSL"
		custom   = "Документ.Custom.МодульОбъекта"
		epfForm  = "MyEPF.Forms.module"
		extForm  = "Форма.Documents/Ext/Forms/Ф.МодульФормы"
	)
	all := []string{capitals, custom, epfForm, extForm}
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		for _, tt := range []struct {
			category, module string
			want             []string
		}{
			{"", "objectmodule", []string{capitals}},
			{"", "ObjectModule", []string{capitals}},
			{"", "МодульОбъекта", []string{capitals, custom}},
			{"", "МодульФормы", []string{epfForm, extForm}},
			{"", "Модуль", nil},
			{"Document", "", []string{capitals, custom}},
		} {
			text := searchCodeText(t, index, map[string]any{
				"query": "ОбщаяЛогика", "category": tt.category, "module": tt.module, "mode": mode,
			})
			for _, name := range all {
				if got, want := strings.Contains(text, "`"+name+"`"), slices.Contains(tt.want, name); got != want {
					t.Errorf("category %q, module %q: %s in the answer = %v, want %v:\n%s",
						tt.category, tt.module, name, got, want, text)
				}
			}
		}
	})
}

// TestSearchCodeDescription_EnglishFilterNamesHold binds the filter descriptions
// to the filters: every English name a description offers selects what its
// Russian name selects, and the one name the module description turns away
// selects nothing.
func TestSearchCodeDescription_EnglishFilterNamesHold(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{
		"Documents/Док/Ext/ObjectModule.bsl",
		"Documents/Док/Ext/ManagerModule.bsl",
		"Documents/Док/Forms/Ф/Ext/Form/Module.bsl",
		"Documents/Док/Commands/К/Ext/CommandModule.bsl",
		"InformationRegisters/Рег/Ext/RecordSetModule.bsl",
		"Constants/Конст/Ext/ValueManagerModule.bsl",
		"CommonModules/Общий/Ext/Module.bsl",
		"Ext/SessionModule.bsl",
		"Documents/Док/Forms/Ф2/Ext/Form/FormModule.bsl",
	} {
		mkBSL(t, dir, path, filterTestBody)
	}
	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)

	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	schemaBytes, err := json.Marshal(SearchCodeTool().InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		t.Fatal(err)
	}
	answer := func(param, value string) string {
		return searchCodeText(t, index, map[string]any{"query": "ОбщаяЛогика", param: value, "mode": "exact"})
	}
	for _, tt := range []struct{ param, english, russian string }{
		{"category", "Document", "Документ"},
		{"category", "Documents", "Документ"},
		{"category", "CommonModule", "ОбщийМодуль"},
		{"category", "CommonModules", "ОбщийМодуль"},
		{"category", "Configuration", "Конфигурация"},
		{"module", "ObjectModule", "МодульОбъекта"},
		{"module", "ManagerModule", "МодульМенеджера"},
		{"module", "RecordSetModule", "МодульНабораЗаписей"},
		{"module", "CommandModule", "МодульКоманды"},
		{"module", "ValueManagerModule", "МодульМенеджераЗначения"},
	} {
		description := schema.Properties[tt.param].Description
		if !strings.Contains(description, tt.english) || !strings.Contains(description, tt.russian) {
			t.Errorf("the %s description no longer offers %s and %s; update this table with it", tt.param, tt.english, tt.russian)
		}
		english, russian := answer(tt.param, tt.english), answer(tt.param, tt.russian)
		if english != russian || searchRenderedMatches(russian) == 0 {
			t.Errorf("%s %s and %s are answered differently, or with nothing:\n%s\n--- %s:\n%s",
				tt.param, tt.english, tt.russian, english, tt.russian, russian)
		}
	}
	module := schema.Properties["module"].Description
	if !strings.Contains(module, "FormModule найдёт только файл FormModule.bsl") || !strings.Contains(module, "Ext/SessionModule.bsl") {
		t.Error("the module description no longer says what FormModule and Module select; update this test with it")
	}
	if text := answer("module", "FormModule"); !strings.Contains(text, "Документ.Док.Форма.Ф2.FormModule") || strings.Contains(text, "МодульФормы") {
		t.Errorf("module FormModule did not select the file of that name alone:\n%s", text)
	}
	if text := answer("module", "Module"); !strings.Contains(text, "Конфигурация.МодульСеанса.Модуль") {
		t.Errorf("module Module lost the configuration module the description promises:\n%s", text)
	}
}

// TestNewSearchCodeHandler_LiteralFilterKeepsItsSpaces pins that a filter value
// is taken as typed. Spaces around a name the filter recognises are ignored, and
// nowhere else: " OddCustom " is not the category OddCustom a dump directory of
// that name gives, and a module filter of spaces alone is a filter that matches
// no module, not an absent one.
func TestNewSearchCodeHandler_LiteralFilterKeepsItsSpaces(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "OddCustom/Объект/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Док/Ext/ObjectModule.bsl", filterTestBody)

	const (
		odd = "OddCustom.Объект.МодульОбъекта"
		doc = "Документ.Док.МодульОбъекта"
	)
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		for _, tt := range []struct {
			category, module string
			want             []string
		}{
			{"OddCustom", "", []string{odd}},
			{" OddCustom ", "", nil},
			{"", "   ", nil},
			{" Документ ", "", []string{doc}},
			{"", " ObjectModule ", []string{odd, doc}},
		} {
			text := searchCodeText(t, index, map[string]any{
				"query": "ОбщаяЛогика", "category": tt.category, "module": tt.module, "mode": mode,
			})
			for _, name := range []string{odd, doc} {
				if got, want := strings.Contains(text, "`"+name+"`"), slices.Contains(tt.want, name); got != want {
					t.Errorf("category %q, module %q: %s in the answer = %v, want %v:\n%s",
						tt.category, tt.module, name, got, want, text)
				}
			}
		}
	})
}

// TestNewSearchCodeHandler_RuntimeIngestedValues pins the values a caller
// supplies with IndexDocWithMeta: they are names, not a kind or a module type,
// whatever they spell, and are found by the filter as entered. A recognised
// alias selects a module of the dump by its type and a caller's value only where
// the caller wrote that very spelling: objectmodule finds a handler named
// objectmodule and not one named МодульОбъекта, МодульОбъекта the other way
// round, and objectmodule does not find МодульОбъекта.bsl, which is no module
// file. A value that arrives decomposed is composed first.
func TestNewSearchCodeHandler_RuntimeIngestedValues(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Documents/Real/Ext/ObjectModule.bsl", filterTestBody)
	mkBSL(t, dir, "Documents/Custom/Ext/МодульОбъекта.bsl", filterTestBody)
	mkBSL(t, dir, "Document/Legacy/Ext/ObjectModule.bsl", filterTestBody)

	const (
		real       = "Документ.Real.МодульОбъекта"
		custom     = "Документ.Custom.МодульОбъекта"
		legacy     = "Document.Legacy.МодульОбъекта"
		handlerRu  = "ext.МодульОбъекта.HTTPHandler.Обработчик"
		handlerLc  = "ext.objectmodule.HTTPHandler.Обработчик"
		callerRu   = "ext.Live.Документ.Свой.МодульОбъекта"
		decomposed = "ext.Live.ОбщийМодуль.Разложенный.Модуль"
	)
	all := []string{real, custom, legacy, handlerRu, handlerLc, callerRu, decomposed}
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		for _, d := range []struct{ id, category, module string }{
			{handlerRu, "Расширение", "МодульОбъекта"},
			{handlerLc, "Расширение", "objectmodule"},
			{callerRu, "Документ", "МодульОбъекта"},
			{decomposed, "Общи\u0438\u0306Модуль", "Модуль"},
		} {
			if err := index.IndexDocWithMeta(d.id, filterTestBody, d.category, d.module); err != nil {
				t.Fatalf("IndexDocWithMeta(%s): %v", d.id, err)
			}
		}
		for _, tt := range []struct {
			category, module string
			want             []string
		}{
			{"", "objectmodule", []string{real, legacy, handlerLc}},
			{"", "ObjectModule", []string{real, legacy}},
			{"", "OBJECTMODULE", []string{real, legacy}},
			{"", "МодульОбъекта", []string{real, legacy, custom, handlerRu, callerRu}},
			{"Расширение", "objectmodule", []string{handlerLc}},
			{"Документ", "", []string{real, custom, legacy, callerRu}},
			{"Document", "", []string{real, custom, legacy}},
			{"ОбщийМодуль", "", []string{decomposed}},
			{"CommonModule", "", nil},
		} {
			text := searchCodeText(t, index, map[string]any{
				"query": "ОбщаяЛогика", "category": tt.category, "module": tt.module, "mode": mode,
			})
			for _, name := range all {
				if got, want := strings.Contains(text, "`"+name+"`"), slices.Contains(tt.want, name); got != want {
					t.Errorf("category %q, module %q: %s in the answer = %v, want %v:\n%s",
						tt.category, tt.module, name, got, want, text)
				}
			}
		}
	})
}

// TestNewSearchCodeHandler_ExtensionNamedLikeAModule pins a runtime-ingested
// module whose module slot holds a name its caller supplied, here an extension
// named ObjectModule. That name is no module type: the literal filter
// ObjectModule finds it, the module type МодульОбъекта does not.
func TestNewSearchCodeHandler_ExtensionNamedLikeAModule(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Documents/Док/Ext/ObjectModule.bsl", filterTestBody)

	const (
		handler = "ext.ObjectModule.HTTPHandler.Обработчик"
		object  = "Документ.Док.МодульОбъекта"
	)
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		if err := index.IndexDocWithMeta(handler, filterTestBody, "Расширение", "ObjectModule"); err != nil {
			t.Fatalf("IndexDocWithMeta: %v", err)
		}
		for _, tt := range []struct {
			module string
			want   []string
		}{
			{"МодульОбъекта", []string{object}},
			{"ObjectModule", []string{handler, object}},
		} {
			text := searchCodeText(t, index, map[string]any{"query": "ОбщаяЛогика", "module": tt.module, "mode": mode})
			for _, name := range []string{handler, object} {
				if got, want := strings.Contains(text, "`"+name+"`"), slices.Contains(tt.want, name); got != want {
					t.Errorf("module %q: %s in the answer = %v, want %v:\n%s", tt.module, name, got, want, text)
				}
			}
		}
	})
}

func TestSearchCodeInitialWaitTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		index := placeholderIndex(t)
		start := time.Now()
		res, err := drive(t, NewSearchCodeHandler(index), `{"query":"Цена"}`)
		text := failureText(t, res, err)
		if elapsed := time.Since(start); elapsed != 10*time.Second {
			t.Fatalf("waited %v, want 10s", elapsed)
		}
		if !strings.HasPrefix(text, "## "+headingSearch) || !strings.Contains(text, "10 с") ||
			!strings.Contains(text, "Повторите вызов через несколько секунд") ||
			strings.Contains(text, lineGeneric) || strings.Contains(text, "building") {
			t.Fatal(text)
		}

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start = time.Now()
		res, err = NewSearchCodeHandler(index)(ctx, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"query":"Цена"}`)}})
		text = failureText(t, res, err)
		if time.Since(start) != time.Second || !strings.Contains(text, context.DeadlineExceeded.Error()) || strings.Contains(text, "Повторите") {
			t.Fatal(text)
		}
	})
}

func TestSearchCodeInitialWaitFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		index := placeholderIndex(t)
		time.AfterFunc(time.Second, func() { index.FinishServeOpen("", nil, errors.New("bad cache")) })
		start := time.Now()
		for _, call := range []struct {
			handler mcp.ToolHandler
			args    string
		}{{NewSearchCodeHandler(index), `{"query":"Цена"}`}, {NewSearchCodeHandler(index), `{"query":"Цена"}`}, {NewReloadDumpHandler(index), `{}`}} {
			res, err := drive(t, call.handler, call.args)
			text := failureText(t, res, err)
			if time.Since(start) != time.Second || !strings.Contains(text, "bad cache") || strings.Contains(text, "Повторите") {
				t.Fatal(text)
			}
		}
	})
}

func TestSearchCodeInitialWaitCancelOne(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	mkBSL(t, dir, "CommonModules/Маркер/Ext/Module.bsl", "// Цена")
	gen, err := dump.PrepareServeGeneration(t.Context(), dir, cache, false)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		index := dump.NewServePlaceholder(dir)
		handler := NewSearchCodeHandler(index)
		req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"query":"Цена"}`)}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			synctest.Wait()
			cancel()
		}()
		result := make(chan *mcp.CallToolResult, 1)
		go func() {
			res, err := handler(t.Context(), req)
			if err != nil {
				t.Error(err)
			}
			result <- res
		}()
		start := time.Now()
		res, err := handler(ctx, req)
		text := failureText(t, res, err)
		if !strings.Contains(text, context.Canceled.Error()) || strings.Contains(text, "Повторите") {
			t.Error(text)
		}
		time.Sleep(10*time.Second - time.Nanosecond)
		index.FinishServeOpen(cache, gen, nil)
		defer index.Close()
		res = <-result
		if res == nil || res.IsError || !strings.Contains(resultText(t, res), "Маркер") || time.Since(start) >= 10*time.Second {
			t.Fatalf("other waiter did not find the marker on initial open: %+v", res)
		}
	})
}

func TestSearchCodeNoMatchFreshness(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	const path = "Catalogs/Тест/Ext/ObjectModule.bsl"
	mkBSL(t, dir, path, "Процедура KnownMarker()\nКонецПроцедуры\n")
	gen, err := dump.PrepareServeGeneration(t.Context(), dir, cache, false)
	if err != nil {
		t.Fatal(err)
	}
	index := dump.NewServePlaceholder(dir)
	defer index.Close()
	index.FinishServeOpen(cache, gen, nil)
	if !index.Ready() {
		t.Fatal(index.BuildError())
	}
	call := func(idx *dump.Index, mode, query, category string) string {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"query": query, "mode": mode, "category": category, "limit": 1})
		res, err := NewSearchCodeHandler(idx)(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: args}})
		if err != nil || res.IsError {
			t.Fatalf("mode %q: %v, %v", mode, res, err)
		}
		return resultText(t, res)
	}
	const known = "Состав выгрузки сверяли с индексом"
	const unknown = "Время последней сверки индекса с выгрузкой неизвестно"
	for _, mode := range []string{"", "smart", "exact", "regex"} {
		body := call(index, mode, "MissingMarker", "Справочник")
		if !strings.Contains(body, "Ничего не найдено.") || !strings.Contains(body, known) || strings.Count(body, "reload_dump") != 1 {
			t.Errorf("mode %q: missing freshness hint in %q", mode, body)
		}
		body = call(index, mode, "KnownMarker", "Справочник")
		if !strings.Contains(body, path) || strings.Contains(body, known) || strings.Contains(body, unknown) {
			t.Errorf("mode %q: unexpected positive result %q", mode, body)
		}
	}
	flat := emptyOpen(t, dir)
	if body := call(flat, "smart", "MissingMarker", "Справочник"); !strings.Contains(body, unknown) || strings.Count(body, "reload_dump") != 1 {
		t.Errorf("unknown check time: %q", body)
	}
	stop := flat.StartRefresh(t.Context(), time.Hour)
	defer stop()
	if body := call(flat, "smart", "MissingMarker", "Справочник"); !strings.Contains(body, "автоматическая проверка выгрузки недоступна") || strings.Contains(body, unknown) || strings.Contains(body, known) {
		t.Errorf("unsigned selection: %q", body)
	}
	if body := call(emptyOpen(t, t.TempDir()), "smart", "MissingMarker", ""); !strings.Contains(body, "Индекс пуст") || strings.Contains(body, known) || strings.Contains(body, unknown) {
		t.Errorf("empty index: %q", body)
	}
	if err := os.Remove(filepath.Join(dir, path)); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"exact", "regex"} {
		_, stats, _, err := index.SearchWithSelection(dump.SearchParams{Query: "MissingMarker", Mode: dump.SearchMode(mode)})
		if err != nil || stats.Unscanned != 1 || stats.Total != 0 {
			t.Fatalf("incomplete scan fixture: %+v, %v", stats, err)
		}
		if body := call(index, mode, "MissingMarker", "Справочник"); strings.Contains(body, known) || strings.Contains(body, unknown) {
			t.Errorf("mode %q: hint on incomplete scan: %q", mode, body)
		}
	}
	if body := call(index, "smart", "KnownMarker", "Справочник"); !strings.Contains(body, "Ни одного совпадения показать не удалось") || strings.Contains(body, known) || strings.Contains(body, unknown) {
		t.Errorf("unreadable indexed match: %q", body)
	}
	if _, err := index.Reload(); err == nil {
		t.Fatal("empty replacement should be refused")
	}
	if body := call(index, "smart", "MissingMarker", "Справочник"); !strings.Contains(body, "выгрузка изменилась, а индекс ещё не обновлён") || strings.Contains(body, known) || strings.Contains(body, unknown) || strings.Count(body, "reload_dump") != 1 {
		t.Errorf("stale selection: %q", body)
	}
}

func TestSearchCodeCheckHintUnits(t *testing.T) {
	for _, tc := range []struct {
		age   time.Duration
		known bool
		want  string
	}{
		{0, false, "Время последней сверки индекса с выгрузкой неизвестно."},
		{999 * time.Millisecond, true, "Состав выгрузки сверяли с индексом менее секунды назад."},
		{time.Second, true, "Состав выгрузки сверяли с индексом 1 с назад."},
		{60*time.Second + 999*time.Millisecond, true, "Состав выгрузки сверяли с индексом 60 с назад."},
		{121 * time.Second, true, "Состав выгрузки сверяли с индексом 121 с назад."},
	} {
		if got := searchCheckHint(tc.age, tc.known); !strings.HasPrefix(got, tc.want) {
			t.Errorf("age=%v, known=%t: %q", tc.age, tc.known, got)
		}
	}
}

func TestSearchCodeFreshnessKeepsIndependentNotices(t *testing.T) {
	for _, tc := range []struct {
		name string
		idx  func(*testing.T) *dump.Index
		want string
	}{
		{"protection", func(t *testing.T) *dump.Index { return noticeIndex(t, true) }, noticeMarker},
		{"structure", func(t *testing.T) *dump.Index {
			dir := t.TempDir()
			mkBSL(t, dir, "wrap/Extension/CommonModules/Original/Ext/Module.bsl", "// KnownMarker\n")
			mkBSL(t, dir, "wrap/Extension/Configuration.xml", "")
			return collapseIndex(t, dir)
		}, wrappedMarker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx := tc.idx(t)
			args := json.RawMessage(`{"query":"MissingMarker"}`)
			res, err := NewSearchCodeHandler(idx)(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: args}})
			if err != nil || res.IsError {
				t.Fatalf("search: %v, %v", res, err)
			}
			body := resultText(t, res)
			if !strings.Contains(body, tc.want) || !strings.Contains(body, "Время последней сверки индекса с выгрузкой неизвестно") || strings.Count(body, "Если выгрузку недавно обновили") != 1 {
				t.Errorf("independent notice lost: %q", body)
			}
		})
	}
}

// TestSearchCodeFiltersWithoutModules pins that filters selecting no module are
// reported as such, and that a query without matches still says so. The all_of
// mode is covered by TestSearchAllOfFiltersAndPartial.
func TestSearchCodeFiltersWithoutModules(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "CommonModules/Job/Ext/Module.bsl", "Procedure Needle()\nEndProcedure")
	mkBSL(t, dir, "Documents/Order/Ext/ObjectModule.bsl", "Procedure Other()\nEndProcedure")
	eachIndexAndMode(t, dir, func(t *testing.T, index *dump.Index, mode string) {
		for _, tc := range []struct{ category, module, namespace, query, want string }{
			{"Докумнет", "", "", "Needle", noModulesForFiltersMessage},
			{"", "МодульОбекта", "", "Needle", noModulesForFiltersMessage},
			{"", "", "ext", "Needle", noExtensionModulesMessage},
			{"Document", "", "ext", "Needle", noExtensionModulesMessage},
			{"CommonModule", "ObjectModule", "", "Needle", noModulesForFiltersMessage},
			{"Document", "", "", "Needle", "Ничего не найдено.\n"},
			{"", "", "", "Absent", "Ничего не найдено.\n"},
		} {
			text := searchCodeText(t, index, map[string]any{
				"query": tc.query, "mode": mode, "category": tc.category, "module": tc.module, "namespace": tc.namespace,
			})
			if !strings.Contains(text, tc.want) || strings.Contains(text, "Ничего не найдено") != strings.HasPrefix(tc.want, "Ничего не найдено") {
				t.Errorf("%+v: got %s", tc, text)
			}
		}
	})
}

func TestSearchCodePathWithoutModules(t *testing.T) {
	dir := t.TempDir()
	const path = "CommonModules/Job/Ext/Module.bsl"
	mkBSL(t, dir, path, "Procedure Needle()\nEndProcedure")
	index, err := dump.NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	waitReady(t, index, 30*time.Second)
	handler := NewSearchCodeHandler(index)
	for _, mode := range []string{"exact", "regex"} {
		for _, tc := range []struct{ path, query, category, want string }{
			{"CommonModules/Job/Ext/Missing.bsl", "Needle", "", "модули в индексе не найдены"},
			{"Missing/", "Needle", "", "модули в индексе не найдены"},
			{"Missing/", "Ничего не найдено.", "", "модули в индексе не найдены"},
			{"commonmodules/Job/Ext/Module.bsl", "Needle", "", "модули в индексе не найдены"},
			{path, "Needle", "Document", "модули в индексе не найдены"},
			{"Missing/", "Needle", "", "Если выгрузку недавно обновили, после завершения выгрузки вызовите reload_dump"},
			{path, "Absent", "", "Ничего не найдено"},
			{path, "Needle", "CommonModule", "строк с совпадениями: 1"},
			{"CommonModules/Job/", "Needle", "", "строк с совпадениями: 1"},
		} {
			args, _ := json.Marshal(map[string]any{"mode": mode, "path": tc.path, "query": tc.query, "category": tc.category})
			result, err := handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "search_code", Arguments: args}})
			if err != nil || result.IsError {
				t.Fatalf("%s %s: %v %+v", mode, tc.path, err, result)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			if tc.query == "Ничего не найдено." && !strings.Contains(text, "## Результаты поиска `Ничего не найдено.` (строк с совпадениями: 0)\n\nПо указанному path") {
				t.Errorf("%s: query or diagnostic changed: %s", mode, text)
			}
			if !strings.Contains(text, tc.want) {
				t.Errorf("%s %s: wanted %q, got %s", mode, tc.path, tc.want, text)
			}
			if n := strings.Count(text, "reload_dump"); n > 1 {
				t.Errorf("%s %s: reload_dump is advised %d times: %s", mode, tc.path, n, text)
			}
		}
	}
}
