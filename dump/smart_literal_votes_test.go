package dump

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
)

func TestSmartLiteralLiveReference(t *testing.T) {
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", "Функция Вид()\nВозврат \"верхний уровень\";\nКонецФункции\n")
	mkBSLFile(t, dir, "CommonModules/Путь/Ext/Module.bsl", "Функция Признак()\nВозврат \"нижний уровень\";\nКонецФункции\n")
	idx, err := NewIndex(dir, t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	<-idx.Done()
	if err := idx.BuildError(); err != nil {
		t.Fatal(err)
	}
	if err := idx.IndexDocWithMeta("ext.Путь.ОбщийМодуль.Рейс.Модуль", "Функция Признак()\nВозврат Истина;\nКонецФункции\n", "ОбщийМодуль", "Модуль"); err != nil {
		t.Fatal(err)
	}
	rows, st, err := idx.SearchWithStats(SearchParams{Query: "верхний уровень"})
	if err != nil || st.Total != 2 || len(rows) != 2 {
		t.Errorf("live declaration must retain both modules: %v %+v", err, st)
	}
}

func TestLiteralVoteBinding(t *testing.T) {
	const (
		query     = "северный причал"
		a         = "ОбщийМодуль.Текст.Модуль"
		b         = "ext.Путь.ОбщийМодуль.Рейс.Модуль"
		c         = "ОбщийМодуль.Другое.Модуль"
		target    = "Функция Вид()\nВозврат \"северный причал\";\nКонецФункции\n"
		candidate = "Функция Признак()\nВозврат \"западный причал\";\nКонецФункции\n"
		external  = "Функция Признак()\nВозврат Истина;\nКонецФункции\n"
	)
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Текст/Ext/Module.bsl", target)
	mkBSLFile(t, dir, "Расширения/Путь/CommonModules/Рейс/Ext/Module.bsl", candidate)
	mkBSLFile(t, dir, "CommonModules/Другое/Ext/Module.bsl", external)
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	ids := idx.ModuleNames()
	slices.Sort(ids)
	scope := idx.BindLiteralScope(ids)
	if scope == nil || idx.BindLiteralScope([]string{c, a}) != nil || idx.BindLiteralScope([]string{"ext.Другой", c, a}) != nil || idx.BindLiteralScope([]string{b, a, a}) != nil {
		t.Fatal("scope mismatch")
	}
	keys := map[string][32]byte{a: sha256.Sum256([]byte(target)), b: sha256.Sum256([]byte(candidate)), c: sha256.Sum256([]byte(external))}
	var selected SearchSelection
	for _, k := range []int{1, 2, 40} {
		rows, st, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: query, Limit: k}, false)
		if err != nil || st.Total != 2 || len(rows) != min(2, k) || rows[0].Module != a || len(s.LexicalVerificationMatches(rows)) != 3 {
			t.Fatalf("k=%d: %v %+v", k, err, st)
		}
		votes := s.LexicalVotes(rows)
		pair, ok := s.LiteralPair()
		if !ok || len(votes) != len(rows) || !votes[0].Protected || pair.TargetName != "Вид" || pair.CandidateName != "Признак" || pair.Target.Module != a || pair.Candidate.Module != b {
			t.Fatal("pair:", ok, pair, votes)
		}
		for _, m := range []RankedMethod{pair.Target, pair.Candidate} {
			if m.StartLine != 1 || m.EndLine != 3 || m.LexicalLine != 2 || m.Source == nil || *m.Source != keys[m.Module] {
				t.Fatal(m)
			}
		}
		if ok, err := idx.CheckLiteralPair(t.Context(), s, scope, idx.gensig, query, nil, keys); err != nil || !ok {
			t.Fatal(k, ok, err)
		}
		old, err := idx.CheckMethodVotes(t.Context(), s, idx.gensig, query, nil, []MethodCheck{pair})
		if err != nil || len(old) != 1 || old[0].Allowed {
			t.Fatalf("old approval changed: %v %v", old, err)
		}
		selected = s
	}
	verify := func(binding *LiteralScope, generation, q string, reads []RankedMethod, want bool, wantErr error) {
		t.Helper()
		ok, err := idx.CheckLiteralPair(t.Context(), selected, binding, generation, q, reads, keys)
		if ok != want || !errors.Is(err, wantErr) {
			t.Fatal(ok, err, want, wantErr)
		}
	}
	verify(nil, idx.gensig, query, nil, false, nil)
	verify(scope, "old", query, nil, false, nil)
	verify(scope, idx.gensig, "другой причал", nil, false, nil)
	for _, id := range ids {
		original := keys[id]
		delete(keys, id)
		verify(scope, idx.gensig, query, nil, false, nil)
		bad := sha256.Sum256([]byte("changed"))
		keys[id] = bad
		verify(scope, idx.gensig, query, nil, false, nil)
		keys[id] = original
		verify(scope, idx.gensig, query, []RankedMethod{{Module: id, Source: &bad}}, false, ErrDumpSourceChanged)
		verify(scope, idx.gensig, query, []RankedMethod{{Module: id, Source: &original}}, true, nil)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, err := idx.CheckLiteralPair(ctx, selected, scope, idx.gensig, query, nil, keys); ok || !errors.Is(err, context.Canceled) {
		t.Fatal(ok, err)
	}
	mkBSLFile(t, dir, "CommonModules/Другое/Ext/Module.bsl", external+"// за пределами цитаты\n")
	if _, ok := idx.GetContent(c); !ok {
		t.Fatal("missing external")
	}
	verify(scope, idx.gensig, query, nil, false, ErrDumpSourceChanged)
	mustReload(t, idx)
	verify(scope, idx.gensig, query, nil, false, ErrDumpSourceChanged)
	var err error
	_, _, selected, _, err = idx.SearchHybridWithSelection(SearchParams{Query: query}, false)
	if err != nil {
		t.Fatal(err)
	}
	keys[c] = sha256.Sum256([]byte(external + "// за пределами цитаты\n"))
	verify(scope, idx.gensig, query, nil, false, nil)
	scope = idx.BindLiteralScope(ids)
	verify(scope, idx.gensig, query, nil, true, nil)
	if err := idx.IndexDocWithMeta("ext.Путь.ОбщийМодуль.Новый.Модуль", "// вызов Признак()", "ОбщийМодуль", "Модуль"); err != nil {
		t.Fatal(err)
	}
	if idx.BindLiteralScope(ids) != nil {
		t.Fatal("overlay")
	}
	verify(scope, idx.gensig, query, nil, false, nil)
}

func TestLiteralVoteFallback(t *testing.T) {
	const q = "зелёный сектор"
	dir := t.TempDir()
	mkBSLFile(t, dir, "CommonModules/Маршрут/Ext/Module.bsl", "Функция Вид()\nВозврат \"зелёный сектор\";\nКонецФункции\n")
	mkBSLFile(t, dir, "CommonModules/Путь/Ext/Module.bsl", "Функция Признак()\nВозврат \"синий сектор\";\nКонецФункции\n")
	idx := newReadOnlyGenIndex(t, dir, t.TempDir())
	for _, linked := range []bool{false, true} {
		if linked {
			mkBSLFile(t, dir, "CommonModules/Помощь/Ext/Module.bsl", "А = Путь.Признак();\n")
			mustReload(t, idx)
		}
		ids := idx.ModuleNames()
		slices.Sort(ids)
		scope := idx.BindLiteralScope(ids)
		for _, k := range []int{1, 2, 40} {
			rows, st, s, _, err := idx.SearchHybridWithSelection(SearchParams{Query: q, Limit: k}, false)
			if err != nil || st.Total != 2 || len(rows) != min(2, k) {
				t.Fatal(k, err, st)
			}
			pair, ok := s.LiteralPair()
			if ok == linked {
				t.Fatal("unexpected pair", k, linked)
			}
			if allowed, err := idx.CheckLiteralPair(t.Context(), s, scope, idx.gensig, q, nil, nil); err != nil || allowed {
				t.Fatalf("missing keys: %v %v", allowed, err)
			}
			votes := s.LexicalVotes(rows)
			if len(votes) != len(rows) || len(s.LexicalVerificationMatches(rows)) != len(ids) {
				t.Errorf("k=%d linked=%v generic votes=%d verification=%d", k, linked, len(votes), len(s.LexicalVerificationMatches(rows)))
			}
			for i, m := range rows {
				want := LexicalVote{Match: m, Method: RankedMethod{Module: m.Module, LexicalLine: m.Line}, Protected: i == 0, Rank: i + 1}
				if votes[i] != want {
					t.Errorf("k=%d linked=%v literal proposal leaked to generic vote %d", k, linked, i)
				}
			}
			if ok {
				old, err := idx.CheckMethodVotes(t.Context(), s, idx.gensig, q, nil, []MethodCheck{pair})
				if err != nil || len(old) != 1 || old[0].LexicalVote != nil {
					t.Errorf("generic check saw literal vote: %v %v", old, err)
				}
			}
		}
	}
}
