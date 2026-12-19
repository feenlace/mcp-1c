package dump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func methodTerms(t *testing.T, raw ...string) MethodTerms {
	t.Helper()
	terms, err := PrepareMethodTerms(raw)
	if err != nil {
		t.Fatal(err)
	}
	return terms
}

func TestMethodLexerBoundaries(t *testing.T) {
	tests := []struct {
		name, source string
		malformed    bool
		want         []string
	}{
		{"headers", "\ufeff&AtClient\r\n&Before(\"EndProcedure\") &After Async PrOcEdUrE Good(\r\n A=\"needle)\", // EndProcedure\r\n B=Foo(\"other\")) Export needle; other; EndProcedure Procedure Good() needle; EndProcedure", false, []string{"Good:2:4:2", "Good:4:4:1"}},
		{"ru", "#Область needle other\nАсинх ФУНКЦИЯ Тест()\nОбъект.КонецФункции();\nКонецФункцииИдентификатор=needle;\nВозврат other; КонецФункции\n#КонецОбласти", false, []string{"Тест:2:5:2"}},
		{"strings", "Procedure Good()\n a=\"https://needle/\"\"EndProcedure\n // other (ignored comment)\n |other\"; // Procedure Fake()\nEndProcedure", false, []string{"Good:1:5:2"}},
		{"comment and module", "needle; other;\nProcedure Only(needle=\"other\") Export\n // needle other\n Object.Function();\nEndProcedure // needle other\nneedle;other;", false, []string{"Only:2:5:0"}},
		{"conditional separate", "#If Client Then\nProcedure Name() needle; EndProcedure\n#Else\nProcedure Name() other; EndProcedure\n#EndIf", false, []string{"Name:2:2:1", "Name:4:4:1"}},
		{"conditional internal", "Procedure Name()\n#Если Клиент Тогда\nneedle;\n#ИначеЕсли Сервер Тогда\nother;\n#Иначе\n#Область needle other\n#КонецОбласти\n#КонецЕсли\nEndProcedure", false, []string{"Name:1:10:2"}},
		{"compact_else_crossing", "#If Client Then\nProcedure Wrong() needle;\n#Else//comment\nother; EndProcedure\n#EndIf", true, nil},
		{"compact_endif_crossing", "#If Client Then\nProcedure Wrong() needle;\n#EndIf//comment\nother; EndProcedure", true, nil},
		{"compact_ru_crossing", "#Если(Клиент) Тогда\nПроцедура Ошибка() needle;\n#Иначе//Комментарий\nother; КонецПроцедуры\n#КонецЕсли//Комментарий", true, nil},
		{"compact_en_independent", "#If(Client) Then\nProcedure First() needle; EndProcedure\n#Else//comment\nProcedure Second() other; EndProcedure\n#EndIf//comment\nProcedure Last() needle; other; EndProcedure", false, []string{"First:2:2:1", "Second:4:4:1", "Last:6:6:2"}},
		{"compact_ru_independent", "#Если(Клиент) Тогда\nПроцедура Первая() needle; КонецПроцедуры\n#Иначе//Комментарий\nФункция Вторая() other; КонецФункции\n#КонецЕсли//Комментарий", false, []string{"Первая:2:2:1", "Вторая:4:4:1"}},
		{"conditional crossing", "Procedure Good() needle; other; EndProcedure\n#If A Then\nProcedure Bad() needle;\n#Else\nother; EndProcedure\n#EndIf", true, []string{"Good:1:1:2"}},
		{"alternative signature", "#If A Then\nProcedure Bad()\n#Else\nProcedure Bad()\n#EndIf\nneedle;other;EndProcedure", true, nil},
		{"closing inside branch", "Procedure Bad()\n#If A Then\nneedle;other;EndProcedure\n#EndIf", true, nil},
		{"nested", "Procedure Bad() needle;\nProcedure Other() other; EndProcedure\nEndProcedure", true, nil},
		{"mismatch", "Procedure Bad() needle;other;EndFunction", true, nil},
		{"missing close", "Procedure Bad() needle;other;", true, nil},
		{"broken header", "Procedure Bad(needle; other;EndProcedure", true, nil},
		{"broken string", "Procedure Bad() \"needle\n other; EndProcedure", true, nil},
		{"unmatched conditional", "#EndIf\nProcedure Bad() needle;other;EndProcedure", true, nil},
		{"stray close", "EndProcedure\nProcedure Good() needle; other; EndProcedure", true, []string{"Good:2:2:2"}},
		{"nul encoding", "Procedure Good() needle;other;EndProcedure\n\x00", true, []string{"Good:1:1:2"}},
		{"bad encoding", "Procedure Good() needle;other;EndProcedure\n\xff", true, []string{"Good:1:1:2"}},
		{"long line", "Procedure Long()\n" + strings.Repeat(" ", 70000) + "needle;other;EndProcedure", false, []string{"Long:1:2:2"}},
		{"no methods", "needle; other; // Procedure Fake()\nObject.Procedure();", false, nil},
		{"annotation args", "&Annot(\"needle\", \"other\")\nProcedure Empty() EndProcedure", false, []string{"Empty:2:2:0"}},
		{"directives ignored", "Procedure Empty()\n#Region needle other\n#EndRegion\nEndProcedure", false, []string{"Empty:1:4:0"}},
	}
	terms := methodTerms(t, "needle", "other")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			malformed := scanMethods(context.Background(), tt.source, terms, func(m MethodMatch) {
				got = append(got, fmt.Sprintf("%s:%d:%d:%d", m.Name, m.StartLine, m.EndLine, m.Found()))
			})
			if malformed != tt.malformed || strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Fatalf("got %v malformed %v, want %v malformed %v", got, malformed, tt.want, tt.malformed)
			}
		})
	}
}

func TestMethodSearchRankingAndLimit(t *testing.T) {
	idx := (IndexOptions{}).newIndexState(t.TempDir(), t.TempDir())
	defer idx.cancel()
	idx.ready.Store(true)
	// Build a known inventory directly, with an independent late full match, >500 partials and >500 full matches.
	var partial strings.Builder
	for i := range 550 {
		fmt.Fprintf(&partial, "Procedure P%d() Alpha; EndProcedure\n", i)
	}
	partial.WriteString("Procedure Strong() Alpha; BETA; EndProcedure\n")
	idx.names = []string{"A", "Z", "B"}
	idx.noteCollapsedKeys(idx.names)
	idx.contentByName["A"] = cachedModule{content: partial.String()}
	idx.contentByName["B"] = cachedModule{content: "Procedure Tie() beta; gamma; EndProcedure"}
	idx.contentByName["Z"] = cachedModule{content: "Procedure Late() Alpha; beta; gamma; EndProcedure"}
	terms := methodTerms(t, "ALPHA", "beta", "Gamma", "alpha")
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	for _, workers := range []int{1, 2} {
		runtime.GOMAXPROCS(workers)
		r, err := idx.SearchMethods(context.Background(), terms, SearchParams{Limit: 1})
		if err != nil || r.Full != 1 || r.Partial != 552 || len(r.Matches) != 1 || r.Matches[0].Name != "Late" {
			t.Fatalf("full: %+v %v", r, err)
		}
	}
	idx.contentByName["Z"] = cachedModule{content: "Procedure Empty() EndProcedure"}
	r, err := idx.SearchMethods(context.Background(), terms, SearchParams{Limit: 2})
	if err != nil || r.Full != 0 || r.Partial != 552 || len(r.Matches) != 2 || r.Matches[0].Name != "Strong" || r.Matches[1].Name != "Tie" || strings.Join(terms.Missing(r.Matches[0]), ",") != "Gamma" || strings.Join(terms.Missing(r.Matches[1]), ",") != "ALPHA" {
		t.Fatalf("partial: %+v %v", r, err)
	}
	var full strings.Builder
	for i := range 550 {
		fmt.Fprintf(&full, "Procedure P%d() Alpha; beta; gamma; EndProcedure\n", i)
	}
	idx.contentByName["A"] = cachedModule{content: full.String()}
	for _, limit := range []int{0, 501} {
		r, err := idx.SearchMethods(context.Background(), terms, SearchParams{Limit: limit})
		want := 500
		if limit == 0 {
			want = 50
		}
		if err != nil || r.Full != 550 || r.Partial != 1 || len(r.Matches) != want || r.Matches[want-1].StartLine != want {
			t.Fatalf("limit=%d full=%d partial=%d len=%d err=%v", limit, r.Full, r.Partial, len(r.Matches), err)
		}
	}
	if len(idx.contentByName) != 3 {
		t.Fatal("cache was populated")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := idx.SearchMethods(ctx, terms, SearchParams{}); err == nil {
		t.Fatal("canceled search succeeded")
	}
	if r, err := idx.SearchMethods(context.Background(), terms, SearchParams{Limit: 1}); err != nil || r.Full != 550 || len(r.Matches) != 1 {
		t.Fatalf("retry after cancel: %+v %v", r, err)
	}
	if _, err := idx.SearchMethods(context.Background(), MethodTerms{}, SearchParams{}); err == nil {
		t.Fatal("invalid direct terms succeeded")
	}
}

func TestMethodSearchIncompleteInventory(t *testing.T) {
	idx := (IndexOptions{}).newIndexState(t.TempDir(), t.TempDir())
	defer idx.cancel()
	idx.ready.Store(true)
	idx.names = []string{"A", "A", "B", "C"}
	idx.noteCollapsedKeys(idx.names)
	idx.contentByName["A"] = cachedModule{content: "Procedure Partial() alpha; EndProcedure"}
	idx.contentByName["B"] = cachedModule{content: "Procedure Broken() alpha; beta;"}
	terms := methodTerms(t, "alpha", "beta")
	r, err := idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || !r.Incomplete() || r.Collapsed != 1 || r.Malformed != 1 || r.Unscanned != 1 || r.Partial != 1 || len(r.Matches) != 0 {
		t.Fatalf("incomplete: %+v %v", r, err)
	}
	idx.contentByName["A"] = cachedModule{content: "Procedure Confirmed() alpha; beta; EndProcedure"}
	r, err = idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || !r.Incomplete() || r.Full != 1 || len(r.Matches) != 1 || r.Matches[0].Name != "Confirmed" {
		t.Fatalf("incomplete full: %+v %v", r, err)
	}
	// A generation change after source capture cannot publish an old failure or paths.
	old := r.Selection
	source, _, _ := idx.cachedContent("C")
	idx.mu.Lock()
	idx.attachmentNotice = &attachmentNotice{}
	idx.mu.Unlock()
	idx.noteScanUnreadable("C", source)
	status, err := idx.MethodSearchFreshness(context.Background(), old)
	_, read := idx.methodContentForScan("A", old)
	if idx.refusedAsUnreadable("C") || err != nil || status != SearchRetired || read || len(idx.SearchResultPaths(old, []Match{{Module: "A"}})) != 0 {
		t.Fatal("retired selection was reused")
	}
}

func TestMethodSearchFileScan(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Module.bsl")
	if err := os.WriteFile(path, []byte("Procedure Known() alpha; beta; EndProcedure"), 0644); err != nil {
		t.Fatal(err)
	}
	idx := (IndexOptions{}).newIndexState(root, t.TempDir())
	defer idx.cancel()
	idx.ready.Store(true)
	idx.names = []string{"A"}
	idx.pathByName["A"] = path
	idx.noteCollapsedKeys(idx.names)
	terms := methodTerms(t, "alpha", "beta")
	r, err := idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || r.Full != 1 || len(idx.contentByName) != 0 {
		t.Fatalf("file: %+v %v", r, err)
	}
	stamp, ok := statStamp(path)
	if !ok {
		t.Fatal("missing fixture stamp")
	}
	idx.contentByName["A"] = cachedModule{content: "Procedure Known() alpha; beta; EndProcedure", stamp: stamp, fromFile: true, source: moduleFileSource{path: path}}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r, err = idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || r.Unscanned != 1 || len(r.Matches) != 0 {
		t.Fatalf("missing: %+v %v", r, err)
	}
	outside := filepath.Join(t.TempDir(), "Module.bsl")
	if err := os.WriteFile(outside, []byte("Procedure Known() alpha; beta; EndProcedure"), 0644); err != nil {
		t.Fatal(err)
	}
	// An equal size/time cannot make the escaped path eligible as a cache hit.
	if err := os.Chtimes(outside, time.UnixMilli(stamp.modTime), time.UnixMilli(stamp.modTime)); err != nil {
		t.Fatal(err)
	}
	if actual, ok := statStamp(outside); !ok || actual != stamp {
		t.Fatal("fixture did not preserve the file stamp")
	}
	if err := os.Symlink(outside, path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
	r, err = idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || r.Unscanned != 1 || r.Full != 0 {
		t.Fatalf("outside: %+v %v", r, err)
	}
}

func TestMethodSearchHeapBound(t *testing.T) {
	for _, limit := range []int{1, 50, 500} {
		var heap methodMatches
		for i := range 1000 {
			heap.keep(MethodMatch{Module: "m", Name: "P", StartLine: 1000 - i, mask: 1}, limit)
			if heap.Len() > limit {
				t.Fatalf("retained %d > %d", heap.Len(), limit)
			}
		}
		heap.keep(MethodMatch{Module: "z", Name: "Late", StartLine: 1, mask: 3}, limit)
		if heap.Len() != limit {
			t.Fatalf("heap length %d", heap.Len())
		}
		var full bool
		for _, m := range heap {
			full = full || m.Name == "Late"
		}
		if !full {
			t.Fatal("late full discarded")
		}
	}
}

func TestMethodSearchBuildAndFreshness(t *testing.T) {
	idx := (IndexOptions{}).newIndexState(t.TempDir(), t.TempDir())
	defer idx.cancel()
	terms := methodTerms(t, "alpha", "beta")
	if _, err := idx.SearchMethods(context.Background(), terms, SearchParams{}); err == nil || !strings.Contains(err.Error(), "building") {
		t.Fatalf("building: %v", err)
	}
	var failure error = errors.New("synthetic build failure")
	idx.buildErr.Store(&failure)
	if _, err := idx.SearchMethods(context.Background(), terms, SearchParams{}); err == nil || !strings.Contains(err.Error(), "synthetic build failure") {
		t.Fatalf("failed: %v", err)
	}
	idx.buildErr.Store(nil)
	idx.ready.Store(true)
	r, err := idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || !r.Selection.Empty() || len(r.Matches) != 0 {
		t.Fatalf("empty: %+v %v", r, err)
	}
	idx.refreshDone = make(chan struct{})
	idx.names = []string{"A"}
	idx.noteCollapsedKeys(idx.names)
	idx.contentByName["A"] = cachedModule{content: "Procedure P() alpha; EndProcedure"}
	r, err = idx.SearchMethods(context.Background(), terms, SearchParams{})
	if err != nil || r.Selection.Freshness() != SearchUnsigned || r.Partial != 1 {
		t.Fatalf("unsigned: %+v %v", r, err)
	}
	idx.attachmentNotice = &attachmentNotice{}
	for _, status := range []SearchFreshness{SearchRefreshing, SearchStale, SearchCurrent} {
		idx.attachmentNotice.status.Store(uint32(status))
		r, err := idx.SearchMethods(context.Background(), terms, SearchParams{})
		got, statusErr := idx.MethodSearchFreshness(context.Background(), r.Selection)
		if err != nil || statusErr != nil || got != status || r.Partial != 1 || len(r.Matches) != 1 {
			t.Fatalf("status %d: %+v %v %v", status, r, err, statusErr)
		}
	}
	idx.closed.Store(true)
	if _, err := idx.SearchMethods(context.Background(), terms, SearchParams{}); err == nil {
		t.Fatal("closed index succeeded")
	}
}

func TestMethodLexerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	terms := methodTerms(t, "alpha", "beta")
	count := 0
	scanMethods(ctx, "Procedure First() alpha; beta; EndProcedure\n"+strings.Repeat("Procedure Later() alpha; beta; EndProcedure\n", 1000), terms, func(m MethodMatch) { count++; cancel() })
	if count != 1 {
		t.Fatalf("canceled scan emitted %d methods", count)
	}
}
