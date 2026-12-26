package dump

import (
	"slices"
	"strings"
)

// The budget is split across the result groups and workers of one search.
// Only pure text analysis lives here. The BSL lexer still sees every location.
type smartRowMemo struct {
	left, bytes              int
	tokenEntries, tokenBytes int
	ranks                    map[string]*smartMemoRank
	evidence                 map[string]smartEvidence
	tokens                   map[string][]int
}

type smartMemoRank struct {
	lower, folded string
	own           lineRank
	haveOwn       bool
}

func (m *smartRowMemo) reserve(size int) bool {
	if m.left == 0 || size > m.bytes {
		return false
	}
	m.left--
	m.bytes -= size
	return true
}

func (m *smartRowMemo) prepare(text string) sourceLine {
	if m == nil {
		return *newSourceLine(text)
	}
	if seen := m.ranks[text]; seen != nil {
		return sourceLine{text: text, lower: seen.lower, folded: seen.folded, memo: seen}
	}
	line := newSourceLine(text)
	if !m.reserve(len(text) + len(line.lower) + len(line.folded) + 128) {
		return *line
	}
	key := strings.Clone(text)
	lower, folded := line.lower, line.folded
	if lower == text {
		lower = key
	}
	if folded == line.lower {
		folded = lower
	}
	if m.ranks == nil {
		m.ranks = make(map[string]*smartMemoRank)
	}
	rank := &smartMemoRank{lower: lower, folded: folded}
	m.ranks[key] = rank
	line.memo = rank
	return *line
}

// Reserve a fraction of the existing budget for evidence on exact raw tokens.
// Both token and row entries count against the original shared ceiling.
func newSmartRowMemo(entries, bytes int) *smartRowMemo {
	return &smartRowMemo{left: entries, bytes: bytes, tokenEntries: entries / 4, tokenBytes: bytes / 4}
}

func (m *smartRowMemo) rememberToken(raw string, matches []int) {
	size := len(raw) + len(matches)*8 + 48
	if m.tokenEntries == 0 || size > m.tokenBytes || !m.reserve(size) {
		return
	}
	m.tokenEntries--
	m.tokenBytes -= size
	if m.tokens == nil {
		m.tokens = make(map[string][]int)
	}
	m.tokens[strings.Clone(raw)] = slices.Clone(matches)
}
