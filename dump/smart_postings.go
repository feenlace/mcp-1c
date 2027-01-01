package dump

import (
	"context"
	"errors"
	"sync"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
	index "github.com/blevesearch/bleve_index_api"
)

// A class returns the score-source match itself. Admission and exclusion are
// unscored streams from the same reader and run before the collector counts.
type smartPostingFilter struct {
	query     query.Query
	phrase    [][]string
	separate  []string
	ambiguous bool
}

type smartGroup struct {
	terms       []string
	alternative bool
	oneMissing  bool
	anyTwo      bool
}

type smartPostingQuery struct {
	source  query.Query
	include smartPostingFilter
	exclude []smartPostingFilter
	grouped smartGroup
}

func (q smartPostingQuery) Searcher(ctx context.Context, reader index.IndexReader, m mapping.IndexMapping, options search.SearcherOptions) (search.Searcher, error) {
	source, err := q.source.Searcher(ctx, reader, m, options)
	if err != nil {
		return nil, err
	}
	s := &smartPostingSearcher{Searcher: source, grouped: q.grouped, proof: smartProofReader{reader: reader}}
	control := search.SearcherOptions{Score: bleve.ScoreNone}
	if q.include.query != nil {
		s.required.searcher, err = q.include.query.Searcher(ctx, reader, m, control)
		s.required.phrase = q.include.phrase
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
	}
	for _, exclusion := range q.exclude {
		child, err := exclusion.query.Searcher(ctx, reader, m, control)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
		s.excluded = append(s.excluded, smartPostingCursor{searcher: child, smartPostingFilter: exclusion})
	}
	return s, nil
}

type smartPostingCursor struct {
	smartPostingFilter
	searcher search.Searcher
	current  *search.DocumentMatch
	done     bool
}

func (c *smartPostingCursor) seek(ctx *search.SearchContext, id index.IndexInternalID) error {
	if c.done {
		return nil
	}
	if c.current != nil {
		if c.current.IndexInternalID.Compare(id) >= 0 {
			return nil
		}
		ctx.DocumentMatchPool.Put(c.current)
		c.current = nil
	}
	var err error
	c.current, err = c.searcher.Advance(ctx, id)
	c.done = c.current == nil
	return err
}

func (c *smartPostingCursor) close(pool *search.DocumentMatchPool) error {
	if c.searcher == nil {
		return nil
	}
	if c.current != nil {
		pool.Put(c.current)
		c.current = nil
	}
	return c.searcher.Close()
}

type smartPostingSearcher struct {
	search.Searcher
	required smartPostingCursor
	excluded []smartPostingCursor
	grouped  smartGroup
	proof    smartProofReader
	pool     *search.DocumentMatchPool
}

func (s *smartPostingSearcher) Next(ctx *search.SearchContext) (*search.DocumentMatch, error) {
	hit, err := s.Searcher.Next(ctx)
	return s.admit(ctx, hit, err)
}

func (s *smartPostingSearcher) Advance(ctx *search.SearchContext, id index.IndexInternalID) (*search.DocumentMatch, error) {
	hit, err := s.Searcher.Advance(ctx, id)
	return s.admit(ctx, hit, err)
}

func (s *smartPostingSearcher) admit(ctx *search.SearchContext, hit *search.DocumentMatch, err error) (*search.DocumentMatch, error) {
	s.pool = ctx.DocumentMatchPool
	for err == nil && hit != nil {
		if s.required.searcher != nil {
			if err = s.required.seek(ctx, hit.IndexInternalID); err != nil {
				break
			}
			required := s.required.current
			if required == nil {
				ctx.DocumentMatchPool.Put(hit)
				return nil, nil
			}
			if required.IndexInternalID.Compare(hit.IndexInternalID) != 0 {
				ctx.DocumentMatchPool.Put(hit)
				hit, err = s.Searcher.Advance(ctx, required.IndexInternalID)
				continue
			}
		}
		rejected := false
		if len(s.required.phrase) != 0 {
			var exact bool
			exact, err = s.proof.matches(hit.IndexInternalID, smartGroup{}, s.required.phrase)
			if err != nil {
				break
			}
			rejected = !exact
		}
		if !rejected {
			for i := range s.excluded {
				cursor := &s.excluded[i]
				if err = cursor.seek(ctx, hit.IndexInternalID); err != nil {
					break
				}
				if cursor.current == nil || cursor.current.IndexInternalID.Compare(hit.IndexInternalID) != 0 {
					continue
				}
				if cursor.ambiguous {
					hit.AddFieldValue(ambiguousStem, true)
					continue
				}
				rejected = true
				if len(cursor.separate) != 0 {
					var together bool
					together, err = s.proof.matches(hit.IndexInternalID, smartGroup{terms: cursor.separate, anyTwo: true}, nil)
					rejected = !together
				} else if len(cursor.phrase) != 0 {
					rejected, err = s.proof.matches(hit.IndexInternalID, smartGroup{}, cursor.phrase)
				}
				if err != nil || rejected {
					break
				}
			}
		}
		if err != nil {
			break
		}
		if !rejected && len(s.grouped.terms) > 1 {
			var covered bool
			covered, err = s.proof.matches(hit.IndexInternalID, s.grouped, nil)
			if err != nil {
				break
			}
			rejected = !covered
		}
		if !rejected {
			return hit, nil
		}
		ctx.DocumentMatchPool.Put(hit)
		hit, err = s.Searcher.Next(ctx)
	}
	if hit != nil {
		ctx.DocumentMatchPool.Put(hit)
	}
	return nil, err
}

func (s *smartPostingSearcher) Close() error {
	err := errors.Join(s.Searcher.Close(), s.required.close(s.pool))
	for i := range s.excluded {
		err = errors.Join(err, s.excluded[i].close(s.pool))
	}
	return err
}

func (s *smartPostingSearcher) DocumentMatchPoolSize() int {
	size := s.Searcher.DocumentMatchPoolSize()
	if s.required.searcher != nil {
		size += 1 + s.required.searcher.DocumentMatchPoolSize()
	}
	for _, cursor := range s.excluded {
		size += 1 + cursor.searcher.DocumentMatchPoolSize()
	}
	return size
}

// Inspect the first two eligible documents for each component on each shard.
// The alias runs this once under the same lock as the direct query. No scores
// or lists of documents are collected.
type componentProbe struct {
	clauses  []query.Query
	mu       sync.Mutex
	ids      []string
	multiple uint64
}

func (q *componentProbe) Searcher(ctx context.Context, r index.IndexReader, m mapping.IndexMapping, o search.SearcherOptions) (search.Searcher, error) {
	for i, clause := range q.clauses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s, err := clause.Searcher(ctx, r, m, o)
		if err != nil {
			return nil, err
		}
		id, many, err := firstComponent(s, r)
		if err = errors.Join(err, s.Close()); err != nil {
			return nil, err
		}
		if id != "" {
			q.mu.Lock()
			if many || q.ids[i] != "" && q.ids[i] != id {
				q.multiple |= 1 << i
			}
			q.ids[i] = id
			q.mu.Unlock()
		}
	}
	return bleve.NewMatchNoneQuery().Searcher(ctx, r, m, o)
}

func firstComponent(s search.Searcher, r index.IndexReader) (string, bool, error) {
	c := &search.SearchContext{IndexReader: r, DocumentMatchPool: search.NewDocumentMatchPool(s.DocumentMatchPoolSize()+2, 0)}
	h, err := s.Next(c)
	if h == nil || err != nil {
		return "", false, err
	}
	id, err := r.ExternalID(h.IndexInternalID)
	if err != nil {
		return "", false, err
	}
	next, err := s.Next(c)
	return id, next != nil, err
}

func (idx *Index) rareDirect(p *proseQuery, direct *bleve.SearchResult) (*search.DocumentMatch, error) {
	filter := idx.smartFilter(SearchParams{})
	q := &componentProbe{ids: make([]string, len(p.words))}
	for _, w := range p.words {
		q.clauses = append(q.clauses, filter(smartTerm(smartTermsField, "p_"+w.term)))
	}
	if _, err := idx.searchSmartRequest(q, 0, nil); err != nil {
		return nil, err
	}
	var id string
	for i, found := range q.ids {
		if found == "" || q.multiple&(1<<i) != 0 {
			continue
		}
		if id != "" && id != found {
			return nil, nil
		}
		id = found
		p.required |= 1 << i
	}
	if id == "" {
		return nil, nil
	}
	for _, h := range direct.Hits {
		if h.ID == id {
			return h, nil
		}
	}
	// Preserve the original score. The unscored ID cursor seeks the OR stream
	// to this document only, including the same live replacement filter.
	exact := smartPostingFilter{query: bleve.NewDocIDQuery([]string{id})}
	hit, err := idx.searchSmartRequest(smartQueryWithPostings(filter(p.original), exact, nil, smartGroup{}), 1, p.order)
	if err != nil || hit.Total != 1 {
		return nil, err
	}
	return hit.Hits[0], nil
}
