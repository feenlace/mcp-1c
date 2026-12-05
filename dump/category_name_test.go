package dump

import (
	"strings"
	"testing"
)

// TestCategoryNameRu pins how a kind name typed by a caller reaches the Russian
// category the index stores: English singular and plural dump directory and the
// Russian plural in any case, a Russian singular exactly as given, anything
// unknown untouched.
func TestCategoryNameRu(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"Document", "Документ"},
		{"document", "Документ"},
		{"DOCUMENTS", "Документ"},
		{"Catalogs", "Справочник"},
		{"CommonModule", "ОбщийМодуль"},
		{"commonmodules", "ОбщийМодуль"},
		{"DocumentJournal", "ЖурналДокументов"},
		{"IntegrationServices", "СервисИнтеграции"},
		{"Документ", "Документ"},
		{"документ", "документ"},
		{"Документы", "Документ"},
		{"ДОКУМЕНТЫ", "Документ"},
		{"ОбщиеМодули", "ОбщийМодуль"},
		{"Конфигурация", "Конфигурация"},
		{"IntegrationService", "СервисИнтеграции"},
		{"bot", "Бот"},
		{"WebSocketClient", "WebSocketКлиент"},
		{"Configuration", "Конфигурация"},
		{"configuration", "Конфигурация"},
		{"NoSuchKind", "NoSuchKind"},
		{"", ""},
	} {
		if got := CategoryNameRu(tt.in); got != tt.want {
			t.Errorf("CategoryNameRu(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestCategoryNameRuKnowsRussianPluralOfEveryKind: the Russian plural names the
// metadata collection (Метаданные.Документы) and the manager in code
// (Документы.ЗаказКлиента); every kind of dumpDirNames resolves by it, in any
// case, and categoryRuPlurals holds no kind dumpDirNames does not know.
func TestCategoryNameRuKnowsRussianPluralOfEveryKind(t *testing.T) {
	for _, ru := range dumpDirNames {
		plural, ok := categoryRuPlurals[ru]
		if !ok {
			t.Errorf("%s has no Russian plural in categoryRuPlurals", ru)
			continue
		}
		for _, spelling := range []string{plural, strings.ToUpper(plural), strings.ToLower(plural)} {
			if got := CategoryNameRu(spelling); got != ru {
				t.Errorf("CategoryNameRu(%q) = %q, want %q", spelling, got, ru)
			}
		}
	}
	for singular := range categoryRuPlurals {
		if _, ok := categoryNames[singular]; !ok {
			t.Errorf("categoryRuPlurals holds %q, which is no kind of dumpDirNames", singular)
		}
	}
}

// TestCategoryNameRuKnowsBothNumbersOfEveryKind pins that no kind resolves in
// one grammatical number only: every dump directory name and a singular spelling
// of the same kind reach the Russian name that directory is stored under. A new
// directory whose singular neither kind table carries and the "drop the final s"
// rule does not produce fails here.
func TestCategoryNameRuKnowsBothNumbersOfEveryKind(t *testing.T) {
	singulars := make(map[string][]string)
	for en, ru := range categoryEnToRu {
		singulars[ru] = append(singulars[ru], en)
	}
	for dir, ru := range dumpDirNames {
		if got := CategoryNameRu(dir); got != ru {
			t.Errorf("CategoryNameRu(%q) = %q, want %q", dir, got, ru)
		}
		hasSingular := false
		for _, en := range singulars[ru] {
			if en != strings.ToLower(dir) {
				hasSingular = true
			}
		}
		if !hasSingular {
			t.Errorf("%s (%s) resolves by its directory name only, no singular spelling", ru, dir)
		}
	}
}
