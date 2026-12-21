package dump

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSearchPage113ManyModules(t *testing.T) {
	dir := t.TempDir()
	n := runtime.NumCPU()*2 + 5
	type hit struct {
		module string
		line   int
	}
	var want []hit
	for i := range n {
		name := fmt.Sprintf("M%06d", i)
		body := "Other\n"
		if i%4 != 0 {
			body += "Needle Needle\nOther\nNeedle"
			want = append(want, hit{"ОбщийМодуль." + name + ".Модуль", 2}, hit{"ОбщийМодуль." + name + ".Модуль", 4})
		}
		writeBSLTB(t, dir, "CommonModules/"+name+"/Ext/Module.bsl", body)
	}
	idx := openStatsIndex(t, dir)
	for _, mode := range []SearchMode{SearchModeExact, SearchModeRegex} {
		for _, offset := range []int{0, 1, 2, len(want) / 2, len(want) - 1, len(want), len(want) + 1, math.MaxInt} {
			p := SearchParams{Mode: mode, Query: "Needle", Limit: 7}
			ms, st, _, err := idx.SearchPageWithSelection(p, "", offset)
			start := min(offset, len(want))
			expected := want[start:min(start+7, len(want))]
			if err != nil || st.Total != len(want) || st.Unscanned != 0 || len(ms) != len(expected) {
				t.Fatalf("%s offset %d: total=%d len=%d unscanned=%d expected len=%d err=%v", mode, offset, st.Total, len(ms), st.Unscanned, len(expected), err)
			}
			for i, m := range ms {
				if (hit{m.Module, m.Line}) != expected[i] || !strings.Contains(m.Context, "Needle") {
					t.Fatalf("%s offset %d row %d: got %+v want %+v", mode, offset, i, m, expected[i])
				}
			}
		}
	}
}

func TestSearchPage113PathSources(t *testing.T) {
	dir := t.TempDir()
	const rel = "Documents/ReverseVATAccrual/Ext/ManagerModule.bsl"
	const prefix = "Documents/ReverseVATAccrual/"
	const sibling = "Documents/ReverseVATAccrualOther/Ext/ManagerModule.bsl"
	const nested = "Documents/ReverseVATAccrual/Ext/ObjectModule.bsl"
	const form = "DataProcessors/RMScheduling/Forms/DataProcessorForm/Ext/Form/Module.bsl"
	const ext = "Расширения/Addon/Documents/Job/Ext/ManagerModule.bsl"
	writeBSLTB(t, dir, "Documents/Alpha/Ext/ManagerModule.bsl", strings.Repeat("Needle\n", 510))
	lines := make([]string, 503)
	for _, i := range []int{20, 66, 501, 503} {
		lines[i-1] = "Needle"
	}
	writeBSLTB(t, dir, rel, strings.Join(lines, "\n"))
	for _, path := range []string{sibling, nested, form, "wrapper/" + ext} {
		writeBSLTB(t, dir, path, "Needle\nNeedle")
	}
	idx := openStatsIndex(t, dir)
	p := SearchParams{Mode: SearchModeExact, Query: "Needle", Category: "Document", Limit: 500}
	check := func(path string, offset, total, unscanned int, wantLines ...int) {
		t.Helper()
		ms, st, sel, err := idx.SearchPageWithSelection(p, path, offset)
		if err != nil || st.Total != total || st.Unscanned != unscanned || st.Unreadable != 0 || len(ms) != len(wantLines) {
			t.Fatalf("%q offset %d: %+v len=%d want total=%d unscanned=%d len=%d err=%v", path, offset, st, len(ms), total, unscanned, len(wantLines), err)
		}
		paths := idx.SearchResultPaths(sel, ms)
		for i, m := range ms {
			if m.Line != wantLines[i] || (paths[m.Module] != path && !strings.HasPrefix(paths[m.Module], path)) {
				t.Fatalf("unexpected match %+v path %q", m, paths[m.Module])
			}
		}
	}
	check(rel, 0, 4, 0, 20, 66, 501, 503)
	check(rel, 2, 4, 0, 501, 503)
	check(prefix, 4, 6, 0, 1, 2)
	check(strings.ToLower(rel), 0, 0, 0)
	p.Mode = SearchModeRegex
	p.Category = "DataProcessors"
	p.Module = "МодульФормы"
	check(form, 1, 2, 0, 2)
	p.Category = "Document"
	p.Module = "ManagerModule"
	p.Namespace = "ext"
	check("wrapper/"+ext, 1, 2, 0, 2)
	check(rel, 0, 0, 0)
	p.Namespace = ""
	p.Module = ""
	// Selected missing file is counted; a missing sibling outside the prefix is not.
	for _, path := range []string{nested, sibling} {
		if err := os.Remove(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
	}
	check(prefix, 2, 4, 1, 501, 503)
	p.Query = "Missing"
	check(prefix, 0, 0, 1)
	p.Query = "Needle"
	writeBSLTB(t, dir, nested, "Needle\nNeedle")
	mustReload(t, idx)
	check(prefix, 4, 6, 0, 1, 2)
}

func TestSearchPage113PathValidation(t *testing.T) {
	for _, path := range []string{"/", "./", "./Mod.bsl", "../", "../Mod.bsl", "C:/", "C:Mod.bsl", "A//", "A//Mod.bsl", "A/../B/", "A/./B/", "A\\B/", "A\n/", "A\u2028/", "A\u2029/", "Mod.txt"} {
		if validSearchPath(path) {
			t.Errorf("accepted %q", path)
		}
	}
	for _, path := range []string{"Mod.bsl", "Mod.BSL", "A/", "A B/Модуль.bsl", "A */"} {
		if !validSearchPath(path) {
			t.Errorf("rejected %q", path)
		}
	}
}

func TestSearchPage113QualifiedKeys(t *testing.T) {
	root := t.TempDir()
	first, second := "Ext/SessionModule.bsl", "Catalogs/Nom/Ext/SessionModule.bsl"
	writeBSLTB(t, root, first, "Needle First")
	writeBSLTB(t, root, second, "Needle Second")
	idx := openStatsIndex(t, root)
	for _, tc := range []struct{ path, body string }{{first, "First"}, {second, "Second"}} {
		ms, st, sel, err := idx.SearchPageWithSelection(SearchParams{Mode: SearchModeExact, Query: "Needle"}, tc.path, 0)
		if err != nil || st.Total != 1 || len(ms) != 1 || !strings.Contains(ms[0].Context, tc.body) || idx.SearchResultPaths(sel, ms)[ms[0].Module] != tc.path {
			t.Fatalf("qualified file %q stats %+v matches %+v err %v", tc.path, st, ms, err)
		}
	}
}

func TestSearchPage113SameSampleAfterReload(t *testing.T) {
	root := t.TempDir()
	const rel = "CommonModules/Job/Ext/Module.bsl"
	oldPath, newPath := "old/"+rel, "new/"+rel
	writeBSLTB(t, root, oldPath, "Needle OldFirst\nNeedle OldSecond")
	idx := newReadOnlyGenIndex(t, root, t.TempDir())
	p := SearchParams{Mode: SearchModeExact, Query: "Needle", Limit: 1}
	type result struct {
		matches   []Match
		stats     SearchStats
		selection SearchSelection
		err       error
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	sampled := make(chan struct{})
	resume := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(finished)
		var sel SearchSelection
		ms, st, err := idx.searchLineByLine(p, func(line, q string) bool {
			once.Do(func() { close(sampled); <-resume })
			return strings.Contains(line, q)
		}, p.Query, false, oldPath, 1, &sel)
		done <- result{ms, st, sel, err}
	}()
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
		<-finished
	}()
	select {
	case <-sampled:
	case <-time.After(5 * time.Second):
		t.Fatal("scan never reached sampled text")
	}
	if err := os.Remove(filepath.Join(root, oldPath)); err != nil {
		t.Fatal(err)
	}
	writeBSLTB(t, root, newPath, "Needle NewFirst\nNeedle NewSecond")
	if report := mustReload(t, idx); !report.Changed {
		t.Fatal("replacement generation did not attach")
	}
	close(resume)
	r := <-done
	if r.err != nil || r.stats.Total != 2 || len(r.matches) != 1 || r.matches[0].Line != 2 || !strings.Contains(r.matches[0].Context, "OldSecond") || strings.Contains(r.matches[0].Context, "NewSecond") {
		t.Fatalf("changed sampled page: stats %+v matches %+v err %v", r.stats, r.matches, r.err)
	}
	fresh, err := idx.MethodSearchFreshness(t.Context(), r.selection)
	if err != nil || fresh != SearchRetired || len(idx.SearchResultPaths(r.selection, r.matches)) != 0 {
		t.Fatalf("old page did not retire: freshness %v error %v", fresh, err)
	}
}
