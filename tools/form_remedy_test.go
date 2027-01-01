package tools

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A 404 under the form heading used to render as a bare «Object not found» with
// nothing to do about it. The remedy branches in renderStatusError covered the
// event log and the query and nothing else, so the one endpoint that answers 404
// for a whole CLASS of metadata answered it with no way forward.
//
// The class is real and is the customer's case: the extension resolves an object
// through a map of applied kinds, and no common kind is in it. The same file
// LISTS common forms in the metadata tree, so the model sees an object it cannot
// read, and the 404 said nothing about why.

// formStatusError builds the 404 the extension itself produces on this endpoint.
func formStatusError(code int) *onec.StatusError {
	return &onec.StatusError{
		StatusCode: code,
		BodyKind:   onec.BodyKindExtension,
		Detail:     "Object not found",
	}
}

// TestFormRemedy_AppearsOnlyOnAFormNotFound covers where the remedy fires and,
// just as much, where it must not. A remedy attached to the wrong refusal is
// worse than none: it asserts a cause the answer cannot support.
func TestFormRemedy_AppearsOnlyOnAFormNotFound(t *testing.T) {
	marker := remedyFormNotFoundMarker()

	body := renderFailure(headingForm, formStatusError(404))
	if !strings.Contains(body, marker) {
		t.Errorf("a 404 under the form heading carries no remedy:\n%s", body)
	}

	// NEGATIVE CONTROLS. Each is a refusal the remedy would be false about.
	for _, tc := range []struct {
		name    string
		heading string
		code    int
	}{
		{"the event log, whose 403 has its own two causes", headingEventLog, 403},
		{"a query rejection, which has its own remedy", headingQuery, 404},
		{"the metadata tree", headingMetadata, 404},
		{"a form endpoint answering 500, which is not a missing object", headingForm, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := renderFailure(tc.heading, formStatusError(tc.code))
			if strings.Contains(body, marker) {
				t.Errorf("the form remedy reached %s (status %d):\n%s", tc.name, tc.code, body)
			}
		})
	}
}

// checkNoFormChosen: the handler says neither that the object is missing nor that it has
// no forms, so the answer may name the second one only as something that happens.
func checkNoFormChosen(t *testing.T, body string) {
	t.Helper()
	const happens = "1С не смогла выбрать форму объекта. Такое бывает, если у объекта нет собственных форм."
	if !strings.Contains(body, happens) {
		t.Errorf("the answer does not say that no form was chosen:\n%s", body)
	}
	rest := strings.ReplaceAll(body, happens, "")
	for _, wrong := range []string{remedyFormNotFoundMarker(), "Объект найден", "исправлять не нужно", "Проверьте имя объекта", "форм у него", "форм этого объекта", "собственных форм", "формы этого объекта в выгрузке нет"} {
		if strings.Contains(rest, wrong) {
			t.Errorf("the answer claims %q:\n%s", wrong, body)
		}
	}
}

// TestFormRemedy_FormNotChosen: the same status also answers when the handler could not
// choose a form, and advice to check the name of the object is false there.
func TestFormRemedy_FormNotChosen(t *testing.T) {
	for _, tc := range []struct{ module, detail string }{
		{"../extension/src/HTTPServices/MCPService/Ext/Module.bsl", "Form not found"},
		{"../epf/source/MCPConnector/Forms/Main/Ext/Form/Module.bsl",
			"Form not found; configure --dump for forms available only in the source export"},
	} {
		source, err := os.ReadFile(filepath.FromSlash(tc.module))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(source), `ОтветОшибка(404, "`+tc.detail+`")`) {
			t.Errorf("%s no longer answers 404 with %q", tc.module, tc.detail)
		}
		se := formStatusError(404)
		se.Detail = tc.detail
		body := renderFailure(headingForm, se)
		checkNoFormChosen(t, body)
	}
}

// TestNewFormStructureHandler_FormNotChosenAnywhere: with a dump the answer has two
// parts, and neither may advise to check the name or to start with `--dump`. A dump that
// lost Form.xml still describes the form, so the answer names the file and not the form.
func TestNewFormStructureHandler_FormNotChosenAnywhere(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Form not found"}`))
	}))
	t.Cleanup(srv.Close)

	incomplete := t.TempDir()
	for name, content := range map[string]string{
		"Catalogs/Валюты.xml":                "<MetaDataObject><Catalog><ChildObjects><Form>ЯСписок</Form></ChildObjects></Catalog></MetaDataObject>",
		"Catalogs/Валюты/Forms/ЯСписок.xml":  "<MetaDataObject><Form><Properties><Name>ЯСписок</Name></Properties></Form></MetaDataObject>",
		"Catalogs/Валюты/Forms/ЯСписок/note": "",
	} {
		path := filepath.Join(incomplete, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, dumpDir := range map[string]string{"no forms in the dump": t.TempDir(), "Form.xml is missing": incomplete} {
		t.Run(name, func(t *testing.T) {
			result, err := callFormHandler(t, srv.URL, dumpDir, "Catalog", "Валюты", "")
			text := failureText(t, result, err)
			checkNoFormChosen(t, text)
			for _, want := range []string{"В выгрузке не найден файл Form.xml для формы этого объекта", "`not_found`", "проверьте полноту выгрузки"} {
				if !strings.Contains(text, want) {
					t.Errorf("the answer does not say %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, "при запуске с флагом `--dump`") {
				t.Errorf("the answer advises the dump the server already has:\n%s", text)
			}
		})
	}

	// A dump that lost Form.xml may still describe the form, so no answer says it has none.
	if text := dumpLegReasonText[dumpReasonNotFound]; !strings.Contains(text, "не найден файл Form.xml") {
		t.Errorf("the reason does not name the missing file: %s", text)
	}

	// Every other combination keeps the text of its reason.
	missing := formStatusError(404)
	missing.Detail = formMissingDetail
	for reason, reasonText := range dumpLegReasonText {
		for _, se := range []*onec.StatusError{missing, formStatusError(404)} {
			if se == missing && reason == dumpReasonNotFound {
				continue
			}
			body := renderFailure(headingForm, withDumpLegReason(se, reason, ""))
			if !strings.Contains(body, fmt.Sprintf(lineDumpLegReason, reason.code(), reasonText)) {
				t.Errorf("%q with %s lost the text of the reason:\n%s", se.Detail, reason.code(), body)
			}
			if se == missing && strings.Contains(body, "при запуске с флагом `--dump`") {
				t.Errorf("%s: the answer advises the dump the server already has:\n%s", reason.code(), body)
			}
		}
	}
}

func TestOfflineFormStructure_ConfirmsObjectWithoutOwnForms(t *testing.T) {
	const catalog = `<MetaDataObject><Catalog><Properties><Name>Склады</Name></Properties>`
	const end = `</Catalog></MetaDataObject>`
	for _, tc := range []struct {
		name, objectXML, formPath string
		want                      dumpLegReason
	}{
		{"confirmed", catalog + `<ChildObjects/>` + end, "", dumpReasonNoOwnForms},
		{"missing object", "", "", dumpReasonNotFound},
		{"missing declarations", catalog + end, "", dumpReasonNotFound},
		{"broken object XML", catalog + `<ChildObjects/>`, "", dumpReasonNotFound},
		{"nested object name", strings.Replace(catalog, "</Name>", "<Extra/></Name>", 1) + `<ChildObjects/>` + end, "", dumpReasonNotFound},
		{"nested default form", strings.Replace(catalog, "</Properties>", "<DefaultListForm><Extra/></DefaultListForm></Properties>", 1) + `<ChildObjects/>` + end, "", dumpReasonNotFound},
		{"unknown belonging", strings.Replace(catalog, "</Properties>", "<ObjectBelonging>Unknown</ObjectBelonging></Properties>", 1) + `<ChildObjects/>` + end, "", dumpReasonNotFound},
		{"wrong object identity", strings.Replace(catalog, "Склады", "Другой", 1) + `<ChildObjects/>` + end, "", dumpReasonNotFound},
		{"missing declared form", catalog + `<ChildObjects><Form>ФормаСписка</Form></ChildObjects>` + end, "", dumpReasonNotFound},
		{"missing default form", strings.Replace(catalog, `</Properties>`, `<DefaultListForm>Catalog.Склады.Form.ФормаСписка</DefaultListForm></Properties>`, 1) + `<ChildObjects/>` + end, "", dumpReasonNotFound},
		{"form descriptor only", catalog + `<ChildObjects/>` + end, "ФормаСписка.xml", dumpReasonNotFound},
		{"binary form", catalog + `<ChildObjects/>` + end, "ФормаСписка/Ext/Form.bin", dumpReasonBinaryForm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.objectXML != "" {
				dumpWrite(t, root, tc.objectXML, "Catalogs", "Склады.xml")
			}
			if tc.formPath != "" {
				dumpWrite(t, root, "fixture", "Catalogs", "Склады", "Forms", filepath.FromSlash(tc.formPath))
			}
			handler := NewOfflineFormStructureHandler(root)
			result, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
				Name:      "get_form_structure",
				Arguments: []byte(`{"object_type":"Catalog","object_name":"склады"}`),
			}})
			text := failureText(t, result, err)
			mustContain(t, text, "`"+tc.want.code()+"`", tc.want.explanation(""))
		})
	}
}

// TestFormRemedy_NamesNoToolRegisteredInThisEdition is a guard on the text, and
// the reason is not style.
//
// This package is VENDORED by a build that registers a different set of tools.
// There, advice naming a tool of this edition names something the caller does
// not have, and the machinery that rewrites such sentences works from a
// hand-written table of whole phrases; a sentence nobody added to that table
// travels through unchanged. So the safe remedy is one that names no tool at
// all, and this is where that is enforced, in the repository the sentence is
// written in.
func TestFormRemedy_NamesNoToolRegisteredInThisEdition(t *testing.T) {
	remedy := remedyFormNotFound + remedyFormNotChosen + remedyFormOnlyInDump + lineNoFormFileInDump

	names := make([]string, 0, len(shippedToolDefs()))
	for _, tool := range shippedToolDefs() {
		names = append(names, tool.Name)
	}
	if len(names) == 0 {
		t.Fatal("control failed: no tool names were collected, so this guard checks nothing")
	}
	t.Logf("checked against %d registered tool names: %v", len(names), names)

	for _, name := range names {
		if strings.Contains(remedy, name) {
			t.Errorf("the form remedy names the tool %q. Advice that names a tool of this "+
				"edition is wrong wherever this package is vendored into an edition that "+
				"does not register it:\n%s", name, remedy)
		}
	}

	// POSITIVE CONTROL over the guard itself: the same scan run against a
	// sentence that DOES name a tool has to fire, or the zero above is measuring
	// a scan that cannot see anything.
	planted := remedy + "\nВызовите get_form_structure ещё раз.\n"
	fired := false
	for _, name := range names {
		if strings.Contains(planted, name) {
			fired = true
		}
	}
	if !fired {
		t.Fatal("control failed: the scan did not find a tool name in a sentence that " +
			"carries one, so the check above proves nothing")
	}
}

// TestFormRemedy_CarriesNoDash scans per codepoint, with the control the house
// rule needs: a no-dash scanner once ate the dashes out of its own control class
// and reported zero on a file full of them.
func TestFormRemedy_CarriesNoDash(t *testing.T) {
	dashes := []rune{'\u2014', '\u2013', '\u2012', '\u2015', '\u2212'}

	seen := false
	for _, r := range "форма \u2014 не найдена" {
		for _, d := range dashes {
			if r == d {
				seen = true
			}
		}
	}
	if !seen {
		t.Fatal("control failed: the per-codepoint scan did not see U+2014 in a string that carries it")
	}

	// EVERY new customer-facing string, not only the remedy. The rendered
	// section is included as RENDERED OUTPUT rather than as literals, because
	// its wording lives in format strings that no constant names, and a scan
	// over constants alone would be blind to exactly those.
	texts := map[string]string{
		"remedyFormNotFound":   remedyFormNotFound,
		"remedyFormNotChosen":  remedyFormNotChosen,
		"remedyFormOnlyInDump": remedyFormOnlyInDump,
		"lineNoFormFileInDump": lineNoFormFileInDump,
		"lineDumpLegReason":    lineDumpLegReason,
		"tool description":     FormStructureTool().Description,
		"rendered dynamic list section": formatFormStructure(
			&onec.FormStructure{Name: "Ф"},
			[]dump.FormDynamicList{
				{Name: "Список", ManualQuery: true, MainTable: "Catalog.Валюты"},
				{Name: "Второй", ManualQuery: false},
			}),
	}
	for name, reason := range dumpLegReasonText {
		texts[fmt.Sprintf("dumpLegReasonText[%d]", name)] = reason
	}
	// POSITIVE CONTROL over the corpus being scanned: the rendered section really
	// is in it, so a clean result is about the text and not about an empty map.
	if !strings.Contains(texts["rendered dynamic list section"], "Динамические списки") {
		t.Fatal("control failed: the rendered section is not in the scanned set")
	}
	for name, text := range texts {
		for i, r := range text {
			for _, d := range dashes {
				if r == d {
					t.Errorf("%s carries %q at byte %d:\n%s", name, d, i, text)
				}
			}
		}
	}
}

// TestDumpLegReasonsAreAClosedSet pins the vocabulary the dump leg may report.
//
// It is closed on purpose: an open string field would carry whatever the lower
// layer's message happened to say, and those messages are exactly what must not
// travel, because one of them used to be built around the absolute path it
// failed on.
func TestDumpLegReasonsAreAClosedSet(t *testing.T) {
	want := map[dumpLegReason]string{
		dumpReasonUnknownType:         "unknown_type",
		dumpReasonNotFound:            "not_found",
		dumpReasonNotRegular:          "not_regular",
		dumpReasonUnreadable:          "unreadable",
		dumpReasonTraversalRefused:    "traversal_refused",
		dumpReasonTooLarge:            "too_large",
		dumpReasonExtensionUnresolved: "extension_unresolved",
		dumpReasonBinaryForm:          "binary_form",
		dumpReasonNoOwnForms:          "no_own_forms",
	}
	if len(dumpLegReasonText) != len(want) {
		t.Fatalf("the reason set holds %d values, want %d. It is closed by design: "+
			"%v", len(dumpLegReasonText), len(want), dumpLegReasonText)
	}
	for reason, code := range want {
		if reason.code() != code {
			t.Errorf("reason %d has code %q, want %q", reason, reason.code(), code)
		}
		if strings.TrimSpace(dumpLegReasonText[reason]) == "" {
			t.Errorf("reason %q has no text for the reader", code)
		}
	}
	// A value outside the set has no code and no text, so a sixth reason cannot
	// be smuggled in as an empty string.
	var outside dumpLegReason = 99
	if outside.code() != "" || dumpLegReasonText[outside] != "" {
		t.Errorf("a value outside the set answered code %q text %q",
			outside.code(), dumpLegReasonText[outside])
	}
}

// TestClassifyDumpLegFailure_MapsEveryCause drives the classifier from the
// SENTINELS the dump package exports, not from message text. Text is what must
// not be trusted here: it is the channel the absolute path used to travel on.
func TestClassifyDumpLegFailure_MapsEveryCause(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want dumpLegReason
	}{
		{"unknown object type", fmt.Errorf("wrapped: %w", dump.ErrFormUnknownObjectType), dumpReasonUnknownType},
		{"extension source unresolved", fmt.Errorf("wrapped: %w", dump.ErrFormExtensionUnresolved), dumpReasonExtensionUnresolved},
		{"name guard", fmt.Errorf("wrapped: %w", dump.ErrFormObjectNameRejected), dumpReasonTraversalRefused},
		{"forms directory unreadable", fmt.Errorf("wrapped: %w", dump.ErrFormsDirUnreadable), dumpReasonUnreadable},
		{"form file is not regular", fmt.Errorf("wrapped: %w", dump.ErrFormXMLNotRegular), dumpReasonNotRegular},
		// NOT dumpReasonUnreadable, which is where it used to land. That code's
		// text advises checking permissions on the dump directory and the
		// completeness of the dump, and an over-size file is present, permitted
		// and complete: the advice was wrong on every clause.
		{"form file over the read limit", fmt.Errorf("wrapped: %w", dump.ErrFormXMLTooLarge), dumpReasonTooLarge},
		// A name the guard refuses before any filesystem access, whatever made it
		// refuse. It is the same sentinel and the same code for all three ways in,
		// which is why that code's text names all three.
		{"a name carrying a NUL", fmt.Errorf("wrapped: %w", dump.ErrFormObjectNameRejected), dumpReasonTraversalRefused},
		{"form not present in the dump", &formNotInDumpError{requested: "Ф", available: "А, Б"}, dumpReasonNotFound},
		{"object without own forms", errNoOwnFormsInDump, dumpReasonNoOwnForms},
		{"anything else", errors.New("что то ещё"), dumpReasonUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyDumpLegFailure(tc.err); got != tc.want {
				t.Errorf("classified as %q, want %q", got.code(), tc.want.code())
			}
		})
	}
}

// TestFormFailure_CarriesTheReasonCodeAndNotTheLowerText is the pair the typed
// field exists for: the CLASS of the dump failure reaches the answer, and the
// message the lower layer built does not.
func TestFormFailure_CarriesTheReasonCodeAndNotTheLowerText(t *testing.T) {
	const secret = "/Users/кто-то/тайный/каталог/выгрузки"
	lower := fmt.Errorf("parsing form XML %q: %w", secret, dump.ErrFormXMLNotRegular)

	// POSITIVE CONTROL: the lower error really does carry the path, so the
	// absence below is the boundary working and not an empty error.
	if !strings.Contains(lower.Error(), secret) {
		t.Fatal("control failed: the planted lower-layer error carries no path to leak")
	}

	err := fmt.Errorf("fetching form structure from 1C: %w", formStatusError(404))
	body := renderFailure(headingForm, withDumpLegReason(err, classifyDumpLegFailure(lower), ""))

	if strings.Contains(body, secret) {
		t.Errorf("the absolute path from the dump leg reached the answer:\n%s", body)
	}
	if !strings.Contains(body, dumpReasonNotRegular.code()) {
		t.Errorf("the answer does not carry the reason code %q:\n%s", dumpReasonNotRegular.code(), body)
	}
}

// TestFormFailure_HasNoAbsolutePathFromTheDumpLeg is the end-to-end half, driven
// through the handler rather than the renderer, because the wrap that carried
// the path was in the handler's own call chain.
func TestFormFailure_HasNoAbsolutePathFromTheDumpLeg(t *testing.T) {
	srv := formHTTPServer(t, "ФормаСписка", "Список")
	dumpDir := t.TempDir()

	// A form_name the object does not have is the one dump failure that is
	// fatal, so it renders through the failure path with both legs' facts.
	writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "ФормаСписка", listsOnlyFormXML)

	// The refusal reaches the caller as a result carrying IsError rather than as
	// a protocol error, so it is read the way the package's other failure tests
	// read it.
	result, err := callFormHandler(t, srv.URL, dumpDir, "Catalog", "Валюты", "НетТакойФормы")
	text := failureText(t, result, err)

	// POSITIVE CONTROL over the case itself: this really is the refusal, and it
	// really did enumerate the object's forms, so the path check below is being
	// run against the answer it is about.
	if !strings.Contains(text, "ФормаСписка") {
		t.Fatalf("control failed: this is not the unknown-form refusal:\n%s", text)
	}
	if strings.Contains(text, dumpDir) {
		t.Errorf("the failure carries the absolute dump path %q:\n%s", dumpDir, text)
	}

	// POSITIVE CONTROL over the detector: it does see the path when one is there.
	if !strings.Contains(fmt.Sprintf("прочитан %s/Ext/Form.xml", dumpDir), dumpDir) {
		t.Fatal("control failed: the detector cannot see the dump path in a string built " +
			"around it, so the assertion above proves nothing")
	}
}

// TestNewFormStructureHandler_DumpFailureReasonReachesTheAnswer covers the
// OTHER half of the reason-reaches-the-reader fix. The both-legs-failed path
// already carries the classified reason into the render (lineDumpLegReason,
// pinned by TestFormFailure_CarriesTheReasonCodeAndNotTheLowerText); this is
// the case where the 1C leg ANSWERS and only the dump leg fails, which used to
// fall back to the generic formDumpUnreadableNote regardless of cause.
//
// too_large is the sharpest case to prove it with: that reason's OWN text
// says explicitly that permissions and dump completeness are not the cause
// ("Права и полнота выгрузки тут ни при чём, файл на месте и доступен"),
// which is the exact opposite of the generic note's advice to check the
// `--dump` path and the completeness of the dump. A caller reading the
// generic note here is sent to check something the accurate reason already
// rules out.
func TestNewFormStructureHandler_DumpFailureReasonReachesTheAnswer(t *testing.T) {
	srv := formHTTPServer(t, "ФормаСписка", "Список валют")
	dumpDir := t.TempDir()

	writeOversizedDumpForm(t, dumpDir, "Catalogs", "Валюты", "ФормаСписка")

	result, err := callFormHandler(t, srv.URL, dumpDir, "Catalog", "Валюты", "")
	if err != nil {
		t.Fatalf("unexpected protocol error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected a normal result (the 1C leg answered), got an error result: %v",
			result.Content)
	}
	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, not text", result.Content[0])
	}
	text := tc.Text

	// POSITIVE CONTROL: this really is the too_large case and not some other
	// dump failure the fixture accidentally exercises.
	if !strings.Contains(text, dumpReasonTooLarge.code()) {
		t.Fatalf("control failed: the answer does not carry the too_large code at all:\n%s", text)
	}

	const accurateClause = "Права и полнота выгрузки тут ни при чём"
	if !strings.Contains(text, accurateClause) {
		t.Errorf("the answer does not carry the accurate too_large reason "+
			"(%q); the precise cause is not reaching the customer:\n%s", accurateClause, text)
	}
	const wrongAdvice = "Проверьте путь, указанный в `--dump`, и полноту выгрузки конфигурации"
	if strings.Contains(text, wrongAdvice) {
		t.Errorf("the answer still carries the generic path/completeness advice, which the "+
			"too_large reason text explicitly contradicts:\n%s", text)
	}
}

func writeOversizedDumpForm(t *testing.T, dir, kind, object, name string) {
	t.Helper()
	writeDumpForm(t, dir, kind, object, name, "<Form/>")
	path := filepath.Join(dir, kind, object, "Forms", name, "Ext", "Form.xml")
	if err := os.Truncate(path, (128<<20)+1); err != nil {
		t.Fatal(err)
	}
}

// TestDumpReasonTraversalRefusedNamesOnlyReachableCauses pins that the text
// does not offer a cause the caller of THIS tool can never trigger.
//
// dumpReasonTraversalRefused classifies dump.ErrFormObjectNameRejected, which
// the dump package returns for three reasons at ITS level: an empty name, a
// NUL byte, or path-traversal characters. But NewFormStructureHandler rejects
// an empty object_name itself, before formFromDump - the only caller of
// dump.FindFormFiles - is ever reached, so the "empty" cause can never be why
// a caller of this tool sees this text.
func TestDumpReasonTraversalRefusedNamesOnlyReachableCauses(t *testing.T) {
	text := dumpLegReasonText[dumpReasonTraversalRefused]

	// "пустое" and NOT the shorter "пуст": "недопустимый" (a word this text is
	// expected to carry, for the invalid-character cause) contains "пуст" as a
	// bare substring, which made an earlier draft of this scan fire on the
	// text this fix produces. Caught by running this test BEFORE trusting it.
	const emptyClaim = "пустое"

	// POSITIVE CONTROL over the scan: it fires on a sentence that does claim
	// emptiness, so the assertion below is not a check that cannot fail.
	planted := text + " оно пустое."
	if !strings.Contains(planted, emptyClaim) {
		t.Fatal("control failed: the substring scan does not find the emptiness claim in a " +
			"sentence that carries it, so the assertion below proves nothing")
	}
	// NEGATIVE CONTROL: "недопустимый", which the text legitimately carries for
	// the invalid-character cause, must NOT itself trip the scan.
	if strings.Contains("недопустимый", emptyClaim) {
		t.Fatal("control failed: the marker matches inside \"недопустимый\", so the assertion " +
			"below would false-positive on the text's own invalid-character clause")
	}
	if strings.Contains(text, emptyClaim) {
		t.Errorf("dumpReasonTraversalRefused's text still claims the name can be empty, "+
			"which is unreachable through this tool: %q", text)
	}

	// GROUNDING: drive the actual handler with a configured dump directory and
	// an empty object_name, and confirm the top-level guard fires - not the
	// dump-leg classification this text belongs to. The table in
	// TestToolWiring_OperationalSitesAreToolResults already pins the message
	// for dumpDir=="", which fires the same unconditional check; this covers
	// the dumpDir!="" configuration the traversal_refused text is about.
	srv := formHTTPServer(t, "ФормаСписка", "Список валют")
	dumpDir := t.TempDir()
	writeDumpForm(t, dumpDir, "Catalogs", "Валюты", "ФормаСписка", listsOnlyFormXML)

	result, err := callFormHandler(t, srv.URL, dumpDir, "Catalog", "", "")
	got := failureText(t, result, err)

	if !strings.Contains(got, "Укажите вид объекта в object_type и имя в object_name.") {
		t.Errorf("an empty object_name with a configured dump did not hit the top-level "+
			"guard, so the unreachability claim above does not hold:\n%s", got)
	}
	if strings.Contains(got, dumpReasonTraversalRefused.code()) {
		t.Errorf("an empty object_name reached the dump-leg classification and produced "+
			"traversal_refused, contradicting the unreachability this fix relies on:\n%s", got)
	}
}

// remedyFormNotFoundMarker is the first line of the remedy, used to detect it
// without pinning the whole text.
func remedyFormNotFoundMarker() string {
	first, _, _ := strings.Cut(remedyFormNotFound, "\n")
	if strings.TrimSpace(first) == "" {
		panic("remedyFormNotFound has no first line to match on")
	}
	return first
}

func TestFormRemedy_PairedEPFWithLocalXML(t *testing.T) {
	for _, tc := range []struct {
		code         int
		detail, want string
	}{
		{404, "Form not found; configure --dump for forms available only in the source export", "1С не смогла выбрать форму объекта."},
		{404, "Object not found", "object_name"},
		{503, "metadata source unavailable; check current user rights and platform support", "check current user rights"},
		{408, "execution deadline expired; nothing dispatched", remedyEPF},
	} {
		status := formStatusError(tc.code)
		status.Source, status.Detail = onec.BaseEPF, tc.detail
		note := formServiceCallFailedNote(onec.BaseEPF, status)
		if !strings.Contains(note, tc.detail) || !strings.Contains(note, tc.want) ||
			strings.Contains(note, remedyEPF) != (tc.want == remedyEPF) || strings.Count(note, "\n") != 1 {
			t.Errorf("unexpected advice for %d: %s", tc.code, note)
		}
		if tc.code == 503 {
			const advice = "Метаданные недоступны. Проверьте права текущего пользователя и поддержку этой операции платформой."
			if strings.Contains(note, advice) {
				t.Errorf("short EPF message repeats the advice: %s", note)
			}
			status.Endpoint = "/form/Document/" + url.PathEscape("ЗаявкаНаОформлениеВозвратаТоваровПоставщику")
			status.Base = "epf://local"
			note = formServiceCallFailedNote(onec.BaseEPF, status)
			if strings.Contains(note, tc.detail) || !strings.Contains(note, "503") || !strings.Contains(note, advice) ||
				strings.Contains(note, remedyEPF) || strings.Count(note, "\n") != 1 {
				t.Errorf("shortened EPF message lost its explanation: %s", note)
			}
		}
	}
}

func TestOfflineFormStructure_AbsenceNeedsCompleteObject(t *testing.T) {
	const catalog = `<MetaDataObject><Catalog><Properties><Name>Склады</Name>`
	const end = `</Properties><ChildObjects/></Catalog></MetaDataObject>`
	for _, tc := range []struct {
		name, belonging           string
		extension, alternateForms bool
		want                      dumpLegReason
	}{
		{"standalone adopted extension", "Adopted", true, false, dumpReasonNotFound},
		{"standalone extension without belonging", "", true, false, dumpReasonNotFound},
		{"own object in extension", "Own", true, false, dumpReasonNoOwnForms},
		{"adopted without manifest", "Adopted", false, false, dumpReasonNotFound},
		{"descriptor in alternate catalog folder", "", false, true, dumpReasonNotFound},
		{"uncontradicted legacy object", "", false, false, dumpReasonNoOwnForms},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.extension {
				dumpWrite(t, root, `<MetaDataObject><Configuration><Properties><ObjectBelonging>Adopted</ObjectBelonging><Name>Extension</Name></Properties></Configuration></MetaDataObject>`, "Configuration.xml")
			}
			belonging := ""
			if tc.belonging != "" {
				belonging = "<ObjectBelonging>" + tc.belonging + "</ObjectBelonging>"
			}
			dumpWrite(t, root, catalog+belonging+end, "Catalog", "Склады", "Ext", "Склады.xml")
			if tc.alternateForms {
				dumpWrite(t, root, "fixture", "Catalogs", "склады", "Forms", "ФормаСписка.xml")
			}
			handler := NewOfflineFormStructureHandler(root)
			result, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
				Name: "get_form_structure", Arguments: []byte(`{"object_type":"Catalog","object_name":"Склады"}`),
			}})
			mustContain(t, failureText(t, result, err), "`"+tc.want.code()+"`")
		})
	}
}
