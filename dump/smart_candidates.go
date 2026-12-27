package dump

import (
	"errors"
	"fmt"
	"strings"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
)

func smartTerm(field, term string) query.Query {
	q := bleve.NewTermQuery(term)
	q.SetField(field)
	return q
}

func countSmartMatches(req *bleve.SearchRequest) {
	req.Score = bleve.ScoreNone
	req.Sort = nil
}

type smartClass uint8

const (
	smartLiteral smartClass = iota
	smartDirectDeclaration
	smartOtherDeclaration
	smartDirect
	smartSupplemental
	smartClasses
)

type smartRankedSearch struct {
	groups      [smartClasses]*bleve.SearchResult
	total       uint64
	direct      uint64
	coverage    []string
	phrase      [][]string
	declaration string
}

func (idx *Index) searchSmartRequest(q query.Query, size int, order search.SortOrder) (*bleve.SearchResult, error) {
	req := bleve.NewSearchRequestOptions(q, size, 0, false)
	if size == 0 {
		countSmartMatches(req)
	} else {
		req.Sort = order
	}
	result, err := idx.alias.Search(req)
	if err != nil {
		return nil, err
	}
	if result.Status == nil {
		return nil, fmt.Errorf("missing search shard status")
	}
	if result.Status.Failed != 0 {
		var failures error
		for _, failure := range result.Status.Errors {
			failures = errors.Join(failures, failure)
		}
		if failures != nil {
			return nil, failures
		}
		return nil, fmt.Errorf("%d search shards failed", result.Status.Failed)
	}
	return result, nil
}

func smartQueryWithPostings(source, include query.Query, exclude []query.Query, grouped []string) query.Query {
	if include == nil && len(exclude) == 0 && len(grouped) <= 1 {
		return source
	}
	return smartPostingQuery{source: source, include: include, exclude: exclude, grouped: grouped}
}

// Search the disjoint classes under the caller's generation lock. The direct
// total used for word attestation includes the full direct query, at any limit.
func (idx *Index) smartRanks(params SearchParams, original query.Query, order search.SortOrder, words []smartExtraWord, written string) (smartRankedSearch, error) {
	phrase, declaration := smartPositionQueries(written)
	out := smartRankedSearch{phrase: phrase, declaration: declaration}
	remaining := params.Limit
	run := func(class smartClass, source, include query.Query, excludes []query.Query, grouped []string) error {
		q := idx.filteredQuery(source, params)
		q = smartQueryWithPostings(q, include, excludes, grouped)
		result, err := idx.searchSmartRequest(q, remaining, order)
		if err != nil {
			return err
		}
		remaining -= len(result.Hits)
		out.groups[class] = result
		out.total += result.Total
		switch class {
		case smartLiteral, smartDirectDeclaration, smartDirect:
			out.direct += result.Total
		}
		return nil
	}
	var excludes []query.Query
	if len(phrase) != 0 {
		terms := make([][]string, len(phrase))
		for i, options := range phrase {
			terms[i] = make([]string, len(options))
			for j, word := range options {
				terms[i][j] = smartPhrasePrefix + word
			}
		}
		literal := query.NewMultiPhraseQuery(terms, smartTermsField)
		if err := run(smartLiteral, original, literal, nil, nil); err != nil {
			return out, err
		}
		if out.groups[smartLiteral].Total != 0 {
			excludes = append(excludes, literal)
		}
	}
	var declared query.Query
	if declaration != "" {
		declared = smartTerm(smartTermsField, declaration)
		if err := run(smartDirectDeclaration, original, declared, excludes, nil); err != nil {
			return out, err
		}
		if strings.HasPrefix(declaration, smartPartsPrefix) {
			if err := run(smartOtherDeclaration, declared, nil, []query.Query{original}, nil); err != nil {
				return out, err
			}
		}
		if out.groups[smartDirectDeclaration].Total != 0 {
			excludes = append(excludes, declared)
		}
	}
	if err := run(smartDirect, original, nil, excludes, nil); err != nil {
		return out, err
	}
	terms, err := idx.smartCoverage(words, out.direct, params)
	if err != nil || len(terms) == 0 {
		return out, err
	}
	out.coverage = terms
	coverage := make([]query.Query, len(terms))
	for i, term := range terms {
		coverage[i] = smartTerm(smartTermsField, term)
	}
	excludes = []query.Query{original}
	if group := out.groups[smartOtherDeclaration]; group != nil && group.Total != 0 {
		excludes = append(excludes, declared)
	}
	err = run(smartSupplemental, bleve.NewConjunctionQuery(coverage...), nil, excludes, terms)
	return out, err
}

func (idx *Index) smartCoverage(words []smartExtraWord, direct uint64, params SearchParams) ([]string, error) {
	stems := make(map[string]int)
	for _, word := range words {
		if !word.expanded {
			return nil, nil
		}
		if word.stem != "" {
			stems[word.stem]++
		}
	}
	terms := make([]string, 0, len(words))
	for _, word := range words {
		stem := word.stem
		if stems[stem] > 1 {
			stem = ""
		}
		if stem != "" && (word.term == stem || word.term == stem+"и") &&
			(len(words) != 1 || len(BSLSearchAliases(word.term)) != 0 || direct == 0) {
			stem = ""
			if direct != 0 {
				witness := idx.filteredQuery(smartTerm("content", word.term), params)
				attested, err := idx.searchSmartRequest(witness, 0, nil)
				if err != nil {
					return nil, err
				}
				if attested.Total != 0 {
					stem = word.stem
				}
			}
		}
		term := "p_" + word.term
		if stem != "" {
			term = "s_" + stem
		}
		terms = append(terms, term)
	}
	return terms, nil
}
