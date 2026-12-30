package dump

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"
)

// SearchFreshness describes the generation selected by a search.
type SearchFreshness uint32

const (
	SearchCurrent SearchFreshness = iota
	SearchRefreshing
	SearchStale
	SearchRetired
	SearchUnsigned
)

type attachmentNotice struct {
	status    atomic.Uint32
	checkedAt atomic.Pointer[time.Time]
}

func (n *attachmentNotice) recordCheck(checkedAt time.Time) {
	if !checkedAt.IsZero() {
		n.checkedAt.Store(&checkedAt)
	}
}

// SearchSelection carries the search's attachment through response formatting.
type SearchSelection struct {
	extension           *extensionScope
	notice              *attachmentNotice
	checkedAt           *time.Time // immutable snapshot of the selected attachment
	empty               bool
	unsigned            bool
	noExtensions        bool // the path index is built and holds no extension module
	supplementalMatches int
	protectedMatches    int
	lexicalWindows      *map[string]lexicalWindow
	exchange            *declarationExchange
	methods             *methodSelection
}

type lexicalWindow struct {
	context string
	start   int
}

func (s SearchSelection) Empty() bool { return s.empty }

// SupplementalMatches counts the additional results at the end of the smart window.
func (s SearchSelection) SupplementalMatches() int { return s.supplementalMatches }

// ProtectedMatches counts the confirmed phrase/declaration prefix shown by smart.
func (s SearchSelection) ProtectedMatches() int { return s.protectedMatches }

func (s *SearchSelection) rememberLexicalWindow(id string, window lexicalWindow) {
	if s.lexicalWindows == nil {
		windows := make(map[string]lexicalWindow)
		s.lexicalWindows = &windows
	}
	(*s.lexicalWindows)[id] = window
}

// ClippedContextStart returns the first source line of a smart match's clipped
// context. It returns zero when the usual context window was kept.
func (s SearchSelection) ClippedContextStart(module string) int {
	if s.lexicalWindows == nil || s.exchange != nil && s.exchange.hidden != nil && s.exchange.hidden.Module == module {
		return 0
	}
	return (*s.lexicalWindows)[module].start
}

// LexicalVerificationMatches supplies the complete former window to the
// prepared-search verification path. The displayed matches stay untouched.
func (s SearchSelection) LexicalVerificationMatches(matches []Match) []Match {
	var hidden *Match
	if s.exchange != nil {
		hidden = s.exchange.hidden
	}
	if s.lexicalWindows == nil && hidden == nil && (s.methods == nil || len(s.methods.votes) == 0 && len(s.methods.verificationOnly) == 0) {
		return matches
	}
	restored := slices.Clone(matches)
	if s.methods != nil {
		for _, vote := range s.methods.votes {
			if !slices.ContainsFunc(matches, func(m Match) bool { return m.Module == vote.Match.Module }) {
				restored = append(restored, vote.Match)
			}
		}
	}
	if hidden != nil {
		restored = append(restored, *hidden)
	}
	if s.lexicalWindows != nil {
		for i, m := range restored {
			if original, ok := (*s.lexicalWindows)[m.Module]; ok {
				restored[i].Context = original.context
			}
		}
	}
	// An off-window read can also be the restored direct hit. Prefer its
	// physical citation. Source-only checks must never inherit excerpt text.
	if s.methods != nil {
		quoted := restored
		for _, id := range s.methods.verificationOnly {
			if !slices.ContainsFunc(quoted, func(m Match) bool { return m.Module == id }) {
				restored = append(restored, Match{Module: id})
			}
		}
	}
	return restored
}

// NoExtensions reports that the searched index holds no extension module, so a
// namespace filter selects nothing whatever the other filters are.
func (s SearchSelection) NoExtensions() bool { return s.noExtensions }

// CheckAge is the time since completion of the last successful source signature
// check accepted for the selected attachment.
func (s SearchSelection) CheckAge() (time.Duration, bool) {
	if s.checkedAt == nil || s.checkedAt.IsZero() {
		return 0, false
	}
	age := time.Since(*s.checkedAt)
	if age < 0 {
		return 0, false
	}
	return age, true
}

func (s SearchSelection) Freshness() SearchFreshness {
	if s.notice != nil {
		return SearchFreshness(s.notice.status.Load())
	}
	if s.unsigned {
		return SearchUnsigned
	}
	return SearchCurrent
}

// SearchSelectionFreshness also detects a replacement of an unsigned attachment.
func (idx *Index) SearchSelectionFreshness(selection SearchSelection) SearchFreshness {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.searchSelectionFreshnessLocked(selection)
}

func (idx *Index) searchSelectionFreshnessLocked(selection SearchSelection) SearchFreshness {
	if selection.notice != idx.attachmentNotice {
		return SearchRetired
	}
	return selection.Freshness()
}

// searchSelectionLocked uses the same inventory as the caller's filter or alias.
func (idx *Index) searchSelectionLocked() SearchSelection {
	var checkedAt *time.Time
	if idx.attachmentNotice != nil {
		checkedAt = idx.attachmentNotice.checkedAt.Load()
	}
	return SearchSelection{
		notice:       idx.attachmentNotice,
		checkedAt:    checkedAt,
		empty:        len(idx.names) == 0,
		unsigned:     idx.refreshDone != nil && idx.attachmentNotice == nil,
		noExtensions: idx.pathIndex != nil && len(idx.pathIndex.byNamespace[extKeyNamespace]) == 0,
	}
}

type automaticReload struct {
	done       chan struct{}
	joined     bool
	finished   bool
	target     string
	verifiedAt time.Time
	report     ReloadReport
	err        error
}

var errAutomaticPromotion = errors.New("dump: automatic refresh requires protected reader registrations")

func protectedRegistration(reg *readerRegistration) bool {
	return reg != nil && !reg.claimless && !reg.lost.Load()
}

// StartRefresh runs Community serving maintenance. Its returned cancellation
// stops only maintenance so the transport may still drain foreground calls.
func (idx *Index) StartRefresh(ctx context.Context, interval time.Duration) context.CancelFunc {
	// Signal cancellation must also unblock an admitted manual rebuild that the
	// SDK is waiting to drain. The return value deliberately has narrower scope.
	stopIndexCancellation := context.AfterFunc(ctx, idx.cancel)
	context.AfterFunc(idx.ctx, func() { stopIndexCancellation() })
	return idx.startRefresh(ctx, interval, idx.options.observeGenerationContext)
}

func (idx *Index) startRefresh(ctx context.Context, interval time.Duration, observe func(context.Context, string) (generationInput, error)) context.CancelFunc {
	ctx, cancel := context.WithCancel(ctx)
	idx.mu.Lock()
	if idx.refreshDone != nil || idx.ctx.Err() != nil {
		idx.mu.Unlock()
		cancel()
		return cancel
	}
	done := make(chan struct{})
	idx.refreshDone = done
	idx.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		stop := context.AfterFunc(idx.ctx, cancel)
		defer stop()

		select {
		case <-ctx.Done():
			return
		case <-idx.Done():
		}
		if !idx.Ready() {
			return
		}

		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}

			idx.reloadState.Lock()
			until := time.Until(idx.lastManualReload.Add(interval))
			idx.reloadState.Unlock()
			if until > 0 {
				timer.Reset(until)
				continue
			}
			idx.refreshOnce(ctx, observe)
			timer.Reset(interval)
		}
	}()
	return cancel
}

func (idx *Index) refreshOnce(ctx context.Context, observe func(context.Context, string) (generationInput, error)) {
	if ctx.Err() != nil || !idx.Ready() || idx.closed.Load() {
		return
	}
	idx.reloadState.Lock()
	idx.mu.RLock()
	notice, sig := idx.attachmentNotice, idx.gensig
	selected := idx.source.Root != ""
	idx.mu.RUnlock()
	token := idx.probeToken
	busy := idx.manualReload || idx.automaticReload != nil
	idx.reloadState.Unlock()
	if notice == nil || busy {
		return
	}

	start := time.Now()
	var input generationInput
	var err error
	if selected {
		var probe *dumpSourceProbe
		probe, err = idx.options.inspectDumpSource(ctx, idx.dir)
		if err == nil {
			defer probe.root.Close()
			input, err = idx.options.observeSelectedGeneration(ctx, idx.dir, probe)
		}
	} else {
		input, err = observe(ctx, idx.dir)
	}
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("dump: background signature check failed", "error", err)
		}
		return
	}

	// Probe reads never take reloadMu. Hold reloadState only for admission and
	// TryLock here so a concurrent Close never waits for a new operation.
	idx.reloadState.Lock()
	if ctx.Err() != nil || idx.closed.Load() || idx.probeToken != token ||
		idx.manualReload || idx.automaticReload != nil {
		idx.reloadState.Unlock()
		return
	}
	idx.mu.RLock()
	current := idx.attachmentNotice == notice
	protected := protectedRegistration(idx.readerReg)
	cacheDir, before := idx.cacheDir, len(idx.names)
	idx.mu.RUnlock()
	if !current {
		idx.reloadState.Unlock()
		return
	}
	if sig == input.sig {
		if input.source != nil {
			idx.mu.Lock()
			idx.source = input.source.source
			idx.mu.Unlock()
		}
		if idx.ctx.Err() == nil {
			notice.recordCheck(input.checkTime())
		}
		notice.status.Store(uint32(SearchCurrent))
		idx.reloadState.Unlock()
		return
	}
	notice.status.Store(uint32(SearchStale))
	if !protected || !idx.reloadMu.TryLock() {
		idx.reloadState.Unlock()
		return
	}

	attempt := &automaticReload{
		done:       make(chan struct{}),
		target:     input.sig,
		verifiedAt: input.observedAt,
	}
	idx.automaticReload = attempt
	idx.probeToken++
	notice.status.Store(uint32(SearchRefreshing))
	idx.reloadState.Unlock()

	input.verifiedAt = &attempt.verifiedAt
	rep := ReloadReport{ModulesBefore: before, ModulesAfter: before, SigBefore: sig, SigAfter: input.sig}
	attempt.report, attempt.err = idx.activateGeneration(input, cacheDir, rep, start, true)

	idx.reloadState.Lock()
	if !attempt.report.Changed {
		notice.status.Store(uint32(SearchStale))
	}
	attempt.finished = true
	if !attempt.joined {
		idx.automaticReload = nil
	}
	idx.reloadMu.Unlock()
	close(attempt.done)
	idx.reloadState.Unlock()
	if attempt.err != nil && !errors.Is(attempt.err, errAutomaticPromotion) && ctx.Err() == nil {
		slog.Warn("dump: background index refresh failed", "error", attempt.err)
	}
}
