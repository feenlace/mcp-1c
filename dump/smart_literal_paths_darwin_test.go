package dump

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2/search"
)

// Interrupt a warm search after the hidden declaration has justified
// removal but before the final source check.
func TestLiteralPaths(t *testing.T) {
	const (
		query     = "северный причал"
		external  = "Функция Признак()\nВозврат Истина;\nКонецФункции\n"
		reference = "ОбщийМодуль.Другое.Модуль"
	)
	for _, name := range []string{"outsideFile", "outsideDir", "root", "sameStamp", "absolute", "fromAbsolute", "permission"} {
		t.Run(name, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			parent := t.TempDir()
			dir := filepath.Join(parent, "dump")
			writeBSLTB(t, dir, "CommonModules/Текст/Ext/Module.bsl", "Функция Вид()\nВозврат \"северный причал\";\nКонецФункции\n")
			writeBSLTB(t, dir, "Расширения/Путь/CommonModules/Рейс/Ext/Module.bsl", "Функция Признак()\nВозврат \"западный причал\";\nКонецФункции\n")
			file := writeBSLTB(t, dir, "CommonModules/Другое/Ext/Module.bsl", external)
			info := statTB(t, file)
			idx := newReadOnlyGenIndex(t, dir, t.TempDir())
			check := func(want int) {
				t.Helper()
				rows, st, err := idx.SearchWithStats(SearchParams{Query: query, Limit: 1})
				if err != nil || st.Total != want || len(rows) != 1 || rows[0].Line != 2 || rows[0].Module != "ОбщийМодуль.Текст.Модуль" {
					t.Fatal(st, err)
				}
			}
			check(1)

			saved := filepath.Join(dir, "saved")
			if name == "fromAbsolute" {
				must(os.Rename(file, saved))
				must(os.Symlink(saved, file))
			}
			order := search.SortOrder{&search.SortScore{Desc: true}, &search.SortDocID{}}
			mq, _ := originalSmartQuery(addComposedWords(query))
			words := smartExtraWords(query)
			rank, err := idx.smartRanks(SearchParams{Limit: 5}, mq, order, words, query, smartOperation{})
			must(err)
			list, err := idx.methodCandidates(&rank, mq, order)
			must(err)
			idx.mu.RLock()
			sel := idx.searchSelectionLocked()
			idx.mu.RUnlock()
			paths := &literalPaths{files: make(map[string]os.FileInfo)}
			defer paths.close()
			w, err := idx.resolveMethods(list, &rank, words, query, 1, &sel, paths)
			must(err)
			if w == nil || len(w.checks) != 3 || w.checks[reference] == nil || w.checks[reference].read.id != reference || rank.total != 1 {
				t.Fatal("missing verified hidden source")
			}

			switch name {
			case "root":
				former := filepath.Join(parent, "former")
				must(os.Rename(dir, former))
				must(os.Mkdir(dir, 0700))
				for _, sub := range []string{"CommonModules", "Расширения"} {
					must(os.Rename(filepath.Join(former, sub), filepath.Join(dir, sub)))
				}
				if w.current(idx) {
					t.Fatal("root replaced")
				}
				return
			case "outsideFile", "outsideDir":
				outside := writeBSLTB(t, parent, "outside/Module.bsl", strings.Replace(external, "Истина", "СВЕТЛО", 1))
				setModTime(t, outside, info.ModTime())
				link := file
				if name == "outsideDir" {
					link, outside = filepath.Dir(file), filepath.Dir(outside)
				}
				must(os.Rename(link, saved))
				must(os.Symlink(outside, link))
				if w.current(idx) {
					t.Fatal("external link accepted")
				}
				if body, ok := idx.GetContent(reference); ok || body != "" {
					t.Fatal("external bytes served")
				}
				check(2)
				must(os.Remove(link))
				must(os.Rename(saved, link))
			case "absolute":
				must(os.Rename(file, saved))
				must(os.Symlink(saved, file))
				if !w.current(idx) {
					t.Fatal("same internal file rejected")
				}
				check(1)
				must(os.Remove(file))
				must(os.Rename(saved, file))
			case "sameStamp", "fromAbsolute":
				if name == "sameStamp" {
					must(os.Rename(file, saved))
				} else {
					must(os.Remove(file))
				}
				must(os.WriteFile(file, []byte(strings.Replace(external, "Истина", "СВЕТЛО", 1)), 0600))
				setModTime(t, file, info.ModTime())
				if stampOf(statTB(t, file)) != stampOf(info) || w.current(idx) {
					t.Fatal("different hidden file under same stamp")
				}
				must(os.Remove(file))
				must(os.Rename(saved, file))
			case "permission":
				sub := filepath.Dir(file)
				mode := statTB(t, sub).Mode().Perm()
				defer func() { must(os.Chmod(sub, mode)) }()
				must(os.Chmod(sub, 0111))
				f, err := os.Open(sub)
				if err == nil {
					f.Close()
					t.Skip("directory read permission not enforced")
				}
				if !errors.Is(err, os.ErrPermission) {
					t.Fatal(err)
				}
				_, err = os.Stat(file)
				must(err)
				if !w.current(idx) {
					t.Fatal("traversable file rejected")
				}
				check(1)
				must(os.Chmod(sub, 0))
				if _, err = os.Stat(file); !errors.Is(err, os.ErrPermission) {
					t.Skip("traversal permission not enforced")
				}
				if w.current(idx) {
					t.Fatal("permission denial ignored")
				}
				check(2)
				must(os.Chmod(sub, mode))
			}
			check(1)
			must(os.WriteFile(file, []byte(external+"// Вызвать Признак()\n"), 0600))
			check(2)
		})
	}
}
