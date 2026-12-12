package dump

import "sync/atomic"

// IndexPhase names the observable stages of opening or rebuilding an index.
type IndexPhase string

const (
	IndexWalking  IndexPhase = "walking"
	IndexBuilding IndexPhase = "building"
	IndexOpening  IndexPhase = "opening"
)

// IndexProgressSnapshot reports the real shard builder count. Total is
// determinate only during IndexBuilding. Check the operation result for readiness.
type IndexProgressSnapshot struct {
	Phase     IndexPhase
	Processed int64
	Total     int
}

// IndexProgress is the observation of a single opening, cache build or reload.
type IndexProgress struct {
	state atomic.Pointer[indexProgressState]
}

type indexProgressState struct {
	phase     IndexPhase
	total     int
	processed atomic.Int64
}

func (p *IndexProgress) Snapshot() IndexProgressSnapshot {
	if p == nil {
		return IndexProgressSnapshot{}
	}
	s := p.state.Load()
	if s == nil {
		return IndexProgressSnapshot{}
	}
	return IndexProgressSnapshot{Phase: s.phase, Processed: s.processed.Load(), Total: s.total}
}

func (p *IndexProgress) begin(phase IndexPhase, total int) *indexProgressState {
	s := &indexProgressState{phase: phase, total: total}
	if p != nil {
		p.state.Store(s)
	}
	return s
}
