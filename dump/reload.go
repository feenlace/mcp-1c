package dump

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/blevesearch/bleve/v2"
)

// In-process reload of a dump index.
//
// PROBLEM. A serving index is opened once, at process start, from an immutable
// generation named by the dump's content signature. Everything derived from that
// generation stays fixed until the next successful activation: the module name
// list (idx.names / pathByName / pathToDocID), its PathIndex, and the bleve shards.
// Between an export and activation the three search modes see different parts of
// the changed source:
//
//   - a module ADDED after the open is invisible to ALL THREE modes, because
//     regex/exact iterate idx.names and smart needs a bleve document;
//   - a module MODIFIED after the open is stale in SMART only (the shard still
//     holds the old text, and still scores it) while regex/exact already read the
//     current file from disk on every query;
//   - a module DELETED after the open still counts toward the SMART total (the
//     document is still in the shard) while regex/exact already skip it, because
//     its file no longer reads.
//
// APPROACH. Reload does NOT mutate the live index. It computes the dump's current
// signature, builds a COMPLETE new generation for it through the ordinary
// BuildGeneration path (temp dir -> READY sentinel -> atomic rename, which never
// writes into a generation a reader holds), opens that generation read-only off to
// the side, and only then swaps it in. Every step before the swap can fail freely:
// nothing the live index serves has been touched yet, so a failed reload leaves
// the previous index serving exactly as before.
//
// A small change can build from a compatible generation held by a reader
// claim. Search keeps using the old generation while either producer runs.
//
// CONCURRENCY. Searches running during a reload are safe by two independent
// mechanisms, either of which suffices:
//
//  1. bleve.IndexAlias.Swap takes the alias WRITE lock, and alias Search holds the
//     alias READ lock for the whole of its call (including the per-shard search).
//     So the swap cannot start while a search is inside the old shards, and no
//     search started after it can reach them.
//  2. bleve's own indexImpl.Close takes its write lock and clears an open flag
//     that Search/Index check under the read lock. A search that somehow still
//     reached a retired shard gets ErrorIndexClosed back. An error, never a panic.
//
// The one window that remains is inside smart search, which asks the alias for
// hit IDs and then resolves each hit's source through GetContent: a swap landing
// between those two steps means a hit from the old generation is looked up in the
// new name map. A module that exists in both resolves normally; one that the
// reload deleted does not, and the hit is dropped by the same `if !ok { continue }`
// that already handles a file deleted underneath a running server. It cannot
// panic and it cannot empty a result set that had other hits.

// ReloadReport describes what one Reload actually did. Every field is measured,
// not assumed: ModulesAfter is the count of the generation that is now attached,
// not a prediction from the diff.
type ReloadReport struct {
	// Changed reports whether a new generation was swapped in. False means the
	// dump's signature was identical to the attached generation's, so no work was
	// done and none was needed.
	Changed bool
	// Rebuilt reports whether the new generation had to be BUILT. False with
	// Changed true means a READY generation for the new signature already existed
	// on disk (an earlier build, or another process's), so the reload only
	// re-opened it.
	Rebuilt bool
	// Incremental reports a build that reused the previous generation’s shards.
	Incremental bool
	// ModulesBefore / ModulesAfter are ModuleCount() around the swap. They are
	// equal when Changed is false.
	ModulesBefore int
	ModulesAfter  int
	// SigBefore is the signature of the generation that was attached, or "" when
	// the index served a legacy flat cache or an in-memory build (neither has a
	// generation, so such an index always rebuilds on the first reload).
	SigBefore string
	// SigAfter is the dump's signature as computed at the start of this reload.
	SigAfter string
	// Elapsed covers the whole call, including the signature walk, so it is the
	// number the caller actually waited.
	Elapsed time.Duration
}

// ErrReloadInProgress is returned when a reload is already running on this index.
// Reloads are not queued: a second caller is told to wait rather than being made
// to sit through the first one and then repeat its work.
var ErrReloadInProgress = errors.New("dump: reload already in progress")

// ErrReloadNotReady is returned when the index has not finished its initial build.
// There is nothing to swap yet, and the build in flight will pick up the current
// dump state anyway.
var ErrReloadNotReady = errors.New("dump: index is still building, nothing to reload yet")

// ErrReloadClosed is returned when Reload is called on a closed index.
var ErrReloadClosed = errors.New("dump: index is closed")

// reloadBuildGeneration is the build step of Reload, indirected through a
// variable so a test can inject a failure at exactly the point where the live
// index has not yet been touched and prove that a failed reload keeps serving.
// Production always builds WITH a claim: a reload must come away already holding
// the generation it is about to serve, because a generation that is merely READY
// in the arena is a legal target for every reaper there (see buildGeneration).
var reloadBuildGeneration = func(opts IndexOptions, dir, cpath string, input generationInput, seed string) (*readerRegistration, generationBuildKind, error) {
	return opts.produceGeneration(dir, cpath, input, seed, withClaim)
}

// Reload picks up on-disk changes to the dump WITHOUT restarting the process, so
// a fresh DumpConfigToFiles becomes visible to search_code in all three modes and
// to every other reader of this index.
//
// It returns a report of what happened. A nil error with Changed == false means
// the dump has not changed since the index was opened and nothing was rebuilt.
// A non-nil error means the reload did not happen AND the previously working
// index is still attached and still serving; the error never leaves the index in
// a partially updated state.
//
// Reload is safe to call while searches run. It is serialised against itself and
// against Close.
func (idx *Index) Reload() (ReloadReport, error) {
	return idx.ReloadContext(context.Background())
}

// ReloadContext allows the caller to stop waiting for a service-owned refresh.
// An operation already admitted by the index is owned by the index lifetime.
func (idx *Index) ReloadContext(ctx context.Context) (ReloadReport, error) {
	return idx.reloadWithProgress(ctx, nil)
}

// ReloadWithProgress runs the same reload and reports its own build phases.
func (idx *Index) ReloadWithProgress(progress *IndexProgress) (ReloadReport, error) {
	return idx.reloadWithProgress(context.Background(), progress)
}

func (idx *Index) reloadWithProgress(ctx context.Context, progress *IndexProgress) (report ReloadReport, err error) {
	start := time.Now()

	idx.reloadState.Lock()
	joined := idx.automaticReload
	if joined != nil {
		if joined.joined {
			idx.reloadState.Unlock()
			return ReloadReport{Elapsed: time.Since(start)}, ErrReloadInProgress
		}
		joined.joined = true
		idx.reloadState.Unlock()
		select {
		case <-ctx.Done():
			idx.reloadState.Lock()
			joined.joined = false
			if joined.finished {
				idx.automaticReload = nil
			}
			idx.reloadState.Unlock()
			return ReloadReport{Elapsed: time.Since(start)}, ctx.Err()
		case <-joined.done:
			idx.reloadState.Lock()
			idx.automaticReload = nil
		}
	}
	if err := ctx.Err(); err != nil {
		idx.reloadState.Unlock()
		return ReloadReport{Elapsed: time.Since(start)}, err
	}
	// A failed initial build can cancel its workers before storing its cause.
	if err := idx.ctx.Err(); err != nil && (idx.ready.Load() || idx.closed.Load()) {
		idx.reloadState.Unlock()
		if idx.closed.Load() {
			return ReloadReport{Elapsed: time.Since(start)}, ErrReloadClosed
		}
		return ReloadReport{Elapsed: time.Since(start)}, err
	}
	if !idx.reloadMu.TryLock() {
		idx.reloadState.Unlock()
		return ReloadReport{Elapsed: time.Since(start)}, ErrReloadInProgress
	}
	idx.manualReload = true
	idx.probeToken++
	idx.reloadState.Unlock()

	defer func() {
		idx.reloadState.Lock()
		idx.manualReload = false
		if err == nil {
			idx.lastManualReload = time.Now()
		}
		idx.reloadMu.Unlock()
		idx.reloadState.Unlock()
	}()

	if idx.closed.Load() {
		return ReloadReport{Elapsed: time.Since(start)}, ErrReloadClosed
	}
	if !idx.ready.Load() {
		if buildErr := idx.BuildError(); buildErr != nil {
			return ReloadReport{Elapsed: time.Since(start)},
				fmt.Errorf("dump: the initial index build failed, reload cannot recover it: %w", buildErr)
		}
		return ReloadReport{Elapsed: time.Since(start)}, ErrReloadNotReady
	}

	// Explicit reload also retries files previously skipped because they were unreadable.
	idx.forgetUnreadable()

	idx.mu.RLock()
	sigBefore, cacheDir, before := idx.gensig, idx.cacheDir, len(idx.names)
	notice := idx.attachmentNotice
	selected := idx.source.Root != ""
	idx.mu.RUnlock()
	rep := ReloadReport{ModulesBefore: before, ModulesAfter: before, SigBefore: sigBefore}

	// A recently verified common result belongs to both calls. A sample older
	// than this request needs one reconciliation. Maintenance cancellation and
	// automatic-only refusals fall through to the manual reload path.
	shareResult := joined != nil && !errors.Is(joined.err, errAutomaticPromotion) && !errors.Is(joined.err, context.Canceled)
	if shareResult && !joined.verifiedAt.Before(start) {
		report := joined.report
		report.Elapsed = time.Since(start)
		return report, joined.err
	}
	progress.begin(IndexWalking, 0)
	var probe *dumpSourceProbe
	if selected {
		probe, err = idx.options.inspectDumpSource(idx.ctx, idx.dir)
		if err != nil {
			rep.Elapsed = time.Since(start)
			return rep, err
		}
		defer probe.root.Close()
	}
	input, err := idx.options.observeSelectedGeneration(idx.ctx, idx.dir, probe)
	if err != nil {
		rep.Elapsed = time.Since(start)
		return rep, fmt.Errorf("dump: reading the dump directory: %w", err)
	}
	input.progress = progress
	rep.SigAfter = input.sig
	if shareResult && input.sig == joined.target {
		report := joined.report
		report.Elapsed = time.Since(start)
		if joined.err == nil {
			if notice != nil && sigBefore == input.sig && idx.ctx.Err() == nil {
				notice.recordCheck(input.checkTime())
			}
			idx.writeReloadMapping(cacheDir, before, report.Elapsed)
		}
		return report, joined.err
	}

	if sigBefore != "" && input.sig == sigBefore {
		rep.Elapsed = time.Since(start)
		if notice != nil {
			if idx.ctx.Err() == nil {
				notice.recordCheck(input.checkTime())
			}
			notice.status.Store(uint32(SearchCurrent))
		}
		if probe != nil {
			idx.mu.Lock()
			idx.source = probe.source
			idx.mu.Unlock()
		}
		idx.writeReloadMapping(cacheDir, before, rep.Elapsed)
		return rep, nil
	}
	if notice != nil {
		notice.status.Store(uint32(SearchRefreshing))
		defer func() {
			if err != nil {
				notice.status.Store(uint32(SearchStale))
			}
		}()
	}

	return idx.activateGeneration(input, cacheDir, rep, start, false)
}

func (idx *Index) writeReloadMapping(cacheDir string, modules int, elapsed time.Duration) {
	if cpath, err := idx.options.CacheDir(idx.dir, cacheDir); err == nil {
		writeDumpInfo(cpath, idx.dir, modules, elapsed)
	} else {
		slog.Warn("dump: could not resolve cache for dump.json", "error", err)
	}
}

func (idx *Index) activateGeneration(input generationInput, cacheDir string, rep ReloadReport, start time.Time, automatic bool) (ReloadReport, error) {
	sigBefore, sigAfter, before := rep.SigBefore, rep.SigAfter, rep.ModulesBefore

	cpath, err := idx.options.CacheDir(idx.dir, cacheDir)
	if err != nil {
		rep.Elapsed = time.Since(start)
		return rep, fmt.Errorf("dump: no writable cache directory for a reload "+
			"(set MCP_1C_CACHE_DIR or --cache-dir): %w", err)
	}
	genDir := generationDir(cpath, sigAfter)

	// Recover a build panic into buildErr so it becomes an ordinary failed
	// reload instead of killing the process. Same shape, and for the same
	// reason, as the recover around the identical build call in
	// cmd/mcp-1c/serve.go: a panic raised here is not caught anywhere above,
	// neither by the MCP SDK's tool dispatch nor by a goroutine of ours, so it
	// would take down the whole server and every session on it.
	//
	// A recovered panic is safe to treat as a plain failure at THIS point
	// precisely because of where the point is: nothing below the swap has run
	// yet, so the live index has not been touched and the old generation keeps
	// serving, exactly as it does when the build returns an error. The deferred
	// idx.reloadMu.Unlock() would have run either way; recovering additionally
	// keeps the caller, and the process, alive to use it.
	var buildErr error
	var kind generationBuildKind
	var reg *readerRegistration
	func() {
		defer func() {
			if recover() != nil {
				buildErr = errors.New("internal error while rebuilding the index")
			}
		}()
		reg, kind, buildErr = reloadBuildGeneration(idx.options, idx.dir, cpath, input, sigBefore)
	}()
	// From here on the reload HOLDS a claim on the new generation, so every early
	// return has to release it — otherwise the generation would stay pinned for the
	// life of the process and never be reclaimed.
	if buildErr != nil {
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, fmt.Errorf("dump: building the new index generation: %w", buildErr)
	}
	// A build that reported success WITHOUT a claim is a build this process cannot
	// safely serve: the generation is in the arena, reapable, and nothing records
	// that it is about to be served. Refusing keeps the previous generation, which
	// is what a failed reload has always promised.
	if reg == nil {
		slog.Error("dump: refusing to swap in an index generation this process cannot claim; "+
			"the previous generation keeps serving. Retry the reload, or give this server its own "+
			"cache directory (MCP_1C_CACHE_DIR / --cache-dir).", "genDir", genDir)
		rep.Elapsed = time.Since(start)
		return rep, fmt.Errorf("dump: the new index generation %s was built without a reader claim", sigAfter)
	}
	if automatic && !protectedRegistration(reg) {
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, errAutomaticPromotion
	}
	if !generationReadyDir(genDir) {
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, fmt.Errorf("dump: the new generation %s has no %s sentinel after a build that reported success",
			sigAfter, readySentinelName)
	}

	// Build the replacement state off to the side. Nothing below this point has
	// touched the live index yet, so every failure returns with the old index
	// intact and serving.
	input.progress.begin(IndexOpening, 0)
	shards, err := openGenerationShards(genDir)
	if err != nil {
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, err
	}
	names, pathByName, pathToDocID, err := readGenerationNames(idx.dir, genDir, shards, input.hasIndexableModule)
	if err != nil {
		closeErr := closeCachedShards(shards)
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, errors.Join(err, closeErr)
	}
	// Emptiness guard. A dump directory that momentarily reads as empty — an
	// unmounted share, a dump interrupted halfway, a wrong --dump path that now
	// resolves somewhere bare — walks cleanly and builds a valid, EMPTY
	// generation. Swapping it in would replace a working index with one that
	// answers nothing, which is precisely the "worse state than before" a reload
	// must never produce. Refuse and keep serving; an operator who really did
	// empty the dump can restart.
	if len(names) == 0 && before > 0 {
		closeErr := closeCachedShards(shards)
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, errors.Join(fmt.Errorf("dump: the new state of %s has no .bsl modules while the "+
			"current index has %d; refusing to replace a working index with an empty one",
			idx.dir, before), closeErr)
	}

	if input.source != nil {
		if len(names) != input.source.modules {
			err = errors.New("число модулей выгрузки не совпадает с открытым индексом. Перестройте индекс или выберите другой кеш")
		}
		if err == nil {
			err = errors.Join(verifyGenerationDocuments(shards, names), input.source.checkCurrentRoot())
		}
		if err != nil {
			reg.Close()
			rep.Elapsed = time.Since(start)
			return rep, errors.Join(err, closeCachedShards(shards))
		}
	}
	oldShards, oldReg, activeCount, err := idx.swapGeneration(input.context(), automatic, sigAfter, shards, reg,
		names, pathByName, pathToDocID, NewPathIndexWithFiles(names, pathByName), input.layout, input.source, input.checkTime())
	if err != nil {
		for _, shard := range shards {
			_ = shard.Close()
		}
		reg.Close()
		rep.Elapsed = time.Since(start)
		return rep, err
	}

	// Retire the old generation only AFTER the swap has published its replacement.
	// alias.Swap took the alias write lock, so no search is inside these shards and
	// none started later can reach them.
	for _, s := range oldShards {
		if s == nil {
			continue
		}
		if err := s.Close(); err != nil {
			slog.Warn("dump: closing a retired shard after reload", "error", err)
		}
	}
	oldReg.Close()

	// Best-effort: reclaim generations no live reader holds. A GC failure must
	// never turn a successful reload into a failed one.
	if dropped, gcErr := idx.options.GCGenerations(idx.dir, cacheDir, sigAfter); gcErr != nil {
		slog.Warn("dump: reload GC of old generations failed", "error", gcErr)
	} else if len(dropped) > 0 {
		slog.Info("dump: reload reaped old generations", "count", len(dropped))
	}

	rep.Changed = true
	rep.Rebuilt = kind != generationReused
	rep.Incremental = kind == generationIncremental
	rep.ModulesAfter = activeCount
	rep.Elapsed = time.Since(start)
	// names belongs to the successfully published generation. Do not read the
	// live index's mutable maps here; reloadMu serializes this write with Reload
	// and Close, and every failure above leaves the previous mapping untouched.
	writeDumpInfo(cpath, idx.dir, len(names), rep.Elapsed)
	slog.Info("dump: reloaded index generation",
		"from", sigBefore, "to", sigAfter,
		"modules_before", rep.ModulesBefore, "modules_after", rep.ModulesAfter,
		"rebuilt", rep.Rebuilt, "incremental", rep.Incremental, "elapsed", rep.Elapsed)
	return rep, nil
}

// swapGeneration publishes an already-opened generation as the index's current
// one and returns its active module count and the shards and reader registration
// it replaced, for the caller to retire.
//
// The bleve alias swap happens INSIDE the same mu critical section as the
// name/path/PathIndex replacement, so no reader can observe the shards of one
// generation together with the name map of another: every path that reads those
// maps (filterModules, GetContent, contentForScan, ModuleCount, ModuleNames)
// takes mu, and alias.Swap is one call, so the alias is never momentarily empty
// and smart search never sees ErrorAliasEmpty.
//
// The content cache is cleared of FILE-BACKED entries only. Those are keyed by a
// path and revision that the new generation may contradict, and dropping them
// costs nothing but a re-read. Runtime-ingested entries (IndexDoc /
// IndexDocWithMeta, which have no file behind them) are kept, because a reload
// replaces the dump, not the documents a caller pushed in.
func (idx *Index) swapGeneration(
	ctx context.Context,
	automatic bool,
	gensig string,
	shards []bleve.Index,
	reg *readerRegistration,
	names []string,
	pathByName, pathToDocID map[string]string,
	pathIndex *PathIndex,
	layout extensionLayout,
	probe *dumpSourceProbe,
	checkedAt time.Time,
) (oldShards []bleve.Index, oldReg *readerRegistration, activeCount int, err error) {
	idx.mu.Lock()
	if err := ctx.Err(); err != nil {
		idx.mu.Unlock()
		return nil, nil, 0, err
	}
	if automatic && (!protectedRegistration(idx.readerReg) || !protectedRegistration(reg)) {
		idx.mu.Unlock()
		return nil, nil, 0, errAutomaticPromotion
	}
	if probe != nil {
		idx.source = probe.source
	}
	oldShards = idx.shards
	oldReg = idx.readerReg

	idx.alias.Swap(shards, oldShards)
	idx.shards = shards
	idx.readerReg = reg
	reg.adoptedBy(idx)
	// The notice follows the generation, in the same critical section that publishes
	// it. A reload onto a cache that has since become unwritable starts warning; one
	// that lands back on a writable cache stops. A notice left describing the RETIRED
	// generation would be a claim about an index nobody is serving any more.
	//
	// The RETIRED registration is closed by the caller, outside this lock, and its
	// heartbeat may beat once more before that. It cannot corrupt what is published
	// here: noteClaimState re-checks under this same mutex that the registration
	// reporting is still idx.readerReg, and after this line it is not.
	idx.setUnprotected(reg.protectionState())
	if idx.attachmentNotice != nil {
		idx.attachmentNotice.status.Store(uint32(SearchRetired))
	}
	idx.attachmentNotice = &attachmentNotice{}
	idx.attachmentNotice.recordCheck(checkedAt)
	idx.gensig = gensig
	idx.names = names
	idx.pathByName = pathByName
	idx.pathToDocID = pathToDocID
	// The collapse report follows the generation, in the same critical section that
	// publishes it, exactly as the protection notice above does. A report left
	// describing the RETIRED generation would state a number about a dump nobody is
	// serving any more, and a reload is precisely how an operator fixes a collapse.
	//
	// AFTER the two maps above, not before. It also publishes the wrap report, which
	// is derived from pathToDocID, so taken one line earlier it would measure the
	// generation this reload is replacing.
	idx.pathIndex = pathIndex
	idx.reloadLayout.Store(&layout)
	idx.noteCollapsedKeys(names)
	// The overlay is not replaced, so the documents a caller ingested into it are
	// still served: they go back into the names and the path index with the values
	// the caller gave them, or a filter would stop selecting them. Where a dump
	// module has the same ID, the caller's entry replaces the module's, as it did
	// when the caller ingested it: the last write of an ID is its entry.
	for _, id := range slices.Sorted(maps.Keys(idx.overlayMeta)) {
		meta := idx.overlayMeta[id]
		if !pathIndex.Contains(id) {
			idx.names = append(idx.names, id)
		}
		pathIndex.setEntry(entryWithMeta(id, meta.category, meta.module))
	}
	// The attached generation is always opened read-only, so an index that was
	// serving a legacy read-write flat cache becomes read-only after its first
	// reload. Runtime writes are rejected from here on, exactly as they are for a
	// process that opened a generation at start.
	idx.readOnly = true
	activeCount = len(idx.names)

	idx.contentMu.Lock()
	for id, entry := range idx.contentByName {
		if entry.fromFile {
			delete(idx.contentByName, id)
		} else if entry.methods != nil {
			entry.methods = nil
			idx.contentByName[id] = entry
		}
	}
	idx.smartMethodBytes = 0
	// The unreadable set describes files under the generation being retired, so it
	// goes with it. Reload clears it as well, and that is not redundant: see
	// Index.unreadable, and the clear at the top of Reload.
	idx.unreadable = nil
	idx.contentMu.Unlock()
	idx.mu.Unlock()

	return oldShards, oldReg, activeCount, nil
}

// writeTarget snapshots the writable shards and whether the key belongs to a
// file under the same lock. Reload replaces that state together.
func (idx *Index) writeTarget(id string) (readOnly bool, shards []bleve.Index, fileKey bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	_, fileKey = idx.pathByName[id]
	return idx.readOnly, idx.shards, fileKey
}
