package dump

import (
	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
)

func smartTerm(field, term string) query.Query {
	q := bleve.NewTermQuery(term)
	q.SetField(field)
	return q
}

// A count-only request still visits every match. Its caller reads Total
// without asking Bleve to score or sort documents that it won't return.
func countSmartMatches(req *bleve.SearchRequest) {
	req.Score = bleve.ScoreNone
	req.Sort = nil
}

// supplementSmart is called under the same lock as the direct request. Its
// window is limited to modules omitted by the original query.
func (idx *Index) supplementSmart(words []smartExtraWord, direct *bleve.SearchResult, original query.Query, req *bleve.SearchRequest, params SearchParams) (*bleve.SearchResult, error) {
	var required []query.Query
	hasSupplement := false
	for i, word := range words {
		options := []query.Query{smartTerm("content", word.term)}
		for _, alias := range BSLSearchAliases(word.term) {
			options = append(options, smartTerm("content", smartTermWord(alias)))
		}
		if word.expanded {
			hasSupplement = true
			options = append(options, smartTerm(smartTermsField, "p_"+word.term))
			if word.stem != "" && (word.term == word.stem || word.term == word.stem+"и") {
				// Single simple direct matches already attest the full word.
				if len(words) != 1 || len(options) != 2 || direct.Total == 0 {
					word.stem = ""
					if direct.Total != 0 {
						witness := idx.filteredQuery(smartTerm("content", word.term), params)
						witnessReq := bleve.NewSearchRequestOptions(witness, 0, 0, false)
						countSmartMatches(witnessReq)
						attested, err := idx.alias.Search(witnessReq)
						if err != nil {
							return nil, err
						}
						if attested.Total != 0 {
							word.stem = words[i].stem
						}
					}
				}
			}
			if word.stem != "" {
				options = append(options, smartTerm(smartTermsField, "s_"+word.stem))
			}
			words[i] = word
		}
		required = append(required, bleve.NewDisjunctionQuery(options...))
	}
	if !hasSupplement {
		return nil, nil
	}
	second := bleve.NewBooleanQuery()
	second.AddMust(bleve.NewConjunctionQuery(required...))
	second.AddMustNot(original)
	extra := bleve.NewSearchRequestOptions(idx.filteredQuery(second, params), max(0, params.Limit-len(direct.Hits)), 0, false)
	if extra.Size == 0 {
		countSmartMatches(extra)
	} else {
		extra.Sort = req.Sort
	}
	return idx.alias.Search(extra)
}
