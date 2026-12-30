package dump

import (
	"slices"
	"strings"
)

// Question punctuation is prose only after a request, never inside BSL.
func questionWords(parts []string) []string {
	if len(parts) < 3 {
		return nil
	}
	switch strings.ToLower(parts[0]) {
	case "где", "найди", "покажи":
	default:
		return nil
	}
	last := parts[len(parts)-1]
	if strings.HasSuffix(last, "?") || strings.HasSuffix(last, ".") {
		parts[len(parts)-1] = last[:len(last)-1]
	}
	return plainWords(parts)
}

func plainWords(parts []string) []string {
	for i, p := range parts {
		if !validMethodName(p) || strings.IndexFunc(p, func(r rune) bool { return !identifierRune(r) }) >= 0 {
			return nil
		}
		parts[i] = smartTermWord(p)
		switch parts[i] {
		case "не", "без", "нет", "и", "или", "но", "ни", "либо", "кроме", "not", "without", "and", "or", "except":
			return nil
		}
	}
	return parts
}

// Only the owner and criterion provide the joint posting. Any additional
// qualification still has to hold in the method returning the selected row.
type lookupRequest struct {
	owner, field, modifier string
}

func requestedLookup(parts []string) *lookupRequest {
	if len(parts) < 5 {
		return nil
	}
	if !(parts[0] == "где" && (parts[1] == "ищут" || parts[1] == "ищется") || (parts[0] == "покажи" || parts[0] == "найди") && parts[1] == "поиск") {
		return nil
	}
	link := slices.Index(parts, "по")
	if link < 3 || link > 4 || link == 4 && BSLWordStem(parts[2]) != BSLWordStem("ссылка") || len(parts) < link+2 || len(parts) > link+3 {
		return nil
	}
	q := &lookupRequest{owner: parts[link-1], field: parts[len(parts)-1]}
	if BSLWordStem(q.owner) == "" || BSLWordStem(q.field) == "" || BSLWordStem(q.owner) == BSLWordStem(q.field) {
		return nil
	}
	if len(parts) == link+3 {
		q.modifier = BSLWordStem(parts[link+1])
		if q.modifier == "" {
			return nil
		}
	}
	return q
}

// A bare stem needs a complete spelling in the same declaration.
func lookupForm(term, word, name string) bool {
	stem := BSLWordStem(term)
	return stem == BSLWordStem(word) && (IsCompleteBSLWordForm(term, word, stem, false) || slices.ContainsFunc(SplitBSLIdentifier(name), func(part string) bool { return SameName(part, term) }))
}

// A single affirmative requirement can qualify a bound key. Mere
// co-occurrence, alternatives or conflicting notes cannot establish it.
func (q *lookupRequest) requiresKey(note string) bool {
	words := plainWords(strings.Fields(strings.TrimSuffix(strings.TrimSpace(note), ".")))
	n := len(words)
	if n < 3 || BSLWordStem(words[n-2]) != q.modifier || BSLWordStem(words[n-1]) != BSLWordStem(q.field) {
		return false
	}
	if n > 3 && (words[0] != "для" || slices.Contains(words, "если") || slices.Contains(words, "ли")) {
		return false
	}
	switch words[n-3] {
	case "нужен", "нужна", "нужно", "нужны", "необходим", "необходима", "необходимо", "необходимы", "требуется", "требуются":
		return true
	}
	return false
}

// Read a simple sequence of statements with the normal BSL tokenizer.
// Multiline strings retain their physical lines for the eventual citation.
func (q *lookupRequest) evidence(lines []string, m smartMethodRange) MethodEvidence {
	args := simpleParameters(lines[m.nameLine-1], m.name)
	if len(args) != 1 || m.start != m.nameLine || !strings.EqualFold(strings.Fields(lines[m.nameLine-1])[0], "функция") {
		return MethodEvidence{}
	}
	var rows []roleLine
	var row roleLine
	var quoted bool
	var scratch []methodToken
	var sqlText strings.Builder
	explained := q.modifier == ""
	for n := m.nameLine + 1; n < m.end; n++ {
		line := lines[n-1]
		tokens, end, ok := methodTokens(line, &quoted, scratch)
		if !ok {
			return MethodEvidence{}
		}
		scratch = tokens[:0]
		if note, comment := strings.CutPrefix(line[end:], "//"); q.modifier != "" && !quoted && comment {
			if explained || !q.requiresKey(note) {
				return MethodEvidence{}
			}
			explained = true
		}
		for _, tok := range tokens {
			text := smartTermWord(line[tok.start:tok.end])
			if len(rows) == 1 && len(row) == 4 && tok.word == "" {
				if sqlText.Len() != 0 {
					sqlText.WriteByte(' ')
				}
				sqlText.WriteString(strings.TrimPrefix(text, "|"))
				if quoted {
					continue
				}
				text = sqlText.String()
			}
			row = append(row, text)
			if text == ";" || text == "тогда" {
				rows = append(rows, row)
				if len(rows) > 8 {
					return MethodEvidence{}
				}
				row = nil
			}
		}
	}
	if quoted || len(row) > 0 || len(rows) != 8 || !explained || len(rows[1]) != 6 {
		return MethodEvidence{}
	}
	stmt := rows[1][4]
	if len(stmt) < 2 || stmt[0] != '"' || stmt[len(stmt)-1] != '"' || strings.ContainsRune(stmt[1:len(stmt)-1], '"') {
		return MethodEvidence{}
	}
	sql := strings.Fields(stmt[1 : len(stmt)-1])
	from := slices.Index(sql, "из")
	if from < 2 || len(sql) != from+8 || sql[from+2] != "как" || sql[from+4] != "где" || sql[from+6] != "=" {
		return MethodEvidence{}
	}
	owner, table := strings.CutPrefix(sql[from+1], "справочник.")
	alias := sql[from+3]
	field, qualified := strings.CutPrefix(sql[from+5], alias+".")
	binding, bound := strings.CutPrefix(sql[from+7], "&")
	if !table || !qualified || !bound || !validMethodName(binding) || !validMethodName(alias) || !lookupForm(q.owner, owner, m.name) || !lookupForm(q.field, field, m.name) {
		return MethodEvidence{}
	}
	projection := sql[:from]
	if projection[0] != "выбрать" {
		return MethodEvidence{}
	}
	projection = projection[1:]
	if len(projection) >= 2 && projection[0] == "первые" && projection[1] == "1" {
		projection = projection[2:]
	}
	if len(projection) == 3 && slices.Equal(projection[1:], []string{"как", "ссылка"}) {
		projection = projection[:1]
	}
	if len(projection) != 1 || projection[0] != alias+".ссылка" {
		return MethodEvidence{}
	}
	query, selection := rows[0][0], rows[3][0]
	operation := catalogRole{rows: rows, param: args[0]}
	if args[0] == "справочники" || !operation.bindsKey(binding) ||
		!rows[3].is(selection, "=", query, ".", "выполнить", "(", ")", ".", "выбрать", "(", ")", ";") ||
		!rows[4].is("если", selection, ".", "следующий", "(", ")", "тогда") ||
		!rows[5].is("возврат", selection, ".", "ссылка", ";") ||
		!rows[6].is("конецесли", ";") ||
		!rows[7].is("возврат", "справочники", ".", owner, ".", "пустаяссылка", "(", ")", ";") {
		return MethodEvidence{}
	}
	for n := m.end - 1; n > m.nameLine; n-- {
		code := strings.TrimPrefix(strings.TrimSpace(smartCodeLine(lines[n-1])), "|")
		if slices.Contains(strings.Fields(smartTermWord(code)), alias+"."+field) {
			return MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: n, Strength: 2, Concepts: 2, Confirmed: true}
		}
	}
	return MethodEvidence{}
}
