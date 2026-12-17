package dump

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

// The pre-correction maps include the old spellings for compatibility with
// persisted generations, even when those spellings are absent from BSL help.
func TestPersistedSynonymVocabulary(t *testing.T) {
	m := buildSynonymMap()
	extra := searchSynonyms(m)
	if len(m) != 454 || len(extra) != 6 {
		t.Fatalf("unexpected synonym counts: %d indexed keys, %d extra keys", len(m), len(extra))
	}
	data, err := json.Marshal([]any{m, extra}) // Sorted map keys and original list order.
	if err != nil {
		t.Fatal(err)
	}
	const baseline = "5d2ad069f1b75478964821985311502c57413e30fa5bc702a19c5a7187c4b445"
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != baseline {
		t.Errorf("persisted synonym vocabulary changed: %s, expected %s; review index schema compatibility", got, baseline)
	}
}
