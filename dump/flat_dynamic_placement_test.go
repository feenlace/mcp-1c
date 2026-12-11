package dump

import (
	"errors"
	"slices"
	"testing"

	index "github.com/blevesearch/bleve_index_api"
)

type flatDynamicFixture struct {
	edited, deleted           string
	common, old, removeMarker string
	editedShard, deletedShard int
	modules                   int
}

func TestDynamicFlatWritesUseExistingPlacement(t *testing.T) {
	_, _, idx := smallMisplacedFlatFixture(t)
	defer idx.Close()
	checkDynamicFlatWrites(t, idx, flatDynamicFixture{
		edited: misplacedEdited, deleted: misplacedDeleted, common: "DynamicFlatCommon",
		old: "DynamicFlatOld", removeMarker: "DynamicFlatDeleted", editedShard: 1, deletedShard: 0, modules: 2,
	})
}

func checkDynamicFlatWrites(t *testing.T, idx *Index, fixture flatDynamicFixture) {
	t.Helper()
	edited, deleted := fixture.edited, fixture.deleted
	first := "// " + fixture.common + " DynamicFlatFirst\n"
	second := "// " + fixture.common + " DynamicFlatSecond\n"
	original, ok := idx.GetContent(edited)
	deletedBody, deletionReadable := idx.GetContent(deleted)
	if idx.readOnly || !ok || !deletionReadable {
		t.Fatal("expected a writable flat and both original texts")
	}
	search := func(query, id, category, module string) {
		t.Helper()
		for _, mode := range []SearchMode{SearchModeSmart, SearchModeExact, SearchModeRegex} {
			hits, total, err := idx.Search(SearchParams{Query: query, Category: category, Module: module, Mode: mode})
			want := 0
			if id != "" {
				want = 1
			}
			if err != nil || len(hits) != want || total != want || (want == 1 && len(hits) == 1 && hits[0].Module != id) {
				t.Errorf("%s %q category %q module %q: hits=%v total=%d want ID %q, err=%v", mode, query, category, module, hits, total, id, err)
			}
		}
	}
	physical := func(id string, expected []int) {
		t.Helper()
		var positions []int
		for i, shard := range idx.shards {
			doc, err := shard.Document(id)
			if err != nil {
				t.Fatal(err)
			}
			if doc != nil {
				positions = append(positions, i)
			}
		}
		if !slices.Equal(positions, expected) {
			t.Errorf("%s in shards %v, want %v", id, positions, expected)
		}
	}
	state := func(body string, count int, deletionPresent bool) {
		t.Helper()
		physical(edited, []int{fixture.editedShard})
		var deletionPosition []int
		if deletionPresent {
			deletionPosition = []int{fixture.deletedShard}
		}
		physical(deleted, deletionPosition)
		physicalCount := uint64(0)
		for _, shard := range idx.shards {
			n, err := shard.DocCount()
			if err != nil {
				t.Fatal(err)
			}
			physicalCount += n
		}
		if n := idx.ModuleCount(); n != count || physicalCount != uint64(count) {
			t.Errorf("modules=%d, physical=%d, want both %d", n, physicalCount, count)
		}
		if names := idx.ModuleNames(); len(names) != count || !slices.Contains(names, edited) || slices.Contains(names, deleted) != deletionPresent {
			t.Errorf("incorrect names count=%d or edited/deleted membership", len(names))
		}
		if got, ok := idx.GetContent(edited); !ok || got != body {
			t.Errorf("edited body=%q/%v want %q", got, ok, body)
		}
		if got, ok := idx.GetContent(deleted); ok != deletionPresent || (ok && got != deletedBody) {
			t.Errorf("deleted body=%q/%v want present %v", got, ok, deletionPresent)
		}
	}
	state(original, fixture.modules, true)
	search(fixture.common, edited, "", "")
	search(fixture.old, edited, "", "")
	search(fixture.removeMarker, deleted, "", "")

	// A rejected shard lookup and a rejected write each leave the document and
	// search metadata untouched. Restore the actual shard and verify before retry.
	injected := errors.New("shard rejected dynamic write")
	nominal := shardForID(edited, len(idx.shards))
	real := idx.shards[nominal]
	idx.shards[nominal] = failingDynamicShard{closeTestIndex: real, lookupError: injected}
	err := idx.IndexDoc(edited, first)
	idx.shards[nominal] = real
	if !errors.Is(err, injected) {
		t.Errorf("lookup failure: %v", err)
	}
	state(original, fixture.modules, true)
	search(fixture.old, edited, "", "")
	search("DynamicFlatFirst", "", "", "")

	real = idx.shards[fixture.editedShard]
	idx.shards[fixture.editedShard] = failingDynamicShard{closeTestIndex: real, indexError: injected}
	err = idx.IndexDocWithMeta(edited, first, "ExplicitCategory", "ExplicitModule")
	idx.shards[fixture.editedShard] = real
	if !errors.Is(err, injected) {
		t.Errorf("mutation failure: %v", err)
	}
	state(original, fixture.modules, true)
	search(fixture.old, edited, "", "")
	search("DynamicFlatFirst", "", "ExplicitCategory", "ExplicitModule")

	if err := idx.IndexDoc(edited, first); err != nil {
		t.Fatal(err)
	}
	state(first, fixture.modules, true)
	search(fixture.common, edited, "", "")
	search(fixture.old, "", "", "")
	search("DynamicFlatFirst", edited, "", "")

	if err := idx.IndexDocWithMeta(edited, second, "ExplicitCategory", "ExplicitModule"); err != nil {
		t.Fatal(err)
	}
	state(second, fixture.modules, true)
	search(fixture.common, edited, "", "")
	search(fixture.old, "", "", "")
	search("DynamicFlatFirst", "", "", "")
	search("DynamicFlatSecond", edited, "ExplicitCategory", "ExplicitModule")
	search("DynamicFlatSecond", "", "WrongCategory", "ExplicitModule")
	search("DynamicFlatSecond", "", "ExplicitCategory", "WrongModule")

	const added = "ОбщийМодуль.DynamicAdded.Модуль"
	if err := idx.IndexDoc(added, "// DynamicFlatAdded\n"); err != nil {
		t.Fatal(err)
	}
	physical(added, []int{shardForID(added, len(idx.shards))})
	state(second, fixture.modules+1, true)
	search("DynamicFlatAdded", added, "", "")
	if err := idx.DeleteDoc(deleted); err != nil {
		t.Fatal(err)
	}
	state(second, fixture.modules, false)
	search(fixture.removeMarker, "", "", "")
	search(fixture.common, edited, "ExplicitCategory", "ExplicitModule")
}

type failingDynamicShard struct {
	closeTestIndex
	lookupError, indexError error
}

func (s failingDynamicShard) Document(id string) (index.Document, error) {
	if s.lookupError != nil {
		return nil, s.lookupError
	}
	return s.closeTestIndex.Document(id)
}

func (s failingDynamicShard) Index(id string, value any) error {
	if s.indexError != nil {
		return s.indexError
	}
	return s.closeTestIndex.Index(id, value)
}
