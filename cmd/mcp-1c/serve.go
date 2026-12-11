package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/feenlace/mcp-1c/dump"
)

const serveRefreshInterval = time.Minute

// Observe the raw input ending while leaving the SDK in charge of framing.
type serveInput struct {
	io.ReadCloser
	stopRefresh context.CancelFunc
}

func (input serveInput) Read(buf []byte) (int, error) {
	n, err := input.ReadCloser.Read(buf)
	if err != nil {
		input.stopRefresh()
	}
	return n, err
}

// The stock SDK stdio transport leaves stdout open on session close.
type serveOutput struct{ io.Writer }

func (serveOutput) Close() error { return nil }

// openServeIndexLocal opens the --dump search index for SERVING without ever
// blocking the MCP initialize handshake and — crucially — WITHOUT taking the
// legacy read-write bbolt exclusive lock (LOCK_EX) that made a second co-located
// mcp-1c process on the same --dump HANG before it could answer initialize
// (issue #30). It returns a not-yet-ready *dump.Index placeholder IMMEDIATELY and
// prepares the on-disk generation in a background goroutine, then opens THAT
// generation READ-ONLY (bbolt LOCK_SH). Because every co-located process opens the
// same READY generation read-only, N processes coexist on one --dump+cache with no
// exclusive-lock hang.
//
// Unlike the paid editions, there is NO build-leader election: a concurrent build
// is content-addressed and concurrency-safe (BuildGeneration builds into a unique
// temp dir and the first to rename wins; the losers discard their temp dir), so
// each process simply builds if it must. This mirrors the paid path's lock-failure
// degrade branch, made unconditional.
//
// No-cache fallback: when no writable cache location can be resolved (a scrubbed
// environment with an unset HOME and no --cache-dir / MCP_1C_CACHE_DIR) there is no
// shared on-disk generation for processes to coexist on, and BuildGeneration would
// hard-fail. This then degrades to the legacy dump.NewIndex path, which builds the
// index in memory and still serves — behaviour identical to before this change for
// that single lone process.
//
// ctx is cancelled by main once s.Run returns, so a background build in flight at
// shutdown cannot wedge process exit: the goroutine checks ctx between steps and
// FinishServeOpen always closes the placeholder's Done() channel exactly once.
func openServeIndexLocal(ctx context.Context, dumpDir, cacheDir string, reindex bool, opts dump.IndexOptions) (*dump.Index, error) {
	// No writable cache => no shared on-disk generation for processes to coexist on.
	// Fall back to the legacy in-memory build, which still serves. CacheDir wraps the
	// same cachePath resolution BuildGeneration/BuildCache use to report "no writable
	// cache", so branching on it here keeps this path consistent with the rest of the
	// dump package.
	if _, err := opts.CacheDir(dumpDir, cacheDir); err != nil {
		slog.Warn("serve index: no writable cache directory; serving a single in-memory "+
			"index (no concurrent multi-process serve without a shared cache)",
			"dump", dumpDir, "error", err)
		return opts.NewIndex(dumpDir, cacheDir, reindex)
	}

	// Hand back a not-yet-ready placeholder NOW, before ANY dump-size-dependent work
	// (the GenSig directory walk and the adopt/build both run in the goroutine below),
	// so the MCP initialize handshake returns immediately regardless of dump size.
	placeholder := opts.NewServePlaceholder(dumpDir)
	go func() {
		var (
			gen     *dump.ServeGeneration
			prepErr error
		)
		// Recover a build panic into prepErr so it becomes a recorded BuildError the
		// readers surface, instead of crashing the process (the blocking legacy open
		// let such a panic crash, and the OS freed its locks; here the process lives on).
		func() {
			defer func() {
				if r := recover(); r != nil {
					prepErr = fmt.Errorf("panic during background serve build for %s: %v", dumpDir, r)
				}
			}()
			if ctx.Err() != nil {
				prepErr = ctx.Err()
				return
			}
			gen, prepErr = prepareServingGeneration(ctx, dumpDir, cacheDir, reindex, opts, serveRefreshInterval)
		}()

		// Finish the open IN PLACE on the placeholder. FinishServeOpen opens the
		// generation gen names READ-ONLY and closes Done() exactly once on every path
		// (success, prepErr, ctx-cancel, recovered panic), so waiters — Close() in
		// particular — never block. It also TAKES OVER gen's reader claim on every
		// one of those paths, either into the index it opened or by releasing it, so
		// there is nothing left for this goroutine to clean up.
		if prepErr == nil {
			prepErr = ctx.Err()
		}
		placeholder.FinishServeOpen(cacheDir, gen, prepErr)
		if ctx.Err() != nil {
			return
		}
		if buildErr := placeholder.BuildError(); buildErr != nil || !placeholder.Ready() {
			slog.Error("serve index: background open failed; search_code / code_read "+
				"report a build error for this dump until restart",
				"dump", dumpDir, "error", buildErr)
			return
		}

		// The generation has been claimed since before it entered the shared arena, so
		// reaping older unheld generations now cannot touch the one being served.
		// Best-effort: a GC error must never disturb serving.
		if removed, gcErr := opts.GCGenerations(dumpDir, cacheDir, gen.Gensig()); gcErr != nil {
			slog.Warn("serve index: old-generation GC failed", "dump", dumpDir, "error", gcErr)
		} else if len(removed) > 0 {
			slog.Info("serve index: reaped old generations", "dump", dumpDir, "removed", removed)
		}
	}()
	return placeholder, nil
}

func prepareServingGeneration(ctx context.Context, dumpDir, cacheDir string, reindex bool, opts dump.IndexOptions, interval time.Duration) (*dump.ServeGeneration, error) {
	for {
		gen, err := opts.PrepareServeGeneration(ctx, dumpDir, cacheDir, reindex)
		if !errors.Is(err, dump.ErrGenerationSourceMoved) {
			return gen, err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
