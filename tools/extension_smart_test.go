package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionSmartEvidence(t *testing.T) {
	dir := t.TempDir()
	const ext = "Расширения/Addon/CommonModules/"
	const suffix = "/Ext/Module.bsl"
	const partial = "аркерПотолк"
	mkBSL(t, dir, ext+"Alpha"+suffix, "Нейтрально\n")
	mkBSL(t, dir, ext+"Omega"+suffix, "МаркерПотолка(0);\r\nПример*Символ\n")
	mkBSL(t, dir, "CommonModules/Base"+suffix, "ИскомогоЗдесьНет\n")
	idx := openSearchIndex(t, dir)
	call := func(t *testing.T, mode, q string, enabled bool) *SearchCodeResult {
		t.Helper()
		args := map[string]any{"namespace": "ext", "query": q, "limit": 1}
		if mode != "" {
			args["mode"] = mode
		}
		raw, _ := json.Marshal(args)
		r, err := ExecuteSearchCode(t.Context(), idx, raw, SearchCodeOptions{ExtensionSmart: enabled})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	check := func(t *testing.T, q string, found, incomplete bool) {
		t.Helper()
		r := call(t, "smart", q, true)
		if r.Stats.ScopedModules != 2 || r.Stats.Total != 0 || r.Shown != 0 || r.Stats.Unscanned != 0 || r.Stats.Unreadable != 0 {
			t.Fatal(r.Stats)
		}
		if strings.Contains(r.Text, "Ничего не найдено") || r.Incomplete != incomplete {
			t.Errorf("unconditional answer or missing incompleteness: %t", r.Incomplete)
		}
		if r.SmartEmpty == nil || r.SmartEmpty.Literal != found || r.SmartEmpty.Incomplete != incomplete {
			t.Errorf("evidence: %+v", r.SmartEmpty)
		}
		if strings.Count(r.Text, "reload_dump") != map[bool]int{true: 0, false: 1}[incomplete] || !strings.Contains(r.Text, "сверк") {
			t.Errorf("wrong freshness hint: %s", r.Text)
		}
	}
	if r := call(t, "exact", partial, false); r.Stats.Total != 1 || r.Shown != 1 {
		t.Fatal(r.Stats)
	}
	t.Run("literal", func(t *testing.T) { check(t, partial, true, false) })
	t.Run("absent", func(t *testing.T) { check(t, "ИскомогоЗдесьНет", false, false) })

	if r := call(t, "", partial, true); r.SmartEmpty == nil || !r.SmartEmpty.Literal || r.SmartEmpty.Incomplete {
		t.Fatal("implicit smart missed literal")
	}
	t.Run("literalMeta", func(t *testing.T) { check(t, "ример*Симво", true, false) })
	const pattern = "^.аркерПотолк."
	if r := call(t, "exact", pattern, true); r.Stats.Total != 0 || r.SmartEmpty != nil {
		t.Fatal(r)
	}
	if r := call(t, "regex", pattern, true); r.Stats.Total != 1 || r.SmartEmpty != nil {
		t.Fatal(r)
	}
	t.Run("regexOnly", func(t *testing.T) { check(t, pattern, false, false) })
	for _, tc := range []struct {
		q, ns, module string
		enabled       bool
	}{
		{partial, "ext", "", false},
		{partial, "", "", true},
		{partial, "ext", "ObjectModule", true},
		{"МаркерПотолка", "ext", "", true},
	} {
		raw, _ := json.Marshal(map[string]string{"query": tc.q, "namespace": tc.ns, "module": tc.module})
		ordinary, err := ExecuteSearchCode(t.Context(), idx, raw, SearchCodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		r, err := ExecuteSearchCode(t.Context(), idx, raw, SearchCodeOptions{ExtensionSmart: tc.enabled})
		if err != nil || r.SmartEmpty != nil || r.Text != ordinary.Text || r.Stats != ordinary.Stats {
			t.Fatal(tc, err, r)
		}
	}

	if err := os.Remove(filepath.Join(dir, ext+"Alpha"+suffix)); err != nil {
		t.Fatal(err)
	}
	if r := call(t, "exact", partial, false); r.Stats.Unscanned != 1 || r.Stats.Total != 1 {
		t.Fatal(r.Stats)
	}
	t.Run("mixed", func(t *testing.T) { check(t, partial, true, true) })
	t.Run("incomplete", func(t *testing.T) { check(t, "ИскомогоЗдесьНет", false, true) })
}
