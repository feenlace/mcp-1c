package dump

import (
	"context"
	"errors"
	"log/slog"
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

type attachmentNotice struct{ status atomic.Uint32 }

// SearchSelection carries the search's attachment through response formatting.
type SearchSelection struct {
	notice   *attachmentNotice
	empty    bool
	unsigned bool
}

func (s SearchSelection) Empty() bool { return s.empty }

func (s SearchSelection) Freshness() SearchFreshness {
	if s.notice != nil {
		return SearchFreshness(s.notice.status.Load())
	}
	if s.unsigned {
		return SearchUnsigned
	}
	return SearchCurrent
}

// searchSelectionLocked uses the same inventory as the caller's filter or alias.
func (idx *Index) searchSelectionLocked() SearchSelection {
	return SearchSelection{
		notice:   idx.attachmentNotice,
		empty:    len(idx.names) == 0,
		unsigned: idx.refreshDone != nil && idx.attachmentNotice == nil,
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

// StartRefresh runs the Community serving index's periodic maintenance until its
// service or index lifetime ends. Library construction alone starts no worker.
func (idx *Index) StartRefresh(ctx context.Context, interval time.Duration) {
	idx.startRefresh(ctx, interval, idx.options.observeGenerationContext)
}

func (idx *Index) startRefresh(ctx context.Context, interval time.Duration, observe func(context.Context, string) (generationInput, error)) {
	idx.mu.Lock()
	if idx.refreshDone != nil || idx.ctx.Err() != nil {
		idx.mu.Unlock()
		return
	}
	done := make(chan struct{})
	idx.refreshDone = done
	idx.mu.Unlock()

	// The MCP SDK drains in-flight commands on signal. Cancel the index lifetime
	// at the same time so an admitted manual rebuild can cooperate with that drain.
	stopService := context.AfterFunc(ctx, idx.cancel)
	go func() {
		defer close(done)
		defer stopService()
		ctx, cancel := context.WithCancel(ctx)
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
}

func (idx *Index) refreshOnce(ctx context.Context, observe func(context.Context, string) (generationInput, error)) {
	if ctx.Err() != nil || !idx.Ready() || idx.closed.Load() {
		return
	}
	idx.reloadState.Lock()
	idx.mu.RLock()
	notice, sig := idx.attachmentNotice, idx.gensig
	idx.mu.RUnlock()
	token := idx.probeToken
	busy := idx.manualReload || idx.automaticReload != nil
	idx.reloadState.Unlock()
	if notice == nil || busy {
		return
	}

	start := time.Now()
	input, err := observe(ctx, idx.dir)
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
