package bsl

import (
	"slices"
	"strings"
	"testing"
)

// Check the accepted help search aliases independently of the search index.
func TestSearchPutsTheNamedFunctionFirst(t *testing.T) {
	aliases := map[string][]string{
		"КоллекцияКолонокТаблицыЗначений.Добавить":      {"ТаблицаЗначений.Колонки.Добавить", "ValueTable.Columns.Add"},
		"СправочникМенеджер.НайтиПоНаименованию":        {"Справочники.НайтиПоНаименованию", "Catalogs.FindByDescription"},
		"СправочникМенеджер.НайтиПоКоду":                {"Справочники.НайтиПоКоду", "Catalogs.FindByCode"},
		"СправочникМенеджер.ПустаяСсылка":               {"Справочники.ПустаяСсылка", "Catalogs.EmptyRef"},
		"СправочникМенеджер.СоздатьЭлемент":             {"Справочники.СоздатьЭлемент", "Catalogs.CreateItem"},
		"ДокументМенеджер.СоздатьДокумент":              {"Документы.СоздатьДокумент", "Documents.CreateDocument"},
		"ДокументМенеджер.НайтиПоНомеру":                {"Документы.НайтиПоНомеру", "Documents.FindByNumber"},
		"РегистрСведенийМенеджер.СоздатьМенеджерЗаписи": {"РегистрыСведений.СоздатьМенеджерЗаписи", "InformationRegisters.CreateRecordManager"},
		"РегистрСведенийМенеджер.СоздатьНаборЗаписей":   {"РегистрыСведений.СоздатьНаборЗаписей", "InformationRegisters.CreateRecordSet"},
		"РегистрСведенийМенеджерЗаписи.Записать":        {"МенеджерЗаписи.Записать", "RecordManager.Write"},
		"РегистрСведенийМенеджерЗаписи.Прочитать":       {"МенеджерЗаписи.Прочитать", "RecordManager.Read"},
		"РегистрСведенийНаборЗаписей.Записать":          {"НаборЗаписей.Записать", "RecordSet.Write"},
		"КопироватьФайл":                                {"CopyFile"},
		"УникальныйИдентификатор":                       {"Новый УникальныйИдентификатор", "New UUID"},
		"РежимЗаписиДокумента.ОтменаПроведения":         {"DocumentObject.UndoPosting", "ДокументОбъект.ОбработкаУдаленияПроведения"},
		"ОбщийМодуль":             {"ОбщегоНазначения.СообщитьПользователю"},
		"ДокументОбъект.Движения": {"Движения", "RegisterRecords"},
	}
	position := make(map[string]int, len(BuiltinFunctions))
	var queries []string
	names := make([][]string, len(BuiltinFunctions))
	for i, f := range BuiltinFunctions {
		position[f.Name+"/"+f.NameEn] = i
		names[i] = append([]string{f.Name, f.NameEn}, aliases[f.Name]...)
		for _, n := range names[i] {
			queries = append(queries, n, strings.ToUpper(n), strings.ToLower(n))
		}
	}
	if len(position) != len(BuiltinFunctions) {
		t.Fatalf("%d of %d functions have a pair of names of their own", len(position), len(BuiltinFunctions))
	}
	for key := range aliases {
		found := false
		for _, f := range BuiltinFunctions {
			found = found || f.Name == key
		}
		if !found {
			t.Fatalf("missing alias target %s", key)
		}
	}
	queries = append(queries, "", "Стр", "Лог", "UndoPosting", "RecordSet", "UUID", "CopyFile", "СообщитьПользователю", "НетТакогоИмени")
	moved := 0
	for _, query := range queries {
		var exact, partial []Function
		for i, group := range names {
			matches, named := false, false
			for _, name := range group {
				matches = matches || strings.Contains(strings.ToLower(name), strings.ToLower(query))
				named = named || strings.EqualFold(name, query)
			}
			if named {
				exact = append(exact, BuiltinFunctions[i])
			} else if matches {
				partial = append(partial, BuiltinFunctions[i])
			}
		}
		want := append(exact, partial...)
		if len(exact) > 0 && len(partial) > 0 && position[partial[0].Name+"/"+partial[0].NameEn] < position[exact[0].Name+"/"+exact[0].NameEn] {
			moved++
		}
		if got := Search(query); !slices.Equal(got, want) {
			t.Errorf("Search(%q): got %d articles in unexpected order or set, want %d", query, len(got), len(want))
		}
	}
	if moved == 0 {
		t.Fatal("control failed: no exact match moves ahead of a partial match")
	}
}

func TestSearchHelpExactOrPartial(t *testing.T) {
	for _, tc := range []struct{ query, want string }{
		{"Log", "Log"},
		{"Format", "Формат"},
		{"Catalogs.FindByCode", "СправочникМенеджер.НайтиПоКоду"},
	} {
		got := SearchHelp(tc.query)
		if len(got) != 1 || got[0].Name != tc.want {
			t.Errorf("SearchHelp(%q) = %v, want only %q", tc.query, got, tc.want)
		}
	}
	if got, want := SearchHelp("Стр"), Search("Стр"); len(got) < 2 || !slices.Equal(got, want) {
		t.Errorf("partial fallback differs: got %d, want %d", len(got), len(want))
	}
	for _, names := range searchIndex {
		for _, query := range names {
			var want []Function
			for i, group := range searchIndex {
				if slices.Contains(group, query) {
					want = append(want, BuiltinFunctions[i])
				}
			}
			if got := SearchHelp(query); !slices.Equal(got, want) {
				t.Errorf("exact %q: got %d, want %d", query, len(got), len(want))
			}
		}
	}
}
