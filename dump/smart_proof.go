package dump

import (
	"encoding/binary"
	"errors"
	"slices"

	index "github.com/blevesearch/bleve_index_api"
)

var errSmartProof = errors.New("missing or invalid smart search evidence")

// Both pieces of evidence come from the reader that supplied the posting.
// A fully excluded candidate never gets here, even while counting.
type smartProofReader struct {
	reader index.IndexReader
	values index.DocValueReader
}

func (r *smartProofReader) matches(id index.IndexInternalID, group smartGroup, phrase [][]string) (bool, error) {
	if r.values == nil {
		values, err := r.reader.DocValueReader([]string{smartTermsField})
		if err != nil {
			return false, err
		}
		r.values = values
	}
	var groups, words []string
	if err := r.values.VisitDocValues(id, func(field string, term []byte) {
		if field != smartTermsField || len(term) < 2 {
			return
		}
		switch string(term[:2]) {
		case "p_", "s_":
			groups = append(groups, string(term))
		case smartPhrasePrefix:
			words = append(words, string(term))
		}
	}); err != nil {
		return false, err
	}
	slices.Sort(groups)
	slices.Sort(words)
	for _, dictionary := range [][]string{groups, words} {
		for i := 1; i < len(dictionary); i++ {
			if dictionary[i] == dictionary[i-1] {
				return false, errSmartProof
			}
		}
	}
	external, err := r.reader.ExternalID(id)
	if err != nil {
		return false, err
	}
	doc, err := r.reader.Document(external)
	if err != nil {
		return false, err
	}
	if doc == nil {
		return false, errSmartProof
	}
	var payload []byte
	fields := 0
	doc.VisitFields(func(field index.Field) {
		if field.Name() == smartPositionsField {
			payload = field.Value()
			fields++
		}
	})
	if fields != 1 || len(payload) == 0 {
		return false, errSmartProof
	}
	return checkSmartPositions(payload, groups, words, group, phrase)
}

type smartProofDecoder struct {
	data []byte
	bad  bool
}

func (d *smartProofDecoder) read() uint64 {
	value, n := binary.Uvarint(d.data)
	if n <= 0 {
		d.bad = true
		return 0
	}
	d.data = d.data[n:]
	return value
}

func (d *smartProofDecoder) boundedCount(bytesPerItem int) int {
	count := d.read()
	if count > uint64(len(d.data)/bytesPerItem) {
		d.bad = true
		return 0
	}
	return int(count)
}

func checkSmartPositions(data []byte, groups, words []string, group smartGroup, phrase [][]string) (bool, error) {
	d := smartProofDecoder{data: data}
	if d.read() != uint64(len(groups)) || d.read() != uint64(len(words)) || d.bad {
		return false, errSmartProof
	}
	var required, alternatives []int
	for i, term := range group.terms {
		index, ok := slices.BinarySearch(groups, term)
		if group.alternative && i > 0 {
			if ok {
				alternatives = append(alternatives, index)
			}
			continue
		}
		if !ok && group.oneMissing {
			continue
		}
		if !ok {
			return false, errSmartProof
		}
		required = append(required, index)
	}
	if group.oneMissing && len(required) < len(group.terms)-1 {
		return false, nil
	}
	if group.alternative && len(alternatives) == 0 {
		return false, errSmartProof
	}
	slices.Sort(required)
	if len(groups) > len(d.data)/2 || len(words) > len(d.data) {
		return false, errSmartProof
	}
	groupSeen := make([]bool, len(groups))
	wordSeen := make([]bool, len(words))
	matched := false
	for blocks := d.boundedCount(3); blocks > 0 && !d.bad; blocks-- {
		remaining := required
		intersection := ^uint64(0)
		var either, almost uint64
		previous := -1
		pairs := d.boundedCount(2)
		if pairs == 0 {
			return false, errSmartProof
		}
		for ; pairs > 0 && !d.bad; pairs-- {
			num, mask := d.read(), d.read()
			if num >= uint64(len(groups)) || int(num) <= previous || mask == 0 {
				return false, errSmartProof
			}
			previous = int(num)
			groupSeen[num] = true
			if slices.Contains(alternatives, previous) {
				either |= mask
			}
			if len(remaining) != 0 && previous == remaining[0] {
				// Track regions missing at most one term without combining methods.
				if group.oneMissing && len(required) == len(group.terms) {
					almost = almost&mask | intersection
				}
				intersection &= mask
				remaining = remaining[1:]
			}
		}
		if group.alternative {
			intersection &= either
		}
		intersection |= almost
		matched = matched || len(required) > 0 && len(remaining) == 0 && intersection != 0
	}

	var options [][]int
	for _, spellings := range phrase {
		var numbers []int
		for _, spelling := range spellings {
			if n, ok := slices.BinarySearch(words, smartPhrasePrefix+spelling); ok {
				numbers = append(numbers, n)
			}
		}
		if len(numbers) == 0 {
			return false, errSmartProof
		}
		options = append(options, numbers)
	}
	var series []int
	for count := d.boundedCount(4); count > 0 && !d.bad; count-- {
		length := d.boundedCount(1)
		if length < 3 {
			return false, errSmartProof
		}
		series = slices.Grow(series[:0], length)
		for range length {
			n := d.read()
			if n >= uint64(len(words)) || d.bad {
				return false, errSmartProof
			}
			wordSeen[n] = true
			series = append(series, int(n))
		}
		if len(options) == 0 || matched {
			continue
		}
		for start := 0; start+len(options) <= len(series); start++ {
			matches := true
			for offset, alternatives := range options {
				if !slices.Contains(alternatives, series[start+offset]) {
					matches = false
					break
				}
			}
			if matches {
				matched = true
				break
			}
		}
	}
	if d.bad || len(d.data) != 0 || slices.Contains(groupSeen, false) || slices.Contains(wordSeen, false) {
		return false, errSmartProof
	}
	return matched, nil
}
