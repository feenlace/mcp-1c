package dump

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const MaxMethodTerms = 16
const MaxMethodTermLength = 256

// MethodTerms are validated, distinct literal search terms in caller order.
// A zero value is invalid.
type MethodTerms struct {
	original  []string
	composed  []string   // the term in lower case and NFC, which makes it distinct
	spellings [][]string // composed, then every other lower case spelling given
}

func PrepareMethodTerms(raw []string) (MethodTerms, error) {
	if len(raw) < 2 || len(raw) > MaxMethodTerms {
		return MethodTerms{}, fmt.Errorf("terms: укажите от 2 до %d строк", MaxMethodTerms)
	}
	var terms MethodTerms
	for _, term := range raw {
		if !utf8.ValidString(term) || utf8.RuneCountInString(term) > MaxMethodTermLength || strings.TrimSpace(term) == "" || strings.ContainsAny(term, "\r\n\v\f\u0085\u2028\u2029") {
			return MethodTerms{}, fmt.Errorf("terms: каждый признак должен содержать от 1 до %d символов, без перевода строки и состоять не только из пробелов", MaxMethodTermLength)
		}
		lower := strings.ToLower(term)
		composed := NFC(lower)
		i := slices.Index(terms.composed, composed)
		if i < 0 {
			i = terms.Count()
			terms.original = append(terms.original, term)
			terms.composed = append(terms.composed, composed)
			terms.spellings = append(terms.spellings, []string{composed})
		}
		if !slices.Contains(terms.spellings[i], lower) {
			terms.spellings[i] = append(terms.spellings[i], lower)
		}
	}
	if terms.Count() < 2 {
		return MethodTerms{}, errors.New("terms: укажите хотя бы два различных признака. При подсчёте не учитываются регистр и способ записи й и ё. Для одного признака используйте exact")
	}
	return terms, nil
}

func (t MethodTerms) Count() int { return len(t.composed) }
func (t MethodTerms) Missing(m MethodMatch) []string {
	var missing []string
	for i, term := range t.original {
		if m.mask&(1<<i) == 0 {
			missing = append(missing, term)
		}
	}
	return missing
}
func (t MethodTerms) fullMask() uint16 { return uint16((1 << t.Count()) - 1) }
func (t MethodTerms) matchLine(line string, mask uint16) uint16 {
	if mask == t.fullMask() || line == "" {
		return mask
	}
	lower := strings.ToLower(line)
	for i, spellings := range t.spellings {
		if mask&(1<<i) != 0 {
			continue
		}
		for _, spelling := range spellings {
			if strings.Contains(lower, spelling) {
				mask |= 1 << i
				break
			}
		}
	}
	return mask
}

// MethodMatch records a confirmed range, without retaining its body.
type MethodMatch struct {
	Module, Name       string
	StartLine, EndLine int
	offset             int
	nameLine, nameByte int
	kind               int
	mask               uint16
}

// WalkConfirmedMethods visits closed methods in source order using the same
// parser as method search. Earlier closed ranges survive malformed later text.
func WalkConfirmedMethods(ctx context.Context, content string, visit func(name string, function bool, first, last int)) {
	scanMethods(ctx, content, MethodTerms{}, func(method MethodMatch) {
		visit(method.Name, method.kind == 2, method.StartLine, method.EndLine)
	})
}

func (m MethodMatch) Found() int { return bits.OnesCount16(m.mask) }

type MethodSearchResult struct {
	Matches                         []MethodMatch
	Full, Partial                   int
	Unscanned, Malformed, Collapsed int
	ScopedModules                   int // indexed modules the filters selected
	Selection                       SearchSelection
}

func (r MethodSearchResult) Incomplete() bool { return r.Unscanned+r.Malformed+r.Collapsed > 0 }

// A min-heap of the worst retained matches permits bounded full-corpus ranking.
type methodMatches []MethodMatch

func betterMethod(a, b MethodMatch) bool {
	if a.Found() != b.Found() {
		return a.Found() > b.Found()
	}
	if a.Module != b.Module {
		return a.Module < b.Module
	}
	if a.StartLine != b.StartLine {
		return a.StartLine < b.StartLine
	}
	return a.offset < b.offset
}
func (h methodMatches) Len() int           { return len(h) }
func (h methodMatches) Less(i, j int) bool { return betterMethod(h[j], h[i]) }
func (h methodMatches) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *methodMatches) Push(v any)        { *h = append(*h, v.(MethodMatch)) }
func (h *methodMatches) Pop() any {
	a := *h
	n := len(a) - 1
	v := a[n]
	a[n] = MethodMatch{}
	*h = a[:n]
	return v
}
func (h *methodMatches) keep(m MethodMatch, limit int) {
	if len(*h) < limit {
		heap.Push(h, m)
	} else if betterMethod(m, (*h)[0]) {
		(*h)[0] = m
		heap.Fix(h, 0)
	}
}

// SearchMethods scans the selected known inventory once. The limit caps retained
// results, never the number of methods examined.
func (idx *Index) SearchMethods(ctx context.Context, terms MethodTerms, params SearchParams) (MethodSearchResult, error) {
	if terms.Count() < 2 || terms.Count() > MaxMethodTerms {
		return MethodSearchResult{}, errors.New("terms: укажите допустимые признаки")
	}
	if err := idx.methodSearchContext(ctx); err != nil {
		return MethodSearchResult{}, err
	}
	if !idx.ready.Load() {
		if err := idx.BuildError(); err != nil {
			return MethodSearchResult{}, fmt.Errorf("index build failed: %w", err)
		}
		return MethodSearchResult{}, errors.New("search index is building, please retry")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if idx.ctx != nil {
		stop := context.AfterFunc(idx.ctx, cancel)
		defer stop()
	}
	limit := params.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	idx.mu.RLock()
	result := MethodSearchResult{Selection: idx.searchSelectionLocked()}
	candidates := distinctNames(idx.filterModulesLocked(params.Namespace, params.Category, params.Module))
	result.ScopedModules = len(candidates)
	for _, name := range candidates {
		result.Collapsed += max(0, idx.KeyMultiplicity(name)-1)
	}
	idx.mu.RUnlock()
	workers := min(len(candidates), runtime.NumCPU(), runtime.GOMAXPROCS(0))
	jobs := make(chan string)
	var wg sync.WaitGroup
	local := make([]MethodSearchResult, workers)
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var best methodMatches
			r := &local[i]
			for name := range jobs {
				if idx.methodSearchContext(ctx) != nil {
					continue
				}
				content, ok := idx.methodContentForScan(name, result.Selection)
				if !ok {
					r.Unscanned++
					continue
				}
				malformed := scanMethods(ctx, content, terms, func(m MethodMatch) {
					if m.mask == 0 {
						return
					}
					m.Module = name
					if m.mask == terms.fullMask() {
						r.Full++
					} else {
						r.Partial++
					}
					best.keep(m, limit)
				})
				if malformed {
					r.Malformed++
				}
			}
			r.Matches = best
		}()
	}
	// Stop dispatching when the selected generation or request is no longer live.
	for _, name := range candidates {
		if idx.methodSearchContext(ctx) != nil {
			break
		}
		if freshness, err := idx.MethodSearchFreshness(ctx, result.Selection); err != nil || freshness == SearchRetired {
			break
		}
		select {
		case jobs <- name:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()
	if err := idx.methodSearchContext(ctx); err != nil {
		return MethodSearchResult{}, err
	}
	if freshness, err := idx.MethodSearchFreshness(ctx, result.Selection); err != nil {
		return MethodSearchResult{}, err
	} else if freshness == SearchRetired {
		return MethodSearchResult{Selection: result.Selection}, nil
	}
	var best methodMatches
	for _, r := range local {
		result.Full += r.Full
		result.Partial += r.Partial
		result.Unscanned += r.Unscanned
		result.Malformed += r.Malformed
		for _, m := range r.Matches {
			best.keep(m, limit)
		}
	}
	slices.SortFunc(best, func(a, b MethodMatch) int {
		if betterMethod(a, b) {
			return -1
		}
		if betterMethod(b, a) {
			return 1
		}
		return 0
	})
	for _, m := range best {
		if m.mask != terms.fullMask() && (result.Full > 0 || result.Incomplete()) {
			break
		}
		result.Matches = append(result.Matches, m)
	}
	if freshness, err := idx.MethodSearchFreshness(ctx, result.Selection); err != nil {
		return MethodSearchResult{}, err
	} else if freshness == SearchRetired {
		return MethodSearchResult{Selection: result.Selection}, nil
	}
	return result, nil
}

func (idx *Index) methodSearchContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if idx.closed.Load() || idx.ready.Load() && idx.ctx != nil && idx.ctx.Err() != nil {
		return errors.New("search index is closed")
	}
	return nil
}

func (idx *Index) methodContentForScan(name string, selection SearchSelection) (string, bool) {
	source, content, found := idx.cachedContent(name)
	if source.notice != selection.notice {
		return "", false
	}
	return idx.scanContent(name, source, content, found)
}

// MethodSearchFreshness also detects the unsigned-to-signed transition.
func (idx *Index) MethodSearchFreshness(ctx context.Context, selection SearchSelection) (SearchFreshness, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.methodSearchContext(ctx); err != nil {
		return SearchCurrent, err
	}
	return idx.searchSelectionFreshnessLocked(selection), nil
}
