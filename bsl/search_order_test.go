package bsl

import (
	"strings"
	"testing"
)

// TestSearchPutsTheNamedFunctionFirst asks for every function by each of its
// names, as written and in another case. The function so named comes first, and
// the answer is otherwise what the substring match gives: the same functions,
// in the order of BuiltinFunctions.
func TestSearchPutsTheNamedFunctionFirst(t *testing.T) {
	position := make(map[string]int, len(BuiltinFunctions))
	for i, f := range BuiltinFunctions {
		position[f.Name+"/"+f.NameEn] = i
	}
	if len(position) != len(BuiltinFunctions) {
		t.Fatalf("%d of %d functions have a pair of names of their own", len(position), len(BuiltinFunctions))
	}
	named := func(f Function, name string) bool {
		return strings.EqualFold(f.Name, name) || strings.EqualFold(f.NameEn, name)
	}

	moved := 0
	for _, f := range BuiltinFunctions {
		for _, name := range []string{f.Name, f.NameEn, strings.ToUpper(f.Name), strings.ToLower(f.NameEn)} {
			results := Search(name)
			if len(results) == 0 || !named(results[0], name) {
				t.Errorf("Search(%q) does not start with the function of that name: %d results", name, len(results))
				continue
			}
			matching, first := 0, -1
			for i, g := range BuiltinFunctions {
				lower := strings.ToLower(name)
				if strings.Contains(strings.ToLower(g.Name), lower) || strings.Contains(strings.ToLower(g.NameEn), lower) {
					matching++
					if first < 0 {
						first = i
					}
				}
			}
			if len(results) != matching {
				t.Errorf("Search(%q) returned %d functions, %d names contain it", name, len(results), matching)
			}
			if !named(BuiltinFunctions[first], name) {
				moved++
			}
			last := -1
			for _, g := range results {
				if named(g, name) {
					continue
				}
				i := position[g.Name+"/"+g.NameEn]
				if i < last {
					t.Errorf("Search(%q): %s is out of the order of BuiltinFunctions", name, g.Name)
				}
				last = i
			}
		}
	}
	// Control: the reference does hold names that are part of an earlier one
	// (СокрЛ in СокрЛП), or the loop above compares an order nothing changes.
	if moved == 0 {
		t.Fatal("control failed: no function is preceded by another whose name contains its own")
	}
}
