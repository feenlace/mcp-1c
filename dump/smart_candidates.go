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
	smartEvent
	smartDirect
	smartSupplemental
	smartClasses
)

type smartRankedSearch struct {
	prose                                 *proseQuery
	requested                             string
	value                                 *valueRequest
	lookup                                *lookupRequest
	fieldRequest                          *fieldQuestion
	tail                                  string
	calculation                           bool
	comparison                            *comparisonGroup
	groups                                [smartClasses]*bleve.SearchResult
	anchor                                smartContentRead
	jointSupplement                       search.DocumentMatchCollection
	total                                 uint64
	direct                                uint64
	coverage                              []string
	alternative, filtered, probe          bool
	leaders                               *smartLeaders
	phrase                                [][]string
	declaration                           string
	eventName, eventOpposite, eventModule string
}

func (idx *Index) searchSmartRequest(q query.Query, size int, order search.SortOrder) (*bleve.SearchResult, error) {
	req := bleve.NewSearchRequestOptions(q, size, 0, false)
	if size == 0 || order == nil {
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

func smartQueryWithPostings(source query.Query, include smartPostingFilter, exclude []smartPostingFilter, grouped smartGroup) query.Query {
	if include.query == nil && len(exclude) == 0 && len(grouped.terms) <= 1 {
		return source
	}
	return smartPostingQuery{source: source, include: include, exclude: exclude, grouped: grouped}
}

// Search the disjoint classes under the caller's generation lock. The direct
// total used for word attestation includes the full direct query, at any limit.
func (idx *Index) smartRanks(params SearchParams, original query.Query, order search.SortOrder, words []smartExtraWord, written string, op smartOperation) (smartRankedSearch, error) {
	parts := strings.Fields(written)
	filtered := params.Namespace != "" || params.Category != "" || params.Module != ""
	var requested string
	if !filtered {
		requested = declarationRequest(parts)
	}
	phrase, declaration := smartWordPositions(parts)
	out := smartRankedSearch{phrase: phrase, declaration: declaration, filtered: filtered}
	if requested != "" {
		declaration = smartNamePrefix + strings.ToLower(requested)
		if len(phrase) == 0 {
			// A terminal prose mark is not part of the last word of a
			// literal either. Keep the original fallback if neither hits.
			parts[len(parts)-1] = requested
			phrase, _ = smartWordPositions(parts)
		}
	}
	if !filtered && requested == "" && len(parts) > 2 {
		last := parts[len(parts)-1]
		if fields := questionWords(parts); fields != nil {
			out.lookup = requestedLookup(fields)
			out.fieldRequest = requestedField(fields)
			if (fields[0] == "каким" || fields[0] == "какие") && out.fieldRequest == nil {
				fields = nil
			}
			if fields != nil && (strings.HasSuffix(last, "?") || strings.HasSuffix(last, ".")) {
				out.tail = fields[len(fields)-1]
			}
		}
	}
	remaining := params.Limit
	filter := idx.smartFilter(params)
	run := func(class smartClass, source query.Query, include smartPostingFilter, excludes []smartPostingFilter, grouped smartGroup) error {
		q := filter(source)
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
	var excludes []smartPostingFilter
	if len(phrase) != 0 {
		literal := smartLiteralFilter(phrase)
		if err := run(smartLiteral, original, literal, nil, smartGroup{}); err != nil {
			return out, err
		}
		if out.groups[smartLiteral].Total != 0 {
			out.phrase = phrase
			excludes = append(excludes, literal)
		}
	}
	var declared smartPostingFilter
	if declaration != "" {
		field := smartTermsField
		if strings.HasPrefix(declaration, smartNamePrefix) {
			field = smartExactField
		}
		declared.query = smartTerm(field, declaration)
		if requested != "" && NFC(declaration) != declaration {
			declared.query = bleve.NewDisjunctionQuery(declared.query, smartTerm(field, NFC(declaration)))
		}
		if err := run(smartDirectDeclaration, original, declared, excludes, smartGroup{}); err != nil {
			return out, err
		}
		// If there is no such full name, a declaration formed by all
		// of the written words still has its ordinary priority.
		if requested != "" && out.groups[smartDirectDeclaration].Total == 0 && strings.HasPrefix(out.declaration, smartPartsPrefix) {
			declaration = out.declaration
			declared.query = smartTerm(smartTermsField, declaration)
			if err := run(smartDirectDeclaration, original, declared, excludes, smartGroup{}); err != nil {
				return out, err
			}
		}
		if strings.HasPrefix(declaration, smartPartsPrefix) {
			if err := run(smartOtherDeclaration, declared.query, smartPostingFilter{}, []smartPostingFilter{{query: original}}, smartGroup{}); err != nil {
				return out, err
			}
		}
		if out.groups[smartDirectDeclaration].Total != 0 {
			out.declaration = declaration
			excludes = append(excludes, declared)
		}
	}
	var event smartPostingFilter
	if op.opposite != "" || op.anchor.id != "" {
		id, err := idx.uniqueSmartID(filter(op.declaration))
		if err != nil {
			return out, err
		}
		if id != "" && op.opposite != "" {
			event.query = op.declaration
			out.eventName, out.eventOpposite, out.eventModule = op.name, op.opposite, id
			exclude := []smartPostingFilter{{query: original}}
			if declared.query != nil {
				exclude = append(exclude, declared)
			}
			if err := run(smartEvent, smartTerm("content", strings.ToLower(op.name)), event, exclude, smartGroup{}); err != nil {
				return out, err
			}
		}
		if id != "" && id == op.anchor.id && idx.smartAnchorCurrentLocked(op.anchor) {
			out.anchor = op.anchor
			excludes = append(excludes, op.commonOnly(words))
		}
	}
	if err := run(smartDirect, original, smartPostingFilter{}, excludes, smartGroup{}); err != nil {
		return out, err
	}
	terms, err := idx.smartCoverage(words, out.direct != 0 || out.anchor.id != "", filter)
	if err != nil || len(terms) == 0 {
		return out, err
	}
	out.coverage = terms
	coverage := make([]query.Query, len(terms))
	for i, term := range terms {
		coverage[i] = smartTerm(smartTermsField, term)
	}
	excludes = []smartPostingFilter{{query: original}}
	if group := out.groups[smartOtherDeclaration]; group != nil && group.Total != 0 {
		excludes = append(excludes, declared)
	}
	if group := out.groups[smartEvent]; group != nil && group.Total != 0 {
		excludes = append(excludes, event)
	}
	out.alternative = smartAlternative(written, words)
	if out.alternative {
		coverage = []query.Query{coverage[0], smartAnyTerm(coverage[1:])}
	}
	leaders := out.leadersFor(words)
	if leaders != nil && remaining == 0 {
		// Use the ordinary sort on the same request instead of a count-only pass.
		out.probe = true
		remaining = 1
	}
	// Keep a bounded joint prefix even if ordinary direct hits filled the window.
	oldRemaining := remaining
	if !out.filtered && order != nil && len(terms) >= 2 && !out.alternative && naturalMethods(written, words) && out.groups[smartLiteral] != nil && out.groups[smartLiteral].Total == 0 {
		remaining = params.Limit
	}
	err = run(smartSupplemental, bleve.NewConjunctionQuery(coverage...), smartPostingFilter{}, excludes, smartGroup{terms: terms, alternative: out.alternative})
	if err == nil {
		g := out.groups[smartSupplemental]
		out.jointSupplement = g.Hits
		g.Hits = g.Hits[:min(oldRemaining, len(g.Hits))]
	}
	if err != nil || leaders == nil || len(out.groups[smartSupplemental].Hits) == 0 {
		return out, err
	}
	veto := leaders.veto(original)
	blocked, err := idx.searchSmartRequest(filter(veto), 0, nil)
	if err != nil || blocked.Total != 0 {
		return out, err
	}
	idx.contentMu.RLock()
	leaders.directRevision = idx.contentByName[out.groups[smartDirect].Hits[0].ID].revision
	leaders.extraRevision = idx.contentByName[out.groups[smartSupplemental].Hits[0].ID].revision
	idx.contentMu.RUnlock()
	leaders.unique = out.groups[smartDirect].Total == 1 && out.groups[smartSupplemental].Total == 1
	out.leaders = leaders
	return out, nil
}

func smartLiteralFilter(phrase [][]string) smartPostingFilter {
	if len(phrase) == 2 {
		var pairs []query.Query
		for _, first := range phrase[0] {
			for _, second := range phrase[1] {
				pairs = append(pairs, smartTerm(smartExactField, smartPairPrefix+first+":"+second))
			}
		}
		return smartPostingFilter{query: smartAnyTerm(pairs)}
	}
	words := make([]query.Query, len(phrase))
	for i, options := range phrase {
		terms := make([]query.Query, 0, len(options))
		for _, word := range options {
			terms = append(terms, smartTerm(smartTermsField, smartPhrasePrefix+word))
		}
		words[i] = smartAnyTerm(terms)
	}
	return smartPostingFilter{query: bleve.NewConjunctionQuery(words...), phrase: phrase}
}

func smartAnyTerm(terms []query.Query) query.Query {
	if len(terms) == 1 {
		return terms[0]
	}
	return bleve.NewDisjunctionQuery(terms...)
}

func (idx *Index) smartCoverage(words []smartExtraWord, direct bool, filter func(query.Query) query.Query) ([]string, error) {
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
			(len(words) != 1 || len(BSLSearchAliases(word.term)) != 0 || !direct) {
			stem = ""
			if direct {
				witness := filter(smartTerm("content", word.term))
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
