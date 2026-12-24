package dump

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSummarySynonymHint(t *testing.T) {
	warning := UnaccountedExtensionsWarning([]string{"Extra"})
	cause := summarySelectionFailure(errMetadataMatch, warning)
	for _, tc := range []struct {
		names      []string
		incomplete bool
		want       []string
	}{
		{[]string{"Заказы"}, false, []string{`name="Заказы"`}},
		{[]string{"Подсистема.A.B", "Подсистема.C.B"}, true, []string{"нескольких", `"Подсистема.A.B"`, `"Подсистема.C.B"`, "не все"}},
		{nil, true, []string{"не все", "техническое имя"}},
	} {
		got := summarySynonymHint(errMetadataMatch, tc.names, tc.incomplete, warning)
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
	text := summarySynonymHint(errMetadataMatch, []string{"А", long, "Я"}, false, warning).Error()
	if utf8.RuneCountInString(text) > 1200 || strings.Contains(text, "Ж") || !strings.Contains(text, `"Я"`) || !strings.Contains(text, "не все") {
		t.Errorf("expected only whole names with omission notice: %s", text)
	}
}

func TestSummarySynonymHintWithManyExtensions(t *testing.T) {
	var extensions []string
	for i := 1; i <= 28; i++ {
		extensions = append(extensions, fmt.Sprintf("Ext%033d", i))
		if i < 25 {
			continue
		}
		warning := UnaccountedExtensionsWarning(extensions)
		got := summarySynonymHint(errMetadataNotFound, []string{"Test"}, false, warning)
		text := got.Error()
		if !errors.Is(got, errMetadataNotFound) || !strings.HasPrefix(text, errMetadataMatch.Error()) ||
			!strings.Contains(text, "Выгрузки расширений не учтены") || !strings.Contains(text, "--dump") ||
			!strings.Contains(text, `name="Test"`) || utf8.RuneCountInString(text) > 1200 {
			t.Errorf("%d extensions: lost error, warning or name, or exceeded limit (%d runes)", i, utf8.RuneCountInString(text))
		}
		if i == 25 && !strings.Contains(text, warning) {
			t.Error("shortened a warning despite room for both the warning and name")
		}
		if i > 25 && !strings.Contains(text, "Список расширений не показан") {
			t.Errorf("%d extensions: missing shortening notice", i)
		}
	}
	text := summarySynonymHint(errSubsystemNotFound, []string{"Подсистема.А"}, true, UnaccountedExtensionsWarning(extensions)).Error()
	if !strings.Contains(text, "Проверены не все объекты") || !strings.Contains(text, `name="Подсистема.А"`) || utf8.RuneCountInString(text) > 1200 {
		t.Error("lost partial-read notice or subsystem path with a long extension list")
	}
}
