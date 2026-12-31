package dump

import (
	"math/bits"
	"slices"
	"strings"
	"unicode"

	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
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

func lookupAction(word string, joint bool) bool {
	switch word {
	case "ищут", "ищется":
		return true
	case "выбирают", "подбирают", "отбирают":
		return joint
	}
	return false
}

func requestedLookup(parts []string) *lookupRequest {
	if len(parts) < 5 {
		return nil
	}
	if !(parts[0] == "где" && lookupAction(parts[1], false) || (parts[0] == "покажи" || parts[0] == "найди") && parts[1] == "поиск") {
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

// Preserve the written query for direct scoring. Only a single, unquoted
// question about a location can supply additional evidence from statements.
type proseQuery struct {
	rare     *methodCandidate
	required uint64
	words    methodConcepts
	direct   map[string]bool
	original query.Query
	order    search.SortOrder
}

func proseWords(written string, smart smartQuery) *proseQuery {
	text, ok := strings.CutSuffix(strings.TrimSpace(written), "?")
	if !ok {
		return nil
	}
	parts := strings.Fields(text)
	where, start := -1, 0
	for i, part := range parts {
		if strings.HasSuffix(part, ".") {
			if start != 0 || where >= 0 {
				return nil
			}
			start = i + 1
			part = strings.TrimSuffix(part, ".")
		} else {
			part = strings.TrimSuffix(part, ",")
		}
		if part == "" || strings.IndexFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) }) >= 0 || len(SplitBSLIdentifier(part)) != 0 {
			return nil
		}
		switch smartTermWord(part) {
		case "где":
			if where >= 0 {
				return nil
			}
			where = i
		case "и", "или", "новый":
			if part != strings.ToLower(part) || i == 0 || i+1 == len(parts) || bslStopWord(smartTermWord(parts[i+1])) {
				return nil
			}
		case "не", "без", "нет", "но", "ни", "кроме", "либо", "когда", "если", "not", "without", "except", "and", "or", "new":
			return nil
		}
	}
	if where < start || where+2 >= len(parts) {
		return nil
	}
	var words methodConcepts
	for _, w := range smartExtraWords(strings.Join(parts[start:], " ")) {
		if !w.expanded {
			return nil
		}
		switch w.stem {
		case "оператор", "конструктор", "синтаксис", "логическ", "слов", "ключев", "выражен", "конструкц":
			return nil
		}
		if !slices.ContainsFunc(words, func(u smartExtraWord) bool {
			return w.stem != "" && u.stem == w.stem || slices.Contains(BSLSearchAliases(w.term), u.term)
		}) {
			words = append(words, w)
		}
	}
	if len(words) < 3 || len(words) > 64 {
		return nil
	}
	q := &proseQuery{words: words, direct: map[string]bool{}}
	for _, part := range smart.parts {
		for _, forms := range part.all {
			for _, form := range forms {
				q.direct[smartTermWord(form)] = true
			}
		}
	}
	return q
}

// Count distinct operands within one statement. A heading, a called
// name, a comment and a string literal cannot establish the operation.
func (words methodConcepts) statement(lines []string, layout *smartMethodIndex, required uint64) (best MethodEvidence, matched int) {
	if layout.incomplete {
		return
	}
	var write bool
	var counts map[string]int
	var tokens []methodToken
	for i, m := range layout.methods {
		if !layout.uniqueQuestionMethod(i, &counts) {
			continue
		}
		previous, previousRows, previousWrite := best, matched, write
		var mask, first, present uint64
		var predicate bool
		var anchor, weight, rows int
		quoted, header, separate := false, true, false
		for n := m.nameLine; n < m.end; n++ {
			if required != 0 && layout.codeEnds[n-1] == 0 {
				continue // A preprocessor directive cannot supply a component or operand.
			}
			line := lines[n-1]
			var ok bool
			tokens, _, ok = methodTokens(line, &quoted, tokens)
			if !ok {
				return MethodEvidence{}, 0
			}
			var row, operand uint64
			var comparing, qualified bool
			for j, tok := range tokens {
				if header {
					header = tok.word != ")"
					continue
				}
				if required != present && (tok.identifier || tok.word == "") {
					present |= words.exactParts(line[tok.start:tok.end], required&^present)
				}
				if tok.word == ";" || strings.EqualFold(tok.word, "тогда") || strings.EqualFold(tok.word, "then") || strings.EqualFold(tok.word, "цикл") || strings.EqualFold(tok.word, "do") {
					// Prefer an update of the matched field to its guard in
					// the same method. Do not reorder equally supported methods.
					assignment := len(tokens) > 4 && tokens[0].identifier && tokens[1].word == "." && tokens[2].identifier && tokens[3].word == "=" && tok.word == ";" && anchor == n
					if count := bits.OnesCount64(mask); separate && count > 1 && (count > best.Concepts || count == best.Concepts && best.StartLine == m.start && assignment && !write) {
						write = assignment
						best = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: anchor, Concepts: count}
						matched = rows
					}
					predicate, operand, comparing = false, 0, false
					mask, first, row, anchor, weight, rows, separate = 0, 0, 0, 0, 0, 0, false
					continue
				}
				switch smartTermWord(tok.word) {
				case "если", "иначеесли", "if", "elsif", "возврат", "return":
					predicate = true
				case "и", "или", "and", "or":
					operand, comparing = 0, false
				case "=", "<", ">":
					comparing = predicate && operand != 0
				}
				if !tok.identifier || j+1 < len(tokens) && tokens[j+1].word == "(" || strings.EqualFold(tok.word, "новый") || strings.EqualFold(tok.word, "new") {
					continue
				}
				// A call may open on the next executable line. Its name
				// remains searchable, but it is not an independent operand.
				if required != 0 && j+1 == len(tokens) && opensCall(lines, layout, n, m.end) {
					continue
				}
				found := words.token(line[tok.start:tok.end]) &^ required
				if found == 0 {
					continue
				}
				// A comparison of a scalar with a field can locate an
				// existing hit, but cannot supply two distinct concepts.
				field := j > 0 && tokens[j-1].word == "."
				if !comparing {
					operand, qualified = found, field
				} else if best.Anchor == 0 && field != qualified && operand&found != 0 {
					best = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: n, Concepts: 1}
				}
				if first == 0 {
					first = found
				}
				separate = separate || first != found
				if row == 0 {
					rows++
				}
				row |= found
				mask |= found
				if count := bits.OnesCount64(row); count > weight {
					weight, anchor = count, n
				}
			}
		}
		if present != required {
			best, matched, write = previous, previousRows, previousWrite
		}
	}
	return
}

// Only the actual component can bind this method. A literal may carry it,
// but cannot contribute an operand to the independent statement.
func (words methodConcepts) exactParts(raw string, required uint64) uint64 {
	var present uint64
	smartWordRanges(raw, func(start, end int) bool {
		for _, part := range SplitBSLIdentifier(raw[start:end]) {
			word := smartTermWord(part)
			for mask := required; mask != 0; mask &= mask - 1 {
				i := bits.TrailingZeros64(mask)
				if words[i].term == word {
					present |= 1 << i
				}
			}
		}
		return present != required
	})
	return present
}

func opensCall(lines []string, layout *smartMethodIndex, next, end int) bool {
	for i := next; i < end; i++ {
		code := strings.TrimSpace(lines[i][:layout.codeEnds[i]])
		if code != "" {
			return code[0] == '('
		}
	}
	return false
}

// Every matching indexed word must be an actual BSL operator. In particular
// raw index matches in comments and strings cannot be dismissed this way.
func (q *proseQuery) onlySyntax(c *methodCandidate) bool {
	layout := c.read.entry.methods
	if layout.incomplete {
		return false
	}
	var tokens []methodToken
	var quoted, condition, seen, dot bool
	for _, line := range c.lines {
		var ok bool
		tokens, _, ok = methodTokens(line, &quoted, tokens)
		if !ok {
			return false
		}
		// Match physical offsets too. A quoted or qualified mention of the
		// same word on this line must not cancel an operator in code.
		active := map[int]int{}
		for _, w := range indexWords(line) {
			if q.direct[NFC(string(w.Term))] {
				active[w.Start] = w.End
			}
			// A named value or advice can carry the adjective even in
			// literal text, comments or a qualified member.
			if q.direct["новый"] {
				for name := range strings.SplitSeq(line[w.Start:w.End], ".") {
					if slices.ContainsFunc(SplitBSLIdentifier(name), func(p string) bool {
						return q.words.token(p) != 0 && BSLWordStem(smartTermWord(p)) == BSLWordStem("новый")
					}) {
						return false
					}
				}
			}
		}
		for j, tok := range tokens {
			qualified := dot
			dot = tok.word == "."
			word := smartTermWord(tok.word)
			if !tok.identifier {
				if word == ";" {
					condition = false
				}
				continue
			}
			if qualified && q.direct[word] {
				return false
			}
			service := false
			switch word {
			case "возврат", "return", "если", "иначеесли", "if", "elsif":
				condition = true
			case "тогда", "then":
				condition = false
			case "и", "или", "and", "or":
				service = condition && j+1 < len(tokens)

			case "новый", "new":
				if q.direct[word] && j+1 < len(tokens) && tokens[j+1].word == "." {
					return false
				}
				if j > 0 && j+1 < len(tokens) && tokens[j+1].identifier {
					switch smartTermWord(tokens[j-1].word) {
					case "возврат", "return", "=", "(", ",":
						service = true
					}
				}
			}
			if service && active[tok.start] == tok.end {
				delete(active, tok.start)
				seen = true
				continue
			}

		}
		if len(active) > 0 {
			return false
		}
	}
	if !seen || quoted || condition {
		return false
	}
	c.evidence, _ = q.words.statement(c.lines, layout, 0)
	return c.evidence.Anchor == 0
}

// A subject followed by conjoined groups of criteria. The flattened list
// supplies possible coordinates, not a claim that every modifier is present.
type rowCriteria [][]string

func selectionCriteria(written string) ([]string, rowCriteria) {
	if !strings.Contains(written, " и ") || !strings.Contains(written, " по ") || !strings.HasSuffix(written, "?") {
		return nil, nil
	}
	parts := requestWords(strings.Fields(written), true)
	by := slices.Index(parts, "по")
	if by < 3 || !lookupAction(parts[by-2], true) || !smartComponent(parts[by-1]) || slices.Contains(parts, "или") || slices.Contains(parts[:by], "и") || proseWords(written, smartQuery{}) == nil {
		return nil, nil
	}
	terms := []string{parts[by-1]}
	groups := rowCriteria{terms}
	start := 1
	for _, word := range append(parts[by+1:], "и") {
		if word == "и" {
			if start == len(terms) {
				return nil, nil
			}
			groups = append(groups, terms[start:])
			start = len(terms)
		} else {
			if len(terms) >= 8 || !smartComponent(word) || slices.Contains(terms, word) {
				return nil, nil
			}
			terms = append(terms, word)
		}
	}
	if len(groups) < 3 {
		return nil, nil
	}
	return terms, groups
}

// A row is selected only when the conjunction binds each criterion to
// a different parameter and the subject to a literal on that same row.
func (q rowCriteria) selectedRow(lines []string, m smartMethodRange) (anchorLine int, complete bool) {
	var raw []string
	args := readParameters(lines[m.nameLine-1], m.name, &raw)
	if len(args) < len(q) || !strings.EqualFold(strings.Fields(lines[m.nameLine-1])[0], "функция") {
		return 0, false
	}
	var row, source string
	var tokens roleLine
	var anchor int
	for n := m.nameLine + 1; n < m.end; n++ {
		if strings.TrimSpace(lines[n-1]) == "" {
			continue
		}
		r := roleTokens(lines[n-1])
		if len(r) == 0 {
			return 0, false
		}
		if row == "" {
			if len(r) == 6 && r[0] == "для" && r[1] == "каждого" && r[3] == "из" && r[5] == "цикл" && slices.Contains(args, r[4]) && !slices.Contains(args, r[2]) && validMethodName(r[2]) {
				// Do not look through an early return or an arbitrary write.
				// A guard may only reject an unfilled input.
				for len(tokens) > 0 {
					if len(tokens) < 12 || !slices.Contains(args, tokens[4]) || !tokens[:12].is("если", "не", "значениезаполнено", "(", tokens[4], ")", "тогда", "возврат", "неопределено", ";", "конецесли", ";") {
						return 0, false
					}
					tokens = tokens[12:]
				}
				row, source = r[2], r[4]
			} else {
				tokens = append(tokens, r...)
			}
			continue
		}
		if anchor == 0 {
			anchor = n
		}
		tokens = append(tokens, r...)
	}
	if len(tokens) < 8 || tokens[0] != "если" {
		return 0, false
	}
	rest := tokens[1:]
	var used []string
	var seen uint64
	for len(rest) >= 6 {
		a := rest[:5]
		if a[1] == "=" {
			a = roleLine{a[2], a[3], a[4], a[1], a[0]}
		}
		if a[0] != row || a[1] != "." || a[3] != "=" || !validMethodName(a[2]) || slices.Contains(used, a[2]) {
			return 0, false
		}
		used = append(used, a[2])
		arg := slices.Index(args, a[4])
		group := -1
		if arg >= 0 && a[4] != source && a[2] == a[4] {
			for i, words := range q[1:] {
				if slices.ContainsFunc(words, func(u string) bool { return matchesPart(u, raw[arg]) }) {
					if group != -1 {
						return 0, false
					}
					group = i + 1
				}
			}
		} else if lit, ok := strings.CutPrefix(a[4], "\""); ok && strings.HasSuffix(lit, "\"") {
			// A literal in a description or historical field cannot
			// classify the selected operation. Require the whole field.
			if !rowOperationField(a[2]) {
				return 0, false
			}
			word := strings.TrimSuffix(lit, "\"")
			if smartComponent(word) && matchesPart(q[0][0], word) {
				group = 0
			}
		}
		if group < 0 || seen&(1<<group) != 0 {
			return 0, false
		}
		seen |= 1 << group
		if rest[5] != "и" {
			break
		}
		rest = rest[6:]
	}
	if seen == (1<<len(q))-1 && len(rest) >= 12 && rest[5:12].is("тогда", "возврат", row, ";", "конецесли", ";", "конеццикла") {
		return anchor, rest[12:].is(";", "возврат", "неопределено", ";")
	}
	return 0, false
}

func rowOperationField(field string) bool {
	return field == "операция" || field == "видоперации" || field == "типоперации"
}

// Weak evidence is narrower than a positive match. Account for the entire
// module, including the end of each declaration and text outside the pair.
func (q rowCriteria) independentUpdate(b *MethodBody, target, other smartMethodRange) bool {
	lines := b.lines
	for n, line := range lines {
		i := n + 1
		if i >= target.start && i <= target.end || i >= other.start && i <= other.end {
			continue
		}
		if strings.TrimSpace(line) != "" {
			return false
		}
	}
	if target.start != target.nameLine || other.start != other.nameLine ||
		!roleTokens(lines[target.end-1]).is("конецфункции") || !roleTokens(lines[other.end-1]).is("конецпроцедуры") ||
		strings.Contains(lines[target.nameLine-1], "//") || !b.declarationOnly(target.name) || !b.declarationOnly(other.name) {
		return false
	}
	// The collection can mention the subject. No criterion or qualifier
	// can participate in the rival, even as a component of a field name.
	var terms []string
	for _, group := range q[1:] {
		terms = append(terms, group...)
	}
	criteria := methodConcepts(smartExtraWords(strings.Join(terms, " ")))
	for _, w := range criteria {
		if w.stem != "" && len(w.stem) < len(w.term) {
			criteria = append(criteria, smartExtraWord{term: w.stem})
		}
	}
	if !disjointQuestion(criteria, lines[other.start-1:other.end]) {
		return false
	}
	header := lines[other.nameLine-1]
	args := simpleParameters(header, other.name)
	h := roleTokens(header)
	if len(args) < 1 || len(h) == 0 || h[0] != "процедура" {
		return false
	}
	var r roleLine
	for _, line := range lines[other.nameLine : other.end-1] {
		if strings.TrimSpace(line) != "" {
			t := roleTokens(line)
			if len(t) == 0 {
				return false
			}
			r = append(r, t...)
		}
	}
	if len(r) < 7 || !r[:7].is("для", "каждого", r[2], "из", r[4], "цикл", "если") ||
		!validMethodName(r[2]) || slices.Contains(args, r[2]) || !slices.Contains(args, r[4]) {
		return false
	}
	row, source := r[2], r[4]
	r = r[7:]
	// Explain the rival's last component only in its own declaration,
	// input collection and current row. Do not mask an entire interval.
	if parts := SplitBSLIdentifier(other.name); len(parts) > 1 {
		tail := declarationTerm(smartTermWord(parts[len(parts)-1]))
		if tail == "" {
			return false
		}
		if strings.Contains(smartTermWord(strings.Join(lines[target.start-1:target.end], "\n")), tail) {
			return false
		}
		for _, t := range h[2:] {
			if t != source && strings.Contains(t, tail) {
				return false
			}
		}
		for i, t := range r {
			receiver := t == row && i+1 < len(r) && r[i+1] == "."
			if !receiver && strings.Contains(t, tail) {
				return false
			}
		}
	}
	return r.skipsThenWrites(row, source, args)
}

// A guard over fields of this row can only skip it. The remainder
// assigns scalar labels to this same row, never to an output argument.
func (r roleLine) skipsThenWrites(row, source string, args []string) bool {
	field := func(t roleLine) bool {
		return t[0] == row && t[1] == "." && validMethodName(t[2]) && !rowOperationField(t[2])
	}
	label := func(t string) bool {
		return len(t) > 2 && t[0] == '"' && t[len(t)-1] == '"' && strings.IndexFunc(t[1:len(t)-1], func(c rune) bool { return !identifierRune(c) }) < 0
	}
	for {
		if len(r) < 7 || !field(r) {
			return false
		}
		switch r[3] {
		case "<", ">":
			if r[4] == "=" || r[3] == "<" && r[4] == ">" {
				r = r[1:]
			}
		case "=":
		default:
			return false
		}
		if !label(r[4]) && (r[4] == source || !slices.Contains(args, r[4])) {
			return false
		}
		r = r[5:]
		if r[0] != "или" && r[0] != "и" {
			break
		}
		r = r[1:]
	}
	if len(r) < 13 || !r[:5].is("тогда", "продолжить", ";", "конецесли", ";") {
		return false
	}
	r = r[5:]
	for len(r) >= 6 {
		if !field(r) || r[3] != "=" || !label(r[4]) || r[5] != ";" {
			return false
		}
		r = r[6:]
	}
	return r.is("конеццикла", ";")
}
