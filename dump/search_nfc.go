package dump

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"
)

// addComposedWords adds to a smart query the composed (NFC) spelling of the words
// that have another one. Any word selects a module, so adding is enough. The query
// is split the way the index splits it: a neighbour joined to such a word by
// punctuation is a word of its own, and adding it again would double its weight.
func addComposedWords(query string) string {
	if NFC(query) == query {
		return query
	}
	var b strings.Builder
	b.WriteString(query)
	for _, token := range unicode.NewUnicodeTokenizer().Tokenize([]byte(query)) {
		word := string(token.Term)
		if composed := NFC(word); composed != word {
			b.WriteString(" " + composed)
		}
	}
	return b.String()
}

// compileSearchRegex compiles a pattern together with its composed letters. The error
// is always about the pattern as written.
func compileSearchRegex(pattern string) (*regexp.Regexp, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	if composed := addComposedLetters(pattern); composed != pattern {
		// The longer pattern can exceed a size limit the given one keeps within.
		if both, err := regexp.Compile(composed); err == nil {
			return both, nil
		}
	}
	return re, nil
}

// quantified matches the rest of a pattern whose quantifier applies to the rune
// before it. An empty quote and a flag group are not operands, so the quantifier
// reaches over them.
var quantified = regexp.MustCompile(`^(?:\\Q\\E|\(\?[a-zA-Z-]*\))*(?:[?*+]|\{[0-9]+(?:,[0-9]*)?\})`)

// addComposedLetters lets a pattern spelling short I or IO as two literal runes
// match the composed letter as well. Only the literal pair is another spelling of
// the letter. In a class the two runes are separate members, and a quantifier after
// the mark covers the mark alone, so both are left as they are written.
func addComposedLetters(pattern string) string {
	if NFC(pattern) == pattern {
		return pattern
	}
	var b strings.Builder
	// literal copies text, adding the composed letter to each pair in it. rest is
	// what follows text, open and end leave a quote for the group and return to it.
	literal := func(text, rest, open, end string) {
		for text != "" {
			_, size := utf8.DecodeRuneInString(text)
			_, mark := utf8.DecodeRuneInString(text[size:])
			pair := text[:size+mark]
			after := text[len(pair):]
			composed := NFC(pair)
			if composed == pair || after == "" && quantified.MatchString(rest) {
				b.WriteString(text[:size])
				text = text[size:]
				continue
			}
			b.WriteString(open + "(?:" + pair + "|" + composed + ")" + end)
			text = after
		}
	}
	for at := 0; at < len(pattern); {
		rest := pattern[at:]
		switch {
		case strings.HasPrefix(rest, `\Q`):
			text, after, closed := strings.Cut(rest[2:], `\E`)
			b.WriteString(`\Q`)
			literal(text, after, `\E`, `\Q`)
			at += 2 + len(text)
			if closed {
				b.WriteString(`\E`)
				at += 2
			}
		case rest[0] == '\\':
			_, size := utf8.DecodeRuneInString(rest[1:])
			b.WriteString(rest[:1+size])
			at += 1 + size
		case rest[0] == '[':
			size := classLength(rest)
			b.WriteString(rest[:size])
			at += size
		default:
			// Up to the next escape or class. A quantifier ends the text too, so
			// that literal sees it in the rest.
			size := strings.IndexAny(rest[1:], `\[?*+{(`) + 1
			if size == 0 {
				size = len(rest)
			}
			literal(rest[:size], rest[size:], "", "")
			at += size
		}
	}
	return b.String()
}

// classLength returns the length of the character class s starts with. A bracket
// standing first is a member, and so is one inside a named class or escaped.
func classLength(s string) int {
	at := 1
	if strings.HasPrefix(s[at:], "^") {
		at++
	}
	for first := true; at < len(s); first = false {
		switch {
		case s[at] == ']' && !first:
			return at + 1
		case s[at] == '\\':
			at += min(2, len(s)-at)
		case strings.HasPrefix(s[at:], "[:") && strings.Contains(s[at+2:], ":]"):
			at += 2 + strings.Index(s[at+2:], ":]") + 2
		default:
			at++
		}
	}
	return len(s)
}
