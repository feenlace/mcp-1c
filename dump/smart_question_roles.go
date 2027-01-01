package dump

import (
	"slices"
	"strings"
)

// QuestionConcepts returns the explicit operands of a supported request.
// The complete question, including qualifications, is still required by AnalyzeMethods.
func QuestionConcepts(written string) []string {
	words, _ := questionOperands(written)
	return words
}

func questionOperands(written string) ([]string, bool) {
	if old := specificQuestionConcepts(written); old != nil {
		return old, false
	}
	q, _ := selectionCriteria(written)
	return q, q != nil
}

func specificQuestionConcepts(written string) []string {
	parts := strings.Fields(written)
	if name := declarationRequest(parts); name != "" {
		return []string{NFC(name)}
	}
	if q := requestedValue(written); q != nil {
		if q.owner != "" {
			return []string{q.owner, q.value}
		}
		if len(q.parts) == 0 {
			return []string{smartTermWord(parts[len(parts)-2]), q.value}
		}
		return append([]string{q.value}, q.parts...)
	}
	words := questionWords(parts)
	if q := requestedLookup(words); q != nil {
		return []string{q.owner, q.field}
	}
	if q := requestedField(words); q != nil {
		if q.field != "" {
			return []string{q.owner, q.field, q.limit}
		}
		return []string{q.owner, q.limit}
	}
	return nil
}

// An independent body must account for the entire result, including
// annotations outside the method. Unrecognized notes never disprove a link.
func independentMethod(lines []string, m smartMethodRange) bool {
	if m.start != 1 || m.start != m.nameLine || m.end <= m.start || strings.Contains(lines[0], "//") {
		return false
	}
	end := smartTermWord(strings.TrimSpace(lines[m.end-1]))
	return (end == "конецфункции" || end == "конецпроцедуры" || end == "endfunction" || end == "endprocedure") &&
		!slices.ContainsFunc(lines[m.end:], func(s string) bool { return strings.TrimSpace(s) != "" })
}

// A possible reference can be explained only by a matching pair
// of independently established roles in the two complete bodies.
type questionLink struct {
	tail                     string
	other                    bool
	writeValue, adviceModule string
}

func (q valueRequest) describes(lines []string, m smartMethodRange, lookup bool) bool {
	noted := false
	for _, line := range lines[m.start : m.end-1] {
		if !strings.Contains(line, "//") {
			continue
		}
		text, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
		if !ok || noted {
			return false
		}
		noted = true
		text = strings.TrimSuffix(strings.TrimSpace(text), ".")
		parts := strings.Fields(text)
		if len(parts) < 3 || slices.ContainsFunc(parts[1:], func(s string) bool { return strings.ToLower(s) != s }) {
			return false
		}
		w := plainWords(parts)
		if len(w) < 3 {
			return false
		}
		if lookup {
			name := lookupRequest{owner: q.owner, field: q.value, modifier: BSLWordStem(w[len(w)-2])}
			if name.modifier == "" || !name.requiresKey(text) {
				return false
			}
			// A purpose and an optional source must not introduce another action.
			purpose := w[:len(w)-3]
			if len(purpose) > 0 && (len(purpose) < 2 || purpose[1] != "поиска") {
				return false
			}
			if len(purpose) > 2 && (len(purpose) < 4 || len(purpose) > 5 || purpose[2] != "в" || !lookupForm(q.owner, purpose[len(purpose)-1], m.name)) {
				return false
			}
		} else {
			key, owner := w[0], w[1]
			if w[0] == "формирование" {
				key, owner = w[1], w[2]
			} else if w[2] != "формируется" {
				return false
			}
			if !lookupForm(q.value, key, m.name) || !lookupForm(q.owner, owner, m.name) {
				return false
			}
			// This constructor has two fields of one argument. Only
			// accept a field description, not another input or call.
			src := w[3:]
			if len(src) > 0 {
				if src[0] != "из" {
					return false
				}
				src = src[1:]
				if len(src) > 0 && src[0] == "двух" {
					src = src[1:]
				}
				if len(src) == 0 || src[0] != "полей" {
					return false
				}
				if len(src) > 1 && (len(src) != 3 || !slices.Contains([]string{"его", "её", "ее", "их"}, src[1]) || !smartComponent(src[2]) || BSLWordStem(src[2]) == BSLWordStem("ссылка")) {
					return false
				}
			}
		}
	}
	return true
}

// A paired write must name the actual value and its destination.
// The two permitted shapes have already passed writesValue.
func (q valueRequest) writeLink(lines []string, m smartMethodRange, value string, direct bool) questionLink {
	if len(q.parts) != 1 || !independentMethod(lines[:m.end], m) {
		return questionLink{}
	}
	parts := SplitBSLIdentifier(m.name)
	if len(parts) != 4 || !strings.EqualFold(parts[0], "Сохранить") || !strings.EqualFold(parts[1], value) || !strings.EqualFold(parts[2], "В") {
		return questionLink{}
	}
	dest := smartTermWord(parts[3])
	if direct {
		if owner := writeAdvice(lines[m.end:], m.name, value, dest); owner != "" {
			return questionLink{writeValue: value, adviceModule: owner}
		}
	} else if independentMethod(lines, m) && (q.qualifier != "" && dest == q.qualifier || q.qualifier == "" && matchesPart(q.parts[0], dest)) {
		return questionLink{writeValue: value}
	}
	return questionLink{}
}

// An instruction must identify exactly this direct write. The caller
// still has to resolve the qualified address and check the other body.
func writeAdvice(lines []string, name, value, dest string) string {
	var module string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		note, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
		if !ok || module != "" {
			return ""
		}
		purpose, action, ok := strings.Cut(strings.TrimSuffix(smartTermWord(strings.TrimSpace(note)), "."), ",")
		p, a := plainWords(strings.Fields(purpose)), strings.Fields(action)
		if !ok || len(p) != 5 || p[0] != "чтобы" || p[1] != "сохранить" || p[2] != value || p[3] != "в" || p[4] != dest ||
			len(a) != 2 || (a[0] != "используйте" && a[0] != "вызовите") {
			return ""
		}
		owner, method, ok := strings.Cut(a[1], ".")
		if !ok || !validMethodName(owner) || !strings.EqualFold(method, name) {
			return ""
		}
		module = "ОбщийМодуль." + owner + ".Модуль"
	}
	return module
}

func (q valueRequest) otherDestination(lines []string, m smartMethodRange, raw string, direct bool, link questionLink) bool {
	if len(q.parts) == 0 {
		return false
	}
	recipient := q.parts
	if link.adviceModule != "" {
		if q.qualifier != "" {
			recipient = []string{q.qualifier}
		}
	} else if q.qualifier != "" || !independentMethod(lines, m) {
		return false
	}
	parts := SplitBSLIdentifier(m.name)
	if len(parts) < 2 || !strings.EqualFold(parts[len(parts)-2], "в") {
		return false
	}
	other := valueRequest{parts: []string{smartTermWord(parts[len(parts)-1])}}
	if !other.destination(m.name, raw, direct) {
		return false
	}
	caption := false
	for _, line := range lines[m.start : m.end-1] {
		if !strings.Contains(line, "//") {
			continue
		}
		text, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
		if !ok || caption {
			return false
		}
		desc := valueOperation(plainWords(strings.Fields(strings.TrimSuffix(strings.TrimSpace(text), "."))))
		if desc == nil || desc.owner != "" || len(desc.parts) != 1 || !matchesPart(desc.value, q.value) || !desc.destination(m.name, raw, direct) {
			return false
		}
		caption = true
	}
	return disjointQuestion(smartExtraWords(strings.Join(recipient, " ")), lines)
}

func questionRole(lines []string, m smartMethodRange, lookup *lookupRequest, value *valueRequest, decl string) (MethodEvidence, questionLink) {
	var e MethodEvidence
	var role questionLink
	if decl != "" {
		if strings.EqualFold(NFC(m.name), NFC(decl)) {
			e = MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: m.nameLine, Strength: 3, Concepts: 1, Confirmed: true}
		}
		return e, role
	}
	if lookup != nil {
		e = lookup.evidence(lines, m)
		value = &valueRequest{owner: lookup.owner, value: lookup.field}
	} else {
		e = value.evidence(lines, m, &role)
	}
	if value.owner == "" || !independentMethod(lines, m) {
		return e, role
	}
	other := !e.Confirmed
	if other {
		if lookup != nil {
			e = value.evidence(lines, m, &role)
		} else {
			opposite := lookupRequest{owner: value.owner, field: value.value}
			e = opposite.evidence(lines, m)
		}
	}
	if e.Confirmed && value.describes(lines, m, (lookup != nil) != other) {
		role.tail = BSLWordStem(value.value)
		if lookup != nil {
			role.tail = BSLWordStem(value.owner)
		}
		role.other = other
		if other {
			e.Confirmed, e.Weak, e.Strength = false, true, 0
		}
	} else if other {
		e = MethodEvidence{}
	}
	return e, role
}

// Match a stop word in the body, but reject any actual subject, even
// inside another identifier, comment or literal.
func incidentalQuestion(written string, words methodConcepts, lines []string, m smartMethodRange) MethodEvidence {
	if !independentMethod(lines, m) {
		return MethodEvidence{}
	}
	parts := strings.Fields(written)
	var service []string
	for _, p := range parts {
		if w := smartTermWord(p); bslStopWord(w) {
			service = append(service, w)
		}
	}
	if len(service) == 0 {
		return MethodEvidence{}
	}
	if name := declarationRequest(parts); name != "" {
		words = smartExtraWords(written + " " + strings.Join(SplitBSLIdentifier(name), " "))
	}
	if !disjointQuestion(words, lines) {
		return MethodEvidence{}
	}
	anchor := 0
	for i, line := range lines {
		var token string
		smartWordRanges(line, func(start, end int) bool {
			if w := smartTermWord(line[start:end]); slices.Contains(service, w) {
				token = w
			}
			return token == ""
		})
		if token == "" {
			continue
		}
		switch token {
		case "где":
			if (&lookupRequest{}).evidence(lines, m).Anchor != i+1 {
				return MethodEvidence{}
			}
		case "в", "по":
			text, ok := strings.CutPrefix(strings.TrimSpace(line), "//")
			if !ok || len(plainWords(strings.Fields(strings.TrimSuffix(strings.TrimSpace(text), ".")))) < 3 {
				return MethodEvidence{}
			}
		default:
			return MethodEvidence{}
		}
		anchor = i + 1
	}
	if anchor > 0 {
		return MethodEvidence{Name: m.name, StartLine: m.start, EndLine: m.end, Anchor: anchor, Weak: true}
	}
	return MethodEvidence{}
}

// For a veto a possible stem is enough. Never use a missing attestation
// of the full form as proof that the concept is absent.
func disjointQuestion(words methodConcepts, lines []string) bool {
	names := newSmartLineSelector(words, nil).wordPositions
	var forms []string
	for _, w := range words {
		forms = append(forms, "p_"+w.term)
		if w.stem != "" {
			forms = append(forms, "s_"+w.stem)
		}
	}
	selector := newSmartLineSelector(words, forms)
	var scratch [8]int
	for _, line := range lines {
		matched := false
		line = strings.ReplaceAll(line, ".", " ")
		smartWordRanges(line, func(start, end int) bool {
			raw := NFC(line[start:end])
			word := smartTermWord(raw)
			matched = len(names[word]) > 0 || len(selector.matchToken(raw, scratch[:0])) > 0
			// A lower-case compound can have lost its component
			// boundaries. A possible embedded operand still vetoes.
			for _, w := range words {
				if strings.Contains(word, w.term) || w.stem != "" && (strings.Index(word, w.stem) > 0 || questionPrefix(w, word)) {
					matched = true
					break
				}
			}
			return !matched
		})
		if matched {
			return false
		}
	}
	return true
}

// A leading stem alone can be shared by unrelated words. Look for an
// inflected first component within the span of the written operand.
func questionPrefix(w smartExtraWord, word string) bool {
	rest, ok := strings.CutPrefix(word, w.stem)
	if !ok {
		return false
	}
	for i := range rest {
		end := len(w.stem) + i
		if end > len(w.term) {
			break
		}
		if BSLWordStem(word[:end]) == w.stem {
			return true
		}
	}
	return false
}
