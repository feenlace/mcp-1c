package dump

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSmartMethodCacheFollowsVerifiedContent(t *testing.T) {
	dir := t.TempDir()
	const rel = "CommonModules/MethodCache/Ext/Module.bsl"
	const id = "ОбщийМодуль.MethodCache.Модуль"
	const source = "Процедура Вызов()\n    Маршрут = Проверка;\n    Маршрут();\nКонецПроцедуры\n"
	mkBSLFile(t, dir, rel, source)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	params := SearchParams{Query: "Маршрут", Limit: 50}
	first, stats, err := idx.SearchWithStats(params)
	if err != nil || len(first) != 1 || first[0].Line != 2 || first[0].LinesMatched != 2 {
		t.Fatalf("first smart search: matches=%v, stats=%+v, err=%v", first, stats, err)
	}
	read, ok := idx.readContent(id)
	if !ok || read.entry.methods == nil {
		t.Fatal("first search did not save its completed parse")
	}
	second, again, err := idx.SearchWithStats(params)
	if err != nil || again != stats || !slices.Equal(first, second) {
		t.Fatalf("repeat changed smart search: %v, %+v, %v", second, again, err)
	}
	same, _ := idx.readContent(id)
	if same.entry.methods != read.entry.methods {
		t.Fatal("repeat replaced the stored parse")
	}

	mkBSLFile(t, dir, rel, "\n"+source)
	changed, ok := idx.readContent(id)
	if !ok || changed.entry.methods != nil || changed.entry.revision == read.entry.revision {
		t.Fatal("new file bytes inherited the previous revision's parse")
	}
	idx.publishSmartMethods(read, read.entry.methods, 48)
	after, _, err := idx.SearchWithStats(params)
	if err != nil || len(after) != 1 || after[0].Line != first[0].Line+1 {
		t.Fatalf("changed file line: matches=%v, err=%v", after, err)
	}
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
	gone, state, err := idx.SearchWithStats(params)
	if err != nil || len(gone) != 0 || state.Unreadable != 1 {
		t.Fatalf("deleted file: matches=%v, stats=%+v, err=%v", gone, state, err)
	}
}

func TestSmartMethodCacheMalformedCancellationAndBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	idx := &Index{ctx: ctx, contentByName: make(map[string]cachedModule)}
	const closed = "Процедура Маршрут()\nПроверка();\nКонецПроцедуры\n"
	const broken = closed + "Процедура БезКонца()\n"
	save := func(text string) smartContentRead {
		entry := idx.setCachedModule("a", cachedModule{content: text})
		return smartContentRead{id: "a", entry: entry}
	}
	collect := func(content string, read smartContentRead) (got []smartMethodRange) {
		idx.scanSmartMethods(content, len(splitLines(content)), read, func(_ []int, method smartMethodRange) {
			got = append(got, method)
		})
		return got
	}

	read := save(broken)
	want := collect(broken, smartContentRead{})
	if got := collect(broken, read); len(want) != 1 || !slices.Equal(got, want) || idx.contentByName["a"].methods != nil {
		t.Fatalf("malformed file lost its closed range or was cached: %v, want %v", got, want)
	}
	read = save(closed)
	idx.smartMethodBytes = smartMethodBudget
	if got := collect(closed, read); !slices.Equal(got, want) || idx.contentByName["a"].methods != nil {
		t.Fatalf("full method cache changed results: %v, want %v", got, want)
	}
	idx.smartMethodBytes = 0
	if got := collect(closed, read); !slices.Equal(got, want) {
		t.Fatalf("complete file: %v, want %v", got, want)
	}
	read.entry = idx.contentByName["a"]
	if read.entry.methods == nil {
		t.Fatal("complete parse was not saved")
	}
	cancel()
	if got := collect(closed, read); len(got) != 0 {
		t.Fatalf("cancelled repeat replayed %v", got)
	}
}

func TestSmartMethodCacheDoesNotCrossOverlayReplacementOrReload(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Base/Ext/Module.bsl", "Base();\n")
	idx := openReloadableIndex(t, dir, t.TempDir())
	const id = "ext.Test.ОбщийМодуль.Virtual.Модуль"
	const source = "Процедура Маршрут()\n    Проверка();\nКонецПроцедуры\n"
	put := func() {
		t.Helper()
		if err := idx.IndexDocWithMeta(id, source, "ОбщийМодуль", "Модуль"); err != nil {
			t.Fatal(err)
		}
	}
	read := func() smartContentRead {
		t.Helper()
		view, ok := idx.readContent(id)
		if !ok || view.entry.content != source {
			t.Fatalf("overlay lookup: %q, %v", view.entry.content, ok)
		}
		return view
	}
	parse := func() smartContentRead {
		t.Helper()
		var matches int
		idx.scanSmartMethods(source, len(splitLines(source)), read(), func(_ []int, _ smartMethodRange) {
			matches++
		})
		got := read()
		if matches != 1 || got.entry.methods == nil {
			t.Fatalf("overlay parse not retained: %d", matches)
		}
		return got
	}

	put()
	first := parse()
	put()
	idx.publishSmartMethods(first, first.entry.methods, 48)
	if read().entry.methods != nil {
		t.Fatal("replacement by identical overlay bytes inherited a previous parse")
	}
	second := parse()
	mkBSLFile(t, dir, "CommonModules/Added/Ext/Module.bsl", "Added();\n")
	mustReload(t, idx)
	idx.publishSmartMethods(second, second.entry.methods, 48)
	if read().entry.methods != nil {
		t.Fatal("reload exposed analysis from the retired generation")
	}
	third := parse()
	if second.notice == third.notice || second.entry.methods == third.entry.methods {
		t.Fatal("overlay did not get a fresh parse after reload")
	}
}
