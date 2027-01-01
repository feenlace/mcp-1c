package dump

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// SmartEmptyEvidence describes only the modules read. An incomplete scan
// cannot establish the absence of a substring.
type SmartEmptyEvidence struct {
	Literal, Incomplete bool
}

type extensionSource struct {
	path string
	live uint64
}

type extensionScope struct {
	params     SearchParams
	paths      *PathIndex
	generation string
	ids        []string
	sources    []extensionSource
}

// SearchExtensionSmart keeps the original unpaged scope on an empty smart
// search. Only callers handling an explicit extensions category opt in.
func (idx *Index) SearchExtensionSmart(params SearchParams) ([]Match, SearchStats, SearchSelection, error) {
	var selection SearchSelection
	if params.Namespace == extKeyNamespace && (params.Mode == "" || params.Mode == SearchModeSmart) {
		selection.extension = &extensionScope{params: params}
	}
	matches, stats, err := idx.searchWithSelection(params, "", 0, &selection, nil)
	return matches, stats, selection, err
}

// A file cache fill is not a change to the selected document.
func sourceForExtension(path string, entry cachedModule) extensionSource {
	src := extensionSource{path: path}
	if !entry.fromFile {
		src.live = entry.revision
	}
	return src
}

// capture and currentLocked require idx.mu.
func (s *extensionScope) capture(idx *Index, ids []string) {
	s.paths, s.generation, s.ids = idx.pathIndex, idx.gensig, ids
	s.sources = make([]extensionSource, len(ids))
	idx.contentMu.RLock()
	defer idx.contentMu.RUnlock()
	for i, id := range ids {
		s.sources[i] = sourceForExtension(idx.pathByName[id], idx.contentByName[id])
	}
}

func (s *extensionScope) currentLocked(idx *Index) bool {
	if s.paths != idx.pathIndex || s.generation != idx.gensig {
		return false
	}
	p := s.params
	if !slices.Equal(s.ids, distinctNames(idx.filterModulesLocked(p.Namespace, p.Category, p.Module))) {
		return false
	}
	idx.contentMu.RLock()
	defer idx.contentMu.RUnlock()
	for i, id := range s.ids {
		if sourceForExtension(idx.pathByName[id], idx.contentByName[id]) != s.sources[i] {
			return false
		}
	}
	return true
}

// ExtensionSmartEvidence checks the selection without populating the file
// cache or producing a second search result. The bool permits a literal
// conclusion. Incomplete remains binding even if the selection goes stale.
func (idx *Index) ExtensionSmartEvidence(ctx context.Context, selection SearchSelection) (SmartEmptyEvidence, bool, error) {
	if selection.extension == nil {
		return SmartEmptyEvidence{}, false, idx.methodSearchContext(ctx)
	}
	return idx.scanExtension(ctx, selection, exactMatcher(selection.extension.params.Query))
}

func (idx *Index) scanExtension(ctx context.Context, selection SearchSelection, match func(string) (int, int)) (SmartEmptyEvidence, bool, error) {
	s := selection.extension
	if freshness, err := idx.MethodSearchFreshness(ctx, selection); err != nil || freshness != SearchCurrent || len(s.ids) == 0 {
		return SmartEmptyEvidence{}, false, err
	}
	var literal, incomplete, stopped atomic.Bool
	stop := func() bool {
		if selection.Freshness() != SearchCurrent {
			stopped.Store(true)
		}
		return stopped.Load()
	}
	// Use the smart formatter's two halves. Finish both before inspecting
	// shared flags, then revalidate all reads after the last body is consumed.
	run := func(work func(int, int) error) error {
		n := len(s.ids)
		if min(n, runtime.GOMAXPROCS(0)) < 2 {
			return work(0, n)
		}
		mid := (n + 1) / 2
		var wg sync.WaitGroup
		var right error
		wg.Go(func() { right = work(mid, n) })
		left := work(0, mid)
		wg.Wait()
		if left != nil {
			return left
		}
		return right
	}
	type fileRead struct {
		path  string
		stamp fileStamp
	}
	files := make([]fileRead, len(s.ids))
	err := run(func(start, end int) error {
		for i := start; i < end; i++ {
			id := s.ids[i]
			if stop() {
				break
			}
			if err := idx.methodSearchContext(ctx); err != nil {
				return err
			}
			want := s.sources[i]
			src, entry, found := idx.cachedContentEntry(id, nil)
			if src.notice != selection.notice || sourceForExtension(src.path, entry) != want {
				return ErrDumpSourceChanged
			}
			content, stamp := entry.content, entry.stamp
			if !found {
				if !idx.scanAllowed(id, src.path) {
					incomplete.Store(true)
					continue
				}
				if stop() {
					break
				}
				if err := idx.methodSearchContext(ctx); err != nil {
					return err
				}
				sampled, err := readStampedModule(src.path, os.Open, nil)
				if errors.Is(err, ErrGenerationSourceMoved) {
					return ErrDumpSourceChanged
				}
				if err != nil {
					idx.scanFailed(id, src, err)
					incomplete.Store(true)
					continue
				}
				stamp = sampled.stamp
				if !literal.Load() {
					content = stripBOM(string(sampled.data))
				}
			}
			if want.live == 0 {
				files[i] = fileRead{src.path, stamp}
			}
			if !literal.Load() {
				for line := range strings.SplitSeq(content, "\n") {
					if err := ctx.Err(); err != nil {
						return err
					}
					if literal.Load() || stop() {
						break
					}
					if start, _ := match(strings.ToLower(strings.TrimSuffix(line, "\r"))); start >= 0 {
						literal.Store(true)
						break
					}
				}
			}
		}
		return nil
	})
	observation := SmartEmptyEvidence{Incomplete: incomplete.Load()}
	if err != nil {
		return observation, false, err
	}
	if freshness, err := idx.MethodSearchFreshness(ctx, selection); err != nil || freshness != SearchCurrent || stopped.Load() {
		return observation, false, err
	}
	if err := run(func(start, end int) error {
		for _, file := range files[start:end] {
			if stop() {
				break
			}
			if file.path == "" {
				continue
			}
			if err := idx.methodSearchContext(ctx); err != nil {
				return err
			}
			if !pathWithinRoot(idx.dir, file.path) {
				return ErrDumpSourceChanged
			}
			if current, ok := statStamp(file.path); !ok || current != file.stamp {
				return ErrDumpSourceChanged
			}
		}
		return nil
	}); err != nil {
		return observation, false, err
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if err := idx.methodSearchContext(ctx); err != nil || idx.searchSelectionFreshnessLocked(selection) != SearchCurrent || stopped.Load() {
		return observation, false, err
	}
	if !s.currentLocked(idx) {
		return observation, false, ErrDumpSourceChanged
	}
	observation.Literal = literal.Load()
	return observation, true, nil
}
