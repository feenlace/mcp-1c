package dump

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"
)

// ServeRefreshInterval bounds the frequency of Community serving refresh attempts.
const ServeRefreshInterval = time.Minute

// firstBuildRetryDelay is the pause before a first index build that a changing
// dump interrupted is started again. Search has no earlier index to answer from
// meanwhile. The pause doubles up to ServeRefreshInterval while the dump keeps changing.
const firstBuildRetryDelay = time.Second

// CacheDisposition distinguishes a new publication from existing usable data.
type CacheDisposition string

const (
	CacheBuilt  CacheDisposition = "built"
	CacheReused CacheDisposition = "reused"
	CacheKept   CacheDisposition = "kept"
)

type CachePreparation struct {
	Disposition CacheDisposition
	CachePath   string
	Modules     int
	Source      DumpSource
}

// OpenServeIndex asynchronously opens the CLI index with its existing cache
// compatibility and in-memory fallback.
func (opts IndexOptions) OpenServeIndex(ctx context.Context, dir, cacheDir string, reindex bool) (*Index, error) {
	if _, err := opts.CacheDir(dir, cacheDir); err != nil {
		slog.Warn("serve index: no writable cache directory; serving a single in-memory index (no concurrent multi-process serve without a shared cache)", "dump", dir, "error", err)
		return opts.NewIndex(dir, cacheDir, reindex)
	}
	return opts.openServeIndex(ctx, dir, cacheDir, reindex, nil, serveSource), nil
}

// OpenSelectedDump opens a validated local source. Source is available from the
// returned index after it is ready. Close it even when the asynchronous open fails.
func (opts IndexOptions) OpenSelectedDump(ctx context.Context, dir, cacheDir string, progress *IndexProgress) *Index {
	return opts.openServeIndex(ctx, filepath.Clean(dir), cacheDir, false, progress, selectedSource)
}

// RecoverSelectedDump rechecks a selected flat cache before rebuilding from the
// dump. Close the returned index even when its asynchronous open fails.
func (opts IndexOptions) RecoverSelectedDump(ctx context.Context, dir, cacheDir string, progress *IndexProgress) *Index {
	return opts.openServeIndex(ctx, filepath.Clean(dir), cacheDir, false, progress, recoverSelectedSource)
}

type openSourceMode uint8

const (
	serveSource openSourceMode = iota
	selectedSource
	recoverSelectedSource
)

func (opts IndexOptions) openServeIndex(ctx context.Context, dir, cacheDir string, reindex bool, progress *IndexProgress, mode openSourceMode) *Index {
	idx := opts.NewServePlaceholder(dir)
	idx.progress = progress
	_, cacheErr := opts.CacheDir(dir, cacheDir)
	progress.begin(IndexWalking, 0)

	go func() {
		if mode == selectedSource && cacheErr != nil {
			defer close(idx.done)
			opts.openSelectedInMemory(ctx, idx)
			return
		}
		gen, err := opts.prepareOpen(ctx, dir, cacheDir, reindex, progress, mode)
		if err == nil && ctx.Err() != nil {
			gen.Release()
			gen, err = nil, ctx.Err()
		}
		if err == nil {
			progress.begin(IndexOpening, 0)
		}
		idx.FinishServeOpen(cacheDir, gen, err)
		if ctx.Err() != nil {
			return
		}
		if !idx.Ready() {
			slog.Error("serve index: failed to open index", "dump", dir, "error", idx.BuildError())
			return
		}
		if mode == recoverSelectedSource {
			return
		}
		if removed, gcErr := opts.GCGenerations(dir, cacheDir, gen.Gensig()); gcErr != nil {
			slog.Warn("serve index: old-generation GC failed", "dump", dir, "error", gcErr)
		} else if len(removed) != 0 {
			slog.Info("serve index: reaped old generations", "dump", dir, "removed", removed)
		}
	}()
	return idx
}

func (opts IndexOptions) openSelectedInMemory(ctx context.Context, idx *Index) {
	defer func() {
		if value := recover(); value != nil {
			idx.setBuildErr(fmt.Errorf("panic during in-memory index build for %s: %v", idx.dir, value))
		}
	}()
	probe, err := opts.inspectDumpSource(ctx, idx.dir)
	if err != nil {
		idx.setBuildErr(err)
		return
	}
	defer probe.root.Close()

	idx.readOnly = false
	layout := opts.detectExtensionLayout(idx.dir)
	idx.reloadLayout.Store(&layout)
	if err := idx.loadBSLPathsWithSource(idx.dir, probe); err != nil {
		idx.setBuildErr(err)
		return
	}
	if err := probe.checkCurrentRoot(); err != nil {
		idx.setBuildErr(err)
		return
	}
	if !probe.source.XML && len(idx.names) == 0 {
		idx.setBuildErr(ErrUnrecognizedDump)
		return
	}
	if err := ctx.Err(); err != nil {
		idx.setBuildErr(err)
		return
	}
	idx.source = probe.source
	idx.buildLoadedShards("", false, nil, true, probe)
}

// DumpSource returns observations obtained during a successful selected open.
func (idx *Index) DumpSource() DumpSource {
	if !idx.Ready() {
		return DumpSource{}
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.source
}

func (opts IndexOptions) prepareOpen(ctx context.Context, dir, cacheDir string, reindex bool, progress *IndexProgress, mode openSourceMode) (gen *ServeGeneration, err error) {
	defer func() {
		if value := recover(); value != nil {
			gen.Release()
			gen, err = nil, fmt.Errorf("panic during background serve build for %s: %v", dir, value)
		}
	}()
	var probe *dumpSourceProbe
	if mode != serveSource {
		probe, err = opts.inspectDumpSource(ctx, dir)
		if err != nil {
			return nil, err
		}
		defer probe.root.Close()
	}
	pause := firstBuildRetryDelay
	for {
		gen, err := opts.prepareServeGeneration(ctx, dir, cacheDir, reindex, progress, probe, mode == recoverSelectedSource)
		if mode != serveSource || !errors.Is(err, ErrGenerationSourceMoved) {
			return gen, err
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		pause = min(2*pause, ServeRefreshInterval)
	}
}

// PrepareDumpCache prepares and verifies a disk cache independently of any
// current index. The verification reader is closed before this returns.
func (opts IndexOptions) PrepareDumpCache(ctx context.Context, dir, cacheDir string, reindex bool, progress *IndexProgress) (CachePreparation, error) {
	progress.begin(IndexWalking, 0)
	dir = filepath.Clean(dir)
	gen, err := opts.prepareOpen(ctx, dir, cacheDir, reindex, progress, selectedSource)
	if err != nil {
		return CachePreparation{}, err
	}
	// Once this operation published a generation its disk result still needs
	// verification and reporting, even if the request has since been canceled.
	if err := ctx.Err(); err != nil && gen.cacheUse != CacheBuilt {
		gen.Release()
		return CachePreparation{}, err
	}
	progress.begin(IndexOpening, 0)
	idx := opts.NewServePlaceholder(dir)
	defer idx.Close()
	idx.FinishServeOpen(cacheDir, gen, nil)
	<-idx.Done()
	if err := idx.BuildError(); err != nil {
		return CachePreparation{}, err
	}
	if !idx.Ready() {
		return CachePreparation{}, errors.New("открытие индекса не завершилось")
	}
	return CachePreparation{
		Disposition: gen.cacheUse,
		CachePath:   gen.cachePath,
		Modules:     idx.ModuleCount(),
		Source:      idx.DumpSource(),
	}, nil
}
