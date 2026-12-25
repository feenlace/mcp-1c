package server

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// baselessSession serves files without a 1C base: code through --dump with an index,
// or --project-root without one.
func baselessSession(t *testing.T, files map[string]string, indexed bool) *mcp.ClientSession {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		mkBSL(t, root, name, content)
	}
	var index *dump.Index
	closeIndex := func() {}
	if indexed {
		var err error
		if index, err = dump.NewIndex(root, t.TempDir(), false); err != nil {
			t.Fatal(err)
		}
		closeIndex = func() { index.Close() }
		for deadline := time.Now().Add(time.Minute); !index.Ready(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for the dump index to become ready")
			}
		}
	}
	session, cleanup := connectSession(t, NewWithOptions("test", nil, index, Options{SourceRoot: root, ProjectRoot: root, Offline: true}), closeIndex)
	t.Cleanup(cleanup)
	return session
}

// answerOf returns the text of an answer and whether the tool gave one. A call rejected
// by its arguments is not an answer either.
func answerOf(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (text string, answered bool) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error(), false
	}
	return result.Content[0].(*mcp.TextContent).Text, !result.IsError
}

func promptOf(t *testing.T, session *mcp.ClientSession, name string) string {
	t.Helper()
	result, err := session.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: name, Arguments: map[string]string{
		"object_type": "Catalog", "object_name": "Товары", "document_name": "Заказ",
		"query": "ВЫБРАТЬ 1", "error_text": "Поле не найдено", "description": "Остатки товаров", "task": "Новый реквизит",
	}})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result.Messages[0].Content.(*mcp.TextContent).Text
}

var (
	codeOnly = map[string]string{"Catalogs/Товары/Ext/ObjectModule.bsl": "Процедура ПередЗаписью(Отказ)\nКонецПроцедуры\n"}
	xmlDump  = map[string]string{
		"Configuration.xml":                 `<MetaDataObject><Configuration><Properties><Name>Demo</Name></Properties><ChildObjects><Catalog>Товары</Catalog><Subsystem>Продажи</Subsystem></ChildObjects></Configuration></MetaDataObject>`,
		"Catalogs/Товары.xml":               `<MetaDataObject><Catalog><Properties><Name>Товары</Name></Properties><ChildObjects><Attribute><Properties><Name>Артикул</Name></Properties></Attribute></ChildObjects></Catalog></MetaDataObject>`,
		"Subsystems/Продажи.xml":            `<MetaDataObject xmlns:xr="urn:xr"><Subsystem><Properties><Name>Продажи</Name><Content><xr:Item>Catalog.Товары</xr:Item></Content></Properties><ChildObjects/></Subsystem></MetaDataObject>`,
		"Documents/Заказ.xml":               `<MetaDataObject xmlns:xr="urn:xr"><Document><Properties><Name>Заказ</Name><RegisterRecords><xr:Item>AccumulationRegister.Остатки</xr:Item></RegisterRecords></Properties><ChildObjects/></Document></MetaDataObject>`,
		"Documents/Письмо.xml":              `<MetaDataObject><Document><Properties><Name>Письмо</Name></Properties><ChildObjects/></Document></MetaDataObject>`,
		"AccumulationRegisters/Остатки.xml": `<MetaDataObject><AccumulationRegister><Properties><Name>Остатки</Name></Properties><ChildObjects><Dimension><Properties><Name>Склад</Name></Properties></Dimension><Resource><Properties><Name>Количество</Name></Properties></Resource></ChildObjects></AccumulationRegister></MetaDataObject>`,
	}
)

// TestPromptsNameNoRefusingToolWithoutAWayOut asks the server itself which tools
// refuse without a base and finds each of them in the prompts. The advice to read the
// XML dump has a condition of its own: a server can have the code and no XML.
func TestPromptsNameNoRefusingToolWithoutAWayOut(t *testing.T) {
	session := baselessSession(t, codeOnly, true)
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// These tools reject object arguments before checking for a connection.
	offlineArgs := map[string]map[string]any{
		"get_metadata_tree": {},
		"execute_query":     {"query": "ВЫБРАТЬ 1"},
		"validate_query":    {"query": "ВЫБРАТЬ 1"},
	}
	var refusing []string
	for _, tool := range tools.Tools {
		args, ok := offlineArgs[tool.Name]
		if !ok {
			args = map[string]any{"object_type": "Catalog", "object_name": "Товары"}
		}
		if text, answered := answerOf(t, session, tool.Name, args); !answered && strings.Contains(text, ErrOffline.Error()) {
			refusing = append(refusing, tool.Name)
		}
	}
	for name := range offlineArgs {
		if !slices.Contains(refusing, name) {
			t.Errorf("%s did not refuse with the expected offline error", name)
		}
	}
	if len(refusing) < 5 {
		t.Fatalf("only %v refuse without a base, so the prompts are hardly checked", refusing)
	}

	prompts, err := session.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range prompts.Prompts {
		text := promptOf(t, session, p.Name)
		// Steps are followed one by one, a reference is read whole.
		parts := []string{text}
		if _, steps, ok := strings.Cut(text, "Шаги:\n"); ok {
			parts = strings.Split(steps, "\n")
		}
		for _, part := range parts {
			for _, tool := range refusing {
				if strings.Contains(part, tool) && !strings.Contains(part, "Без подключения к базе 1С") {
					t.Errorf("%s leads to %s, which refuses without a base, and does not say what to do then:\n%s", p.Name, tool, part)
				}
			}
			if strings.Contains(part, "metadata_summary") && !strings.Contains(part, "XML-выгрузк") {
				t.Errorf("%s leads to metadata_summary and does not say that it needs an XML dump:\n%s", p.Name, part)
			}
		}
	}
}

// TestPromptAdviceWithoutBaseCanBeFollowed makes the calls the prompts advise. The
// argument names for an object and a register are taken from the texts of the prompts.
func TestPromptAdviceWithoutBaseCanBeFollowed(t *testing.T) {
	object := regexp.MustCompile(`metadata_summary с kind=(\w+), (\w+) и именем объекта в (\w+), если доступна XML-выгрузка`)
	register := regexp.MustCompile(`например, (\w+)\.(\p{L}+) читает metadata_summary с kind=(\w+), (\w+)=(\w+) и (\w+)=(\p{L}+)`)

	withXML := baselessSession(t, xmlDump, false)
	for _, name := range []string{"review_module", "write_posting", "explain_config", "analyze_error", "find_duplicates", "explain_object", "optimize_query", "write_report"} {
		m := object.FindStringSubmatch(promptOf(t, withXML, name))
		if m == nil {
			t.Errorf("%s does not say how to read an object from the XML dump", name)
			continue
		}
		if text, answered := answerOf(t, withXML, "metadata_summary", map[string]any{"kind": m[1], m[2]: "Catalog", m[3]: "Товары"}); !answered || !strings.Contains(text, "Артикул") {
			t.Errorf("%s: the advised call does not return the object: %s", name, text)
		}
	}

	// explain_config: the counts name no object, an object named by the user is read,
	// a subsystem like any other.
	if text, answered := answerOf(t, withXML, "metadata_summary", map[string]any{"kind": "configuration"}); !answered || !strings.Contains(text, `"Subsystem": 1`) || strings.Contains(text, "Продажи") {
		t.Errorf("the summary of the configuration must count objects and not name them: %s", text)
	}
	if text, answered := answerOf(t, withXML, "metadata_summary", map[string]any{"kind": "object", "object_type": "Subsystem", "name": "Продажи"}); !answered || !strings.Contains(text, "Справочник.Товары") {
		t.Errorf("a subsystem named by the user is not read: %s", text)
	}

	// write_posting: the registers of the document, and a document without them.
	m := register.FindStringSubmatch(promptOf(t, withXML, "write_posting"))
	if m == nil {
		t.Fatal("write_posting does not say how to read a register of the document")
	}
	if text, answered := answerOf(t, withXML, "metadata_summary", map[string]any{"kind": "object", "object_type": "Document", "name": "Заказ"}); !answered || !strings.Contains(text, `"RegisterRecords"`) || !strings.Contains(text, m[1]+"."+m[2]) {
		t.Errorf("the summary of the document does not list %s.%s: %s", m[1], m[2], text)
	}
	if text, answered := answerOf(t, withXML, "metadata_summary", map[string]any{"kind": m[3], m[4]: m[5], m[6]: m[7]}); !answered || !strings.Contains(text, "Склад") || !strings.Contains(text, "Количество") {
		t.Errorf("the advised call does not return the register: %s", text)
	}
	if text, answered := answerOf(t, withXML, "metadata_summary", map[string]any{"kind": "object", "object_type": "Document", "name": "Письмо"}); !answered || strings.Contains(text, "RegisterRecords") {
		t.Errorf("a document without registers must have no list of them: %s", text)
	}

	// Without XML both summaries refuse, and the code is still there to go on with.
	for name, session := range map[string]*mcp.ClientSession{"--dump": baselessSession(t, codeOnly, true), "--project-root": baselessSession(t, codeOnly, false)} {
		for _, args := range []map[string]any{{"kind": "configuration"}, {"kind": "object", "object_type": "Catalog", "name": "Товары"}} {
			if text, answered := answerOf(t, session, "metadata_summary", args); answered {
				t.Errorf("%s: metadata_summary %v answered without Configuration.xml: %s", name, args, text)
			}
		}
		if text, answered := answerOf(t, session, "search_code", map[string]any{"query": "ПередЗаписью"}); answered != (name == "--dump") {
			t.Errorf("%s: search_code answered = %v: %s", name, answered, text)
		}
		for _, prompt := range []string{"review_module", "explain_config"} {
			if text := promptOf(t, session, prompt); !strings.Contains(text, "Если её нет, пропусти вызов: продолжи с доступным кодом или запроси недостающие данные") {
				t.Errorf("%s: %s does not say how to go on without an XML dump:\n%s", name, prompt, text)
			}
		}
	}
}

// TestPromptAdviceOnSubsystemsCanBeFollowed makes the calls the prompts advise for a
// subsystem with a nested one, in both modes, with Configuration.xml and without it.
func TestPromptAdviceOnSubsystemsCanBeFollowed(t *testing.T) {
	const direct, nested, child = "Справочник.Товары", "Документ.Заказ", "Подсистема.Продажи.Опт"
	full := maps.Clone(xmlDump)
	full["Subsystems/Продажи.xml"] = `<MetaDataObject xmlns:xr="urn:xr"><Subsystem><Properties><Name>Продажи</Name><Content><xr:Item>Catalog.Товары</xr:Item></Content></Properties><ChildObjects><Subsystem>Опт</Subsystem></ChildObjects></Subsystem></MetaDataObject>`
	full["Subsystems/Продажи/Subsystems/Опт.xml"] = `<MetaDataObject xmlns:xr="urn:xr"><Subsystem><Properties><Name>Опт</Name><Content><xr:Item>Document.Заказ</xr:Item></Content></Properties><ChildObjects/></Subsystem></MetaDataObject>`
	maps.Copy(full, codeOnly) // the index of --dump needs a module
	noConfiguration := maps.Clone(full)
	delete(noConfiguration, "Configuration.xml")

	withDump := regexp.MustCompile(`подсистему читает (\w+) с object_type=(\w+), если сервер запущен с --dump`)
	withProjectRoot := regexp.MustCompile(`С одним --project-root вызови (\w+) с kind=(\w+), object_type=(\w+) и именем подсистемы в (\w+)`)
	for _, tt := range []struct {
		mode            string
		files           map[string]string
		indexed         bool
		branch, summary bool // which of the two calls answers
	}{
		{"--dump", full, true, true, true},
		{"--dump without Configuration.xml", noConfiguration, true, true, false},
		{"--project-root", full, false, false, true},
		{"--project-root without Configuration.xml", noConfiguration, false, false, false},
	} {
		session := baselessSession(t, tt.files, tt.indexed)
		for _, name := range []string{"explain_config", "1c_metadata_navigation", "1c_development_workflow"} {
			text := promptOf(t, session, name)
			b, s := withDump.FindStringSubmatch(text), withProjectRoot.FindStringSubmatch(text)
			if b == nil || s == nil {
				t.Errorf("%s does not say how to read a subsystem in each mode:\n%s", name, text)
				continue
			}
			got, answered := answerOf(t, session, b[1], map[string]any{"object_type": b[2], "object_name": "Продажи"})
			if answered != tt.branch || answered && (!strings.Contains(got, direct) || !strings.Contains(got, nested)) {
				t.Errorf("%s, %s: the whole branch answered = %v, want %v: %s", tt.mode, name, answered, tt.branch, got)
			}
			got, answered = answerOf(t, session, s[1], map[string]any{"kind": s[2], "object_type": s[3], s[4]: "Продажи"})
			if answered != tt.summary || answered && (!strings.Contains(got, direct) || !strings.Contains(got, child) || strings.Contains(got, nested)) {
				t.Errorf("%s, %s: the direct content answered = %v, want %v: %s", tt.mode, name, answered, tt.summary, got)
			}
			if !answered {
				continue
			}
			// The name of the nested subsystem goes into the next call as it is.
			if got, answered = answerOf(t, session, s[1], map[string]any{"kind": s[2], "object_type": s[3], s[4]: child}); !answered || !strings.Contains(got, nested) {
				t.Errorf("%s, %s: the nested subsystem is not read by its name: %s", tt.mode, name, got)
			}
		}
	}
}
