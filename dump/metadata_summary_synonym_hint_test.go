package dump

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSummarySynonymHint(t *testing.T) {
	cause := fmt.Errorf("%w. %s", errMetadataMatch, UnaccountedExtensionsWarning([]string{"Extra"}))
	for _, tc := range []struct {
		names      []string
		incomplete bool
		want       []string
	}{
		{[]string{"Заказы"}, false, []string{`name="Заказы"`}},
		{[]string{"Подсистема.A.B", "Подсистема.C.B"}, true, []string{"нескольких", `"Подсистема.A.B"`, `"Подсистема.C.B"`, "не все"}},
		{nil, true, []string{"не все", "техническое имя"}},
	} {
		got := summarySynonymHint(cause, tc.names, tc.incomplete)
		if !errors.Is(got, errMetadataMatch) || !strings.HasPrefix(got.Error(), cause.Error()) {
			t.Fatalf("lost original reason or warning: %v", got)
		}
		for _, want := range tc.want {
			if !strings.Contains(got.Error(), want) {
				t.Errorf("missing %q in %v", want, got)
			}
		}
	}
	long := strings.Repeat("Ж", 1200)
	text := summarySynonymHint(cause, []string{"А", long, "Я"}, false).Error()
	if utf8.RuneCountInString(text) > 1200 || strings.Contains(text, "Ж") || !strings.Contains(text, `"Я"`) || !strings.Contains(text, "не все") {
		t.Errorf("expected only whole names with omission notice: %s", text)
	}
}
