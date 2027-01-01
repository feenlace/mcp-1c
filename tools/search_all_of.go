package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/feenlace/mcp-1c/dump"
)

// Keep the legacy query decoder and its null/duplicate semantics, while
// distinguishing an explicitly supplied query in the all_of mode.
func validateSearchTerms(raw json.RawMessage, input searchCodeInput) (dump.MethodTerms, error) {
	if input.Mode == "all_of" {
		var presence struct {
			Query json.RawMessage `json:"query"`
		}
		if err := json.Unmarshal(raw, &presence); err != nil {
			return dump.MethodTerms{}, InvalidParams(argumentDecodeError(err))
		}
		if presence.Query != nil {
			return dump.MethodTerms{}, fmt.Errorf("query: в режиме all_of передайте только terms")
		}
		return decodeMethodTerms(input.Terms)
	}
	if input.Terms != nil {
		return dump.MethodTerms{}, fmt.Errorf("terms: поле используется только в режиме all_of, в других режимах передайте query")
	}
	if input.Query == "" {
		return dump.MethodTerms{}, fmt.Errorf("Укажите в query текст для поиска.")
	}
	return dump.MethodTerms{}, nil
}

func decodeMethodTerms(raw json.RawMessage) (dump.MethodTerms, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('[') {
		return dump.MethodTerms{}, fmt.Errorf("terms: укажите массив строк")
	}
	var terms []string
	for dec.More() {
		if len(terms) == dump.MaxMethodTerms {
			return dump.MethodTerms{}, fmt.Errorf("terms: укажите не более %d строк", dump.MaxMethodTerms)
		}
		var term *string
		if err := dec.Decode(&term); err != nil || term == nil {
			return dump.MethodTerms{}, fmt.Errorf("terms: каждый элемент массива должен быть строкой")
		}
		terms = append(terms, *term)
	}
	return dump.PrepareMethodTerms(terms)
}

func searchAllOf(ctx context.Context, index *dump.Index, terms dump.MethodTerms, params dump.SearchParams, opts SearchCodeOptions) (*SearchCodeResult, error) {
	r, err := index.SearchMethods(ctx, terms, params)
	if err != nil {
		return nil, err
	}
	result := &SearchCodeResult{Mode: "all_of", Incomplete: r.Incomplete()}

	var shown []dump.Match
	for _, m := range r.Matches {
		shown = append(shown, dump.Match{Module: m.Module})
	}
	paths := index.SearchResultPaths(r.Selection, shown)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	freshness, err := index.MethodSearchFreshness(ctx, r.Selection)
	if err != nil {
		return nil, err
	}
	if freshness == dump.SearchRetired {
		result.Freshness, result.Text = freshness, opts.freshnessNotice(freshness)
		return result, nil
	}
	var b strings.Builder
	if r.Selection.Empty() {
		b.WriteString(emptyIndexMessage)
	} else {
		if r.Incomplete() {
			fmt.Fprintf(&b, "Просмотр неполный. Модулей без доступного текста: %d; модулей с неподтверждёнными границами методов: %d; файлов, потерянных при совпадении ключей: %d.\n", r.Unscanned, r.Malformed, r.Collapsed)
			if r.Full == 0 {
				b.WriteString("Невозможно установить отсутствие полных совпадений. Проверьте выгрузку, доступ к файлам и границы методов, вызовите reload_dump и повторите поиск.\n")
			}
		}
		fmt.Fprintf(&b, "Полных совпадений по проверенным методам выбранного состава: %d.\n", r.Full)
		if r.Full == 0 && !r.Incomplete() {
			fmt.Fprintf(&b, "Частичных совпадений: %d.\n", r.Partial)
			if params.Namespace != "" && r.Selection.NoExtensions() {
				b.WriteString(noExtensionModulesMessage)
			} else if r.ScopedModules == 0 {
				b.WriteString(noModulesForFiltersMessage)
			} else if r.Partial == 0 {
				b.WriteString("Ничего не найдено по проверенным методам выбранного состава.\n")
			} else {
				b.WriteString("Ближайшие методы:\n")
			}
		}
		fmt.Fprintf(&b, "Показано методов: %d.\n", len(r.Matches))
		for _, m := range r.Matches {
			display := MatchDisplay{DisplayName: m.Module}
			if opts.DisplayMatch != nil {
				display = opts.DisplayMatch(m.Module)
			}
			fmt.Fprintf(&b, "- %s%s, %s, строки %d–%d", display.Prefix, inlineCode(display.DisplayName), inlineCode(m.Name), m.StartLine, m.EndLine)
			if path := paths[m.Module]; path != "" {
				fmt.Fprintf(&b, " (%s)", inlineCode(path))
			}
			fmt.Fprintf(&b, ". Найдено %d из %d.", m.Found(), terms.Count())
			if missing := terms.Missing(m); len(missing) > 0 {
				for i, term := range missing {
					missing[i] = inlineCode(term)
				}
				fmt.Fprintf(&b, " Не хватает: %s.", strings.Join(missing, ", "))
			}
			b.WriteByte('\n')
		}
	}
	freshness, err = index.MethodSearchFreshness(ctx, r.Selection)
	if err != nil {
		return nil, err
	}
	if freshness == dump.SearchRetired {
		result.Freshness, result.Text = freshness, opts.freshnessNotice(freshness)
		return result, nil
	}
	if freshness == dump.SearchCurrent && !r.Selection.Empty() && !r.Incomplete() && r.Full == 0 && r.Partial == 0 {
		age, known := r.Selection.CheckAge()
		b.WriteString("\n" + searchCheckHint(age, known))
	}
	if freshness == dump.SearchRefreshing || freshness == dump.SearchStale {
		b.WriteString("Ответ предварительный, по известному составу выгрузки. Повторите поиск после обновления индекса.\n")
	}
	result.Freshness, result.Shown, result.Text = freshness, len(r.Matches), b.String()
	if notice := opts.freshnessNotice(freshness); notice != "" {
		result.Text = noticedBody(result.Text, notice, false)
	}
	return result, nil
}
