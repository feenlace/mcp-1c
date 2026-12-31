package dump

import (
	"math/bits"
	"slices"
	"strconv"
	"strings"
)

// A partial answer proves only the concepts actually consumed by the
// calculation. A separate accessor can describe a different subject using
// one of those concepts, but must not answer any other part of the question.
func (words methodConcepts) unrelatedAccessor(c, target *methodCandidate, core uint64) bool {
	layout := c.read.entry.methods
	if layout == nil || layout.incomplete || len(layout.methods) != 1 {
		return false
	}
	m := layout.methods[0]
	args := simpleParameters(c.lines[m.nameLine-1], m.name)
	if len(args) != 1 || m.start != m.nameLine || !strings.EqualFold(strings.Fields(c.lines[m.nameLine-1])[0], "Функция") {
		return false
	}
	var note []string
	var field string
	for i, line := range c.lines {
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		if i+1 < m.nameLine || i+1 > m.end {
			return false
		}
		if raw, ok := strings.CutPrefix(text, "//"); ok {
			if note != nil || field != "" {
				return false
			}
			raw = strings.TrimSuffix(raw, ".")
			note = strings.Fields(raw)
			for j, t := range note {
				if len(SplitBSLIdentifier(t)) != 0 {
					return false
				}
				note[j] = smartTermWord(t)
			}
			continue
		}
		if words.text(line) != 0 || strings.Contains(line, "//") {
			return false
		}
		if i+1 == m.end && len(roleTokens(line)) != 1 {
			return false
		}
		if i+1 == m.nameLine || i+1 == m.end {
			continue
		}
		ts := roleTokens(line)
		if len(ts) != 5 || field != "" || ts[0] != "возврат" || ts[1] != args[0] || ts[2] != "." || !validMethodName(ts[3]) || ts[4] != ";" {
			return false
		}
		field = ts[3]
	}
	// Include the input operands, even when only the intermediate and
	// divisor are named in the question. A shared field could be a useful
	// step of the same calculation.
	if field == "" || strings.Contains(smartTermWord(target.read.entry.content), field) || len(note) != 2 && (len(note) != 4 || !bslStopWord(note[2])) {
		return false
	}
	for _, part := range note {
		if _, ok := bslWordLanguage(part); !ok {
			return false
		}
	}
	if phrase := strings.Join(note, " "); len(note) > 2 && (words.token(note[3]) != 0 || !naturalMethods(phrase, smartExtraWords(phrase))) {
		return false
	}
	for i, part := range note[:2] {
		if stem := BSLWordStem(part); part != field && (stem == "" || stem != BSLWordStem(field) || !IsCompleteBSLWordForm(part, field, stem, false)) {
			continue
		}
		mask := words.token(note[1-i])
		if words.token(part) == 0 && bits.OnesCount64(mask) == 1 && mask&core != 0 {
			c.evidence = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Weak: true, Concepts: 1}
			return true
		}
	}
	return false
}

// One complete statement per line. Keep string literals distinct from code,
// including their delimiters, and retain every operator.
type roleLine []string

func (r roleLine) is(tokens ...string) bool { return slices.Equal(r, tokens) }

func roleTokens(line string) roleLine {
	r, _ := roleSpans(line)
	return r
}

func roleSpans(line string) (roleLine, []methodToken) {
	var inString bool
	ts, end, ok := methodTokens(line, &inString, nil)
	if !ok || inString || end != len(line) {
		return nil, nil
	}
	result := make([]string, len(ts))
	for i, t := range ts {
		result[i] = smartTermWord(line[t.start:t.end])
	}
	return result, ts
}

// Preserve complete source ownership. Only unambiguous single-parameter
// methods in base catalog object modules can contribute to this proof.
type catalogRole struct {
	method      smartMethodRange
	param, kind string
	rows        []roleLine
}

func (words methodConcepts) objectRoles(c *methodCandidate, kind string) (string, []catalogRole) {
	id := strings.Split(c.read.id, ".")
	layout := c.read.entry.methods
	if len(id) != 3 || id[0] != kind || id[2] != "МодульОбъекта" || !validMethodName(id[1]) || strings.IndexFunc(id[1], func(r rune) bool { return !identifierRune(r) }) != -1 || layout == nil || layout.incomplete {
		return "", nil
	}
	var roles []catalogRole
	index := 0
	for n, line := range c.lines {
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		if note, ok := strings.CutPrefix(text, "//"); ok {
			if words.text(note) == 0 && !strings.Contains(smartTermWord(note), words[1].term) {
				continue
			}
			if index >= len(roles) || len(roles[index].rows) != 0 || !lookupCaption(note, id[1], roles[index].method.name) {
				return "", nil
			}
			continue
		}
		if index >= len(layout.methods) {
			return "", nil
		}
		m := layout.methods[index]
		row := roleTokens(line)
		if len(row) == 0 {
			return "", nil
		}
		switch {
		case n+1 == m.nameLine:
			args := simpleParameters(line, m.name)
			if len(args) != 1 || args[0] == "справочники" || args[0] == "документы" || args[0] == "этотобъект" || m.start != m.nameLine || !layout.separateMethod(index) || layout.uniqueNamedMethod(m.name).nameLine == 0 {
				return "", nil
			}
			roles = append(roles, catalogRole{method: m, param: args[0], kind: row[0]})
		case n+1 == m.end:
			if len(row) != 1 {
				return "", nil
			}
			index++
		case n+1 > m.nameLine && n+1 < m.end:
			roles[index].rows = append(roles[index].rows, row)
		default:
			return "", nil
		}
	}
	if index != len(layout.methods) {
		return "", nil
	}
	return smartTermWord(id[1]), roles
}

// A bilingual heading is independent only when the operation, owner
// and full parenthetical method name agree. Free-form advice is retained.
func lookupCaption(note, owner, name string) bool {
	prefix, phrase, ok := strings.Cut(strings.TrimSuffix(note, "."), "(")
	caption := strings.Fields(smartTermWord(prefix))
	if !ok || !strings.HasSuffix(phrase, ")") || len(caption) != 4 || !strings.EqualFold(caption[1], owner) || !smartComponent(caption[3]) {
		return false
	}
	terms := strings.Fields(smartTermWord(strings.TrimSuffix(phrase, ")")))
	if len(terms) > 1 && terms[1] == "справочник" {
		terms = slices.Delete(terms, 1, 2)
	}
	if strings.Join(terms, "") != smartTermWord(name) {
		return false
	}
	for _, alias := range BSLSearchAliases("Справочники." + name) {
		parts := SplitBSLIdentifier(memberName(alias))
		if len(parts) >= 3 && strings.EqualFold(parts[1], caption[2]) && (caption[0] == "lookup" || strings.EqualFold(parts[0], caption[0])) {
			return true
		}
	}
	return false
}

// Follow the composed value through its guards to the actual return.
// The optional lookup must test that same value in the same object.
func (m catalogRole) composition(local, key string) (bool, bool) {
	var first, field, result string
	called := false
	for i := 0; i < len(m.rows); i++ {
		row := m.rows[i]
		switch row[0] {
		case "если":
			if first == "" || i+2 >= len(m.rows) || !m.rows[i+1].is("возврат", "\"\"", ";") || !m.rows[i+2].is("конецесли", ";") {
				return false, false
			}
			if result == "" {
				if !row.is("если", "пустаястрока", "(", first, ")", "тогда") {
					return false, false
				}
			} else {
				if len(row) < 8 || !row[:6].is("если", "стрдлина", "(", result, ")", ">") || row[len(row)-1] != "тогда" {
					return false, false
				}
				if _, err := strconv.ParseUint(row[6], 10, 32); err != nil {
					return false, false
				}
				if len(row) > 8 {
					if called || !row[7:len(row)-1].is("или", "значениезаполнено", "(", local, "(", result, ")", ")") {
						return false, false
					}
					called = true
				}
			}
			i += 2
		case "возврат":
			return result != "" && i+1 == len(m.rows) && row.is("возврат", result, ";"), called
		default:
			if len(row) < 9 || !validMethodName(row[0]) || row[0] == m.param || row[0] == local || row[1] != "=" || result != "" {
				return false, false
			}
			expr := row[2:]
			if first != "" {
				if row[0] == first || expr[0] != first || expr[1] != "+" {
					return false, false
				}
				expr = expr[2:]
				if strings.HasPrefix(expr[0], "\"") && expr[1] == "+" {
					expr = expr[2:]
				}
			}
			if key != "" && first != "" {
				if row[0] != key || !expr.formats(m.param) || expr[4] == field {
					return false, false
				}
				result = row[0]
				continue
			}
			if len(expr) != 7 || !validMethodName(expr[4]) || !expr.is("сокрлп", "(", m.param, ".", expr[4], ")", ";") {
				return false, false
			}
			if first == "" {
				first, field = row[0], expr[4]
			} else if field != expr[4] {
				result = row[0]
			} else {
				return false, false
			}
		}
	}
	return false, false
}

// Prove both uses of the existing attribute. Neither a validation failure
// nor deriving a different attribute constitutes assigning this one.
func (m catalogRole) consumes(field string, words methodConcepts) bool {
	if m.kind != "процедура" || len(m.rows) < 7 || m.param == field {
		return false
	}
	for _, r := range m.rows {
		for _, t := range r {
			if strings.HasPrefix(t, "\"") && (words.text(t) != 0 || strings.Contains(t, field)) {
				return false
			}
		}
	}
	rows := m.rows
	if !rows[0].is("если", "пустаястрока", "(", field, ")", "тогда") {
		return false
	}
	if r := rows[1]; len(r) == 5 && strings.HasPrefix(r[2], "\"") && r.is("сообщить", "(", r[2], ")", ";") {
		rows = rows[1:]
	}
	if len(rows) != 7 || !rows[1].is(m.param, "=", "истина", ";") || !rows[2].is("возврат", ";") || !rows[3].is("конецесли", ";") || !slices.Equal(rows[6], rows[3]) {
		return false
	}
	r := rows[5]
	if len(r) != 11 || !validMethodName(r[0]) || r[0] == field || r[0] == m.param || !strings.HasPrefix(r[9], "\"") {
		return false
	}
	_, err := strconv.ParseUint(r[6], 10, 32)
	return err == nil && rows[4].is("если", "пустаястрока", "(", r[0], ")", "тогда") && r.is(r[0], "=", "лев", "(", field, ",", r[6], ")", "+", r[9], ";")
}

// Both result-reading forms require the same query object, text and
// parameter binding before execution. Callers verify the statement layout.
func (m catalogRole) bindsKey(binding string) bool {
	r := m.rows
	q, result := r[0][0], r[3][0]
	return q != "справочники" && result != "справочники" && validMethodName(q) && validMethodName(result) && q != result && q != m.param && result != m.param &&
		r[0].is(q, "=", "новый", "запрос", ";") &&
		r[1].is(q, ".", "текст", "=", r[1][4], ";") &&
		r[2].is(q, ".", "установитьпараметр", "(", "\""+binding+"\"", ",", m.param, ")", ";")
}

// A lookup takes the key as input, binds it to the same table's attribute,
// and returns only a reference on both paths.
func (m catalogRole) lookup(owner, field string, sameKey bool) bool {
	r := m.rows
	if m.kind != "функция" || len(r) != 8 || len(r[1]) != 6 {
		return false
	}
	q, result := r[0][0], r[3][0]
	if q == field || result == field || (m.param == field) != sameKey || !m.bindsKey(m.param) {
		return false
	}
	sql := strings.Join(strings.Fields(r[1][4]), " ")
	return sql == "\"выбрать ссылка из справочник."+owner+" где "+field+" = &"+m.param+"\"" &&
		r[3].is(result, "=", q, ".", "выполнить", "(", ")", ".", "выгрузить", "(", ")", ";") &&
		r[4].is("если", result, ".", "количество", "(", ")", "=", "0", "тогда") &&
		r[5].is("возврат", "справочники", ".", owner, ".", "пустаяссылка", "(", ")", ";") &&
		r[6].is("конецесли", ";") &&
		r[7].is("возврат", result, "[", "0", "]", ".", "ссылка", ";")
}

// Prove that the target's local name, optional direct call and manager
// lookup do not denote the other catalog. No vote is transferred to fusion.
func (words methodConcepts) titleSource(written string, target *methodCandidate) *methodSide {
	owner, a := words.objectRoles(target, "Справочник")
	if owner == "" || len(a) != 2 {
		return nil
	}
	if a[1].method.name == target.evidence.Name {
		a[0], a[1] = a[1], a[0]
	}
	source, neighbor := a[0], a[1]
	local := smartTermWord(neighbor.method.name)
	if source.kind != "функция" || neighbor.kind != "функция" || source.method.name != target.evidence.Name || words.token(source.method.name) != 3 || !completeSmartParameter(words, source.param) || len(neighbor.rows) != 1 {
		return nil
	}
	ok, called := source.composition(local, "")
	if !ok {
		return nil
	}
	count := 1
	if called {
		if !ConfirmsMethodCall(written, source.method.name, target.lines[source.method.start-1:source.method.end], "", local, target.lines[neighbor.method.start-1:neighbor.method.end]) {
			return nil
		}
		count++
	}
	row := neighbor.rows[0]
	if row.is("возврат", "справочники", ".", owner, ".", local, "(", neighbor.param, ",", "истина", ")", ";") {
		count++
	} else if called || len(row) != 12 || !validMethodName(row[3]) || !strings.HasPrefix(row[9], "\"") || !row.is("возврат", "этотобъект", ".", row[3], ".", "найти", "(", neighbor.param, ",", row[9], ")", ";") {
		return nil
	}
	x := words.candidateSide(target)
	if x == nil || strings.Count(x.lower, local) != count {
		return nil
	}
	parts := SplitBSLIdentifier(neighbor.method.name)
	if len(parts) < 2 || words.token(parts[len(parts)-1]) != 2 {
		return nil
	}
	subject := BSLWordStem(smartTermWord(parts[len(parts)-1]))
	// Every subject stem on this side is accounted for by the
	// constructing method's name and the resolved local occurrences.
	if subject == "" || strings.Count(x.lower, subject) != count+1 {
		return nil
	}
	// The two same-named declarations denote different owners. The remaining
	// vetoes (including aliases, reverse references and self-use) still apply.
	x.owned = local
	return x
}

func (words methodConcepts) independentCatalog(written string, target, other *methodCandidate) []*methodCandidate {
	x := words.titleSource(written, target)
	foreign, b := words.objectRoles(other, "Справочник")
	if x == nil || foreign == "" || strings.EqualFold(target.read.id, other.read.id) || len(b) < 2 {
		return nil
	}
	local, field := x.owned, words[1].term
	y := &MethodBody{lines: other.lines, layout: other.read.entry.methods, lower: smartTermWord(other.read.entry.content)}
	var checks []*methodCandidate
	var key, input bool
	for _, m := range b {
		name := smartTermWord(m.method.name)
		text := strings.Join(other.lines[m.method.start-1:m.method.end], "\n")
		mask := words.text(text)
		if mask == 0 {
			// Even a method with no lexical hit could write the field by
			// indirection. Only a separate, named setter is independent.
			if m.kind != "процедура" || len(m.rows) != 1 || m.rows[0][0] == field || !validMethodName(m.rows[0][0]) || !m.rows[0].is(m.rows[0][0], "=", m.param, ";") {
				return nil
			}
			continue
		}
		if mask != 2 {
			return nil
		}
		switch {
		case !key && name == local && m.lookup(foreign, field, false):
			key = true
		case !input && m.consumes(field, words):
			input = true
		default:
			return nil
		}
		if words.methodRemovalVeto(x, words.methodSide(y, name)) {
			return nil
		}
		checks = append(checks, &methodCandidate{read: other.read, drop: true, evidence: MethodEvidence{Name: name}})
	}
	if !key || !input {
		return nil
	}
	return checks
}

func (idx *Index) catalogRoles(w *methodWindow, words methodConcepts, written string, target, other *methodCandidate, sel *SearchSelection) error {
	checks := words.independentCatalog(written, target, other)
	if len(checks) == 0 {
		return nil
	}
	if err := idx.checkedReferences(w, checks, sel, target.read.id); err != nil {
		return err
	}
	other.drop = checks[0].drop && checks[1].drop
	return nil
}
