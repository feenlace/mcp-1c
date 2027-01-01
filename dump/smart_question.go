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

type moveConstraint struct {
	item, actor      string
	retained         []string
	reschedule       bool
	pickup           bool
	release, session bool
}

// Preserve the written query for direct scoring. Only a single, unquoted
// question about a location can supply additional evidence from statements.
type proseQuery struct {
	moveConstraint
	module, declaration string
	pick                []string
	adjunct             bool
	reject              string
	bound               int
	probes              []string
	moving              bool
	boundary            bool
	main                []string
	prefaced            bool
	unchanged           bool
	condition           methodConcepts
	ways                methodConcepts
	detail              methodConcepts
	destination         string
	rare                *methodCandidate
	required            uint64
	words               methodConcepts
	direct              map[string]bool
	original            query.Query
	order               search.SortOrder
}

// QuestionFrame reports only grammatical words in one ordinary question.
// A preposition says nothing about the role of a source occurrence.
func QuestionFrame(written string) (ordinary bool, prepositions []string) {
	q := parseProse(written, smartQuery{}, true)
	if q == nil || q.declaration != "" {
		return false, nil
	}
	var prev string
	for word := range strings.FieldsSeq(written) {
		switch prev {
		case "на", "при", "по", "для", "в", "с", "к", "из":
			if smartComponent(strings.TrimRight(word, ",.?")) && !slices.Contains(prepositions, prev) {
				prepositions = append(prepositions, prev)
			}
		}
		if prev == "" || strings.HasSuffix(prev, ".") {
			word = strings.ToLower(word)
		}
		prev = word
	}
	return true, prepositions
}

func proseWords(written string, smart smartQuery) *proseQuery {
	return parseProse(written, smart, false)
}

func questionHead(text string, frame bool) bool {
	found := false
	for word := range strings.FieldsSeq(text) {
		subject := strings.EqualFold(word, "какая")
		if strings.EqualFold(word, "где") || strings.EqualFold(word, "какие") || subject {
			if found || subject && !frame {
				return false
			}
			found = true
		}
	}
	return found
}

func parseProse(written string, smart smartQuery, frame bool) *proseQuery {
	text, suffix, marked := strings.Cut(strings.TrimSpace(written), "?")
	if !marked && !questionHead(text, frame) && (frame || len(smart.parts) == 0 || !strings.HasPrefix(strings.ToLower(text), "каким ")) {
		return nil
	}
	parts := strings.Fields(text)
	if module, name := qualifiedDeclaration(parts); suffix == "" && name != "" {
		return &proseQuery{module: module, declaration: name}
	}
	bySubject := false
	where, start, clauseEnd, mainEnd := -1, 0, len(parts), len(parts)
	q := &proseQuery{direct: map[string]bool{}}
	if changes := boundaryTerms(text, suffix); changes != nil {
		if marked && !questionHead(text, frame) {
			return nil
		}
		q.probes, q.boundary = changes, true
		q.words = smartExtraWords(text)
		return q
	}
	if suffix == "" && holdingLimit(parts) {
		q.probes = []string{"срок", "мин"}
	}
	if suffix != "" {
		// A second request is not a qualification of the first one.
		forms := normalizedWords(strings.Fields(strings.TrimSuffix(suffix, ".")), true)
		link := slices.Index(parts, "и")
		if len(forms) != 7 || forms[0] != "подойдёт" && forms[0] != "подойдет" ||
			forms[2] != "по" || forms[4] != "или" || forms[5] != "по" || link < 3 || link+4 != len(parts) {
			return nil
		}
		q.ways = smartExtraWords(forms[3] + " " + forms[6])
		q.detail = smartExtraWords(strings.Join(parts[link+2:], " "))
		q.condition = smartExtraWords(parts[link-1])
		if len(q.ways) != 2 || len(q.condition) != 1 || len(q.detail) != 2 || q.detail.token(forms[1]) != 2 {
			return nil
		}
	}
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
		if strings.HasPrefix(part, "«") && strings.HasSuffix(part, "»") && i+1 < len(parts) && strings.HasSuffix(parts[i], ",") && (parts[i+1] == "когда" || parts[i+1] == "если") {
			part = strings.TrimSuffix(strings.TrimPrefix(part, "«"), "»")
			q.destination = smartTermWord(part)
		}
		if part == "" || strings.IndexFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsMark(r) }) >= 0 || len(SplitBSLIdentifier(part)) != 0 {
			return nil
		}
		switch word := smartTermWord(part); word {
		case "каким":
			if i == 0 && suffix == "" && !frame && len(smart.parts) > 0 {
				set := slices.Index(parts, "среди")
				by := slices.Index(parts, "по")
				action := slices.IndexFunc(parts, func(w string) bool {
					return w == "найти" || w == "отобрать" || w == "выбрать" || w == "подобрать"
				})
				if by >= 2 && action > by+2 && (set == action+2 || set == action+3 && matchesPart(parts[action+1], "нужный")) && set+1 < len(parts) && !slices.Contains(parts[action-1:], "и") && !slices.ContainsFunc(parts[by+1:action], func(w string) bool { return strings.HasSuffix(strings.TrimSuffix(w, ","), "ть") }) && !slices.Contains(parts, "или") {
					where = i
					q.pick = parts[set-1 : set]
				}
			}
		case "какая":
			// A question about the responsible subject can identify a
			// grammatical preposition, but never proves the predicate.
			if frame {
				if where >= 0 || i != start || len(parts)-i < 5 {
					return nil
				}
				where, bySubject = i, true
			}
		case "где":
			if where >= 0 {
				return nil
			}
			where = i
		case "и", "или", "новый":
			if bySubject && part != "новый" || part != strings.ToLower(part) || i == 0 || i+1 == len(parts) || bslStopWord(smartTermWord(parts[i+1])) {
				return nil
			}
		case "чтобы":
			if where >= 0 && i > where+2 && q.condition == nil && parts[where+1] == "перенести" {
				q.probes = q.releaseTerms(parts, where, i)
				if q.probes == nil {
					return nil
				}
				q.moving = true
			}
			if q.probes != nil {
				continue
			}
			mainEnd = i
			if q.condition != nil || where != 0 || i < 4 || !strings.HasSuffix(parts[i-1], ",") || !(i+4 == len(parts) || i+5 == len(parts) && parts[i+1] == "сами") || parts[len(parts)-2] != "не" || parts[len(parts)-1] != "менялись" {
				return nil
			}
			// A constraint on mutations alone does not request a result.
			switch smartTermWord(parts[1]) {
			case "собирают", "формируют", "составляют", "возвращают":
			default:
				return nil
			}
			switch smartTermWord(strings.TrimSuffix(parts[2], ",")) {
			case "список", "массив", "коллекцию", "выборку":
			default:
				return nil
			}
			q.condition = smartExtraWords(parts[len(parts)-3])
			if len(q.condition) != 1 {
				return nil
			}
			q.unchanged = true
		case "если", "когда":
			if i == 0 && part == "Если" && q.condition == nil {
				j := slices.Index(parts, "где")
				if j < 3 || !strings.HasSuffix(parts[j-1], ",") {
					return nil
				}
				q.condition = smartExtraWords(strings.Join(parts[1:j], " "))
				if len(q.condition) < 2 {
					return nil
				}
				q.adjunct = true
				continue
			}
			if part == "если" && i >= 4 && parts[i-1] == "даже" && strings.HasSuffix(parts[i-2], ",") && where == 0 && q.condition == nil {
				q.condition = smartExtraWords(strings.Join(parts[i+1:], " "))
				if len(q.condition) < 2 {
					return nil
				}
				mainEnd = i - 1
				q.adjunct = true
				continue
			}
			mainEnd = i
			if where != 0 || i < 4 || i+2 >= len(parts) || q.condition != nil ||
				!strings.HasSuffix(parts[i-1], ",") || part != strings.ToLower(part) {
				return nil
			}
			if q.destination != "" && i == 6 && parts[2] == "переводят" && parts[3] == "в" && parts[i] == "если" && !slices.Contains(parts[i+1:], "и") {
				j := slices.Index(parts, "не")
				if j <= i+1 || j+2 >= len(parts) {
					return nil
				}
				switch parts[j+1] {
				case "выше":
					q.reject = ">"
				case "ниже":
					q.reject = "<"
				default:
					return nil
				}
				q.bound = len(smartExtraWords(strings.Join(parts[i+1:j], " ")))
				q.condition = smartExtraWords(strings.Join(append(slices.Clone(parts[i+1:j]), parts[j+2:]...), " "))
				if q.bound == 0 || q.bound >= len(q.condition) {
					return nil
				}
				continue
			}
			if q.destination != "" {
				// A negative circumstance ends at the comma. The second
				// action must be a positive continuation, never an alternative.
				if i+5 >= len(parts) || parts[len(parts)-3] != "и" || !strings.HasSuffix(parts[len(parts)-4], ",") {
					return nil
				}
				clauseEnd = len(parts) - 3
				if !slices.Contains(parts[i+1:clauseEnd], "не") {
					return nil
				}
				q.detail = smartExtraWords(parts[len(parts)-1])
				if len(q.detail) != 1 {
					return nil
				}
			} else if parts[i-2] == "в" {
				q.destination = smartTermWord(strings.TrimSuffix(parts[i-1], ","))
			}
			q.condition = smartExtraWords(strings.Join(parts[i+1:clauseEnd], " "))
			if len(q.condition) < 2 || q.destination != "" && !smartComponent(q.destination) {
				return nil
			}
		case "не":
			if q.probes != nil && !q.moving {
				continue
			}
			if q.condition == nil || q.ways != nil || i >= clauseEnd || q.destination != "" && q.detail == nil && q.reject == "" {
				return nil
			}
		case "без", "нет", "но", "ни", "кроме", "либо", "not", "without", "except", "and", "or", "new":
			return nil
		}
	}
	if where < start || where+2 >= mainEnd || q.moving && where != start {
		return nil
	}
	if q.condition != nil && q.ways == nil && (slices.Contains(parts[:mainEnd], "и") || slices.Contains(parts[:mainEnd], "или")) {
		return nil
	}
	action := parts[where+1 : mainEnd]
	if q.adjunct || where == start || where > start && smartTermWord(parts[start]) == "при" {
		q.main = action
		q.prefaced = where > start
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
	if len(words) < 3 || len(words)+len(q.ways) > 64 {
		return nil
	}
	q.words = append(words, q.ways...)
	// Recognize the transfer even if the lead-in left q.main empty.
	// Only the fully parsed question can establish its constraints.
	for j, w := range action {
		action[j] = smartTermWord(strings.TrimSuffix(w, ","))
	}
	if q.probes == nil && q.condition == nil {
		switch {
		case slices.Contains(action, "переносится") && slices.Contains(action, "из"):
			q.probes = moveTerms(q.main)
			if q.probes == nil {
				return nil
			}
			q.moving = true
			q.item = q.probes[0]
			q.retained = q.probes[3:]
		case slices.Contains(action, "и") && (slices.Contains(action, "освобождают") || slices.Contains(action, "освободить")):
			if releasedTerms(q.main) == nil {
				return nil
			}
			q.release = true
		default:
			q.probes = extensionTerms(q.main)
		}
	}
	if q.moving || q.release {
		if q.prefaced {
			prefix := parts[start:where]
			if !q.release || len(prefix) < 3 || prefix[1] != "переносе" || !smartComponent(prefix[2]) ||
				len(prefix) > 3 && !roleLine(prefix[3:]).is("на", "другое", "время") {
				return nil
			}
			// A scheduled activity has its own proof, distinct from
			// a request naming the record which receives a new key.
			switch prefix[2] {
			case "самовывоза":
				q.pickup = true
			case "занятия":
				q.session = true
			default:
				q.item = prefix[2]
			}
			q.reschedule = len(prefix) > 3 || q.pickup || q.session
		}
		if start > 0 && !q.moveIntro(parts[:start]) {
			q.retained = []string{""}
		}
	}
	// A bare word sequence is not a request. Without the delimiter
	// require a complete operation or condition, not just "где".
	if q.pick == nil && (!marked || frame) && !bySubject && q.probes == nil && q.condition == nil && len(q.operationTerms()) == 0 {
		if terms, _ := q.semanticTerms(); len(terms) == 0 {
			return nil
		}
	}
	for _, part := range smart.parts {
		for _, forms := range part.all {
			for _, form := range forms {
				q.direct[smartTermWord(form)] = true
			}
		}
	}
	return q
}

// Keep this decision local. Generic method and declaration evidence
// has different requirements and may still apply when the role is unknown.
func (q *proseQuery) operation(lines []string, m smartMethodRange) (int, bool) {
	if q.moving {
		return (&MethodBody{lines: lines}).transfer(m, q.probes[0], q), false
	}
	if m.nameLine+2 >= m.end || q.destination == "" && q.ways == nil && !q.unchanged {
		return 0, false
	}
	if q.reject != "" {
		return q.conditionalWrite(lines, m), false
	}
	args := simpleParameters(lines[m.nameLine-1], m.name)
	if len(args) == 0 {
		return 0, false
	}
	if q.ways != nil {
		return q.update(lines, m, args)
	}
	if q.unchanged {
		if q.condition.token(args[0]) == 0 {
			return 0, false
		}
		return rowCollection(lines, m, args)
	}
	if q.detail != nil && independentMethod(lines, m) {
		if read, _ := rowCollection(lines, m, args); read != 0 {
			return 0, true
		}
	}
	return q.selectedValue(lines, m, args), false
}

// Only a selection in the actual branch can turn an unfiltered condition
// into an answer. Do not look through an early return or an unrelated call.
func (q *proseQuery) selectedValue(lines []string, m smartMethodRange, args []string) int {
	if q.detail != nil {
		return q.recordedValue(lines, m, args)
	}
	var row string
	var guarded, alternative, identified bool
	var field string
	var anchor int
	for n := m.nameLine + 1; n < m.end; n++ {
		line := lines[n-1]
		if strings.TrimSpace(line) == "" {
			continue
		}
		r, ts := roleSpans(line)
		if !guarded {
			if row == "" && len(r) == 6 && r.is("для", "каждого", r[2], "из", r[4], "цикл") && slices.Contains(args, r[4]) && !slices.Contains(args, r[2]) {
				row = r[2]
				continue
			}
			if len(r) != 5 || !r.is("если", r[1], ".", r[3], "тогда") || !(row == r[1] || row == "" && slices.Contains(args, r[1])) {
				return 0
			}
			// Preserve the original boundaries of the compound predicate.
			predicate := line[ts[3].start:ts[3].end]
			if len(SplitBSLIdentifier(predicate)) != len(q.condition) || bits.OnesCount64(q.condition.token(predicate)) != len(q.condition) {
				return 0
			}
			row, guarded = r[1], true
			continue
		}
		if r.is("иначе") && anchor != 0 && !alternative && !identified {
			alternative = true
			continue
		}
		if r.is("конецесли", ";") && !alternative && identified {
			return anchor
		}
		if len(r) != 6 || !r.is(row, ".", r[2], "=", r[4], ";") || !scalarLabel(r[4]) {
			return 0
		}
		if anchor == 0 {
			if r[4] != "\""+q.destination+"\"" {
				return 0
			}
			anchor, field = n, r[2]
		} else if alternative {
			// A choice between two values must concern the same field.
			if r[2] != field || r[4] == "\""+q.destination+"\"" {
				return 0
			}
			alternative, identified = false, true
		} else if r[2] == field || r[4] == "\""+q.destination+"\"" {
			return 0
		}
	}
	return 0
}

// A skip protects the current row. The two following writes must
// establish the quoted value and the requested detail on that row.
func (q *proseQuery) recordedValue(lines []string, m smartMethodRange, args []string) int {
	if len(args) != 2 {
		return 0
	}
	var row, source string
	var guard roleLine
	var bounded bool
	for n := m.nameLine + 1; n < m.end; n++ {
		line := lines[n-1]
		if strings.TrimSpace(line) == "" {
			continue
		}
		r, spans := roleSpans(line)
		if len(r) == 0 {
			return 0
		}
		if row == "" {
			if len(r) == 4 && r.is(r[0], "=", "0", ";") && validMethodName(r[0]) && !slices.Contains(args, r[0]) {
				continue
			}
			if len(r) != 6 || !r.is("для", "каждого", r[2], "из", r[4], "цикл") || !slices.Contains(args, r[4]) || slices.Contains(args, r[2]) {
				return 0
			}
			row, source = r[2], r[4]
			continue
		}
		if len(r) == 6 && r.rowField(row) && r[3] == "=" && r[4] == "\""+q.destination+"\"" && r[5] == ";" {
			if len(guard) == 0 || slices.Contains(guard, "и") || guard[0] != "если" || !bounded || n+1 >= m.end {
				return 0
			}
			next, ts := roleSpans(lines[n])
			if len(next) != 6 || !next.rowField(row) || next[2] == r[2] || next[3] != "=" || !scalarLabel(next[4]) || next[5] != ";" {
				return 0
			}
			if q.detail.token(lines[n][ts[2].start:ts[2].end]) == 0 {
				return 0
			}
			rest := append(guard[1:], r...)
			rest = append(rest, next...)
			if len(rest.afterSkip(row, source, args)) == 12 {
				return n
			}
			return 0
		}
		// A skipped upper range leaves this row at or below the
		// input limit. This proves the guard, not a narrated cause.
		if len(r) >= 6 && (r[0] == "если" || r[0] == "или") && r[1:4].is(row, ".", r[3]) && r[4] == ">" {
			j := 5
			if r[j] == "=" {
				j++
			}
			if j < len(r) && r[j] != source && slices.Contains(args, r[j]) && bits.OnesCount64(q.condition.token(line[spans[3].start:spans[3].end])) >= 2 {
				bounded = true
			}
		}
		guard = append(guard, r...)
	}
	return 0
}

// A guarded update has a literal state and a second field written
// from an input. An alternative is evidence only on this same receiver.
func (q *proseQuery) update(lines []string, m smartMethodRange, args []string) (anchor int, other bool) {
	var guard roleLine
	var receiver, field, second string
	var value, detail, way uint64
	var count int
	for n := m.nameLine + 1; n < m.end; n++ {
		line := lines[n-1]
		if strings.TrimSpace(line) == "" {
			continue
		}
		r, ts := roleSpans(line)
		if len(r) == 0 {
			return 0, false
		}
		if anchor == 0 && (r[0] == "если" || len(guard) > 0) {
			guard = append(guard, r...)
			if len(guard) >= 6 && guard[len(guard)-6:].is("тогда", "возврат", "ложь", ";", "конецесли", ";") {
				for j, t := range guard[:len(guard)-6] {
					if t == "." {
						if j == 0 || !slices.Contains(args, guard[j-1]) || receiver != "" && guard[j-1] != receiver {
							return 0, false
						}
						receiver = guard[j-1]
					}
					if t == "[" || t == ";" || t == "(" && (j == 0 || j >= 2 && guard[j-2] == "." || !proseBuiltin(guard[j-1])) {
						return 0, false
					}
				}
				guard = nil
			}
			continue
		}
		if r.is("возврат", "истина", ";") && n == m.end-1 {
			break
		}
		if len(r) != 6 || r[1] != "." || r[3] != "=" || r[5] != ";" || !slices.Contains(args, r[0]) {
			return 0, false
		}
		raw := func(i int) string { return line[ts[i].start:ts[i].end] }
		switch count {
		case 0:
			if !scalarLabel(r[4]) || receiver != r[0] {
				return 0, false
			}
			anchor, field = n, r[2]
			// A status is one value. A positive component of a negated
			// compound is not evidence of the requested state.
			value = q.condition.label(r[4][1 : len(r[4])-1])
		case 1:
			if r[0] != receiver || r[2] == field || !slices.Contains(args, r[4]) || r[4] == receiver {
				return 0, false
			}
			second = r[2]
			detail = q.detail.token(raw(2))
		case 2:
			if r[0] != receiver || r[2] == field || r[2] == second || !scalarLabel(r[4]) {
				return 0, false
			}
			label := raw(4)
			form := label[1 : len(label)-1]
			if parts := SplitBSLIdentifier(form); len(parts) == 2 && strings.EqualFold(parts[0], "по") {
				form = parts[1]
			}
			way = q.ways.label(smartTermWord(form))
		default:
			return 0, false
		}
		count++
	}
	if value != 0 && detail == 3 && bits.OnesCount64(way) == 1 {
		return anchor, false
	}
	if count == 2 && value == 0 && detail == 1 && independentMethod(lines, m) {
		return 0, true
	}
	return 0, false
}

func (words methodConcepts) label(normalized string) uint64 {
	if len(SplitBSLIdentifier(normalized)) != 0 {
		return 0
	}
	return words.token(normalized)
}

// A known built-in is not necessarily pure. Limit the exception
// to scalar comparisons, bounds and trimming their operands.
func proseBuiltin(word string) bool {
	return word == "значениезаполнено" || word == "valueisfilled" || word == "мин" || word == "макс" || word == "min" || word == "max" || trimsValue(word)
}
func trimsValue(word string) bool {
	switch word {
	case "сокрлп", "trimall", "сокрл", "triml", "сокрп", "trimr":
		return true
	}
	return false
}

// Compare a selection into a fresh array with an update of the input
// rows. Consume the body to the return. In particular a copied reference
// cannot establish the independence of the two collections.
func rowCollection(lines []string, m smartMethodRange, args []string) (anchor int, modifies bool) {
	if m.nameLine+4 >= m.end || !strings.HasPrefix(smartTermWord(strings.TrimSpace(lines[m.nameLine-1])), "функция ") {
		return 0, false
	}
	if len(args) != 2 {
		return 0, false
	}
	init := roleTokens(lines[m.nameLine])
	loop := roleTokens(lines[m.nameLine+1])
	if len(loop) != 6 || !loop.is("для", "каждого", loop[2], "из", args[0], "цикл") || len(init) < 4 {
		return 0, false
	}
	result, row := init[0], loop[2]
	if result == row || !validMethodName(result) || !validMethodName(row) || slices.Contains(args, result) || slices.Contains(args, row) {
		return 0, false
	}
	fresh := init.is(result, "=", "новый", "массив", ";")
	if !fresh && !init.is(result, "=", "0", ";") {
		return 0, false
	}
	var r roleLine
	for n := m.nameLine + 3; n < m.end; n++ {
		line := roleTokens(lines[n-1])
		if len(line) == 0 {
			return 0, false
		}
		if line[0] == result {
			anchor = n
		}
		r = append(r, line...)
	}
	if len(r) < 13 || r[0] != "если" || !r[len(r)-5:].is("конеццикла", ";", "возврат", result, ";") {
		return 0, false
	}
	if !fresh {
		rest := r[1:].afterSkip(row, args[0], args)
		for len(rest) >= 6 && rest[:3].rowField(row) && rest[3] == "=" && scalarLabel(rest[4]) && rest[5] == ";" {
			modifies = true
			rest = rest[6:]
		}
		return 0, modifies && rest.is(result, "=", result, "+", "1", ";", "конеццикла", ";", "возврат", result, ";")
	}
	r = r[1 : len(r)-5]
	for len(r) >= 6 && r.rowField(row) && r[3] == "=" && scalarLabel(r[4]) && r[5] == "и" {
		r = r[6:]
	}
	if len(r) < 23 || !r.rowField(row) || r[3] != "<" {
		return 0, false
	}
	if r[4] == "=" {
		r = r[1:]
	}
	if r[4:10].is(args[1], "тогда", result, ".", "добавить", "(") && r[len(r)-4:].is(")", ";", "конецесли", ";") && r[10:len(r)-4].projection(row) {
		return anchor, false
	}
	return 0, false
}

func (q *proseQuery) soleHit(lines []string, m smartMethodRange) bool {
	if m.start != m.nameLine || !roleTokens(lines[m.end-1]).is("конецфункции") {
		return false
	}
	// Other methods may use the same object. A separate operation
	// or result, even in a compound name, keeps the module.
	terms := slices.DeleteFunc(slices.Clone(q.words), func(w smartExtraWord) bool { return q.condition.token(w.term) != 0 })
	for i, s := range lines {
		if strings.Contains(s, "//") {
			return false
		}
		if i+1 >= m.start && i+1 <= m.end {
			continue
		}
		if terms.text(s) != 0 {
			return false
		}
		for _, w := range indexWords(s) {
			if q.direct[NFC(string(w.Term))] {
				return false
			}
		}
	}
	return true
}

// The wrapper must pass the same collection and bound, and return
// precisely the result of that write.
func (q *proseQuery) forwards(c *methodCandidate, writer *methodCandidate) (smartMethodRange, bool) {
	e := writer.evidence
	if !strings.HasSuffix(smartTermWord(strings.TrimSpace(writer.lines[e.StartLine-1])), "экспорт") {
		return smartMethodRange{}, false
	}
	for _, m := range c.read.entry.methods.methods {
		if m.end != m.nameLine+2 {
			continue
		}
		args := simpleParameters(c.lines[m.nameLine-1], m.name)
		r := roleTokens(c.lines[m.nameLine])
		if len(r) == 10 && r.forward(args) && strings.EqualFold(writer.read.id, "ОбщийМодуль."+r[1]+".Модуль") && strings.EqualFold(e.Name, r[3]) &&
			q.condition.token(args[0]) != 0 && declarationOnly(c, m.name) && q.soleHit(c.lines, m) && unreferencedOutside(c.lines, m, e.Name) {
			return m, true
		}
	}
	return smartMethodRange{}, false
}

func unreferencedOutside(lines []string, m smartMethodRange, name string) bool {
	name = smartTermWord(name)
	for i, line := range lines {
		if (i+1 < m.start || i+1 > m.end) && strings.Contains(smartTermWord(line), name) {
			return false
		}
	}
	return true
}

// Keep a real occurrence even when the assignment cannot prove a
// required property of the move. Only the original anchor rules out syntax.
func (q *proseQuery) statement(lines []string, layout *smartMethodIndex, required uint64) (MethodEvidence, int, bool) {
	e, n := q.words.statement(lines, layout, required)
	if n > 0 && q.release {
		b := MethodBody{lines: lines, layout: layout}
		// A comparison still locates an ordinary hit. Only an assignment
		// can supply a vote for the action.
		if len(q.retained) == 0 && !e.operandWrite(&b, q.main) {
			return e, n, true
		}
		m := layout.uniqueNamedMethod(e.Name)
		if m.nameLine == 0 || b.transferAt(m, q.main[1], q, true) != e.Anchor {
			return MethodEvidence{}, 0, true
		}
	}
	return e, n, e.Anchor != 0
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
	return q.syntaxHit(c, false)
}

// A returned structure can be checked locally only when the entire
// method does nothing but copy named fields of its single argument.
func projectionEnd(c *methodCandidate, n int) int {
	b := MethodBody{lines: c.lines, layout: c.read.entry.methods}
	for _, m := range b.layout.methods {
		if n < m.nameLine || n >= m.end-1 {
			continue
		}
		args := simpleParameters(c.lines[m.nameLine-1], m.name)
		code := b.operationTokens(m)
		if len(args) == 1 && len(code) > 2 && code[0] == "возврат" && code[len(code)-1] == ";" && code[1:len(code)-1].projection(args[0]) {
			for _, label := range strings.Split(strings.Trim(code[4], "\""), ",") {
				if !validMethodName(strings.TrimSpace(label)) {
					return 0
				}
			}
			return m.end - 1
		}
		break
	}
	return 0
}

func (q *proseQuery) syntaxHit(c *methodCandidate, from bool) bool {
	layout := c.read.entry.methods
	strict := q.condition != nil || from
	endCopy := 0
	if layout.incomplete {
		return false
	}
	var tokens []methodToken
	var quoted, condition, seen, dot bool
	for n, line := range c.lines {
		var ok bool
		var end int
		tokens, end, ok = methodTokens(line, &quoted, tokens)
		if !ok || strict && end < len(line) || from && (strings.HasPrefix(strings.TrimSpace(line), "&") || strings.HasPrefix(strings.TrimSpace(line), "#")) {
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
			if strict {
				// Check original identifier components and literal values in
				// every method, including code outside the winning excerpt.
				raw := line[tok.start:tok.end]
				if from {
					if word == "структура" {
						endCopy = projectionEnd(c, n)
					}
					if word == "добавитьобработчик" || word == "удалитьобработчик" || word == "addhandler" || word == "removehandler" || word != "из" && active[tok.start] == tok.end || slices.ContainsFunc(SplitBSLIdentifier(raw), func(p string) bool { return smartTermWord(p) == "из" }) {
						return false
					}
				}
				if word == "[" || word == "выполнить" || word == "execute" || tok.identifier && q.words.token(raw) != 0 || tok.word == "" && (n >= endCopy && !scalarLabel(raw) || q.words.text(raw) != 0) {
					return false
				}
				if tok.identifier && (j+1 < len(tokens) && tokens[j+1].word == "(" || j+1 == len(tokens) && opensCall(c.lines, layout, n+1, len(c.lines))) {
					kind, _ := methodKind(tokens[0].word)
					if !(kind != 0 && j == 1) && (qualified || n >= endCopy && !proseBuiltin(word)) {
						return false
					}
				}
			}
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
			case "из":
				service = from && len(tokens) == 6 && j == 3 && tokens[2].identifier && tokens[4].identifier && strings.EqualFold(tokens[0].word, "для") && strings.EqualFold(tokens[1].word, "каждого") && strings.EqualFold(tokens[5].word, "цикл")
			case "возврат", "return", "если", "иначеесли", "if", "elsif":
				condition = true
				service = q.condition != nil && j == 0 && (word == "если" || word == "if") && j+1 < len(tokens)
			case "не", "not":
				service = q.probes != nil && condition && j > 0 && j+1 < len(tokens) && tokens[j+1].identifier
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
	if strict {
		return true
	} // No operand in any statement.
	var found bool
	c.evidence, _, found = q.statement(c.lines, layout, 0)
	return !found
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
func (r roleLine) rowField(row string) bool {
	return r[0] == row && r[1] == "." && validMethodName(r[2]) && !rowOperationField(r[2])
}

func scalarLabel(t string) bool {
	return len(t) > 2 && t[0] == '"' && t[len(t)-1] == '"' && strings.IndexFunc(t[1:len(t)-1], func(c rune) bool { return !identifierRune(c) }) < 0
}

func (r roleLine) afterSkip(row, source string, args []string) roleLine {
	for {
		if len(r) < 7 || !r.rowField(row) {
			return nil
		}
		switch r[3] {
		case "<", ">":
			if r[4] == "=" || r[3] == "<" && r[4] == ">" {
				r = r[1:]
			}
		case "=":
		default:
			return nil
		}
		if !scalarLabel(r[4]) && (r[4] == source || !slices.Contains(args, r[4])) {
			return nil
		}
		r = r[5:]
		if r[0] != "или" && r[0] != "и" {
			break
		}
		r = r[1:]
	}
	if len(r) < 13 || !r[:5].is("тогда", "продолжить", ";", "конецесли", ";") {
		return nil
	}
	return r[5:]
}

func (r roleLine) skipsThenWrites(row, source string, args []string) bool {
	r = r.afterSkip(row, source, args)
	for len(r) >= 6 {
		if !r.rowField(row) || r[3] != "=" || !scalarLabel(r[4]) || r[5] != ";" {
			return false
		}
		r = r[6:]
	}
	return r.is("конеццикла", ";")
}

// Qualification belongs to a declaration question, never a bare BSL
// expression. A hit on either name alone does not establish a location.
func qualifiedDeclaration(parts []string) (string, string) {
	if len(parts) < 3 {
		return "", ""
	}
	var module, name string
	i := 2
	if strings.EqualFold(parts[i], "метод") {
		i++
	}
	if len(parts) <= i {
		return "", ""
	}
	if strings.Contains(parts[i], ".") {
		full := parts[i]
		if len(parts) > i+1 {
			// A relative clause leaves the named declaration searchable.
			// It does not establish an operation or authorize a removal.
			if len(parts) < i+3 || !strings.HasSuffix(full, ",") || !slices.Contains([]string{"который", "которая", "которое"}, strings.ToLower(parts[i+1])) || plainWords(slices.Clone(parts[i+2:])) == nil {
				return "", ""
			}
			full = strings.TrimSuffix(full, ",")
		}
		module, name, _ = strings.Cut(full, ".")
	} else if i == 3 && len(parts) == 7 {
		if !strings.EqualFold(parts[4], "общего") || !strings.EqualFold(parts[5], "модуля") {
			return "", ""
		}
		quoted := func(s string) string {
			for _, pair := range [][2]string{{"«", "»"}, {"“", "”"}, {"\"", "\""}} {
				if rest, ok := strings.CutPrefix(s, pair[0]); ok && strings.HasSuffix(rest, pair[1]) {
					return strings.TrimSuffix(rest, pair[1])
				}
			}
			return ""
		}
		name, module = quoted(parts[3]), quoted(parts[6])
	}
	if !validMethodName(module) || strings.IndexFunc(module, func(r rune) bool { return !identifierRune(r) }) >= 0 || declarationRequest(append(slices.Clone(parts[:i]), name)) != name || name == "" {
		return "", ""
	}
	return "ОбщийМодуль." + module + ".Модуль", name
}

// The operation must write the requested field on the complement of
// the rejecting comparison. A boolean predicate alone is not a write.
func (q *proseQuery) conditionalWrite(lines []string, m smartMethodRange) int {
	var raw []string
	args := readParameters(lines[m.nameLine-1], m.name, &raw)
	if len(args) != 3 || len(q.main) != 5 {
		return 0
	}
	r := (&MethodBody{lines: lines}).operationTokens(m)
	if len(r) < 13 || r[0] != "если" || r[2] != q.reject || r[1] == r[3] || r[1] == r[5] || r[3] == r[5] || !slices.Contains(args, r[1]) || !slices.Contains(args, r[3]) || !slices.Contains(args, r[5]) {
		return 0
	}
	obj, field, value := r[5], r[7], "\""+q.destination+"\""
	if !r[4:].is("или", obj, ".", field, "=", value, "тогда", "возврат", "ложь", ";", "конецесли", ";", obj, ".", field, "=", value, ";", "возврат", "истина", ";") || !matchesPart(q.main[0], obj) || !matchesPart(q.main[3], field) {
		return 0
	}
	left, right := q.condition[:q.bound], q.condition[q.bound:]
	if bits.OnesCount64(left.token(raw[slices.Index(args, r[1])])) != len(left) || bits.OnesCount64(right.token(raw[slices.Index(args, r[3])])) != len(right) {
		return 0
	}
	for n := m.end - 1; n > m.nameLine; n-- {
		if roleTokens(lines[n-1]).is(obj, ".", field, "=", value, ";") {
			return n
		}
	}
	return 0
}

// A lexical focus only: support for the requested kind of returned
// row is not evidence that every additional selection criterion holds.
func (q *proseQuery) pickedLine(lines []string, layout *smartMethodIndex) int {
	e, _ := q.words.statement(lines, layout, 0)
	if e.Concepts < 2 || e.Anchor+1 >= e.EndLine {
		return 0
	}
	r, t := roleSpans(lines[e.Anchor-1])
	if len(r) != 7 || !r.is("и", r[1], ".", r[3], "=", r[5], "тогда") || !rowOperationField(r[3]) || !scalarLabel(r[5]) || !roleTokens(lines[e.Anchor]).is("возврат", r[1], ";") {
		return 0
	}
	row := lines[e.Anchor-1][t[1].start:t[1].end]
	if q.words.token(row) == 0 || !matchesPart(q.pick[0], r[5][1:len(r[5])-1]) {
		return 0
	}
	return e.Anchor
}
