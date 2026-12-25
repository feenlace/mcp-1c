package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// queryPosition is the line and the column of part in text, both from zero and
// the column in characters, the way 1C counts them in a query error.
func queryPosition(t *testing.T, text, part string) [2]int {
	t.Helper()
	before, _, found := strings.Cut(text, part)
	if !found {
		t.Fatalf("%q is not in %q", part, text)
	}
	line := before[strings.LastIndex(before, "\n")+1:]
	return [2]int{strings.Count(before, "\n"), len([]rune(line))}
}

// TestQueryCommentAboveTheKeyword: 1C runs a query with comment lines above
// ВЫБРАТЬ, while the extension looks for the keyword in the first ten characters.
// The text it gets has to pass that check, hold the same comments and keep what
// follows the keyword in its place, because an error of 1C names a line and a column.
func TestQueryCommentAboveTheKeyword(t *testing.T) {
	tr := &queryReferenceTransport{status: 200, response: `{"columns":["П"],"rows":[["x"]],"total":1,"truncated":false}`}
	client := onec.NewClient("http://example.test", "", "")
	client.HTTPClient.Transport = tr
	handler := NewQueryHandler(client)
	// send returns the query text 1C received, or "" when the call was refused.
	send := func(query string) string {
		t.Helper()
		args, err := json.Marshal(map[string]any{"query": query})
		if err != nil {
			t.Fatal(err)
		}
		before := tr.calls
		res, err := handler(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "execute_query", Arguments: args}})
		if tr.calls == before {
			if text := failureText(t, res, err); !strings.Contains(text, queryNotSelectMsg) {
				t.Errorf("%q is refused for another reason:\n%s", query, text)
			}
			return ""
		}
		var body onec.QueryRequest
		if err := json.Unmarshal([]byte(tr.body), &body); err != nil {
			t.Fatal(err)
		}
		return body.Query
	}

	for _, query := range []string{
		"// Остатки\nВЫБРАТЬ 1 КАК Поле",
		"// Остатки\r\nВЫБРАТЬ 1 КАК Поле",
		"//Остатки\nвыбрать 1 КАК Поле",
		"// Остатки\nSELECT 1 КАК Поле",
		"// Остатки\n// по складам\n\n  // на дату\n    ВЫБРАТЬ\n        1 КАК Поле\n",
		"\n\n// Остатки\nВЫБРАТЬ 1 КАК Поле",
		"//\nВЫБРАТЬ(1) КАК Поле",
		"// ВЫБРАТЬ 2 КАК Поле2\nВЫБРАТЬ // строка\n 1 КАК Поле",
		"// Остатки\nВЫБРАТЬ\"а б\", 1 КАК Поле",
		"// Остатки\nВЫБРАТЬ\"1\" КАК Поле",
	} {
		got := send(query)
		if got == "" {
			t.Errorf("%q was refused", query)
			continue
		}
		if !extensionWouldAccept(got) {
			t.Errorf("the extension would answer 400 for %q", got)
		}
		if want := queryPosition(t, query, "1"); queryPosition(t, got, "1") != want {
			t.Errorf("%q: the text after the keyword moved from %v in %q", query, want, got)
		}
		// Nothing but the place of the keyword may change.
		if a, b := sortedLetters(got), sortedLetters(query); a != b {
			t.Errorf("%q became %q", query, got)
		}
	}

	for _, query := range []string{
		"// ВЫБРАТЬ 1",
		"// Остатки\nУДАЛИТЬ Справочник.Товары",
		"// ВЫБРАТЬ\nУДАЛИТЬ Справочник.Товары",
		"/ Остатки\nВЫБРАТЬ 1",
		// The first word only begins with the keyword: cutting it would change the query.
		"// Остатки\nВЫБРАТЬ1 КАК Поле",
		"// Остатки\nВЫБРАТЬ_1 КАК Поле",
		"// Остатки\nSELECT_field",
		"// Остатки\nSELECT1",
		"// Остатки\nSELECTED 1",
		"// Остатки\nВЫБРАТЬ1",
	} {
		if got := send(query); got != "" {
			t.Errorf("%q was sent as %q", query, got)
		}
	}

	// Without a comment the text goes out as before.
	for _, query := range []string{"ВЫБРАТЬ 1 // конец", "\n  ВЫБРАТЬ\n // поле\n 1\n"} {
		if got := send(query); got != strings.TrimSpace(query) {
			t.Errorf("%q was sent as %q", query, got)
		}
	}
}

// sortedLetters is the text without spaces and without the order of its characters.
func sortedLetters(s string) string {
	letters := strings.Split(strings.Join(strings.Fields(s), ""), "")
	slices.Sort(letters)
	return strings.Join(letters, "")
}
