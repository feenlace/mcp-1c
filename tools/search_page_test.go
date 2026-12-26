package tools

import (
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
)

func TestSearchCodePage113(t *testing.T) {
	dir := t.TempDir()
	mkBSL(t, dir, "Documents/Alpha/Ext/ManagerModule.bsl", strings.Repeat("Needle113\n", 310))
	const zulu = "Documents/Zulu/Ext/ManagerModule.bsl"
	mkBSL(t, dir, zulu, strings.Repeat("Needle113\n", 310))
	eachIndexAndMode(t, dir, func(t *testing.T, idx *dump.Index, mode string) {
		if mode == "smart" {
			return
		}
		args := map[string]any{"query": "Needle113", "mode": mode, "limit": 500}
		first := searchCodeText(t, idx, args)
		if !strings.Contains(first, "offset=500") || strings.Contains(first, "увеличьте limit") {
			t.Error("first page lacks actionable next offset")
		}
		args["offset"] = 500
		second := searchCodeText(t, idx, args)
		if !strings.Contains(second, "(строка 191)") || strings.Contains(second, "(строка 190)") || searchRenderedMatches(second) != 120 {
			t.Error("second page must contain Zulu lines 191–310")
		}
		args["path"] = zulu
		args["offset"] = 0
		limited := searchCodeText(t, idx, args)
		if !strings.Contains(limited, "строк с совпадениями: 310") || searchRenderedMatches(limited) != 310 || strings.Contains(limited, "Documents/Alpha") {
			t.Error("path must filter before the limit and total")
		}
	})
}

func TestSearchCodePage113LongFile(t *testing.T) {
	dir := t.TempDir()
	const rel = "Documents/Single/Ext/ManagerModule.bsl"
	mkBSL(t, dir, rel, strings.Repeat("Needle113\n", 1782))
	idx := openSearchIndex(t, dir)
	heading := regexp.MustCompile("(?m)^### .* \\(строка (\\d+)\\)$")
	read := func(body string) []int {
		var got []int
		for _, m := range heading.FindAllStringSubmatch(body, -1) {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, n)
		}
		return got
	}
	for _, mode := range []string{"exact", "regex"} {
		args := map[string]any{"query": "Needle113", "mode": mode, "limit": 500}
		var all []int
		for _, offset := range []int{0, 500, 1000, 1500} {
			args["offset"] = offset
			body := searchCodeText(t, idx, args)
			nums := read(body)
			if offset == 500 && searchCodeText(t, idx, args) != body {
				t.Error("middle page changed")
			}
			if !strings.Contains(body, "строк с совпадениями: 1782") || len(nums) != min(500, 1782-offset) {
				t.Fatalf("%s offset %d: unexpected total or rows %d", mode, offset, len(nums))
			}
			if offset < 1500 && !strings.Contains(body, fmt.Sprintf("offset=%d", offset+500)) {
				t.Error("missing next offset")
			}
			if offset == 1500 && strings.Contains(body, "Повторите тот же поиск") {
				t.Error("last page offers continuation")
			}
			all = append(all, nums...)
		}
		want := make([]int, 1782)
		for i := range want {
			want[i] = i + 1
		}
		if !slices.Equal(all, want) {
			t.Fatalf("%s concatenated page order differs", mode)
		}
		args["path"] = rel
		args["offset"] = 500
		if got := read(searchCodeText(t, idx, args)); !slices.Equal(got, want[500:1000]) {
			t.Error("filtered page differs")
		}
		for _, offset := range []int{1782, 2000, math.MaxInt} {
			args["offset"] = offset
			body := searchCodeText(t, idx, args)
			if searchRenderedMatches(body) != 0 || !strings.Contains(body, "результатов больше нет") || strings.Contains(body, "Ничего не найдено") {
				t.Errorf("exhausted offset %d gives wrong response", offset)
			}
		}
		args["offset"] = 1282
		if body := searchCodeText(t, idx, args); searchRenderedMatches(body) != 500 || strings.Contains(body, "Повторите тот же поиск") {
			t.Error("full last page offers continuation")
		}
		args["offset"] = 0
		for _, limit := range []int{0, 1, 1000} {
			args["limit"] = limit
			if got := searchRenderedMatches(searchCodeText(t, idx, args)); got != clampLimit(limit, 50, 500) {
				t.Errorf("limit %d: %d", limit, got)
			}
		}
	}
}

func TestSearchCodePage113IncompleteAndRecovery(t *testing.T) {
	dir := t.TempDir()
	a, b := "Documents/A/Ext/ManagerModule.bsl", "Documents/A/Ext/ObjectModule.bsl"
	mkBSL(t, dir, a, "Needle\nNeedle")
	mkBSL(t, dir, b, "Needle\nNeedle")
	idx := openSearchIndex(t, dir)
	if err := os.Remove(filepath.Join(dir, b)); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"query": "Needle", "mode": "exact", "path": "Documents/A/", "limit": 1, "offset": 1}
	body := searchCodeText(t, idx, args)
	if !strings.Contains(body, "непросмотренных модулей 1") || !strings.Contains(body, "только к прочитанным модулям") || !strings.Contains(body, "reload_dump") || searchRenderedMatches(body) != 1 {
		t.Fatal("missing bounded partial result")
	}
	args["query"] = "Missing"
	body = searchCodeText(t, idx, args)
	if !strings.Contains(body, "В прочитанных модулях совпадений нет") || strings.Contains(body, "Ничего не найдено") {
		t.Fatal("partial zero claims no matches")
	}
	mkBSL(t, dir, b, "Needle\nNeedle")
	if _, err := idx.Reload(); err != nil {
		t.Fatal(err)
	}
	args["query"] = "Needle"
	args["offset"] = 0
	args["limit"] = 500
	body = searchCodeText(t, idx, args)
	if searchRenderedMatches(body) != 4 || strings.Contains(body, "Просмотр неполный") {
		t.Fatal("reload did not recover the complete result set")
	}
}

func TestSearchCodePage113Errors(t *testing.T) {
	idx := openSearchIndex(t, t.TempDir())
	h := NewSearchCodeHandler(idx)
	for _, tc := range []struct {
		raw, field string
		protocol   bool
	}{
		{`{"query":"x","mode":"exact","offset":9223372036854775808}`, "offset", true},
		{`{"query":"x","mode":"exact","offset":null}`, "offset", true},
		{`{"query":"x","mode":"exact","offset":-1}`, "offset", false},
		{`{"query":"x","mode":"exact","path":"../private.bsl"}`, "path", false},
		{`{"query":"x","mode":"exact","path":null}`, "path", true},
		{`{"query":"([","mode":"regex"}`, "regex", false},
	} {
		r, err := h(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(tc.raw)}})
		if tc.protocol {
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("expected protocol error for %s: %v", tc.field, err)
			}
		} else if err != nil || r == nil || !r.IsError || !strings.Contains(resultText(t, r), tc.field) || strings.Contains(resultText(t, r), "private.bsl") {
			t.Fatalf("expected field diagnostic %s", tc.field)
		}
	}
	if body := searchCodeText(t, idx, map[string]any{"query": "x", "mode": "exact", "offset": 0}); !strings.Contains(body, "Индекс пуст") {
		t.Fatal("valid query failed after errors")
	}
}

func TestSearchCodePage113SmartLimitAndRetirement(t *testing.T) {
	matches := []dump.Match{{Module: "M", Line: 1, Context: "Needle"}}
	for _, tc := range []struct{ total, unreadable int }{{501, 0}, {501, 1}, {2, 1}} {
		st := dump.SearchStats{Total: tc.total, Unreadable: tc.unreadable, Unit: dump.SearchUnitModules}
		body := formatSearchResultWithPaths(matches, st, "Needle", dump.SearchModeSmart, nil, nil, &searchPageOutput{limit: 500})
		if strings.Contains(body, "увеличьте limit") || strings.Contains(body, "offset=") || (tc.unreadable > 0) != strings.Contains(body, "reload_dump") || (tc.total > 1+tc.unreadable) != strings.Contains(body, "Уточните запрос или фильтры") {
			t.Fatalf("wrong smart remedy total=%d unavailable=%d", tc.total, tc.unreadable)
		}
	}
	st := dump.SearchStats{Total: 2, Unit: dump.SearchUnitLines}
	body := formatSearchResultWithPaths(matches, st, "Needle", dump.SearchModeExact, nil, nil, &searchPageOutput{limit: 1, freshness: dump.SearchRetired})
	if !strings.Contains(body, "offset=0") || strings.Contains(body, "offset=1") {
		t.Fatal("retired generation recommends continuation")
	}
}

func TestExecuteSearchCodePreservesSelectionAndReportsIncomplete(t *testing.T) {
	dir := t.TempDir()
	const kept = "Documents/Alpha/Ext/ManagerModule.bsl"
	const lost = "Documents/Zulu/Ext/ManagerModule.bsl"
	mkBSL(t, dir, kept, "Needle\nNeedle")
	mkBSL(t, dir, lost, "Needle")
	idx := openSearchIndex(t, dir)
	if err := os.Remove(filepath.Join(dir, lost)); err != nil {
		t.Fatal(err)
	}
	result, err := ExecuteSearchCode(t.Context(), idx, json.RawMessage(`{"query":"Needle","mode":"exact","offset":1.0}`), SearchCodeOptions{
		DisplayQuery: func(string) string { return "Probe label" },
		DisplayMatch: func(string) MatchDisplay { return MatchDisplay{Prefix: "[Probe] ", DisplayName: "Visible module"} },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Incomplete || result.Stats.Unscanned != 1 || result.Stats.Unreadable != 0 ||
		result.Stats.Total != 2 || result.Shown != 1 || result.Mode != dump.SearchModeExact {
		t.Fatalf("unexpected selected result: %+v", result)
	}
	for _, want := range []string{"Probe label", "Visible module", "[Probe]", "(строка 2)", kept} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("missing %q in result", want)
		}
	}
	if strings.Contains(result.Text, lost) || strings.Contains(result.Text, "(строка 1)") {
		t.Fatal("presentation changed the selected page")
	}
}
