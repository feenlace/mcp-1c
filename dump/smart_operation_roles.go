package dump

import (
	"slices"
	"strings"
)

// OperationConcepts separates a single action with objects from context.
// A paired role instead requires a separate target in the same question.
func OperationConcepts(written string) (terms []string, pair bool) {
	q := proseWords(written, smartQuery{})
	if q == nil {
		return nil, false
	}
	return q.operationTerms(), q.detail != nil || q.unchanged
}

// These are roles of complete clauses. They supply no aliases to
// either search: an unknown action leaves the existing vote intact.
func transferAction(w string) bool { return w == "отправляют" || w == "передают" }
func calculationAction(w string) bool {
	return w == "вычисляют" || w == "рассчитывают" || w == "пересчитывают"
}

func (q *proseQuery) operationTerms() []string {
	if q.destination != "" || q.detail != nil || q.unchanged || len(q.main) < 2 {
		return nil
	}
	p := q.main
	if slices.Contains(p, "или") {
		return nil
	}
	// A recipient before a predicate with its own object and subordinate
	// condition, distinct from a request about the condition itself.
	if q.condition != nil {
		if len(p) == 3 && (strings.HasSuffix(p[0], "у") || strings.HasSuffix(p[0], "ю")) && transferAction(p[1]) && smartComponent(p[2]) {
			return p[1:]
		}
		return nil
	}
	i := slices.IndexFunc(p, func(w string) bool { return lookupAction(w, true) })
	if i >= 0 {
		if i > 0 && p[0] != "при" || slices.Contains(p, "и") {
			return nil
		}
		p = p[i:]
		if len(p) < 4 || p[1] != "самый" || (p[2] != "ранний" && p[2] != "малый") {
			return nil
		}
		for j, w := range p[3:] {
			if w == "в" || w == "на" || w == "после" {
				p = p[:j+3]
				break
			}
		}
		if len(p) >= 4 {
			return p
		}
	} else if q.prefaced && calculationAction(p[0]) {
		// Nominal coordination shares a predicate. A second action does not.
		if j := slices.Index(p, "за"); j > 0 && j+1 < len(p) && !slices.Contains(p[j:], "и") {
			p = p[:j]
		}
		if j := slices.Index(p, "и"); j > 1 && j+2 == len(p) && smartComponent(p[j+1]) {
			return p
		}
	}
	return nil
}

// A standalone comment attached to the declaration can tell the
// reader how to use the result. It is not part of the ranked interval.
func (b *MethodBody) leadingComment(m smartMethodRange) bool {
	return b.leadingVeto(m, false)
}

// A parameterized annotation can point to another handler. Only the
// preposition-only decision requires every intervening annotation to be bare.
func (b *MethodBody) leadingVeto(m smartMethodRange, bareOnly bool) bool {
	for i := m.start - 2; i >= 0; i-- {
		line := strings.TrimSpace(b.lines[i])
		if bareOnly && line == "" {
			continue
		}
		if !strings.HasPrefix(line, "&") {
			if !bareOnly {
				return strings.HasPrefix(line, "//")
			}
			// A continuation may end on a line without the ampersand.
			// Stop only at an established method boundary.
			return !slices.ContainsFunc(b.layout.methods, func(prev smartMethodRange) bool { return prev.end == i+1 })
		}
		if r := roleTokens(line); len(r) == 0 || bareOnly && len(r) != 2 {
			return true
		}
	}
	return false
}

// No skipped instructions or comments. Use the same literal-preserving
// lexer for multiline guards, argument lists and returned projections.
func (b *MethodBody) operationTokens(m smartMethodRange) roleLine {
	return b.operationSource(m, nil)
}

// Preserve the spelling of guard operands when their identifier parts matter.
func (b *MethodBody) operationSource(m smartMethodRange, guard *[]string) roleLine {
	if m.start != m.nameLine || strings.Contains(b.lines[m.nameLine-1], "//") {
		return nil
	}
	last := roleTokens(b.lines[m.end-1])
	if !(last.is("конецфункции") || last.is("конецпроцедуры")) {
		return nil
	}
	var code roleLine
	for _, line := range b.lines[m.nameLine : m.end-1] {
		r, spans := roleSpans(line)
		if guard != nil {
			for i, t := range spans {
				if r[i] == "тогда" {
					guard = nil
					break
				}
				*guard = append(*guard, line[t.start:t.end])
			}
		}
		if len(r) == 0 && strings.TrimSpace(line) != "" {
			return nil
		}
		code = append(code, r...)
	}
	return code
}

// The accumulator is replaced only by a smaller eligible row, and it is
// the result of the function. A comparison in an unrelated guard is not enough.
func (b *MethodBody) minimumRow(q *proseQuery, terms []string, m smartMethodRange, args []string) int {
	if len(terms) < 4 || m.nameLine+4 >= m.end || len(args) < 2 {
		return 0
	}
	r := b.operationTokens(m)
	if len(r) < 12 || !r[1:4].is("=", "неопределено", ";") || !r[4:11].is("для", "каждого", r[6], "из", r[8], "цикл", "если") || !slices.Contains(args, r[8]) {
		return 0
	}
	best, row, source := r[0], r[6], r[8]
	if best == row || slices.Contains(args, best) || slices.Contains(args, row) {
		return 0
	}
	// The sort operand must have the lower bound. Named conditions apply
	// to this same row. The order of the rejection tests is immaterial.
	var key, capacity, owner, bound string
	for r = r[11:]; ; {
		if len(r) < 7 || !r.rowField(row) {
			return 0
		}
		field := r[2]
		r = r[3:]
		switch {
		case r[:3].is("<", "=", "0") && capacity == "":
			capacity, r = field, r[3:]
		case r[:3].is("<", ">", field) && field != source && slices.Contains(args, field) && owner == "":
			owner, r = field, r[3:]
		case r[0] == "<" && r[1] != source && slices.Contains(args, r[1]) && key == "":
			key, bound, r = field, r[1], r[2:]
		default:
			return 0
		}
		if r[0] != "или" {
			break
		}
		r = r[1:]
	}
	if key == "" || bound == owner || key == owner || key == capacity || owner == capacity || !r.is("тогда", "продолжить", ";", "конецесли", ";", "если", best, "=", "неопределено", "или", row, ".", key, "<", best, ".", key, "тогда", best, "=", row, ";", "конецесли", ";", "конеццикла", ";", "возврат", best, ";") {
		return 0
	}
	var anchor int
	var relevant, restricted bool
	for n := m.nameLine + 1; n < m.end; n++ {
		line := b.lines[n-1]
		t, spans := roleSpans(line)
		if t.is(best, "=", row, ";") {
			anchor = n
		}
		for j := 2; j < len(t); j++ {
			if t[j-1] != "." || t[j-2] != row {
				continue
			}
			raw := line[spans[j].start:spans[j].end]
			if t[j] == capacity || t[j] == key {
				relevant = relevant || slices.ContainsFunc(terms[3:], func(w string) bool { return matchesPart(w, raw) })
			}
			if t[j] == owner {
				restricted = restricted || slices.ContainsFunc(q.main, func(w string) bool { return matchesPart(w, raw) })
			}
		}
	}
	if relevant && restricted {
		return anchor
	}
	return 0
}

// A returned structure built entirely from direct fields is a projection,
// not a side effect. Do not look through expressions, calls or extra actions.
func (r roleLine) projection(arg string) bool {
	if len(r) < 9 || !r[:3].is("новый", "структура", "(") || !strings.HasPrefix(r[3], "\"") {
		return false
	}
	for r = r[4:]; len(r) > 1; r = r[4:] {
		if len(r) < 5 || !r[:3].is(",", arg, ".") || !validMethodName(r[3]) {
			return false
		}
	}
	return r.is(")")
}

func limitAction(word string) bool {
	return word == "ограничивают" || word == "ограничить" || word == "ограничивается"
}

// A modifier or the name of the object alone does not identify the
// quantity being increased. Check the actual field, not the temporary.
func limitedSubject(terms []string) (subject, tail []string) {
	if slices.Contains(terms, "и") || slices.Contains(terms, "или") || slices.Contains(terms, "не") {
		return nil, nil
	}
	if len(terms) > 0 && BSLWordStem(terms[0]) == BSLWordStem("новый") {
		terms = terms[1:]
	}
	subject = terms
	for i, term := range terms {
		if term == "тем" || term == "до" || term == "по" || term == "при" {
			subject, tail = terms[:i], terms[i:]
			break
		}
	}
	return subject, tail
}
func limitedField(terms []string, field string, args []string) bool {
	subject, tail := limitedSubject(terms)
	parts := valueParts(field)
	if len(subject) != len(parts) {
		return false
	}
	for i := 1; i < len(subject); i++ {
		if !matchesPart(subject[i], parts[i]) {
			return false
		}
	}
	if matchesPart(subject[0], parts[0]) {
		return true
	}

	// A request for an upper time bound can establish a deadline
	// extension, not a calendar type. Both actual inputs to Min must
	// describe that role for the same subject.
	if len(tail) > 0 && tail[0] == "тем" {
		tail = tail[1:]
	}
	if len(subject) < 2 || BSLWordStem(subject[0]) != BSLWordStem("дата") || len(tail) < 3 || tail[0] != "до" || tail[1] != "какого" {
		return false
	}
	switch tail[2] {
	case "дня", "часа", "момента":
		// With exactly two scalar arguments boundedUpdate proves
		// their use in either order. Reject conflicting qualifiers.
		if len(args) != 3 || !matchesPart("срок", parts[0]) {
			return false
		}
		a, b := deadlineRole(args[1], field), deadlineRole(args[2], field)
		return a != "" && b != "" && a != b
	}
	return false
}

func deadlineRole(arg, field string) string {
	if !matchesPart("срок", arg) {
		return ""
	}
	var role string
	for _, part := range valueParts(arg) {
		word := smartTermWord(part)
		switch word {
		case "срок":
			continue
		case "запрошенный", "предельный":
			if role != "" {
				return ""
			}
			role = word
		default:
			if !matchesPart(word, field) {
				return ""
			}
		}
	}
	return role
}

// The computed bound may update just one input field. Check the guard,
// both operands, the tested field and the final recipient.
func (r roleLine) boundedUpdate(args []string) bool {
	if len(args) < 3 {
		return false
	}
	obj := args[0]
	if len(r) >= 13 && r[:13].is("если", obj, ".", r[3], "<", ">", r[6], "тогда", "возврат", "ложь", ";", "конецесли", ";") && scalarLabel(r[6]) {
		r = r[13:]
	}
	if len(r) < 16 || !r[1:4].is("=", "мин", "(") && !r[1:4].is("=", "min", "(") || r[4] == r[6] || !slices.Contains(args[1:], r[4]) || !slices.Contains(args[1:], r[6]) || !r[7:9].is(")", ";") || r[5] != "," || slices.Contains(args, r[0]) {
		return false
	}
	tmp, field := r[0], r[15]
	return r[9:].is("если", tmp, "<", "=", obj, ".", field, "тогда", "возврат", "ложь", ";", "конецесли", ";", obj, ".", field, "=", tmp, ";", "возврат", "истина", ";")
}

// Compare the actual scalar to a field. Other conjuncts may only
// test a literal or require a populated field on the same input.
func (r roleLine) compares(obj, arg string) bool {
	if len(r) < 7 || r[0] != "возврат" || r[len(r)-1] != ";" {
		return false
	}
	matched := false
	for r = r[1 : len(r)-1]; len(r) > 0; {
		j := slices.Index(r, "и")
		if j < 0 {
			j = len(r)
		}
		part := r[:j]
		switch {
		case j == 5 && part.rowField(obj) && part[3] == "=" && scalarLabel(part[4]):
		case j == 6 && part.is("значениезаполнено", "(", obj, ".", part[4], ")"):
		case j == 5 && (part.is(arg, "=", obj, ".", part[4]) || part.is(obj, ".", part[2], "=", arg)):
			matched = true
		case j == 8 && trimsValue(part[0]) && part.is(part[0], "(", arg, ")", "=", obj, ".", part[7]):
			matched = true
		default:
			return false
		}
		r = r[min(j+1, len(r)):]
	}
	return matched
}

// Resolve a local predicate against the same receiver and actual arguments.
func (b *MethodBody) conditionalWrite(r roleLine, args []string) bool {
	if len(args) < 3 || len(r) < 14 || !r[:14].is("если", "не", r[2], "(", args[0], ",", r[6], ")", "тогда", "возврат", "ложь", ";", "конецесли", ";") || !slices.Contains(args[1:], r[6]) {
		return false
	}
	m := b.layout.uniqueNamedMethod(r[2])
	if m.nameLine == 0 {
		return false
	}
	a := simpleParameters(b.lines[m.nameLine-1], m.name)
	if len(a) != 2 || b.leadingComment(m) || !b.operationTokens(m).compares(a[0], a[1]) {
		return false
	}
	var fields []string
	var state, bound bool
	for r = r[14:]; len(r) >= 6 && r.rowField(args[0]) && r[3] == "=" && r[5] == ";"; r = r[6:] {
		if slices.Contains(fields, r[2]) {
			return false
		}
		fields = append(fields, r[2])
		if slices.Contains(args[1:], r[4]) {
			bound = true
		} else if scalarLabel(r[4]) {
			state = true
		} else {
			return false
		}
	}
	return state && bound && r.is("возврат", "истина", ";")
}

// Exact delegation is not itself proof of the effect. The bound check
// resolves the other end and verifies the returned value and arguments.
func (r roleLine) forward(args []string) bool {
	if len(args) != 2 || len(r) < 10 || slices.Contains(args, r[1]) || !r[:6].is("возврат", r[1], ".", r[3], "(", args[0]) {
		return false
	}
	return r[6:].is(",", args[1], ")", ";") || len(r) == 16 && r[6:].is(",", args[1], ".", r[9], ",", args[1], ".", r[13], ")", ";") && r[9] != r[13]
}

func (b *MethodBody) distinctOperation(q *proseQuery, terms []string, m smartMethodRange) (int, bool) {
	args := simpleParameters(b.lines[m.nameLine-1], m.name)
	if len(args) == 0 {
		return 0, false
	}
	if lookupAction(terms[0], true) {
		if a := b.minimumRow(q, terms, m, args); a > 0 {
			return a, false
		}
	}
	// Context overlap alone never justifies removal. A matching object
	// or its ordinary alias keeps the method, even outside the excerpt.
	var words methodConcepts
	for _, word := range terms[1:] {
		if bslStopWord(word) {
			continue
		}
		for _, form := range append([]string{word}, BSLSearchAliases(word)...) {
			words = append(words, smartExtraWord{term: form, stem: BSLWordStem(form), expanded: true})
		}
	}
	if len(words) == 0 || !disjointQuestion(words, b.lines[m.start-1:m.end]) {
		return 0, false
	}
	r := b.operationTokens(m)
	if len(args) == 1 && len(r) > 2 && r[0] == "возврат" && r[len(r)-1] == ";" && r[1:len(r)-1].projection(args[0]) || r.boundedUpdate(args) || b.conditionalWrite(r, args) {
		return 0, true
	}
	if len(args) == 2 && len(r) > 7 && r[:6].is("для", "каждого", r[2], "из", args[0], "цикл") && !slices.Contains(args, r[2]) && r[6] == "если" && r[7:].skipsThenWrites(r[2], args[0], args) {
		return 0, true
	}
	_, writer := rowCollection(b.lines, m, args)
	return 0, writer
}
