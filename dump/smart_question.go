package dump

import (
	"slices"
	"strings"
)

// Question punctuation is prose only after a request, never inside BSL.
func questionWords(parts []string) []string { return requestWords(parts, false) }

func requestWords(parts []string, branches bool) []string {
	if len(parts) < 3 {
		return nil
	}
	switch strings.ToLower(parts[0]) {
	case "где", "найди", "покажи", "каким", "какие":
	default:
		return nil
	}
	last := parts[len(parts)-1]
	if strings.HasSuffix(last, "?") || strings.HasSuffix(last, ".") {
		parts[len(parts)-1] = last[:len(last)-1]
	}
	return normalizedWords(parts, branches)
}

func plainWords(parts []string) []string { return normalizedWords(parts, false) }

func normalizedWords(parts []string, branches bool) []string {
	for i, p := range parts {
		if !validMethodName(p) || strings.IndexFunc(p, func(r rune) bool { return !identifierRune(r) }) >= 0 {
			return nil
		}
		parts[i] = smartTermWord(p)
		switch parts[i] {
		case "и", "или":
			if !branches {
				return nil
			}
		case "не", "без", "нет", "но", "ни", "либо", "кроме", "not", "without", "and", "or", "except":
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
	if !table || !qualified || !bound || !validMethodName(binding) || !validMethodName(alias) {
		return MethodEvidence{}
	}
	// With no requested operands this only identifies the actual
	// WHERE in an executed query, never a stand-alone literal.
	if q.owner != "" && (!lookupForm(q.owner, owner, m.name) || !lookupForm(q.field, field, m.name)) {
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

// A request about a field and a limit is distinct from a comparison of
// two owners' like fields. The question can also leave the field open.
type fieldQuestion struct{ owner, field, limit string }

func requestedField(p []string) *fieldQuestion {
	if len(p) < 6 || len(p) > 8 {
		return nil
	}
	prefix, op := p[:len(p)-5], p[len(p)-5:]
	if !((op[0] == "сравнивают" || op[0] == "сравнение") && op[3] == "с" || (op[0] == "проверяют" || op[0] == "проверку") && op[3] == "по") {
		return nil
	}
	q := fieldQuestion{field: op[1], owner: op[2], limit: op[4]}
	switch len(prefix) {
	case 1:
		if prefix[0] != "где" && prefix[0] != "найди" && prefix[0] != "покажи" {
			return nil
		}
	case 2:
		if !slices.Equal(prefix, []string{"каким", "методом"}) {
			return nil
		}
	case 3:
		if prefix[0] != "какие" || prefix[1] != "проверки" && prefix[1] != "методы" {
			return nil
		}
		switch op[1] {
		case "её", "ее", "его", "их":
			q.owner, q.field = prefix[2], op[2]
			if q.field == "параметры" || q.field == "поля" {
				q.field = ""
			}
		default:
			return nil
		}
	}
	if BSLWordStem(q.owner) == "" || BSLWordStem(q.limit) == "" || q.field != "" && BSLWordStem(q.field) == "" {
		return nil
	}
	return &q
}

// Keep the identity of both bound parameters for the shared-name veto.
// Only a self-contained, unambiguous method can supply this proof.
type fieldProof struct {
	MethodEvidence
	owner, limit, field string
}

// Full parameter names can lose a verb ending when stemmed again.
// Require equality with the complete operand, never a prefix.
func boundForm(term, stem, operand, name string) bool {
	return term == operand || stem == operand || lookupForm(term, operand, name)
}

func (q fieldQuestion) assess(lines []string, layout *smartMethodIndex) *fieldProof {
	if layout.incomplete {
		return nil
	}
	owner, limit := BSLWordStem(q.owner), BSLWordStem(q.limit)
	var counts map[string]int
	for i, m := range layout.methods {
		if m.start != m.nameLine || m.end <= m.nameLine {
			continue
		}
		header := lines[m.nameLine-1]
		args := simpleParameters(header, m.name)
		if len(args) != 2 || !boundForm(q.owner, owner, args[0], m.name) || !boundForm(q.limit, limit, args[1], m.name) {
			continue
		}
		e := q.returnedField(lines, m, args)
		if e == nil || !strings.EqualFold(strings.Fields(header)[0], "функция") {
			continue
		}
		if len(layout.methods) != 1 || m.start != 1 || slices.ContainsFunc(lines[m.end:], func(s string) bool { return strings.TrimSpace(s) != "" }) || strings.Contains(header, "//") || !strings.EqualFold(strings.TrimSpace(lines[m.end-1]), "конецфункции") {
			e.owner = ""
		}
		if !e.Confirmed && !(e.Weak && e.owner != "") {
			continue
		}
		// Count only for a usable role, with the same spelling rules as
		// assessMethods even on the first match.
		if layout.uniqueQuestionMethod(i, &counts) {
			return e
		}
	}
	return nil
}

func (layout *smartMethodIndex) uniqueQuestionMethod(i int, counts *map[string]int) bool {
	if len(layout.methods) == 1 {
		return true
	}
	if *counts == nil {
		*counts = layout.nameCounts()
	}
	return layout.separateMethod(i) && (*counts)[methodNameKey(layout.methods[i].name)] == 1
}

// Follow an optional field read and a comparison result to the return.
// Refuse branches, overwrites, arbitrary calls and discarded comparisons.
func (q fieldQuestion) returnedField(lines []string, m smartMethodRange, args []string) *fieldProof {
	owner, limit := args[0], args[1]
	var local, field, result string
	var note []string
	var anchor int
	done, plain := false, true
	for n := m.nameLine + 1; n < m.end; n++ {
		line := strings.TrimSpace(lines[n-1])
		if line == "" {
			continue
		}
		if text, comment := strings.CutPrefix(line, "//"); comment {
			plain = plain && note == nil && local == "" && anchor == 0
			note = plainWords(strings.Fields(strings.TrimSuffix(text, ".")))
			plain = plain && len(note) == 5
			continue
		}
		if result == "" && !strings.ContainsAny(line, "=<>(") {
			return nil
		}
		r := roleTokens(line)
		if done || len(r) < 3 || r[len(r)-1] != ";" {
			return nil
		}
		if result != "" {
			if !r.is("возврат", result, ";") {
				return nil
			}
			done = true
			continue
		}
		if len(r) == 5 && r[0] == "записьжурналарегистрации" && r[1] == "(" && r[3] == ")" {
			// A bare logged member is not an operand or an instruction.
			member, ok := strings.CutPrefix(r[2], "\""+owner+".")
			member, closed := strings.CutSuffix(member, "\"")
			if !ok || !closed || !validMethodName(member) || strings.IndexFunc(member, func(r rune) bool { return !identifierRune(r) }) >= 0 {
				return nil
			}
			continue
		}
		if r[0] == "возврат" {
			done = true
			r = r[1:]
		} else if r[1] == "=" && validMethodName(r[0]) && !slices.Contains(args, r[0]) && r[0] != local {
			if len(r) == 6 && r[2] == owner && r[3] == "." && local == "" {
				local, field = r[0], r[4]
				continue
			}
			result, r = r[0], r[2:]
		} else {
			return nil
		}
		if len(r) >= 6 && r[0] == owner && r[1] == "." && (field == "" || field == r[2]) {
			field, r = r[2], r[3:]
		} else if local != "" && len(r) > 0 && r[0] == local {
			r = r[1:]
		} else {
			return nil
		}
		if len(r) < 3 || len(r) > 4 || r[len(r)-2] != limit || !validMethodName(field) {
			return nil
		}
		switch strings.Join(r[:len(r)-2], "") {
		case "=", "<", ">", "<=", ">=", "<>":
		default:
			return nil
		}
		anchor = n
	}
	if !done || anchor == 0 {
		return nil
	}
	e := &fieldProof{MethodEvidence: MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: anchor}, field: field, limit: limit}
	if plain && (note == nil || (note[0] == "сравнение" && note[3] == "с" || note[0] == "проверка" && note[3] == "по") &&
		boundForm(note[1], BSLWordStem(note[1]), field, m.name) && boundForm(note[2], BSLWordStem(note[2]), owner, m.name) && boundForm(note[4], BSLWordStem(note[4]), limit, m.name)) {
		e.owner = owner
	}
	stem := BSLWordStem(q.field)
	if q.field == "" || boundForm(q.field, stem, field, m.name) {
		e.Confirmed, e.Strength, e.Concepts = true, 2, 2
	} else if e.owner != "" && !strings.Contains(smartTermWord(m.name), stem) && !strings.Contains(field, stem) && !strings.Contains(local, stem) && !strings.Contains(result, stem) {
		e.Weak = true
	}
	return e
}
