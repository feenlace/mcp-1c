package dump

import (
	"context"
	"errors"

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
