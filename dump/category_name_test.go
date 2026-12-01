package dump

import "testing"

// TestCategoryNameRu pins how a kind name typed by a caller reaches the Russian
// category the index stores: English singular and plural dump directory in any
// case, a Russian name exactly as given, anything unknown untouched.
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
		{"Конфигурация", "Конфигурация"},
		{"IntegrationService", "IntegrationService"},
		{"Configuration", "Configuration"},
		{"NoSuchKind", "NoSuchKind"},
		{"", ""},
	} {
		if got := CategoryNameRu(tt.in); got != tt.want {
			t.Errorf("CategoryNameRu(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
