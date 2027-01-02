package dump

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/blevesearch/bleve/v2"
)

// Immutable cache generations.
//
// A "generation" is a fully-built, immutable copy of the on-disk index for a
// specific content signature (gensig). Builds write a new generation to a temp
// directory, write the READY sentinel LAST, then atomically rename the temp
// directory into place — so a generation directory only ever becomes visible
// fully-formed and already containing READY. Readers open a generation that has
// a READY sentinel READ-ONLY (bbolt LOCK_SH), so N processes coexist on the same
// generation, and a concurrent rebuild — which produces a DIFFERENT generation
// directory (a different gensig) — never touches the files a live reader holds.
//
// Layout under the per-dump cache dir (cachePath(dumpDir, cacheDir)):
//
//	<cpath>/shard_*              ← LEGACY flat layout (pre-generations; still read for back-compat)
//	<cpath>/manifest.json        ← LEGACY flat manifest
//	<cpath>/g/<gensig>/shard_*   ← generation shards, immutable once READY
//	<cpath>/g/<gensig>/manifest.json
//	<cpath>/g/<gensig>/READY      ← sentinel, written LAST (before the atomic adopt)
//	<cpath>/g/<gensig>/readers/   ← liveness-checked multi-holder reader registry (see readers.go)
//	<cpath>/g/.building-<gensig>-<rand>/  ← in-progress build temp dir (renamed away on adopt)
//
// COORDINATOR-SAFETY (implemented here + in readers.go): generation-aware reindex
// (build a new generation, never wipe a live one — see NewIndex), the
// liveness-checked reader registry (readers/), and old-generation GC
// (GCGenerations, which never removes a generation a live reader holds).
//
// DEFERRED to later chunks (NOT implemented here): the build-leader election
// (instancelock) + async-readiness wiring (advanced layer, after re-vendor) and
// the per-process extension overlay. The schema/format version component of
// gensig and the legacy-flat → generation migration shim are implemented here.
const (
	generationsDirName      = "g"
	readySentinelName       = "READY"
	buildTmpPrefix          = ".building-"
	generationReservePrefix = buildTmpPrefix + "reaping-"

	// defaultBoltTimeout bounds how long a read-only open waits for a conflicting
	// flock before failing. MUST be a Go duration STRING (see openCachedShards).
	defaultBoltTimeout = "5s"

	// buildDirStaleAfter is how long a .building-* temp generation dir may go with
	// NO new write anywhere in its tree before ReapStaleBuildDirs treats it as
	// abandoned (its builder was SIGKILLed / OOM-killed / lost power mid-build) and
	// removes it. It is the staleness gate that makes reaping safe to run while a
	// CONCURRENT build-leader is still writing: a healthy build streams zap segments
	// into its shard subdirs continuously (bleve's offline builder, batchSize 5000,
	// with the shard subdirs created up front), so SOME file in a live build's tree
	// is always fresher than this window — only a build that has written nothing for
	// the whole window is dead. This is the no-write age (the newest mtime ANYWHERE
	// in the tree, not the dir's creation time), so it never false-reaps a build that
	// legitimately runs LONGER than the window — only one that has gone silent. It is
	// a constant rather than a flag to keep the single-binary surface small, matching
	// the reader-registry's readerStaleAfter; 30m is far beyond any healthy build's
	// inter-write gap yet short enough that a crash-cascade's leaks are reclaimed on
	// the next serve open rather than accumulating to ENOSPC.
	buildDirStaleAfter = 30 * time.Minute
)

const generationLockName = ".generation.lock"
const generationWaitLimit = 5 * time.Second
const generationWaitStep = 25 * time.Millisecond

var errGenerationWait = errors.New("generation arena remained busy")
var errGenerationVacant = errors.New("generation name is vacant")

type generationWait struct {
	deadline time.Time
}

func (w *generationWait) begin() {
	if w.deadline.IsZero() {
		w.deadline = time.Now().Add(generationWaitLimit)
	}
}

func (w *generationWait) expired() bool {
	return !w.deadline.IsZero() && time.Until(w.deadline) <= 0
}

func (w *generationWait) pause(ctx context.Context) error {
	w.begin()
	if err := ctx.Err(); err != nil {
		return err
	}
	left := time.Until(w.deadline)
	if left <= 0 {
		return errGenerationWait
	}
	timer := time.NewTimer(min(left, generationWaitStep))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

// A nil wait makes the lock best-effort. The descriptor owns the OS lock until Close.
func lockGenerationArena(ctx context.Context, gensDir string, wait *generationWait) (*os.File, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if wait != nil && wait.expired() {
			return nil, fmt.Errorf("waiting to lock the generations arena %s: %w", gensDir, errGenerationWait)
		}
		lock, err := tryGenerationLock(filepath.Join(gensDir, generationLockName))
		if err != nil {
			return nil, fmt.Errorf("locking the generations arena %s: %w", gensDir, err)
		}
		if lock != nil || wait == nil {
			return lock, nil
		}
		wait.begin()
		beforeGenerationDecision("lock-busy", gensDir)
		if err := wait.pause(ctx); err != nil {
			return nil, fmt.Errorf("waiting to lock the generations arena %s: %w", gensDir, err)
		}
	}
}

// generationDirectoryInfo captures identity before the path can change again.
func generationDirectoryInfo(path string) (os.FileInfo, error) {
	info, err := generationPathInfo(path, true)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("generation path is not a directory: %s", path)
	}
	return info, nil
}

func generationVacant(source, destination string) error {
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent, err := os.Stat(filepath.Dir(source))
	if err != nil {
		return err
	}
	if !parent.IsDir() {
		return fmt.Errorf("generations arena is not a directory: %s", filepath.Dir(source))
	}
	if destination != "" {
		if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			if err == nil {
				err = os.ErrExist
			}
			return fmt.Errorf("removal destination is not available: %w", err)
		}
	}
	return errGenerationVacant
}

// Index version components folded into GenSig.
//
// GenSig hashes THREE independent version integers alongside the dump content, so
// a bump of ANY of them yields a different gensig → a different generation
// directory (g/<gensig>/). A reader computes the gensig with the CURRENT versions
// and therefore only ever finds/adopts a generation built with the SAME versions:
// it NEVER opens a generation produced by an incompatible derivation, schema, or
// on-disk format. This is the reader schema-drift protection (design #2/#6).
//
// BUMP PROTOCOL — bump the matching const (and ONLY that const) when:
//
//   - genSigVersion: the gensig DERIVATION changes — i.e. HOW GenSig walks/hashes
//     the dump (today: sorted relpath+mtime+size of every .bsl). Bump if that
//     algorithm changes so old and new signatures can never spuriously collide.
//
//   - dumpIndexSchemaVersion: the LOGICAL index schema changes — the BSL field
//     mapping/analyzers (buildBSLMapping), the indexed document shape
//     (bslDocument), the document-ID derivation (bslPathToModuleName, including its
//     NFC key normalisation), or the shard-assignment hash (shardForID/splitByHash)
//     — any change after which a generation built by an OLDER binary would yield
//     wrong or degraded results if SERVED by a NEWER one. Bumping it forces every
//     reader onto a freshly-built generation rather than silently mis-reading old
//     shards.
//
//   - zapSegmentVersion: the on-disk scorch "zap" segment format version handed to
//     bleve.NewBuilder (forceSegmentVersion). Bump ONLY when intentionally moving
//     to a new zap format that the pinned bleve version supports. Bumping it makes
//     a new binary skip (and rebuild) generations written in the old binary
//     format instead of failing at open time.
//
// Each bump is one-way and additive: it changes the gensig, the new generation is
// built on demand, and the now-orphaned old-version generations are reaped by the
// normal old-generation GC (GCGenerations) once no live reader holds them.
const (
	// genSigVersion versions the gensig derivation. See BUMP PROTOCOL above.
	genSigVersion = 2
	// Linked trees also sign the resolved revision, while other trees retain v2.
	genSigVersionLinked = 3

	// dumpIndexSchemaVersion versions the logical index schema. See BUMP PROTOCOL.
	//
	// v2: module-name docIDs are NFC-normalised at the build chokepoint
	// (bslPathToModuleName). A v1 cache built on macOS stored decomposable Cyrillic
	// names (short-I / IO letters) in NFD, so they never matched an NFC
	// GetContent/resolve query — module_code and resolve returned not-found for any
	// such name. The bump forces a fresh NFC-keyed build: a v1 generation now derives
	// a different gensig (rebuilt on serve, never adopted), and a v1 legacy-flat cache
	// is bypassed by the schema gate in NewIndex (flatCacheManifest) and rebuilt separately.
	//
	// v3: the docID derivation (bslPathToModuleName) changed for six top-level dump
	// directories. Five service kinds (HTTPServices, WebServices, SettingsStorages,
	// FilterCriteria, Sequences) had no dumpDirNames entry, so their keys carried the
	// raw English directory name as the prefix; HTTPServices/WebServices additionally
	// got the form-module suffix for their own Module.bsl. The root "Ext" directory,
	// which holds the configuration's own four modules, produced keys with a literal
	// ".bsl" mid-key and the name repeated. Without this bump a warm generation or
	// flat cache built by a v2 binary keeps its old gensig, is adopted as current, and
	// serves the old keys — the whole fix would be inert for every existing user.
	//
	// v4: TWO reasons, and the second is the one that matters for people who are
	// already affected.
	//
	// The first is an ordinary derivation change. dumpDirNames gained the nineteen
	// kinds it did not know (see metadata_types.go), so a module found under any of
	// them now keys off a Russian prefix instead of the raw English directory name.
	// Measured, that moves exactly one row of the pinned corpus
	// (Styles/Основной/Ext/Module.bsl) and no path in either real dump on hand,
	// because none of those kinds holds a .bsl at all. On its own it would be a very
	// weak reason to invalidate every warm generation on every installation.
	//
	// The second is the reason. The anchor scan changes the key of every module in a
	// WRONGLY ROOTED dump, and for exactly those users the derived keys are what is
	// wrong today. Those keys are PERSISTED: a generation manifest carries one DocID
	// per file (readGenerationNames and loadFromManifestAndDiff read them back and
	// use them verbatim), and gensig hashes the dump's .bsl paths, mtimes and sizes,
	// none of which changes when the fix ships. So without this bump a user whose
	// dump root was pointed one level too high keeps their old generation, keeps its
	// collapsed DocIDs, and never sees the fix at all: the one population the whole
	// branch exists for is the one population it would not reach. The bump is a
	// deliberate decision to make every installation pay one cold rebuild so that
	// the affected ones actually receive the fix.
	//
	// The extension-layout keying added in the same branch rides this same bump
	// rather than taking one of its own. Nothing has ever shipped with v4, so there
	// is no cache anywhere that was built under it and that a second bump could
	// protect.
	//
	// v5: bslDocument gained an indexed "namespace" field and buildBSLMapping gained
	// the keyword mapping for it, so a search can select the modules that belong to a
	// configuration extension.
	//
	// It takes its own bump because v4 HAS shipped: it is the schema of the released
	// v1.14.0. A generation built by that binary holds shards in which no document
	// carries a namespace at all. Served by this binary without a bump, the gensig
	// would match, the old generation would be adopted as current, and a namespace
	// filter would run against shards that cannot answer it — returning an empty
	// result, which reads as «this configuration has no extensions» rather than as
	// «this cache predates the field». A silently wrong answer is exactly what this
	// protocol exists to prevent, and it is worse here than a missing one because the
	// caller has no way to tell the two apart.
	//
	// v6: the RULE that fills that namespace field changed. Membership is now the
	// "ext." prefix alone (extKeyPrefix); the five-segment/known-category condition
	// that used to decide it as well now decides only the category. No key changes —
	// bslKeyCorpusDigest is unmoved across this bump, which is the guard's own way of
	// saying the derivation is the same — but the VALUE indexed in the namespace
	// field moves from "" to "ext" for keys the old condition rejected.
	//
	// It takes a bump because that value is PERSISTED and its counterpart is not.
	// MEASURED on the deriver at the tip: of six dump paths under a root holding a
	// directory literally named «ext», FOUR mint keys whose namespace moves —
	// "ext.Ном.Форма.Ф.МодульФормы" (five segments, «Форма» is not a category) and
	// the three-segment "ext.Ном.МодульОбъекта", "ext.A.МодульОбъекта" (that A is
	// LATIN, it is what the path held), "ext.Расш.МодульОбъекта". Every one of the
	// four was read back off the deriver rather than composed here, because the
	// first attempt at this list DID compose one and spelled that A in Cyrillic —
	// a key the deriver never produces. A generation persists that field in its bleve
	// shards, while PathIndex is rebuilt in-process from the manifest's names on
	// every start (NewPathIndex, generation.go and index.go). Served without a bump,
	// the same module would then be OUT of the namespace for smart, which reads the
	// stale shard, and IN it for regex and exact, which read the freshly derived
	// PathIndex — one process answering one question two ways, which is worse than
	// either answer alone. The bump forces the rebuild that makes them agree.
	//
	// v7: the docID derivation moved again, and this time one layer ABOVE
	// bslPathToModuleName. detectExtensionLayout now descends one level below the
	// dump root and records what it finds under a two-segment prefix, and moduleKey
	// resolves that longer prefix before the one-segment one. The change is in extlayout.go and
	// reaches a docID through moduleKeyFor, the chokepoint in index.go.
	//
	// It takes a bump for the reason the v4 entry above gives, applied to a different
	// tree shape. A docID is PERSISTED: buildManifest writes one per file as "d", and
	// readGenerationNames and the unchanged half of a manifest diff read it back out
	// of the manifest rather than re-deriving it from the path. genSig hashes the
	// relpath, mtime and size of every .bsl plus the three version integers and
	// nothing else, and this branch adds no .bsl and moves none, so a wrongly nested
	// installation computes the same signature before and after. Without the bump it
	// keeps its READY generation, or keeps a flat cache flatCacheSchemaStale would
	// otherwise call current, and goes on answering with the pre-fix keys until an
	// operator runs --reindex. The population whose keys are wrong today would be the
	// one population the fix does not reach.
	//
	// v8: the docID derivation again, and back inside bslPathToModuleName. Four
	// nested metadata kinds (Recalculations, Tables, Cubes, DimensionTables) had no
	// entry in subdirSegmentNames. The
	// derivation now accumulates one such pair per nesting level instead of stopping
	// at the first, and reads them only at even offsets from the kind, which also
	// stops an object literally named Forms or Tables being read as a nested kind.
	//
	// IT TAKES A BUMP FOR THE REASON THE v4 ENTRY GIVES, and the affected population
	// is the sharp part. A DocID is PERSISTED: buildManifest writes one per file and
	// readGenerationNames reads it back rather than re-deriving it. genSig hashes
	// relpaths, mtimes, sizes and the three version integers, and this change adds no
	// .bsl and moves none, so a configuration with a calculation register or an
	// external data source computes the SAME signature before and after. Without the
	// bump its warm generation stays current and keeps serving the collapsed keys,
	// under which only one of the files sharing a key is reachable at all.
	// v9: the BSL index recognizes classic extension manifests below the
	// shallow scan and uses the full relative prefix for docIDs. The same BSL
	// files can now have different keys, so READY and flat v8 caches must rebuild.
	// v10: conflicting manifest roots have distinct BSL docIDs qualified by
	// their full relative paths.
	// v11: standalone forms and colliding BSL paths have distinct DocIDs.
	// v12: cache admission binds document IDs to effective extension ownership.
	// v13: supplementary code-search terms are indexed separately from content.
	// v16: smart_exact protects dotted name components by stem or whole word.
	dumpIndexSchemaVersion = 16

	// IndexSchemaVersion is the stamp used by readers and writers of this index.
	IndexSchemaVersion = dumpIndexSchemaVersion

	// zapSegmentVersion is the scorch zap segment format version used by every
	// build path (buildShardOffline / buildIndexBuilder forceSegmentVersion) and
	// folded into the gensig. See BUMP PROTOCOL above.
	zapSegmentVersion = 17

	// IndexZapVersion is the physical segment format stamp used by this index.
	IndexZapVersion = zapSegmentVersion
)

// baselineSchemaVersion / baselineZapVersion are the schema and zap versions that
// shipped BEFORE the manifest stamped them (Manifest.SchemaVersion/ZapVersion were
// added together with this versioning). A legacy manifest written by an older
// binary carries neither field (they unmarshal to 0); such a manifest is, by
// construction, the only schema/format that ever existed pre-stamping — exactly
// these baseline values — so flat-cache adoption treats a 0 as the baseline.
//
// FROZEN: these record history. NEVER change them when bumping
// dumpIndexSchemaVersion / zapSegmentVersion — that would mis-classify genuinely
// old flat caches as current and adopt incompatible shards.
const (
	baselineSchemaVersion = 1
	baselineZapVersion    = 16
)

// genStamp is the (index schema, zap format) pair a generation declares in its own
// manifest. It answers "which binary built this", which is what lets the GC tell a
// peer's generation from this binary's own superseded one. See GCGenerations.
type genStamp struct{ schema, zap int }

// unknownGenStamp is the stamp of a generation whose manifest cannot be read, or
// that carries none at all (an empty-dump build). It is deliberately a value no
// binary can ever stamp, so it groups with nothing and equals no real stamp: unknown
// provenance is not this binary's provenance.
var unknownGenStamp = genStamp{schema: -1, zap: -1}

// currentGenStamp is what this binary stamps on everything it builds.
func currentGenStamp() genStamp {
	return genStamp{schema: dumpIndexSchemaVersion, zap: zapSegmentVersion}
}

// generationStamp reads the stamp a generation declares.
func generationStamp(genDir string) genStamp {
	m, err := LoadManifest(genDir)
	if err != nil || m == nil {
		return unknownGenStamp
	}
	return genStamp{schema: m.schemaVersion(), zap: m.zapVersion()}
}

// generationsDir returns <cpath>/g.
func generationsDir(cpath string) string {
	return filepath.Join(cpath, generationsDirName)
}

// generationDir returns the immutable directory for a specific generation.
func generationDir(cpath, gensig string) string {
	return filepath.Join(cpath, generationsDirName, gensig)
}

// readySentinelPath returns the READY sentinel path inside a generation dir.
func readySentinelPath(genDir string) string {
	return filepath.Join(genDir, readySentinelName)
}

// generationReadyDir reports whether genDir holds a READY sentinel file. A
// generation without READY is partial / in-progress and MUST NOT be adopted.
func generationReadyDir(genDir string) bool {
	st, err := os.Stat(readySentinelPath(genDir))
	return err == nil && !st.IsDir()
}

// GenSig signs the dump's BSL file revisions and effective extension ownership
// using the default discovery options.
func GenSig(dir string) (string, error) {
	return (IndexOptions{}).GenSig(dir)
}

// GenSig signs the dump using this index's extension discovery options.
func (opts IndexOptions) GenSig(dir string) (string, error) {
	input, err := opts.observeGeneration(dir)
	return input.sig, err
}

// ErrGenerationSourceMoved means a completed observation found a different dump.
var ErrGenerationSourceMoved = errors.New("dump changed while preparing the index")

// Keep the ownership observation with the signature through build and attach.
type generationInput struct {
	sig                string
	files              []generationFile
	links              map[string]generationLink
	regular            bool
	hasIndexableModule bool
	layout             extensionLayout
	ctx                context.Context
	observedAt         time.Time
	verifiedAt         *time.Time
	checkedAt          *time.Time
	progress           *IndexProgress
	published          *bool
	protected          *bool
	source             *dumpSourceProbe
	force              bool
}

func (input generationInput) checkTime() time.Time {
	if input.checkedAt == nil {
		return time.Time{}
	}
	return *input.checkedAt
}

func (input generationInput) context() context.Context {
	if input.ctx == nil {
		return context.Background()
	}
	return input.ctx
}

func (opts IndexOptions) observeGeneration(dir string) (generationInput, error) {
	return opts.observeGenerationContext(context.Background(), dir)
}

func (opts IndexOptions) observeGenerationContext(ctx context.Context, dir string) (generationInput, error) {
	return opts.observeSelectedGeneration(ctx, dir, nil)
}

func (opts IndexOptions) observeSelectedGeneration(ctx context.Context, dir string, probe *dumpSourceProbe) (generationInput, error) {
	input := generationInput{ctx: ctx, observedAt: time.Now(), source: probe}
	if err := input.checkPublication(); err != nil {
		return input, err
	}
	input.layout = opts.detectExtensionLayout(dir)
	var err error
	input.sig, err = signGenerationContext(ctx, dir, input.layout, dumpIndexSchemaVersion, zapSegmentVersion, &input)
	if err != nil {
		return input, err
	}
	if err := input.checkPublication(); err != nil {
		return input, err
	}
	if probe != nil && !probe.source.XML && probe.modules == 0 {
		return input, ErrUnrecognizedDump
	}
	return input, nil
}

// observeGenerationForVerification lets tests hold or fail the final source sample.
var observeGenerationForVerification = IndexOptions.observeGenerationContext

func (opts IndexOptions) verifyGenerationSource(dir string, input generationInput) error {
	current, err := observeGenerationForVerification(opts, input.context(), dir)
	if err != nil {
		return opts.confirmFailedGenerationRead(dir, input, err)
	}
	if current.sig != input.sig || (input.regular && !current.regular) {
		return ErrGenerationSourceMoved
	}
	if input.verifiedAt != nil {
		*input.verifiedAt = current.observedAt
	}
	if input.checkedAt != nil && current.checkedAt != nil {
		*input.checkedAt = current.checkTime()
	}
	return nil
}

// An export can remove a file between the directory listing and stat. A failed
// read alone cannot establish drift or make a normal startup failure retryable.
func (opts IndexOptions) confirmFailedGenerationRead(dir string, input generationInput, readErr error) error {
	if err := input.context().Err(); err != nil {
		return err
	}
	current, err := opts.observeGenerationContext(input.context(), dir)
	if err == nil && (current.sig != input.sig || (input.regular && !current.regular)) {
		return fmt.Errorf("%w: %w", ErrGenerationSourceMoved, readErr)
	}
	return readErr
}

// generationSourceError distinguishes a source read failure from a cache write failure.
type generationSourceError struct{ err error }

func (e generationSourceError) Error() string { return e.err.Error() }
func (e generationSourceError) Unwrap() error { return e.err }

// genSig allows the schema and segment versions to vary in compatibility tests.
func genSig(dir string, schemaVer, zapVer int) (string, error) {
	return signGeneration(dir, detectExtensionLayout(dir), schemaVer, zapVer)
}

func signGeneration(dir string, layout extensionLayout, schemaVer, zapVer int) (string, error) {
	return signGenerationContext(context.Background(), dir, layout, schemaVer, zapVer, nil)
}

type generationFile struct {
	rel       string
	mod, size int64
}

type generationLink struct {
	target string // Slash-separated and relative to the resolved dump root.
	stamp  fileStamp
}

func observeGenerationLink(rootReal, path string) (generationLink, error) {
	real, ok := resolveReal(path)
	if !ok || !withinResolvedRoot(rootReal, real) {
		return generationLink{}, nil
	}
	relative, err := filepath.Rel(rootReal, real)
	if err != nil {
		return generationLink{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return generationLink{}, err
	}
	return generationLink{target: filepath.ToSlash(relative), stamp: stampOf(info)}, nil
}

func signGenerationContext(ctx context.Context, dir string, layout extensionLayout, schemaVer, zapVer int, observed *generationInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var files []generationFile
	var links map[string]generationLink
	var rootReal string
	regular := true
	hasIndexableModule := false
	var probe *dumpSourceProbe
	var inspectXML func(string)
	if observed != nil {
		probe = observed.source
		if probe != nil {
			inspectXML = probe.inspectXML
		}
	}
	err := visitDumpFiles(ctx, dir, readDumpDir, func(f bslFile) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := f.entry.Info()
		if err != nil {
			return err
		}
		files = append(files, generationFile{f.rel, info.ModTime().UnixMilli(), info.Size()})
		mode := info.Mode()
		if probe != nil && selectedBSLPath(dir, f.path, mode) {
			probe.modules++
		}
		regular = regular && mode.IsRegular()
		if mode&fs.ModeSymlink != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if links == nil {
				links = make(map[string]generationLink)
				rootReal, _ = resolveReal(dir)
			}
			link, err := observeGenerationLink(rootReal, f.path)
			if err != nil {
				return fmt.Errorf("observing linked BSL %q: %w", f.rel, err)
			}
			links[f.rel] = link
			hasIndexableModule = hasIndexableModule || link.target != ""
		} else {
			hasIndexableModule = true
		}
		return nil
	}, inspectXML)
	if err != nil {
		return "", fmt.Errorf("computing dump signature: %w", err)
	}

	slices.SortFunc(files, func(a, b generationFile) int { return strings.Compare(a.rel, b.rel) })

	h := sha256.New()
	// The version header folds the derivation, schema, and on-disk format versions
	// into the signature so a bump of any one yields a distinct gensig.
	version := genSigVersion
	if len(links) != 0 {
		version = genSigVersionLinked
	}
	fmt.Fprintf(h, "gensig-v%d schema-v%d zap-v%d\n", version, schemaVer, zapVer)
	fmt.Fprintf(h, "self %q\n", NFC(layout.self))
	for _, roots := range []map[string]string{layout.byDir, layout.byPrefix} {
		fmt.Fprintf(h, "roots %d\n", len(roots))
		for _, path := range slices.Sorted(maps.Keys(roots)) {
			fmt.Fprintf(h, "%q %q\n", path, NFC(roots[path]))
		}
	}
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00%d\x00%d\n", f.rel, f.mod, f.size)
		if len(links) != 0 {
			if link, ok := links[f.rel]; ok {
				fmt.Fprintf(h, "link\x00%q\x00%d\x00%d\n", link.target, link.stamp.modTime, link.stamp.size)
			}
		}
	}
	sig := hex.EncodeToString(h.Sum(nil))[:16]
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if observed != nil {
		observed.files, observed.links, observed.regular, observed.hasIndexableModule = files, links, regular, hasIndexableModule
		checkedAt := time.Now()
		observed.checkedAt = &checkedAt
	}
	return sig, nil
}

// GenerationReady reports whether a READY (adoptable) generation for gensig
// exists for the given dump+cache dir. It stats a single sentinel file — cheap
// enough to be the wake/selection predicate without walking the generation tree.
func GenerationReady(dir, cacheDir, gensig string) bool {
	cpath, err := cachePath(dir, cacheDir)
	if err != nil {
		return false
	}
	return generationReadyDir(generationDir(cpath, gensig))
}

// OpenGenerationReadOnly opens the immutable generation gensig READ-ONLY. N
// processes may call this concurrently on the same generation without blocking
// (bbolt LOCK_SH). It never writes into the generation directory: there is no
// serve-lock write, no warm-start diff, and no manifest rewrite — the generation
// is trusted to match its gensig by construction. Returns an error if the
// generation has no READY sentinel (partial / absent build).
func OpenGenerationReadOnly(dir, cacheDir, gensig string) (*Index, error) {
	return (IndexOptions{}).OpenGenerationReadOnly(dir, cacheDir, gensig)
}

// OpenGenerationReadOnly opens a READY generation in the cache selected by opts.
// It returns an error if that generation is unavailable and never builds it.
func (opts IndexOptions) OpenGenerationReadOnly(dir, cacheDir, gensig string) (*Index, error) {
	cpath, err := opts.CacheDir(dir, cacheDir)
	if err != nil {
		return nil, err
	}
	genDir := generationDir(cpath, gensig)
	if !generationReadyDir(genDir) {
		return nil, fmt.Errorf("generation %q is not ready (no %s sentinel at %s)",
			gensig, readySentinelName, genDir)
	}
	return opts.openReadOnlyFrom(dir, cacheDir, genDir, nil)
}

// openReadOnlyFrom builds an Index serving the already-built shards under genDir
// in read-only mode. Names/paths are loaded from the generation's manifest in a
// background goroutine (Ready()/Done() follow the usual contract).
//
// cacheDir is recorded on the Index (NewIndex semantics: empty = platform cache
// dir) so a later Reload builds its replacement generation under the same cache
// this one was opened from.
//
// held is a claim the caller already took on genDir, or nil; see
// attachReadOnlyShards, which owns it from here on either way.
func openReadOnlyFrom(dumpDir, cacheDir, genDir string, held *readerRegistration) (*Index, error) {
	return (IndexOptions{}).openReadOnlyFrom(dumpDir, cacheDir, genDir, held)
}

func (opts IndexOptions) openReadOnlyFrom(dumpDir, cacheDir, genDir string, held *readerRegistration) (*Index, error) {
	return opts.openReadOnlyWithLayout(dumpDir, cacheDir, genDir, held, opts.detectExtensionLayout(dumpDir), false, time.Time{})
}

func (opts IndexOptions) openReadOnlyWithLayout(dumpDir, cacheDir, genDir string, held *readerRegistration, layout extensionLayout, sourceHasModules bool, checkedAt time.Time) (*Index, error) {
	start := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	idx := &Index{
		dir:           dumpDir,
		cacheDir:      cacheDir,
		options:       opts,
		alias:         bleve.NewIndexAlias(),
		contentByName: make(map[string]cachedModule),
		pathByName:    make(map[string]string),
		pathToDocID:   make(map[string]string),
		readOnly:      true,
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
	}

	idx.reloadLayout.Store(&layout)

	cpath, err := opts.CacheDir(dumpDir, cacheDir)
	if err == nil {
		idx.metadata, _ = openDumpInfoMetadata(cpath, dumpDir)
	}
	if err := idx.attachReadOnlyShards(genDir, held); err != nil {
		if idx.metadata != nil {
			idx.metadata.Close()
		}
		cancel()
		return nil, err
	}

	go func() {
		defer close(idx.done)
		if err := idx.loadNamesReadOnly(genDir, sourceHasModules, false); err != nil {
			idx.setBuildErr(err)
			return
		}
		idx.pathIndex = NewPathIndexWithFiles(idx.names, idx.pathByName)
		// Once ready, live writes and Reload can replace these slices.
		shards, modules := len(idx.shards), len(idx.names)
		writeDumpInfo(cpath, idx.dir, modules, time.Since(start))
		if idx.ctx.Err() == nil {
			idx.attachmentNotice.recordCheck(checkedAt)
		}
		idx.ready.Store(true)
		slog.Info("Opened read-only index generation",
			"shards", shards, "modules", modules, "gen", filepath.Base(genDir))
		if showProgress.Load() {
			fmt.Fprintf(os.Stderr, "[%s] Индекс открыт только для чтения: %d модулей\n",
				time.Now().Format("15:04:05"), modules)
		}
	}()

	return idx, nil
}

// NewServePlaceholder returns a not-yet-ready, read-only serve Index for dumpDir.
// It is the async-serve analogue of openReadOnlyFrom: it allocates the Index with
// Ready()==false and an OPEN Done() channel but attaches NO shards and loads NO
// names yet. The advanced build-leader path hands this placeholder out IMMEDIATELY
// — so the MCP initialize handshake is never blocked on a cold BuildGeneration —
// then completes the open in a background goroutine via (*Index).FinishServeOpen
// once the generation is built (or records the build failure there).
//
// Until FinishServeOpen runs, every reader observes the usual not-ready contract:
// Search() reports "building", GetContent()/ModuleNames()/ModuleCount() return
// their not-ready zero values, GetPathIndex() returns nil, and BuildError() is
// nil. Dependents (the Pro analyzers, extension auto-ingest, Close()) may block on
// Done() to await readiness.
//
// The returned Index has a live ctx/cancel and an open done channel, so Close()
// (idx.cancel(); <-idx.done) is well-defined even if the open never succeeds: it
// blocks until FinishServeOpen closes done. FinishServeOpen MUST be called exactly
// once on the returned Index. The struct literal is kept identical to
// openReadOnlyFrom's for the fields that describe an opened index. A placeholder
// additionally records its start time for dump.json build_seconds, and cacheDir is
// not known here (the caller passes it to FinishServeOpen, which records it there).
func NewServePlaceholder(dumpDir string) *Index {
	return (IndexOptions{}).NewServePlaceholder(dumpDir)
}

// NewServePlaceholder starts an async serve open with these index options.
func (opts IndexOptions) NewServePlaceholder(dumpDir string) *Index {
	ctx, cancel := context.WithCancel(context.Background())
	return &Index{
		dir:            dumpDir,
		options:        opts,
		serveStartedAt: time.Now(),
		alias:          bleve.NewIndexAlias(),
		contentByName:  make(map[string]cachedModule),
		pathByName:     make(map[string]string),
		pathToDocID:    make(map[string]string),
		readOnly:       true,
		ctx:            ctx,
		cancel:         cancel,
		done:           make(chan struct{}),
	}
}

// FinishServeOpen completes — or fails — a placeholder created by
// NewServePlaceholder, IN PLACE on the SAME *Index, and ALWAYS closes Done()
// exactly once on every exit path (success, failure, a ctx-cancel funneled in via
// prepErr, or a panic while attaching). It MUST be called exactly once.
//
// On success it attaches the generation named by gen READ-ONLY, loads names from
// the generation manifest, builds the path index, and flips Ready() via a RELEASE
// store. The shards (attachReadOnlyShards) and names (loadNamesReadOnly) are
// therefore fully published BEFORE ready.Store(true), so any reader that observes
// Ready()==true (or passes the Search() gate, an ACQUIRE load) sees a
// fully-populated index with no torn read.
//
// gen CARRIES THE CLAIM, and that is the point of its existing at all. It is what
// PrepareServeGeneration came away holding, taken while the generation was still
// a private build directory, so the generation entered the arena already held and
// no reaper could take it — or rename it away — between the build and this attach.
// A gensig alone could not express that: the claim is a live handle with a
// heartbeat and a lifetime, and re-deriving one here would put back the very
// window it was taken early to avoid.
//
// On any failure it records BuildError(), RELEASES gen's claim, and returns
// WITHOUT flipping Ready():
//   - a non-nil prepErr handed in by the caller (signature compute, build error,
//     ctx cancellation, or a recovered build panic), in which case gen is nil,
//   - an unresolvable cache path or a generation with no READY sentinel,
//   - an attach/load error (corrupt shards, unreadable manifest),
//   - a panic raised while attaching/loading (converted to BuildError by the
//     deferred recover, so the goroutine never crashes the process).
//
// Done() still closes on every one of those paths, so waiters never block and
// Close()'s <-done never deadlocks; Search()/content readers then surface the
// recorded build error (index.go Search wraps BuildError) instead of a silent
// not-found or a hang.
//
// This mirrors openReadOnlyFrom (struct + background close) and the tail of
// reindexGeneration (attach -> loadNames -> NewPathIndex -> ready.Store(true)),
// but populates an existing placeholder rather than a freshly-allocated Index, so
// dependents that captured the placeholder pointer (and are waiting on its Done())
// transition with it instead of being orphaned by a pointer swap.
func (idx *Index) FinishServeOpen(cacheDir string, gen *ServeGeneration, prepErr error) {
	gensig := gen.Gensig()
	// Defers run LIFO: close(done) is registered first so it runs LAST — after the
	// recover below has recorded any panic as BuildError. A waiter unblocked by the
	// done-close therefore always sees a stable Ready()/BuildError() pair.
	defer close(idx.done)
	// The claim is released on every path that does NOT reach the attach. Past the
	// attach idx owns it and Close releases it, so releasing again here would
	// deregister a claim on the generation this index is now serving — hence the
	// flag rather than a bare defer.
	attached := false
	defer func() {
		if !attached {
			gen.Release()
		}
		if recover() != nil {
			idx.setBuildErr(errors.New("serve open: internal error while opening the index"))
		}
	}()

	if prepErr != nil {
		idx.setBuildErr(prepErr)
		return
	}
	if gen == nil {
		idx.setBuildErr(fmt.Errorf("serve open: no prepared generation was handed in and no error explains why"))
		return
	}

	// Record the cache this serve was opened from BEFORE anything can fail, so a
	// later Reload rebuilds into the same cache the caller chose rather than
	// re-resolving one from the environment.
	idx.cacheDir = cacheDir

	cpath, err := idx.options.CacheDir(idx.dir, cacheDir)
	if err != nil {
		idx.setBuildErr(fmt.Errorf("serve open: resolve cache path: %w", err))
		return
	}
	if idx.options.deepScanLimit() != gen.options.deepScanLimit() {
		idx.setBuildErr(fmt.Errorf("serve open: prepared generation uses a different extension deep scan limit"))
		return
	}
	if cpath != gen.cachePath {
		// Preserve equivalent spellings of the same cache directory.
		a, aErr := os.Stat(cpath)
		b, bErr := os.Stat(gen.cachePath)
		if aErr != nil || bErr != nil || !os.SameFile(a, b) {
			idx.setBuildErr(fmt.Errorf("serve open: prepared generation belongs to a different cache directory"))
			return
		}
	}
	idx.metadata, _ = openDumpInfoMetadata(cpath, idx.dir)
	genDir := generationDir(cpath, gensig)
	if !generationReadyDir(genDir) {
		idx.setBuildErr(fmt.Errorf("serve open: generation %q is not ready (no %s sentinel at %s)",
			gensig, readySentinelName, genDir))
		return
	}

	// From here idx owns the claim: attachReadOnlyShards releases it itself if it
	// fails, and Close releases it if it succeeds.
	attached = true
	if err := idx.attachReadOnlyShards(genDir, gen.claim()); err != nil {
		idx.setBuildErr(err)
		return
	}
	idx.reloadLayout.Store(&gen.layout)
	if err := idx.loadNamesReadOnly(genDir, gen.sourceHasModules, gen.source != nil); err != nil {
		idx.setBuildErr(err)
		return
	}
	if gen.source != nil {
		if err := gen.source.checkCurrentRoot(); err != nil {
			idx.setBuildErr(err)
			return
		}
		if len(idx.names) != gen.source.modules {
			idx.setBuildErr(errors.New("число модулей выгрузки не совпадает с открытым индексом. Перестройте индекс или выберите другой кеш"))
			return
		}
		idx.source = gen.source.source
	}
	idx.pathIndex = NewPathIndexWithFiles(idx.names, idx.pathByName)
	// Issue #53: ordinary serve opens bypass BuildCache, so record the same
	// top-level dump-to-cache mapping here once the read-only index is complete.
	// writeDumpInfo is deliberately best-effort, so a metadata write failure cannot
	// turn a successful serve open into a failed index.
	shards, modules := len(idx.shards), len(idx.names)
	writeDumpInfo(cpath, idx.dir, modules, time.Since(idx.serveStartedAt))
	// Publish readiness after the mapping: Reload must not swap in a new
	// generation and write its mapping before this initial write finishes.
	if idx.ctx.Err() == nil {
		idx.attachmentNotice.recordCheck(gen.checkedAt)
	}
	idx.ready.Store(true) // release: publishes shards+names to acquire-side readers

	slog.Info("Finished async serve index open",
		"shards", shards, "modules", modules, "gen", gensig)
	if showProgress.Load() {
		fmt.Fprintf(os.Stderr, "[%s] Индекс открыт только для чтения: %d модулей\n",
			time.Now().Format("15:04:05"), modules)
	}
}

// attachReadOnlyShards opens the shards under genDir READ-ONLY (bbolt LOCK_SH) and
// attaches them to idx, marks idx read-only, and makes idx the holder of a live
// claim in the generation's readers/ registry, so concurrent old-generation GC
// never reaps a generation this process is serving. The claim exists BEFORE the
// shards are opened, so a live reader is visible to GC as early as possible; if
// the open fails the claim is released. The caller is responsible for loading
// names and flipping Ready().
//
// held is a claim the CALLER already took on this same genDir, or nil. Passing a
// held claim is what the paths that produce their own generation do: they claim
// it while it is still a private build directory and adopt the two together, so
// there is no instant at which the generation is READY in the arena and unheld
// (see buildGeneration). Taking a fresh claim here instead would put that instant
// back. nil means "this process did not produce this generation", and then the
// only thing left to do is claimOrServeUnprotected's post-adopt claim.
//
// A nil held is NOT what the serve fast path passes. PrepareServeGeneration already
// went through claimOrServeUnprotected and hands its result down, including the
// claimless registration an unwritable arena yields, which is non-nil — so this
// branch does not re-run for it and the unprotected state is logged once per open,
// not twice. The callers that DO arrive with nil are the ones that never claimed at
// all: OpenGenerationReadOnly, and OpenForServe through it.
//
// OWNERSHIP: on entry idx owns held, on every path. It is released here if
// anything below fails, and released by Close otherwise.
func (idx *Index) attachReadOnlyShards(genDir string, held *readerRegistration) error {
	// Claim FIRST, so a live reader is visible to every reaper in the arena as early
	// as possible. A claim that cannot be written does not stop the open — it is
	// carried on the registration and surfaced to the user by UnprotectedReason, and
	// that is what claimOrServeUnprotected decides.
	reg := held
	if reg == nil {
		reg = claimOrServeUnprotected(genDir)
	}
	// adoptClaim installs the claim, tells it which Index is now serving behind it,
	// and publishes its state, all under one lock. The middle part is what lets a
	// claim LOST later reach the same tool response a claim never taken reaches.
	idx.adoptClaim(reg)

	shards, err := openGenerationShards(genDir)
	if err != nil {
		// Close outside mu because the heartbeat can report a lost claim.
		reg.Close()
		idx.dropClaim()
		return err
	}
	idx.readOnly = true
	idx.shards = shards
	// Record WHICH generation is attached. Reload compares this against a freshly
	// computed dump signature to decide whether anything changed on disk, and
	// replaces it when it swaps a new generation in. A generation directory is
	// named by its gensig, so the base name IS the signature.
	idx.gensig = filepath.Base(genDir)
	idx.attachmentNotice = &attachmentNotice{}
	idx.alias.Add(shards...)
	return nil
}

func openGenerationShards(genDir string) ([]bleve.Index, error) {
	shardDirs, err := canonicalCacheShardDirs(genDir)
	if err != nil {
		return nil, generationAttachmentError(genDir, fmt.Errorf("listing generation shards: %w", err))
	}
	// A reaper renames the entire directory, including READY. A genuine
	// empty-dump generation has no shards and still carries its sentinel.
	if len(shardDirs) == 0 && !generationReadyDir(genDir) {
		return nil, generationAttachmentError(genDir, fmt.Errorf("no shards and no %s sentinel", readySentinelName))
	}
	if err := checkGenerationFileSizes(genDir); err != nil {
		return nil, generationAttachmentError(genDir, err)
	}
	shards, err := openCachedShards(shardDirs, true, defaultBoltTimeout)
	if err != nil {
		return nil, generationAttachmentError(genDir, fmt.Errorf("opening read-only generation shards: %w", err))
	}
	return shards, nil
}

const cacheDamageAdvice = "Stop processes using this cache, then restart with --reindex, or use a separate writable --cache-dir"

func generationAttachmentError(genDir string, err error) error {
	return fmt.Errorf("cannot open index generation %s: %w. %s", filepath.Base(genDir), err, cacheDamageAdvice)
}

func flatAttachmentError(err error) error {
	return fmt.Errorf("cannot open the flat index cache: %w. %s", err, cacheDamageAdvice)
}

// GCGenerations removes old immutable generations that are safe to delete: any
// adopted (READY) generation that is NEITHER the current one (keepGensig) NOR held
// by a live reader (consulted via each generation's readers/ registry). It never
// removes:
//   - the current generation (keepGensig),
//   - the generationRetainOthers most recently adopted OTHER generations, which is
//     what stops two binaries on opposite sides of a schema bump from deleting
//     each other's index (see the retention comment in the body),
//   - a generation a live reader still holds,
//   - an in-progress build (a .building-* temp dir),
//   - a non-adopted directory (no READY sentinel) — reaped instead by
//     ReapStaleBuildDirs, which also sweeps orphaned READY-less generations.
//
// Removal is best-effort and per-generation: a permission error (a cross-user
// generation on a shared cacheDir) is skipped, not fatal, so one undeletable
// generation never blocks reclaiming the others. Returns the gensigs actually
// removed.
//
// IT FAILS CLOSED. "No live reader is registered" is only acted on when the
// registry could actually be read AND could actually have been written to by a
// peer; anything else leaves the generation alone and says so at slog.Error (see
// removeOldGeneration and registryTrustworthy). The removal itself takes the
// generation OUT of the arena by an atomic rename BEFORE deleting it, so a
// process that claims it while this pass is deciding is detected and the
// generation is put back rather than deleted underneath it.
func GCGenerations(dir, cacheDir, keepGensig string) ([]string, error) {
	return (IndexOptions{}).GCGenerations(dir, cacheDir, keepGensig)
}

// GCGenerations reaps old generations within the selected cache directory.
func (opts IndexOptions) GCGenerations(dir, cacheDir, keepGensig string) ([]string, error) {
	cpath, err := opts.CacheDir(dir, cacheDir)
	if err != nil {
		return nil, err
	}
	gensDir := generationsDir(cpath)
	entries, err := os.ReadDir(gensDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // no generations arena yet — nothing to GC
		}
		return nil, fmt.Errorf("reading generations dir: %w", err)
	}

	type adopted struct {
		name  string
		ready os.FileInfo
		stamp genStamp
	}
	var others []adopted
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, buildTmpPrefix) {
			continue // in-progress (or crashed) build temp dir — never GC here
		}
		if name == keepGensig {
			continue // current generation
		}
		// One stat, used for two questions: is this an adopted generation, and when
		// was it adopted. READY is written LAST and the directory is renamed into
		// place already holding it, so its timestamp is the moment the generation
		// became usable.
		genDir := generationDir(cpath, name)
		st, statErr := generationReadyInfo(genDir)
		if statErr != nil || st.IsDir() {
			continue // not an adopted generation
		}
		others = append(others, adopted{name: name, ready: st, stamp: generationStamp(genDir)})
	}

	// A GENERATION BUILT UNDER ANOTHER SCHEMA BELONGS TO ANOTHER BINARY, AND IS NOT
	// THIS ONE'S TO RECLAIM.
	//
	// The gensig folds in dumpIndexSchemaVersion, so two binaries on opposite sides
	// of a schema bump compute DIFFERENT signatures for the same dump in the same
	// cache dir. Removing every adopted generation that is not the one being served
	// made those two take turns deleting each other's index, and a binary that is
	// not running holds no reader claim to stop it. On the 13575-file corpus this
	// branch measures against, that is a 21 second cold rebuild on every start, for
	// both binaries, for as long as both are in use.
	//
	// Before v4 it could not happen: no schema bump had landed since generations
	// were introduced, so every binary in the field agreed on the signature and
	// every foreign generation really was abandoned. The v3 -> v4 bump makes
	// disagreement the NORMAL shape of an upgrade or a rollback, which is why this
	// is a rule and not a coincidence.
	//
	// THE DISCRIMINATOR IS THE STAMP AND NOT RECENCY. A generation carries its own
	// manifest, stamped with the schema and zap versions that built it, so "whose
	// is this" is a question the arena can answer instead of guess. Keeping the N
	// most recent generations instead would have retained THIS binary's own
	// superseded generation just as readily, which is the ordinary case the GC
	// exists to reclaim, and would have doubled every cache dir for nothing.
	//
	// Growth stays bounded: only the most recently adopted generation per foreign
	// stamp is kept, so a peer that rebuilds repeatedly does not accumulate, and a
	// stamp nobody writes any more disappears as soon as a newer one for the same
	// stamp appears. A generation whose manifest cannot be read counts as its own
	// unknown stamp, on the same "unknown is not mine" reading flatCacheSchemaStale
	// uses, so an arena of unreadable generations retains one of them and no more.
	mine := currentGenStamp()
	keepForeign := make(map[genStamp]adopted, 2)
	for _, o := range others {
		if o.stamp == mine {
			continue
		}
		cur, seen := keepForeign[o.stamp]
		if !seen || o.ready.ModTime().After(cur.ready.ModTime()) ||
			(o.ready.ModTime().Equal(cur.ready.ModTime()) && o.name > cur.name) { // total order, so ties are not random
			keepForeign[o.stamp] = o
		}
	}

	var removed []string
	for _, cand := range others {
		name := cand.name
		if kept, ok := keepForeign[cand.stamp]; ok && kept.name == name {
			slog.Debug("GC: keeping a generation built under another index schema",
				"gen", name, "schema", cand.stamp.schema, "zap", cand.stamp.zap)
			continue
		}
		gone, err := removeOldGeneration(gensDir, name, cand.ready, cand.stamp)
		if err != nil {
			// errors.Is, NOT os.IsPermission. os.IsPermission predates error
			// wrapping and unwraps only *PathError / *LinkError / *SyscallError, so
			// it answers FALSE for the fmt.Errorf("%w")-wrapped errors this path now
			// returns — which would push every cross-user generation on a shared
			// arena from Debug to Error on every pass. Measured, not assumed.
			if errors.Is(err, fs.ErrPermission) {
				slog.Debug("GC: skipping generation owned by another user", "gen", name, "error", err)
			} else {
				// NOT a Warn. Every reason this can fail is a reason a generation that
				// might be in use was left alone, and the operator has to be able to
				// see that the arena is unhealthy at the default log level.
				slog.Error("GC: refusing to remove a generation whose holders cannot be established",
					"gen", name, "error", err)
			}
			continue
		}
		if !gone {
			continue // a live reader holds it, or claimed it while we were deciding
		}
		removed = append(removed, name)
		slog.Info("GC: removed old unheld generation", "gen", name)
	}
	return removed, nil
}

// removeOldGeneration rechecks the selected READY and registry inside the arena
// lock. Moving the directory before the second reader check prevents new
// registrations at its original path. If an earlier claim moved with the tree,
// restore the directory before releasing the lock.
func removeOldGeneration(gensDir, name string, observed os.FileInfo, stamp genStamp) (bool, error) {
	genDir := filepath.Join(gensDir, name)
	beforeGenerationDecision("gc", genDir)
	lock, err := lockGenerationArena(context.Background(), gensDir, nil)
	if err != nil || lock == nil {
		return false, err
	}
	claimed, err := func() (string, error) {
		defer lock.Close()
		current, err := generationReadyInfo(genDir)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if current.IsDir() || !os.SameFile(observed, current) ||
			!observed.ModTime().Equal(current.ModTime()) || stamp != generationStamp(genDir) {
			return "", nil
		}
		return reserveUnheldGeneration(gensDir, name, false)
	}()
	if err == errGenerationVacant {
		return false, nil
	}
	if err != nil || claimed == "" {
		return false, err
	}
	if err := os.RemoveAll(claimed); err != nil {
		return false, err
	}
	return true, nil
}

func generationReadyInfo(genDir string) (os.FileInfo, error) {
	return generationPathInfo(readySentinelPath(genDir), false)
}

var beforeGenerationDecision = func(stage, path string) {}

var moveGenerationForRemoval = renameGenerationForRemoval

func reserveUnheldGeneration(gensDir, name string, retryClaim bool) (string, error) {
	genDir := filepath.Join(gensDir, name)
	info, err := os.Lstat(genDir)
	if errors.Is(err, os.ErrNotExist) {
		return "", generationVacant(genDir, "")
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("generation path is not a directory: %s", genDir)
	}
	allowed, err := canClaimGenerationForRemoval(genDir)
	if err != nil || !allowed {
		return "", err
	}
	claimed, err := claimGenerationForRemoval(gensDir, name, retryClaim)
	if err != nil || claimed == "" {
		return "", err
	}
	return finishGenerationReservation(genDir, claimed, generationHasLiveReader)
}

func finishGenerationReservation(genDir, claimed string, readers func(string) (bool, error)) (string, error) {
	info, err := generationDirectoryInfo(claimed)
	if err == nil {
		var live bool
		live, err = readers(claimed)
		if err == nil && !live {
			current, err := generationDirectoryInfo(claimed)
			if err != nil {
				return "", fmt.Errorf("checking generation after removal reservation %s: %w", claimed, err)
			}
			if !os.SameFile(info, current) {
				return "", fmt.Errorf("generation removal reserve changed: %s", claimed)
			}
			return claimed, nil
		}
	}
	// A reader arrived before the rename, or the registry could not be established.
	if restoreErr := renameWithoutReplace(claimed, genDir); restoreErr != nil {
		return "", errors.Join(err, fmt.Errorf("restoring held generation from %s: %w", claimed, restoreErr))
	}
	return "", err
}

func canClaimGenerationForRemoval(genDir string) (bool, error) {
	live, err := generationHasLiveReader(genDir)
	if err != nil || live {
		return false, err
	}
	// An empty registry only means "unheld" if a peer could have written to it.
	err = registryTrustworthy(genDir)
	return err == nil, err
}

// A removal reserve stays in the arena under a unique name. This keeps removal
// failures away from the canonical name and lets startup cleanup reclaim
// abandoned, proven-unheld reserves.
func removalReservePath(gensDir, name string) string {
	return filepath.Join(gensDir, fmt.Sprintf("%s%s-%d-%d",
		generationReservePrefix, name, os.Getpid(), time.Now().UnixNano()))
}

func claimGenerationForRemoval(gensDir, name string, retryClaim bool) (string, error) {
	genDir := filepath.Join(gensDir, name)
	claimed := removalReservePath(gensDir, name)
	moved, err := moveGenerationForRemoval(genDir, claimed, retryClaim)
	if err == errGenerationVacant {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("claiming generation %s for removal: %w", name, err)
	}
	if !moved {
		return "", nil
	}
	return claimed, nil
}

// ReapStaleBuildDirs sweeps the generations arena (g/) for the two kinds of
// reclaimable remnant that nothing else removes and os.RemoveAll's each. It is meant
// to run on startup / BEFORE a build (see PrepareServeGeneration), not only after a
// successful build, so a leak is reclaimed even when the process that produced it
// never reached its own cleanup. Removal is best-effort and per-dir: a permission
// error (a cross-user dir on a shared cacheDir) is skipped, not fatal, so one
// undeletable dir never blocks reclaiming the others. Returns the dir names removed.
//
// 1) ABANDONED .building-* temp dirs — the partial generation a builder leaves
// behind when it dies mid-build (SIGKILL, OOM, power loss) before it can adopt the
// build (atomic rename into g/<gensig>/) or roll it back. GCGenerations deliberately
// SKIPS .building-* (it cannot tell an in-progress build from a dead one) and the
// post-build deferred cleanup only runs in the surviving process, so without this
// every interrupted build leaks hundreds of MB of shards until ENOSPC. The same
// prefix is used by BuildGeneration and adoptFlatShards, so an interrupted flat-cache
// adoption's temp dir is reaped too. SAFETY — a fresh in-progress build MUST survive:
// a .building-* dir is removed ONLY when the newest mtime ANYWHERE in its tree is
// older than buildDirStaleAfter, so a concurrent build-leader streaming segments
// (fresh tree) is never reaped; the caller has not yet started its own build, so it
// has no live temp dir of its own to protect. (A crash mid-adoptFlatShards can leave
// the only copy of the legacy flat shards inside the reaped temp dir — reaping loses
// a CACHE the next open rebuilds, never source data.)
//
// 2) ORPHANED READY-less committed generations — a g/<gensig>/ dir that carries
// shards but NO READY sentinel. A normal build renames a fully-READY temp into place
// atomically, so a committed dir can only lack READY when a prior GCGenerations'
// os.RemoveAll partially FAILED: classically on Windows, where after READY and
// readers/ were stripped the generation's still-mmap-locked shard files could not be
// deleted, leaving shards with no READY. GCGenerations then skips it forever (it
// requires READY) and the .building-* branch skips it (wrong prefix), so it leaks
// permanently. SAFETY — the three gates below are what make deleting a cache dir here
// safe, and a healthy build never lands in this branch: reap ONLY when there is no
// READY (a healthy adopted generation is left untouched), no live reader (never yank
// a generation a co-located serving process holds — consulted via readers/), AND the
// whole tree is stale (belt-and-suspenders). On Windows an orphan whose shards are
// still mmap-locked by a living holder simply fails os.RemoveAll again (the holder is
// never yanked) and is cleared on a later pass once that holder exits.
func ReapStaleBuildDirs(dir, cacheDir string) ([]string, error) {
	cpath, err := cachePath(dir, cacheDir)
	if err != nil {
		return nil, err
	}
	return reapStaleBuildDirs(cpath)
}

func reapStaleBuildDirs(cpath string) ([]string, error) {
	return reapStaleBuildDirsFor(context.Background(), cpath, "")
}

func reapStaleBuildDirsFor(ctx context.Context, cpath, currentSig string) ([]string, error) {
	gensDir := generationsDir(cpath)
	entries, err := os.ReadDir(gensDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // no generations arena yet — nothing to reap
		}
		return nil, fmt.Errorf("reading generations dir: %w", err)
	}

	cutoff := time.Now().Add(-buildDirStaleAfter)
	var removed []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		genPath := filepath.Join(gensDir, name)

		if strings.HasPrefix(name, generationReservePrefix) {
			if reapAbandonedGenerationReserve(ctx, gensDir, name) {
				removed = append(removed, name)
			}
			continue
		}
		if strings.HasPrefix(name, buildTmpPrefix) {
			// (1) Abandoned mid-build temp dir. A fresh tree means a live build may
			// still be writing it — MUST NOT remove.
			if !buildDirStale(genPath, cutoff) {
				noteRetainedBuildDir(genPath, name)
				continue
			}
			if removeReapable(genPath, name, "abandoned build temp dir") {
				removed = append(removed, name)
			}
			continue
		}

		claimed, err := reserveOrphanGeneration(ctx, genPath, name == currentSig, cutoff)
		if err != nil {
			if name == currentSig && (errors.Is(err, errGenerationWait) || ctx.Err() != nil) {
				return removed, err
			}
			logGenerationCleanupError(name, err)
		}
		if claimed != "" && removeReapable(claimed, name, "orphaned READY-less generation") {
			removed = append(removed, name)
		}
	}
	return removed, nil
}

func logGenerationCleanupError(name string, err error) {
	if errors.Is(err, os.ErrPermission) {
		slog.Debug("reap: skipping generation owned by another user", "dir", name, "error", err)
	} else {
		slog.Error("reap: refusing to remove a generation whose holders cannot be established", "dir", name, "error", err)
	}
}

func reserveOrphanGeneration(ctx context.Context, genDir string, current bool, cutoff time.Time) (string, error) {
	gensDir, name := filepath.Dir(genDir), filepath.Base(genDir)
	var wait generationWait
	var initial os.FileInfo
	for {
		if ready, err := generationReadyInfo(genDir); err == nil {
			if !ready.IsDir() {
				return "", nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		observed, err := generationDirectoryInfo(genDir)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if initial == nil {
			initial = observed
		} else if !os.SameFile(initial, observed) {
			return "", nil
		}
		if live, err := generationHasLiveReader(genDir); err != nil || live {
			return "", err
		}
		if !buildDirStale(genDir, cutoff) {
			return "", nil
		}
		if wait.expired() {
			return "", fmt.Errorf("waiting to reap the current generation %s: %w", name, errGenerationWait)
		}
		beforeGenerationDecision("orphan", genDir)
		lock, err := lockGenerationArena(ctx, gensDir, nil)
		if err != nil {
			return "", err
		}
		if lock == nil {
			if !current {
				return "", nil
			}
			wait.begin()
			beforeGenerationDecision("orphan-busy", genDir)
			lock, err := lockGenerationArena(ctx, gensDir, &wait)
			if err != nil {
				return "", fmt.Errorf("waiting to reap the current generation %s: %w", name, err)
			}
			_ = lock.Close()
			continue
		}
		defer lock.Close()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if wait.expired() {
			return "", fmt.Errorf("waiting to reap the current generation %s: %w", name, errGenerationWait)
		}
		info, err := generationDirectoryInfo(genDir)
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !os.SameFile(observed, info) || !observed.ModTime().Equal(info.ModTime()) {
			return "", nil
		}
		if ready, err := generationReadyInfo(genDir); err == nil {
			if !ready.IsDir() {
				return "", nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		claimed, err := reserveUnheldGeneration(gensDir, name, false)
		if err == errGenerationVacant {
			return "", nil
		}
		return claimed, err
	}
}

func reserveSignature(name string) (string, bool) {
	suffix, ok := strings.CutPrefix(name, generationReservePrefix)
	if !ok {
		return "", false
	}
	parts := strings.Split(suffix, "-")
	if len(parts) != 3 || len(parts[0]) != 16 || parts[0] != strings.ToLower(parts[0]) {
		return "", false
	}
	if _, err := hex.DecodeString(parts[0]); err != nil {
		return "", false
	}
	pid, pidErr := strconv.ParseUint(parts[1], 10, 32)
	ns, nsErr := strconv.ParseInt(parts[2], 10, 64)
	if pidErr != nil || nsErr != nil || pid == 0 || ns <= 0 ||
		strconv.FormatUint(pid, 10) != parts[1] || strconv.FormatInt(ns, 10) != parts[2] {
		return "", false
	}
	return parts[0], true
}

func inspectAbandonedReserve(path string) (os.FileInfo, error) {
	info, err := generationDirectoryInfo(path)
	if err != nil {
		return nil, err
	}
	if !buildDirStale(path, time.Now().Add(-buildDirStaleAfter)) {
		return nil, nil
	}
	beforeGenerationDecision("abandoned-reserve", path)
	return info, nil
}

func reserveAbandonedGeneration(gensDir, name, sig string, observed os.FileInfo) (string, error) {
	path := filepath.Join(gensDir, name)
	info, err := generationDirectoryInfo(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !os.SameFile(observed, info) || !observed.ModTime().Equal(info.ModTime()) {
		return "", nil
	}
	// Heartbeats use the canonical path. A record moved with the tree may
	// belong to a live reader even when its timestamp is old.
	if reader, err := generationReaderState(path, true); err != nil || reader {
		return "", err
	}
	if err := registryTrustworthy(path); err != nil {
		return "", err
	}
	claimed := removalReservePath(gensDir, sig)
	moved, err := moveAbandonedGeneration(path, claimed, observed)
	if err != nil || !moved {
		return "", err
	}
	return finishGenerationReservation(path, claimed, func(dir string) (bool, error) {
		return generationReaderState(dir, true)
	})
}

func reapAbandonedGenerationReserve(ctx context.Context, gensDir, name string) bool {
	sig, ok := reserveSignature(name)
	if !ok {
		return false
	}
	path := filepath.Join(gensDir, name)
	info, err := inspectAbandonedReserve(path)
	if err != nil || info == nil {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			logGenerationCleanupError(name, err)
		}
		return false
	}
	lock, err := lockGenerationArena(ctx, gensDir, nil)
	if err != nil || lock == nil {
		if err != nil {
			logGenerationCleanupError(name, err)
		}
		return false
	}
	claimed, err := reserveAbandonedGeneration(gensDir, name, sig, info)
	_ = lock.Close()
	if err != nil {
		logGenerationCleanupError(name, err)
	}
	return claimed != "" && removeReapable(claimed, name, "abandoned removal reserve")
}

// removeReapable os.RemoveAll's a single reclaimable dir (an abandoned .building-*
// temp or an orphaned READY-less generation) best-effort and reports whether it was
// removed. A permission error (a cross-user dir on a shared cacheDir) is logged at
// Debug and any other error at Warn — never fatal, so one undeletable dir never
// blocks reclaiming the rest. On Windows a partial failure (an orphan's shard files
// still mmap-locked by a living holder) returns false and leaves the shrinking
// remnant for a later pass once that holder exits; the holder's mapping is never
// yanked because Windows refuses to delete files it still has open.
func removeReapable(path, name, kind string) bool {
	if err := os.RemoveAll(path); err != nil {
		if os.IsPermission(err) {
			slog.Debug("reap: skipping "+kind+" owned by another user", "dir", name, "error", err)
		} else {
			slog.Warn("reap: could not remove "+kind, "dir", name, "error", err)
		}
		return false
	}
	slog.Info("reap: removed "+kind, "dir", name)
	return true
}

// buildDirSizeWalkLimit bounds the entry count noteRetainedBuildDir will walk to
// size a retained build dir. The number it publishes must be honest, so the walk
// says when it stopped rather than rounding a partial sum up into a total. A build
// dir is a handful of shard subdirs holding zap segments, so this reaches the whole
// tree of any real one; the bound exists so a pathological arena cannot turn a
// diagnostic into the expensive part of opening a serve.
const buildDirSizeWalkLimit = 20000

// noteRetainedBuildDir reports a .building-* temp dir that ReapStaleBuildDirs
// declined to remove, with what it costs to keep.
//
// WHY THE DIR IS KEPT AT ALL, AND WHY REAPING IT SOONER WOULD BE WRONG. The only
// evidence available here that a build is dead is that nothing in its tree has been
// written for buildDirStaleAfter. The name carries no owner to ask after: the build
// temp dir is os.MkdirTemp(gensDir, buildTmpPrefix+gensig+"-"), so the suffix is
// MkdirTemp's random number and not a pid, and a pid would not settle it either on
// a shared cache dir where the owner may live in another container or on another
// host. Reaping a fresh tree therefore cannot be made safe: it would delete the
// shards a live build-leader is streaming, and on the adoptFlatShards path the temp
// dir can hold the ONLY copy of the legacy flat cache mid-rename.
//
// SO THE LEAK IS MADE VISIBLE INSTEAD OF SMALLER. Before this, a serve open that
// found such a dir said nothing whatsoever: PrepareServeGeneration logs only when
// something was actually reaped, so a killed build's temp dir sat there through
// serve after serve, and through an explicit --reindex, with no line naming it and
// no number for the space. That silence is the defect. The dir itself is correct
// behaviour.
//
// WHAT AN OPERATOR CAN AND CANNOT SEE. This is slog.Info, the level its sibling
// reap-summary line already uses, and deliberately not louder: retained space that
// clears itself on a later start is not the class of event that justifies Error.
// The consequence is stated rather than glossed. cmd/mcp-1c installs FIVE default
// loggers and THREE of them sit at LevelError: the early default that --build-index
// runs under, the MCP pipe
// launch, and the devnull fallback the pipe launch takes when it cannot open its
// stderr log. Those three drop this line, exactly as they would drop a Warn. The
// two at LevelInfo, the terminal serve and --debug, show it. Raising the level
// would not change that; only Error would, and this is not one.
//
// Both figures are resolved by, and only by:
//
//	/usr/bin/grep -v '^[[:space:]]*//' cmd/mcp-1c/main.go | /usr/bin/grep -c 'slog.SetDefault('
//
// It reads ONE file and drops comment lines, so naming the identifier in prose,
// which this paragraph and two others in this package now do, cannot move either
// number.
func noteRetainedBuildDir(path, name string) {
	var bytes int64
	// entries, NOT files: the walk visits directories too, and the attribute is named
	// for what it counts. The dir itself is one of them.
	entries, truncated := 0, false
	walkErr := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entries >= buildDirSizeWalkLimit {
			truncated = true
			return fs.SkipAll
		}
		entries++
		if d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			bytes += info.Size()
		}
		return nil
	})
	if walkErr != nil {
		// The dir may have been adopted or removed under us mid-walk, which is the
		// ordinary end of a healthy build. Report what was counted and say the count
		// is partial rather than publishing it as a total.
		truncated = true
	}
	slog.Info("reap: keeping an in-progress build temp dir; it holds space until its "+
		"whole tree has gone untouched for the staleness window",
		"dir", name, "bytes", bytes, "entries", entries, "partial", truncated,
		"stale_after", buildDirStaleAfter.String())
}

// buildDirStale reports whether EVERY entry in the temp build dir tree is older
// than cutoff — i.e. nothing has been written anywhere in it for buildDirStaleAfter,
// so the build that owns it is abandoned. It walks the tree but RETURNS EARLY
// (fs.SkipAll) the instant it finds any entry at-or-after cutoff, so detecting a
// live build (which has a fresh segment somewhere) is cheap and never reaps it. A
// walk error is treated as "not stale" (keep) so a transient read error or a dir
// vanishing mid-walk never causes a removal.
func buildDirStale(tmpDir string, cutoff time.Time) bool {
	stale := true
	walkErr := filepath.WalkDir(tmpDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			stale = false
			return fs.SkipAll // a fresh entry → this build is live; stop walking
		}
		return nil
	})
	if walkErr != nil {
		return false // walk failed → be conservative, do NOT reap
	}
	return stale
}

// loadNamesReadOnly installs the stored document IDs without consulting the
// live dump for names or running the warm-start diff.
func (idx *Index) loadNamesReadOnly(genDir string, sourceHasModules, verifyDocuments bool) (err error) {
	loaded := false
	defer func() {
		if loaded {
			return
		}
		idx.alias.Remove(idx.shards...)
		err = errors.Join(err, closeCachedShards(idx.shards))
		idx.shards = nil
		idx.mu.Lock()
		idx.gensig = ""
		idx.attachmentNotice = nil
		reg := idx.readerReg
		idx.mu.Unlock()
		reg.Close()
		idx.dropClaim()
	}()

	names, pathByName, pathToDocID, err := readGenerationNames(idx.dir, genDir, idx.shards, sourceHasModules)
	if err != nil {
		return err
	}
	if verifyDocuments {
		if err := verifyGenerationDocuments(idx.shards, names); err != nil {
			return err
		}
	}
	idx.mu.Lock()
	idx.names, idx.pathByName, idx.pathToDocID = names, pathByName, pathToDocID
	idx.noteCollapsedKeys(names)
	idx.mu.Unlock()
	loaded = true
	return nil
}

// readGenerationNames validates the already-opened shards against the same
// manifest that supplies the inventory. Opening a generation at an arbitrary
// old signature has no observation of the original dump's module count.
func readGenerationNames(dumpDir, genDir string, shards []bleve.Index, sourceHasModules bool) (names []string, pathByName, pathToDocID map[string]string, err error) {
	manifest, err := LoadManifest(genDir)
	if err != nil {
		return nil, nil, nil, generationAttachmentError(genDir, fmt.Errorf("loading generation manifest: %w", err))
	}
	if manifest == nil {
		if len(shards) != 0 || sourceHasModules {
			return nil, nil, nil, generationAttachmentError(genDir, fmt.Errorf("generation manifest missing or incompatible"))
		}
		return nil, map[string]string{}, map[string]string{}, nil
	}

	names = make([]string, 0, len(manifest.Files))
	pathByName = make(map[string]string, len(manifest.Files))
	pathToDocID = make(map[string]string, len(manifest.Files))
	counts := make([]uint64, len(shards))
	for relPath, entry := range manifest.Files {
		docID := NFC(entry.DocID)
		if _, duplicate := pathByName[docID]; duplicate {
			return nil, nil, nil, generationAttachmentError(genDir, fmt.Errorf("generation manifest contains duplicate document ID %q", docID))
		}
		names = append(names, docID)
		pathByName[docID] = filepath.Join(dumpDir, filepath.FromSlash(relPath))
		pathToDocID[relPath] = docID
		if len(counts) != 0 {
			counts[shardForID(docID, len(counts))]++
		}
	}
	if (sourceHasModules || len(names) != 0) && len(shards) == 0 {
		return nil, nil, nil, generationAttachmentError(genDir, fmt.Errorf("nonempty generation contains no shards"))
	}
	if sourceHasModules && len(names) == 0 {
		return nil, nil, nil, generationAttachmentError(genDir, fmt.Errorf("nonempty dump has an empty generation manifest"))
	}
	if err := verifyShardCounts(shards, counts); err != nil {
		return nil, nil, nil, generationAttachmentError(genDir, err)
	}
	slices.Sort(names)
	return names, pathByName, pathToDocID, nil
}

// BuildGeneration builds a fresh immutable generation for gensig and adopts it
// atomically: it builds the shards + manifest into a unique temp directory,
// writes the READY sentinel LAST, then renames the temp directory into place. If
// a READY generation for gensig already exists it is a no-op (generations are
// content-addressed, so the same gensig is the same content — nothing to do).
//
// It NEVER writes in-place into a live generation directory, so concurrent
// readers on an older generation are never blocked or corrupted. Old generations
// are left on disk (GC is a later chunk).
//
// NOTE: this does not elect a build leader — concurrent builders of the SAME
// gensig each build into their own temp dir and the first to rename wins (the
// losers discard their temp dir). That is safe but redundant; the single-leader
// optimization lives in the (deferred) advanced coordination layer.
func BuildGeneration(dir, cacheDir, gensig string) error {
	cpath, err := cachePath(dir, cacheDir)
	if err != nil {
		return fmt.Errorf("no writable cache directory (set MCP_1C_CACHE_DIR to a writable path): %w", err)
	}
	opts := IndexOptions{}
	input, err := opts.observeGeneration(dir)
	if err != nil {
		return err
	}
	if input.sig != gensig {
		return fmt.Errorf("generation signature changed: requested %q, current %q", gensig, input.sig)
	}
	_, err = opts.buildGeneration(dir, cpath, input, noClaim)
	return err
}

// buildClaim says whether a build should come away HOLDING a reader claim on the
// generation it produced. It is a named type rather than a bare bool so the call
// sites read as what they mean instead of as a trailing true/false.
type buildClaim bool

const (
	noClaim   buildClaim = false
	withClaim buildClaim = true
)

// buildGeneration is BuildGeneration plus the option to come away holding a
// reader claim on the result. It returns a live registration only when claim is
// withClaim, and only on success; the caller owns it and must Close it.
//
// WHY A BUILD CAN CLAIM WITHOUT A WINDOW AND AN OPEN CANNOT. Registering AFTER
// the generation is adopted always leaves a window: from the instant the atomic
// rename publishes g/<gensig>/, the generation is READY, unclaimed, and therefore
// a legal target for every reaper in the arena, and it stays that way until the
// claim lands. That window is not theoretical — a reload's manifest read sits
// inside it, and a co-located reaper firing there was measured to delete the
// generation the reload then published (with the old code the claim's os.MkdirAll
// even recreated the directory, so the reload reported success over an empty
// shell).
//
// A build has something an open does not: the generation is still a PRIVATE temp
// directory nothing else can see. Writing the claim there, BEFORE the rename,
// means the directory enters the arena already carrying a live reader. There is
// no instant at which it is visible and unclaimed, so for this caller the window
// is not narrowed, it is absent.
//
// Callers that cannot do this — the content-addressed no-op, and the loser of an
// adopt race — fall back to the ordinary registerReader path and its
// claim/READY barrier, which is fail-closed but, as registerReader documents,
// still has an open window.
func (opts IndexOptions) buildGeneration(dir, cpath string, input generationInput, claim buildClaim) (*readerRegistration, error) {
	reg, _, err := opts.produceGeneration(dir, cpath, input, "", claim)
	return reg, err
}

type generationBuildKind uint8

const (
	generationReused generationBuildKind = iota
	generationFull
	generationIncremental
)

func (opts IndexOptions) produceGeneration(dir, cpath string, input generationInput, seed string, claim buildClaim) (*readerRegistration, generationBuildKind, error) {
	ctx := input.context()
	if err := input.checkPublication(); err != nil {
		return nil, generationReused, err
	}
	gensig := input.sig
	genDir := generationDir(cpath, gensig)
	if generationReadyDir(genDir) {
		if !input.force {
			reg, err := claimBuiltGeneration(genDir, claim)
			return reg, generationReused, err
		}
		if reg, kept, err := input.decideEarlyReindex(genDir, claim); kept || err != nil {
			return reg, generationReused, err
		}
	}

	gensDir := generationsDir(cpath)
	if err := os.MkdirAll(gensDir, 0o755); err != nil {
		return nil, generationReused, input.generationWriteError(fmt.Errorf("creating generations dir: %w", err))
	}

	tmpDir, err := os.MkdirTemp(gensDir, buildTmpPrefix+gensig+"-")
	if err != nil {
		if input.force && (errors.Is(err, os.ErrPermission) || probeProvesReadOnlyFilesystem(err)) {
			reg, reuseErr := input.keepAfterStagingRefusal(genDir, claim, err)
			return reg, generationReused, input.generationWriteError(reuseErr)
		}
		return nil, generationReused, input.generationWriteError(fmt.Errorf("creating generation temp dir: %w", err))
	}
	committed := false
	defer func() {
		if !committed {
			// Build failed or lost the adopt race — drop the partial temp dir.
			if rmErr := os.RemoveAll(tmpDir); rmErr != nil {
				slog.Warn("could not remove generation temp dir", "path", tmpDir, "error", rmErr)
			}
		}
	}()

	kind := generationFull
	var cert *generationCertificate
	if seed != "" {
		cert, err = buildIncrementalGeneration(input, dir, generationDir(cpath, seed), seed, tmpDir)
		if err == nil {
			kind = generationIncremental
		} else {
			var sourceErr generationSourceError
			switch {
			case ctx.Err() != nil:
				return nil, generationReused, ctx.Err()
			case errors.Is(err, ErrGenerationSourceMoved):
				return nil, generationReused, err
			case errors.As(err, &sourceErr):
				return nil, generationReused, opts.confirmFailedGenerationRead(dir, input, err)
			}
			// Ineligibility is established before writing to staging.
			if !errors.Is(err, errGenerationDeltaIneligible) {
				slog.Warn("dump: could not build from the previous generation; doing a full build",
					"gen", gensig, "error", err)
				if err := os.RemoveAll(tmpDir); err != nil {
					return nil, generationReused, fmt.Errorf("discarding incomplete generation: %w", err)
				}
				if err := os.Mkdir(tmpDir, 0o700); err != nil {
					return nil, generationReused, fmt.Errorf("recreating private generation directory: %w", err)
				}
			}
		}
	}

	if kind == generationFull {
		if err := ctx.Err(); err != nil {
			return nil, generationReused, err
		}
		cert, err = buildFullGeneration(opts, input, dir, tmpDir)
		if err != nil {
			var sourceErr generationSourceError
			if errors.As(err, &sourceErr) && !errors.Is(err, ErrGenerationSourceMoved) {
				err = opts.confirmFailedGenerationRead(dir, input, err)
			}
			return nil, generationReused, fmt.Errorf("building generation %q: %w", gensig, err)
		}
	}
	if err := opts.verifyGenerationSource(dir, input); err != nil {
		return nil, generationReused, fmt.Errorf("verifying generation %q before publication: %w", gensig, err)
	}
	if input.force {
		if err := validateStagedGeneration(dir, tmpDir, input.hasIndexableModule); err != nil {
			return nil, generationReused, fmt.Errorf("opening replacement generation %q: %w", gensig, err)
		}
	}

	// An empty-dump build writes no shards/manifest; ensure the dir exists so the
	// sentinel can be written and the (empty) generation is still adoptable.
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, generationReused, fmt.Errorf("ensuring generation temp dir: %w", err)
	}

	// Write the READY sentinel LAST, into the temp dir, BEFORE the atomic adopt.
	// The final generation dir therefore appears (via rename) already containing
	// READY and is never visible in a half-written, READY-less state.
	version := genSigVersion
	if len(input.links) != 0 {
		version = genSigVersionLinked
	}
	if err := writeGenerationReady(tmpDir, gensig, version, cert); err != nil {
		return nil, generationReused, fmt.Errorf("writing READY sentinel: %w", err)
	}

	// The claim goes in BEFORE the adopt. See the doc comment.
	var reg *readerRegistration
	if claim {
		if reg, err = claimReader(tmpDir, genDir); err != nil {
			return nil, generationReused, fmt.Errorf("claiming the generation %q this build produced: %w", gensig, err)
		}
	}

	reg, published, _, err := input.publishGeneration(cpath, tmpDir, claim, reg, false)
	if err != nil || !published {
		return reg, generationReused, err
	}
	committed = true
	if input.published != nil {
		*input.published = true
	}
	slog.Info("Built and adopted index generation", "gen", gensig, "dir", genDir, "incremental", kind == generationIncremental)
	return reg, kind, nil
}

// The usual claimless fallback still applies when a complete cache is read-only.
func claimReadyGeneration(genDir string, claim buildClaim) (*readerRegistration, bool) {
	before, err := generationReadyInfo(genDir)
	if err != nil || before.IsDir() {
		return nil, false
	}
	reg, _ := claimBuiltGeneration(genDir, claim)
	after, err := generationReadyInfo(genDir)
	if err != nil || !os.SameFile(before, after) {
		reg.Close()
		return nil, false
	}
	return reg, true
}

func (input generationInput) decideEarlyReindex(genDir string, claim buildClaim) (*readerRegistration, bool, error) {
	beforeGenerationDecision("force", genDir)
	ctx := input.context()
	lock, err := lockGenerationArena(ctx, filepath.Dir(genDir), &generationWait{})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, errGenerationWait) {
			return nil, false, err
		}
		return input.keepReadyGeneration(genDir, claim, err)
	}
	defer lock.Close()
	if err := input.checkPublication(); err != nil {
		return nil, false, err
	}
	if !generationReadyDir(genDir) {
		return nil, false, nil
	}
	if allowed, err := canClaimGenerationForRemoval(genDir); !allowed {
		if generationVacant(genDir, "") == errGenerationVacant {
			return nil, false, nil
		}
		return input.keepReadyGeneration(genDir, claim, err)
	}
	return nil, false, nil
}

func (input generationInput) keepAfterStagingRefusal(genDir string, claim buildClaim, reason error) (*readerRegistration, error) {
	beforeGenerationDecision("force-staging-fallback", genDir)
	ctx := input.context()
	lock, err := lockGenerationArena(ctx, filepath.Dir(genDir), &generationWait{})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, errGenerationWait) {
			return nil, err
		}
		reason = errors.Join(reason, err)
	} else {
		defer lock.Close()
	}
	if err := input.checkPublication(); err != nil {
		return nil, err
	}
	reg, _, err := input.keepReadyGeneration(genDir, claim, reason)
	return reg, err
}

func (input generationInput) keepReadyGeneration(genDir string, claim buildClaim, reason error) (*readerRegistration, bool, error) {
	reg, found := claimReadyGeneration(genDir, claim)
	if !found {
		if reason == nil {
			reason = fmt.Errorf("generation %q changed during replacement", input.sig)
		}
		return nil, false, reason
	}
	if input.protected != nil {
		*input.protected = true
	}
	if reason != nil {
		slog.Error("reindex: refusing to drop the current generation before a rebuild; reusing the existing generation",
			"gen", input.sig, "error", reason)
	} else {
		slog.Warn("reindex: a live reader holds the current generation; serving the existing generation WITHOUT an in-place rebuild (stop other servers on this dump to force a full rebuild)",
			"gen", input.sig)
	}
	return reg, true, nil
}

var moveGenerationIntoPlace = func(from, to string) error {
	if err := renameWithoutReplace(from, to); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// stageMoveWait is shorter than generationWaitLimit: the arena stays locked meanwhile.
const stageMoveWait = 2 * time.Second

// moveStageIntoPlace waits while another program, an antivirus for one, holds a
// file of the finished stage. Windows refuses to rename the directory until the
// file is closed, and giving up at once would cost the whole build.
func (input generationInput) moveStageIntoPlace(stage, genDir string) error {
	wait := generationWait{deadline: time.Now().Add(stageMoveWait)}
	for {
		err := moveGenerationIntoPlace(stage, genDir)
		if !stageHeldByAnotherProgram(err) || wait.pause(input.context()) != nil {
			return err
		}
	}
}

// publishGeneration owns reg once called. A migration restores its flat files
// outside the section before claiming a winner.
func (input generationInput) publishGeneration(cpath, stage string, claim buildClaim, reg *readerRegistration, migration bool) (registration *readerRegistration, published, winner bool, err error) {
	defer func() {
		if !published {
			reg.Close()
		}
	}()
	gensDir := generationsDir(cpath)
	genDir := filepath.Join(gensDir, input.sig)
	ctx := input.context()
	var wait generationWait
	var rechecked bool
	inspected := make(map[string]struct{})
	for {
		lock, err := lockGenerationArena(ctx, gensDir, &wait)
		if err != nil {
			if input.force && ctx.Err() == nil && !errors.Is(err, errGenerationWait) {
				existing, found, keepErr := input.keepReadyGeneration(genDir, claim, err)
				return existing, false, found, keepErr
			}
			return nil, false, false, err
		}
		if err := input.checkPublication(); err != nil {
			_ = lock.Close()
			return nil, false, false, err
		}
		previous, vacant, err := input.prepareGenerationPlacement(genDir, rechecked)
		if !vacant {
			defer lock.Close()
			if input.force && !rechecked {
				existing, found, keepErr := input.keepReadyGeneration(genDir, claim, err)
				return existing, false, found, keepErr
			}
			if err != nil {
				return nil, false, false, err
			}
			if migration {
				return nil, false, generationReadyDir(genDir), fmt.Errorf("generation %q already exists: %w", input.sig, os.ErrExist)
			}
			if input.force {
				if live, err := generationHasLiveReader(genDir); live || err != nil {
					existing, found, keepErr := input.keepReadyGeneration(genDir, claim, err)
					return existing, false, found, keepErr
				}
			}
			existing, found := claimReadyGeneration(genDir, claim)
			if !found {
				return nil, false, false, fmt.Errorf("generation %q exists without usable READY: %w", input.sig, os.ErrExist)
			}
			return existing, false, true, nil
		}
		if previous == "" {
			names, err := legacyGenerationReserves(gensDir, input.sig)
			if err != nil {
				_ = lock.Close()
				return nil, false, false, err
			}
			if len(names) != 0 {
				wait.begin()
				rechecked = true
				_ = lock.Close()
				beforeGenerationDecision("reserve-busy", genDir)
				released, err := input.releaseAbandonedPublicationReserves(gensDir, names, inspected, &wait)
				if err != nil {
					return nil, false, false, err
				}
				if !released {
					if err := wait.pause(ctx); err != nil {
						return nil, false, false, fmt.Errorf("waiting for removal reserve of generation %q: %w", input.sig, err)
					}
				}
				continue
			}
		}
		registration, published, winner, err = input.placeStagedGeneration(stage, genDir, previous, reg, claim, migration)
		_ = lock.Close()
		if published {
			removeReplacedGeneration(previous)
		}
		return registration, published, winner, err
	}
}

func (input generationInput) prepareGenerationPlacement(genDir string, rechecked bool) (previous string, vacant bool, err error) {
	_, err = os.Lstat(genDir)
	if errors.Is(err, os.ErrNotExist) {
		vacancy := generationVacant(genDir, "")
		return "", vacancy == errGenerationVacant, nilIfVacant(vacancy)
	}
	if err != nil || !input.force || rechecked {
		return "", false, err
	}
	previous, err = reserveUnheldGeneration(filepath.Dir(genDir), input.sig, true)
	return previous, previous != "" || err == errGenerationVacant, nilIfVacant(err)
}

func nilIfVacant(err error) error {
	if err == errGenerationVacant {
		return nil
	}
	return err
}

func (input generationInput) placeStagedGeneration(stage, genDir, previous string, reg *readerRegistration, claim buildClaim, migration bool) (*readerRegistration, bool, bool, error) {
	if err := input.checkPublication(); err != nil {
		return nil, false, false, restorePreviousGeneration(previous, genDir, err)
	}
	if reg != nil {
		if err := readerClaimVisible(filepath.Join(stage, readersDirName), filepath.Base(reg.tmpPath)); err != nil {
			return nil, false, false, restorePreviousGeneration(previous, genDir, fmt.Errorf("confirming the publication reader claim: %w", err))
		}
	}
	if err := input.moveStageIntoPlace(stage, genDir); err != nil {
		if migration {
			return nil, false, generationReadyDir(genDir), fmt.Errorf("adopting migrated generation %q: %w", input.sig, err)
		}
		if previous == "" {
			if existing, found := claimReadyGeneration(genDir, claim); found {
				return existing, false, true, nil
			}
		}
		return nil, false, false, restorePreviousGeneration(previous, genDir, fmt.Errorf("adopting generation %q: %w", input.sig, err))
	}
	reg.start()
	return reg, true, false, nil
}

func (input generationInput) releaseAbandonedPublicationReserves(gensDir string, names []string, inspected map[string]struct{}, wait *generationWait) (bool, error) {
	released := false
	for _, name := range names {
		ctx := input.context()
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if wait.expired() {
			return false, fmt.Errorf("waiting for removal reserve of generation %q: %w", input.sig, errGenerationWait)
		}
		if sig, ok := reserveSignature(name); !ok || sig != input.sig {
			continue
		}
		if _, seen := inspected[name]; seen {
			continue
		}
		inspected[name] = struct{}{}
		info, err := inspectAbandonedReserve(filepath.Join(gensDir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if info == nil {
			continue
		}
		lock, err := lockGenerationArena(ctx, gensDir, wait)
		if err != nil {
			return false, err
		}
		pathToDelete, err := func() (string, error) {
			defer lock.Close()
			if err := input.checkPublication(); err != nil {
				return "", err
			}
			vacancy := generationVacant(filepath.Join(gensDir, input.sig), "")
			if vacancy != errGenerationVacant {
				return "", vacancy
			}
			return reserveAbandonedGeneration(gensDir, name, input.sig, info)
		}()
		if err != nil {
			return false, err
		}
		if pathToDelete != "" {
			if err := os.RemoveAll(pathToDelete); err != nil {
				return false, fmt.Errorf("removing abandoned reserve %s: %w", pathToDelete, err)
			}
			released = true
		}
	}
	return released, nil
}

func (input generationInput) generationWriteError(err error) error {
	if len(input.links) != 0 && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS)) {
		return fmt.Errorf("cannot prepare the current index for a dump with linked BSL files: %w. "+
			"Start this version of the server once with write access to this cache and the same --dump and traversal options. "+
			"Wait until search_code is ready, stop the server normally, then restore read-only access. "+
			"Alternatively, choose a separate writable --cache-dir.", err)
	}
	return err
}

// claimBuiltGeneration takes an ordinary post-adopt claim on an already-published
// generation, or nothing at all when the caller did not ask for one.
//
// Its callers all reach it holding a generation this process did NOT produce: the
// content-addressed build no-op, the loser of an adopt race, the migration that
// found the generation already there, and the migration in adoptFlatShards whose
// rename lost to a concurrent adopter. That last one used to be missing from this
// list, which also said «three callers» over four call sites; the situations are
// enumerated and not counted now, so the sentence cannot disagree with itself.
// They all go through the same
// claimOrServeUnprotected as the serve fast path rather than through registerReader
// directly. MEASURED, and it is why: with the bare registerReader here, `--reindex`
// against a read-only cache refused to serve ("force-rebuilding ... permission
// denied") while v1.12.0 served, because forceRebuildGeneration's drop is skipped,
// its build no-ops on the still-READY generation, and the claim lands here.
//
// The error result is retained because the signature is shared with the callers'
// own failure handling; claimOrServeUnprotected never produces one.
func claimBuiltGeneration(genDir string, claim buildClaim) (*readerRegistration, error) {
	if !claim {
		return nil, nil
	}
	return claimOrServeUnprotected(genDir), nil
}

func (input generationInput) checkPublication() error {
	if input.ctx != nil {
		if err := input.ctx.Err(); err != nil {
			return err
		}
	}
	return input.source.checkCurrentRoot()
}

func restorePreviousGeneration(previous, genDir string, err error) error {
	if previous != "" {
		if restoreErr := renameWithoutReplace(previous, genDir); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restoring prior generation from %s: %w", previous, restoreErr))
		}
	}
	return err
}

func removeReplacedGeneration(previous string) {
	if previous != "" {
		if err := os.RemoveAll(previous); err != nil {
			slog.Warn("reindex: could not remove the replaced generation", "path", previous, "error", err)
		}
	}
}

func verifyGenerationDocuments(shards []bleve.Index, names []string) error {
	missing := make(map[string]struct{}, len(names))
	for _, name := range names {
		missing[name] = struct{}{}
	}
	for i, shard := range shards {
		if len(missing) == 0 {
			break
		}
		if err := verifyShardDocuments(shard, missing); err != nil {
			return fmt.Errorf("reading document IDs from shard %d: %w", i, err)
		}
	}
	if len(missing) != 0 {
		return fmt.Errorf("индекс неполный: в шардах отсутствует %d из %d модулей манифеста. Перестройте индекс или выберите другой кеш", len(missing), len(names))
	}
	return nil
}

func verifyShardDocuments(shard bleve.Index, missing map[string]struct{}) error {
	index, err := shard.Advanced()
	if err != nil {
		return err
	}
	reader, err := index.Reader()
	if err != nil {
		return err
	}
	defer reader.Close()
	ids, err := reader.DocIDReaderAll()
	if err != nil {
		return err
	}
	defer ids.Close()
	for len(missing) != 0 {
		id, err := ids.Next()
		if err != nil || id == nil {
			return err
		}
		name, err := reader.ExternalID(id)
		if err != nil {
			return err
		}
		delete(missing, NFC(name))
	}
	return nil
}

func validateStagedGeneration(dir, genDir string, sourceHasModules bool) error {
	shards, err := openGenerationShards(genDir)
	if err != nil {
		return err
	}
	names, _, _, err := readGenerationNames(dir, genDir, shards, sourceHasModules)
	if err == nil {
		err = verifyGenerationDocuments(shards, names)
	}
	return errors.Join(err, closeCachedShards(shards))
}

// ForceRebuildGeneration builds a fresh copy for the current signature and
// replaces the old copy only when no live reader holds it. If the existing
// generation is protected, it remains usable and this call succeeds as before.
// Call PrepareServeGeneration when a reader claim must travel with the result.
func ForceRebuildGeneration(dir, cacheDir, gensig string) error {
	cpath, err := cachePath(dir, cacheDir)
	if err != nil {
		return fmt.Errorf("force-rebuild: no writable cache directory (set MCP_1C_CACHE_DIR to a writable path): %w", err)
	}
	opts := IndexOptions{}
	input, err := opts.observeGeneration(dir)
	if err != nil {
		return err
	}
	if input.sig != gensig {
		return fmt.Errorf("generation signature changed: requested %q, current %q", gensig, input.sig)
	}
	_, err = opts.forceRebuildGeneration(dir, cpath, input, noClaim)
	return err
}

func (opts IndexOptions) forceRebuildGeneration(dir, cpath string, input generationInput, claim buildClaim) (*readerRegistration, error) {
	input.force = true
	return opts.buildGeneration(dir, cpath, input, claim)
}

var buildFullGeneration = IndexOptions.buildSampledGenerationInto

// Build the shards and manifest synchronously, then release mutable shard
// handles before the publisher renames the directory.
func (opts IndexOptions) buildSampledGenerationInto(input generationInput, dumpDir, targetDir string) (*generationCertificate, error) {
	ctx, cancel := context.WithCancel(input.context())
	defer cancel()
	idx := &Index{
		dir:           dumpDir,
		progress:      input.progress,
		options:       opts,
		alias:         bleve.NewIndexAlias(),
		contentByName: make(map[string]cachedModule),
		pathByName:    make(map[string]string),
		pathToDocID:   make(map[string]string),
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
	}

	idx.reloadLayout.Store(&input.layout)
	var manifest *Manifest
	var source *sampledGenerationSource
	if (input.regular || len(input.links) != 0) && len(input.files) != 0 {
		root, err := os.OpenRoot(dumpDir)
		if err != nil {
			return nil, generationSourceError{err}
		}
		defer root.Close()
		manifest = input.generationManifest()
		source = &sampledGenerationSource{root: root, modules: make(map[string]*sampledGenerationModule, len(manifest.Files)), certify: input.regular}
		paths := make([]string, 0, len(manifest.Files))
		ids := make(map[string]string, len(manifest.Files))
		for _, file := range input.files {
			entry, indexed := manifest.Files[file.rel]
			if !indexed {
				continue
			}
			readPath := file.rel
			if link, ok := input.links[file.rel]; ok {
				readPath = link.target
			}
			source.modules[entry.DocID] = &sampledGenerationModule{rel: readPath, stamp: fileStamp{modTime: entry.ModTime, size: entry.Size}}
			paths = append(paths, file.rel)
			ids[file.rel] = entry.DocID
		}
		idx.installBSLPaths(dumpDir, paths, ids)
		idx.buildLoadedShards(targetDir, true, source, false, input.source)
	} else if input.source != nil {
		if err := idx.loadBSLPathsWithSource(dumpDir, input.source); err != nil {
			return nil, generationSourceError{err}
		}
		idx.buildLoadedShards(targetDir, true, nil, true, input.source)
	} else {
		idx.buildShards(targetDir, true, false)
	}
	if err := idx.BuildError(); err != nil {
		return nil, err
	}

	// Close the freshly-built shards: buildShardOffline opens each shard mutable
	// (LOCK_EX); they must be closed before the directory is renamed (Windows
	// cannot rename open files) and before any read-only reopen takes LOCK_SH.
	var firstErr error
	for _, s := range idx.shards {
		if s == nil {
			continue
		}
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if input.source != nil && len(idx.names) != input.source.modules {
		return nil, errors.Join(firstErr, errors.New("состав модулей изменился во время индексации. Повторите операцию"))
	}
	if firstErr != nil || manifest == nil || len(manifest.Files) == 0 {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !source.certify {
		return nil, manifest.Save(targetDir)
	}
	for rel, entry := range manifest.Files {
		entry.SHA256 = source.modules[entry.DocID].digest
		manifest.Files[rel] = entry
	}
	return saveCertifiedManifest(targetDir, manifest, 0)
}

// writeReadySentinel writes the READY sentinel into genDir. The file's PRESENCE
// is the authority that a generation is complete and adoptable; its contents are
// advisory (gensig + build timestamp + derivation version) for debugging, except
// the file=<size> <path> lines that checkGenerationFileSizes compares on open.
func writeReadySentinel(genDir, gensig string) error {
	return writeGenerationReady(genDir, gensig, genSigVersion, nil)
}

func writeGenerationReady(genDir, gensig string, version int, cert *generationCertificate) error {
	body := fmt.Sprintf("gensig=%s\ngensig_version=%d\nschema_version=%d\nzap_version=%d\nbuilt=%s\n",
		gensig, version, dumpIndexSchemaVersion, zapSegmentVersion,
		time.Now().UTC().Format(time.RFC3339))
	if cert != nil {
		body += fmt.Sprintf("seed_version=%d\ndelta_depth=%d\nmanifest_sha256=%s\n", generationSeedVersion, cert.depth, cert.manifest)
	}
	sizes, err := generationFileSizes(genDir)
	if err != nil {
		return err
	}
	return os.WriteFile(readySentinelPath(genDir), []byte(body+sizes), 0o644)
}

// generationFileSizes lists the shard files for READY. The shards are closed by
// now and never written again.
func generationFileSizes(genDir string) (string, error) {
	var body strings.Builder
	for _, dir := range cacheShardDirs(genDir) {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			// Not entry.Info: a Windows directory listing can report an old size.
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(genDir, path)
			if err != nil {
				return err
			}
			fmt.Fprintf(&body, "file=%d %s\n", info.Size(), filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return body.String(), nil
}

// checkGenerationFileSizes compares the shard files with the sizes in READY
// without reading them. A generation written before READY listed its files has
// nothing to compare and opens as it always did.
func checkGenerationFileSizes(genDir string) error {
	body, err := os.ReadFile(readySentinelPath(genDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // a private build has no READY yet
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", readySentinelName, err)
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		recorded, ok := strings.CutPrefix(line, "file=")
		if !ok {
			continue
		}
		size, name, _ := strings.Cut(recorded, " ")
		info, err := os.Stat(filepath.Join(genDir, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // a missing file fails its own open with an ordinary error
		}
		if err != nil {
			return fmt.Errorf("checking generation files: %w", err)
		}
		if strconv.FormatInt(info.Size(), 10) != size {
			return fmt.Errorf("%s has %d bytes instead of %s", name, info.Size(), size)
		}
	}
	return nil
}

// OpenForServe opens dir for serving, preferring the immutable generation path.
// If a READY generation for the current dump signature exists it is opened
// READ-ONLY (so N concurrent serves on the same dump coexist). If not, but a
// LEGACY flat cache exists, it is migrated to the generation layout in place
// (migrateFlatToGeneration — adopt the existing shards, or one-time build if
// adoption is unsafe) and the resulting generation is opened read-only. Only when
// neither a generation nor a flat cache is present does it fall back to the
// legacy flat NewIndex behavior. If migration fails after finding a flat cache,
// it can build a temporary in-memory index and leave the flat cache in place.
//
// Dumps containing BSL links need the current linked-generation signature.
// They build a generation when it is missing, independent of legacy flat data.
func OpenForServe(dir, cacheDir string) (*Index, error) {
	opts := IndexOptions{}
	input, err := opts.observeGeneration(dir)
	if err != nil {
		slog.Warn("dump: could not compute generation signature; using legacy flat cache",
			"dir", dir, "error", err)
		return NewIndex(dir, cacheDir, false)
	}
	cpath, err := opts.CacheDir(dir, cacheDir)
	if err != nil {
		return NewIndex(dir, cacheDir, false)
	}
	genDir := generationDir(cpath, input.sig)
	if generationReadyDir(genDir) {
		return (IndexOptions{}).openReadOnlyWithLayout(dir, cacheDir, genDir, nil, input.layout, input.hasIndexableModule, input.checkTime())
	}
	if len(input.links) != 0 {
		reg, err := opts.buildGeneration(dir, cpath, input, withClaim)
		if err != nil {
			return nil, err
		}
		return openClaimedGeneration(dir, cacheDir, input, reg)
	}
	_, reg, migrated, mErr := opts.migrateFlatToGeneration(dir, cpath, input, withClaim)
	var rollbackErr flatMigrationRollbackError
	var sourceErr generationSourceError
	if errors.As(mErr, &rollbackErr) || errors.As(mErr, &sourceErr) {
		return nil, mErr
	}
	if mErr != nil {
		slog.Warn("dump: flat→generation migration failed; building a temporary index in memory",
			"dir", dir, "error", mErr)
		idx := opts.newIndexState(dir, cacheDir)
		go func() {
			defer close(idx.done)
			idx.buildShards("", false, true)
			if err := idx.BuildError(); err != nil {
				idx.setBuildErr(fmt.Errorf("building an in-memory index: %w", errors.Join(err, mErr)))
			}
		}()
		return idx, nil
	}
	if migrated {
		return openClaimedGeneration(dir, cacheDir, input, reg)
	}
	return NewIndex(dir, cacheDir, false)
}

func openClaimedGeneration(dir, cacheDir string, input generationInput, reg *readerRegistration) (*Index, error) {
	gensig := input.sig
	if reg == nil {
		return nil, fmt.Errorf("the migrated generation %s carries no reader claim, so it cannot be served", gensig)
	}
	cpath, err := cachePath(dir, cacheDir)
	if err != nil {
		reg.Close()
		return nil, err
	}
	genDir := generationDir(cpath, gensig)
	if !generationReadyDir(genDir) {
		reg.Close()
		return nil, fmt.Errorf("generation %q is not ready (no %s sentinel at %s)",
			gensig, readySentinelName, genDir)
	}
	return (IndexOptions{}).openReadOnlyWithLayout(dir, cacheDir, genDir, reg, input.layout, input.hasIndexableModule, input.checkTime())
}

// migrateFlatToGeneration migrates an existing LEGACY flat cache (shard_* directly
// under the per-dump cache dir, no generation for the current signature yet) to
// the immutable generation layout, WITHOUT a full rebuild storm. It returns the
// current gensig, whether a READY generation for it now exists, and any error.
//
// It PREFERS adopting the existing flat shards as the first generation: a metadata
// move (rename) of each shard_* dir into g/<gensig>/ plus a READY sentinel, which
// is O(number-of-shards) and re-indexes nothing. It falls back to a one-time
// BuildGeneration (logged) ONLY when adoption is unsafe — the flat cache is in use
// by another process, has no compatible manifest, was built under a different
// index schema / zap format, or has drifted from the current dump. The build
// fallback never rewrites the flat cache in place and never touches a generation a
// live reader holds.
//
// Backward-compat: when there is nothing to migrate (no flat cache) it is a no-op
// (migrated=false) and the caller's legacy flat path still opens/builds normally;
// a failed adoption rolls the flat shards back so the flat cache remains openable.
//
// claim says whether the caller wants to come away HOLDING the generation. With
// withClaim every branch that produces one claims it while it is still private
// (adoptFlatShards writes the claim into its temp dir, buildGeneration into its
// own), so the caller never has to claim a generation that has already been
// visible in the arena. The branch that finds a generation ALREADY READY has no
// such phase and returns no claim, so its caller takes the ordinary post-adopt
// one. A non-nil registration is returned ONLY on a successful migrated=true.
func migrateFlatToGeneration(dir, cacheDir string, claim buildClaim) (string, *readerRegistration, bool, error) {
	cpath, err := cachePath(dir, cacheDir)
	if err != nil {
		return "", nil, false, err
	}
	opts := IndexOptions{}
	input, err := opts.observeGeneration(dir)
	if err != nil {
		return "", nil, false, fmt.Errorf("computing generation signature for migration: %w", err)
	}
	return opts.migrateFlatToGeneration(dir, cpath, input, claim)
}

type flatGenerationAdoption uint8

const (
	flatGenerationAbsent flatGenerationAdoption = iota
	flatGenerationIneligible
	flatGenerationReady
	flatGenerationMoved
	flatGenerationAdoptable
)

func (opts IndexOptions) adoptFlatGeneration(dir, cpath string, input generationInput, claim buildClaim) (*readerRegistration, flatGenerationAdoption, error) {
	genDir := generationDir(cpath, input.sig)
	if generationReadyDir(genDir) {
		reg, err := claimBuiltGeneration(genDir, claim)
		return reg, flatGenerationReady, err
	}
	shardDirs, manifest, status, err := checkFlatGeneration(dir, cpath, input)
	if err != nil && manifest != nil && !errors.Is(err, errDamagedShard) {
		slog.Info("Legacy flat cache not safely adoptable; leaving it in place", "gen", input.sig, "reason", fmt.Sprintf("flat shards do not match the manifest: %v", err))
		return nil, flatGenerationIneligible, nil
	}
	if err != nil || status != flatGenerationAdoptable {
		return nil, status, err
	}
	if err := opts.verifyGenerationSource(dir, input); err != nil {
		return nil, flatGenerationIneligible,
			generationSourceError{fmt.Errorf("verifying source before flat cache migration: %w", err)}
	}
	reg, moved, err := adoptFlatShards(cpath, input, shardDirs, manifest, claim)
	if err != nil {
		return nil, flatGenerationIneligible, fmt.Errorf("adopting flat cache as generation %q: %w", input.sig, err)
	}
	if moved {
		slog.Info("Migrated legacy flat cache to a generation by adopting its shards (no rebuild)",
			"gen", input.sig, "shards", len(shardDirs))
		return reg, flatGenerationMoved, nil
	}
	return reg, flatGenerationReady, nil
}

// checkFlatGeneration verifies whether the current flat cache may be adopted, without moving it.
func checkFlatGeneration(dir, cpath string, input generationInput) ([]string, *Manifest, flatGenerationAdoption, error) {
	shardDirs, err := canonicalCacheShardDirs(cpath)
	if err != nil {
		if errors.Is(err, errShardSetMismatch) {
			slog.Info("Legacy flat cache not safely adoptable; leaving it in place", "gen", input.sig, "reason", err)
			return nil, nil, flatGenerationIneligible, nil
		}
		return nil, nil, flatGenerationIneligible, fmt.Errorf("listing flat shards: %w", err)
	}
	if len(shardDirs) == 0 {
		manifest, err := LoadManifest(cpath)
		if err == nil && manifest != nil && len(manifest.Files) != 0 {
			return nil, nil, flatGenerationIneligible, nil
		}
		return nil, nil, flatGenerationAbsent, nil
	}

	if len(input.links) != 0 {
		// A legacy flat stamp has no evidence about the linked target that
		// supplied the cached text, even when both stat tuples match.
		return nil, nil, flatGenerationIneligible, nil
	}

	manifest, reason, err := flatCacheAdoptable(cpath, dir, input.layout)
	if err != nil {
		return nil, nil, flatGenerationIneligible, err
	}
	if manifest != nil {
		err := verifyFlatShards(shardDirs, manifest)
		if errors.Is(err, errDamagedShard) {
			err = flatAttachmentError(err)
		}
		if err != nil {
			return nil, manifest, flatGenerationIneligible, err
		}
	}
	if manifest == nil {
		slog.Info("Legacy flat cache not safely adoptable; leaving it in place", "gen", input.sig, "reason", reason)
		return nil, nil, flatGenerationIneligible, nil
	}
	return shardDirs, manifest, flatGenerationAdoptable, nil
}

func (opts IndexOptions) migrateFlatToGeneration(dir, cpath string, input generationInput, claim buildClaim) (string, *readerRegistration, bool, error) {
	reg, adoption, err := opts.adoptFlatGeneration(dir, cpath, input, claim)
	if err != nil {
		return input.sig, nil, false, err
	}
	if adoption != flatGenerationIneligible {
		ready := adoption != flatGenerationAbsent && generationReadyDir(generationDir(cpath, input.sig))
		if !ready {
			reg.Close()
			reg = nil
		}
		return input.sig, reg, ready, nil
	}
	// The migration API retains its full-build fallback. The normal serving
	// entry point owns its one build attempt separately.
	reg, err = opts.buildGeneration(dir, cpath, input, claim)
	if err != nil {
		return input.sig, nil, false, fmt.Errorf("building generation for migration: %w", err)
	}
	return input.sig, reg, generationReadyDir(generationDir(cpath, input.sig)), nil
}

// AdoptFlatGeneration is the exported entry point for the serve build-leader's
// flat→generation adoption shim. It attempts to migrate an existing LEGACY flat
// cache to the immutable generation layout via the cheap O(shards) adopt-by-rename
// (which also RECLAIMS the flat cache, since the shards are MOVED, not copied),
// falling back to a one-time build ONLY when adoption is unsafe — and NEVER to a
// flat NewIndex rebuild. It returns the current gensig, whether a READY generation
// for it now exists (true after an adopt or a one-time build), and any error.
//
// When there is no flat cache to migrate it is a no-op (migrated=false, err=nil):
// the caller is serving a genuinely cache-less dump and must build a fresh
// generation itself. Distinct from OpenForServe, this never builds a flat cache on
// a cache miss, so a build-leader can branch on "adopted vs needs-cold-build"
// WITHOUT regressing a fresh dump to the single-writer flat path.
//
// The flat-shard move is guarded by the read-cache lock (serve.lock): a flat cache
// another live process still serves is reported non-adoptable, so that process's
// memory-mapped shards are never moved out from under it.
//
// IT PUBLISHES AN UNCLAIMED GENERATION, so a caller that intends to SERVE the
// result must not use it: between this returning and that caller's claim the
// generation is READY and held by nobody, which is a legal target for every reaper
// in the arena. PrepareServeGeneration is the serving path and takes the claim
// with the migration instead. This entry point remains for callers that only want
// the flat cache reclaimed.
func AdoptFlatGeneration(dir, cacheDir string) (gensig string, migrated bool, err error) {
	gensig, _, migrated, err = migrateFlatToGeneration(dir, cacheDir, noClaim)
	return gensig, migrated, err
}

// flatCacheAdoptable reports whether the legacy flat cache under cpath can be
// SAFELY adopted as the generation for the current dump — i.e. moved into
// g/<gensig>/ and trusted to match that signature by construction — and, if not, a
// human-readable reason for the build fallback. Adoption is safe only when no
// other process holds the flat cache open, a version-compatible manifest is
// present, the manifest's schema+zap versions match the running binary, and the
// flat cache has not drifted from the current dump content.
func flatCacheAdoptable(cpath, dir string, layout extensionLayout) (*Manifest, string, error) {
	// A foreign process serving the flat cache (serve.lock) must not have its
	// shard files moved out from under it; build a separate generation instead. A
	// stale lock conservatively forces the (safe) build fallback rather than risk
	// corrupting a live process — at worst a one-time rebuild.
	if pid, present := readCacheLock(cpath); present && pid != os.Getpid() {
		return nil, fmt.Sprintf("flat cache is in use (serve.lock pid=%d)", pid), nil
	}

	m, err := LoadManifest(cpath)
	if err != nil {
		return nil, fmt.Sprintf("flat manifest unreadable: %v", err), nil
	}
	if m == nil {
		// No manifest (or an incompatible manifest version): cannot verify the flat
		// shards match the current dump+schema, so adopting them under this gensig
		// would be unfounded. Rebuild instead.
		return nil, "flat manifest missing or incompatible version", nil
	}
	if m.schemaVersion() != dumpIndexSchemaVersion || m.zapVersion() != zapSegmentVersion {
		return nil, fmt.Sprintf("flat cache schema/format mismatch (cache schema=%d zap=%d; current schema=%d zap=%d)",
			m.schemaVersion(), m.zapVersion(), dumpIndexSchemaVersion, zapSegmentVersion), nil
	}
	diff, paths, err := m.diffAndPaths(dir)
	if err != nil {
		return nil, "", generationSourceError{fmt.Errorf("checking the source before flat cache migration: %w", err)}
	}
	if !diff.Empty() {
		return nil, fmt.Sprintf("flat cache is stale (added=%d modified=%d deleted=%d)",
			len(diff.Added), len(diff.Modified), len(diff.Deleted)), nil
	}
	for path, id := range assignBSLDocIDs(paths, layout) {
		if m.Files[path].DocID != id {
			return nil, "flat cache document IDs differ from current extension ownership", nil
		}
	}
	return m, "", nil
}

// checkFlatShards compares per-shard document counts with the manifest's
// expected distribution across the shards present. It detects a missing
// nonempty shard, but cannot prove document identity or detect a missing empty
// tail when the remaining counts happen to match.
func checkFlatShards(shards []bleve.Index, manifest *Manifest) error {
	if len(shards) == 0 && len(manifest.Files) != 0 {
		return fmt.Errorf("%w: all shards are missing", errShardSetMismatch)
	}
	return verifyShardCounts(shards, generationShardCounts(manifest, len(shards)))
}

func verifyShardCounts(shards []bleve.Index, counts []uint64) error {
	for i, count := range counts {
		if err := validateShardCount(shards[i], count); err != nil {
			return fmt.Errorf("shard %d: %w", i, err)
		}
	}
	return nil
}

// RecoverableFlatCacheError identifies proven damage in a flat cache that matched
// the selected dump and the current index format. It preserves the original
// shard failure in the error chain.
type RecoverableFlatCacheError struct {
	cause error
	shard int
}

func (e *RecoverableFlatCacheError) Error() string { return e.cause.Error() }
func (e *RecoverableFlatCacheError) Unwrap() error { return e.cause }

// FlatCacheShard returns the index of the damaged shard within the flat cache.
func (e *RecoverableFlatCacheError) FlatCacheShard() int { return e.shard }

// verifyFlatShards opens the flat shards read-only for checkFlatShards.
func verifyFlatShards(shardDirs []string, manifest *Manifest) (err error) {
	shards, err := openCachedShards(shardDirs, true, defaultBoltTimeout)
	if err != nil {
		if shard, ok := flatShardToDiagnose(err); ok && flatShardHasZapVersionMismatch(shardDirs[shard]) {
			return &RecoverableFlatCacheError{
				cause: fmt.Errorf("opening shard %d: %w: active zap segment version differs from its snapshot", shard, errDamagedShard),
				shard: shard,
			}
		}
		var closeErr cachedShardCloseError
		var openErr cachedShardOpenError
		if errors.Is(err, errTruncatedStore) && !errors.As(err, &closeErr) && errors.As(err, &openErr) {
			return &RecoverableFlatCacheError{cause: err, shard: openErr.number}
		}
		return err
	}
	defer func() { err = errors.Join(err, closeCachedShards(shards)) }()
	return checkFlatShards(shards, manifest)
}

// flatCacheManifest reads the flat stamp once before opening any shards. An
// existing but unusable stamp has unknown provenance and is treated as stale.
// An absent stamp can come from an interrupted build of any layout or schema.
func flatCacheManifest(cpath string) (*Manifest, bool) {
	m, err := LoadManifest(cpath)
	if err == nil && m != nil {
		return m, m.schemaVersion() != dumpIndexSchemaVersion || m.zapVersion() != zapSegmentVersion
	}
	if _, statErr := os.Stat(manifestPath(cpath)); statErr != nil {
		return nil, false // no manifest on disk at all
	}
	// A manifest file exists and nothing usable came out of it. What schema wrote
	// the shards beside it is unknown, and "unknown" is not "mine".
	slog.Info("dump: the flat index cache has a manifest that cannot be read; treating the "+
		"cache as built under an unknown index schema", "path", cpath, "error", err)
	return nil, true
}

// adoptFlatShards adopts the legacy flat shards (shardDirs, all directly under
// cpath) as the immutable generation for gensig by MOVING them — not rebuilding
// them — into g/<gensig>/. It mirrors BuildGeneration's atomic-adopt invariant:
// the admitted flat manifest and the shards are renamed into a unique temp
// dir, the READY sentinel is written LAST, and the temp dir is renamed into place,
// so the generation only ever becomes visible already containing READY. The whole
// move is metadata-only (same filesystem), so adoption re-indexes nothing — the
// no-rebuild-storm guarantee.
//
// On any failure before the atomic adopt, the already-moved entries are renamed
// back so the flat cache is restored intact (a bypassed/failed migration must
// still leave an openable flat cache). If a concurrent migrator/builder adopts the
// same gensig first, this rolls back too and defers to that equivalent generation.
//
// claim mirrors buildGeneration's, for the same reason and at the same point: the
// claim is written into the temp dir BEFORE the atomic adopt, so the adopted
// generation enters the arena already held and is never observable as
// READY-and-unclaimed. On the concurrent-adopter branch there is no such phase —
// the generation being deferred to is someone else's, already published — so the
// claim taken there is the ordinary post-adopt one.
const flatMigrationPrefix = ".flat-migration-"

type flatMigrationRollbackError struct {
	stage          string
	cause, restore error
}

func (e flatMigrationRollbackError) Error() string {
	return fmt.Sprintf("legacy flat index migration stopped: %v. Restoring the original files failed: %v. "+
		"Keep %q with the original cache. Use a separate writable --cache-dir to rebuild from the dump.",
		e.cause, e.restore, e.stage)
}

func (e flatMigrationRollbackError) Unwrap() error { return e.restore }

type flatCacheMove struct{ from, to string }

var moveFlatCacheEntry = os.Rename
var moveEmptyMigrationStage = renameWithoutReplace

func createFlatMigrationStage(cpath, gensig string) (string, error) {
	cpath, err := filepath.Abs(cpath)
	if err != nil {
		return "", err
	}
	gensDir := generationsDir(cpath)
	if err := os.MkdirAll(gensDir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(gensDir, buildTmpPrefix+gensig+"-")
	if err != nil {
		return "", err
	}
	// The empty wrapper inherits access from the ordinary generation
	// parent. Move it outside both stock cleanup scopes before it can
	// contain the only copy of any flat cache file.
	stage := filepath.Join(filepath.Dir(cpath),
		flatMigrationPrefix+filepath.Base(cpath)+"-"+strings.TrimPrefix(filepath.Base(tmp), buildTmpPrefix))
	if err := moveEmptyMigrationStage(tmp, stage); err != nil {
		return "", errors.Join(err, os.Remove(tmp))
	}
	return stage, nil
}

func restoreFlatCache(cpath string, shardDirs []string, originalShards []fs.FileInfo, moved []flatCacheMove) error {
	if len(moved) == 0 {
		return nil
	}
	var failure error
	for i := len(moved) - 1; i >= 1; i-- {
		entry := moved[i]
		if err := renameWithoutReplace(entry.to, entry.from); err != nil {
			failure = errors.Join(failure, fmt.Errorf("restoring %q: %w", entry.from, err))
		}
	}
	// The admission manifest is restored only once the entire original shard
	// set is back, including any shard the failed forward move never took.
	if failure != nil {
		return failure
	}
	if !slices.Equal(cacheShardDirs(cpath), shardDirs) {
		return fmt.Errorf("the original flat shard set is no longer present")
	}
	for i, path := range shardDirs {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !os.SameFile(info, originalShards[i]) {
			return fmt.Errorf("flat shard %q has changed since admission", path)
		}
	}
	manifest := moved[0]
	if err := renameWithoutReplace(manifest.to, manifest.from); err != nil {
		return fmt.Errorf("restoring %q: %w", manifest.from, err)
	}
	return nil
}

func adoptFlatShards(cpath string, input generationInput, shardDirs []string, admitted *Manifest, claim buildClaim) (reg *readerRegistration, published bool, err error) {
	gensig := input.sig
	currentShards, err := canonicalCacheShardDirs(cpath)
	if err != nil {
		return nil, false, err
	}
	if !slices.Equal(currentShards, shardDirs) {
		return nil, false, fmt.Errorf("flat shard paths changed after admission")
	}
	originalShards := make([]fs.FileInfo, len(shardDirs))
	for i, path := range shardDirs {
		// File.Stat captures the identity now on Windows as well as Unix.
		file, err := os.Open(path)
		if err != nil {
			return nil, false, fmt.Errorf("opening admitted flat shard %q: %w", path, err)
		}
		info, statErr := file.Stat()
		if err := errors.Join(statErr, file.Close()); err != nil {
			return nil, false, fmt.Errorf("checking admitted flat shard %q: %w", path, err)
		}
		if !info.IsDir() {
			return nil, false, fmt.Errorf("admitted flat shard %q is no longer a directory", path)
		}
		originalShards[i] = info
	}
	stage, err := createFlatMigrationStage(cpath, gensig)
	if err != nil {
		return nil, false, fmt.Errorf("creating protected migration staging: %w", err)
	}
	genDir := generationDir(cpath, gensig)
	var moved []flatCacheMove
	var publicationLost bool
	defer func() {
		if published {
			return
		}
		if restoreErr := restoreFlatCache(cpath, shardDirs, originalShards, moved); restoreErr != nil {
			err = flatMigrationRollbackError{stage: stage, cause: err, restore: restoreErr}
			return
		}
		if rmErr := os.RemoveAll(stage); rmErr != nil {
			slog.Warn("migration: could not remove stage after restoring the flat cache", "path", stage, "error", rmErr)
		}
		if publicationLost {
			if existing, found := claimReadyGeneration(genDir, claim); found {
				reg, err = existing, nil
			}
		}
	}()

	// Move and verify the admitted stamp before taking any shard. A writer
	// must remove that same stamp before it can change the shards.
	src, dst := manifestPath(cpath), manifestPath(stage)
	if err := moveFlatCacheEntry(src, dst); err != nil {
		return nil, false, fmt.Errorf("moving admitted flat manifest: %w", err)
	}
	moved = append(moved, flatCacheMove{from: src, to: dst})
	manifest, err := LoadManifest(stage)
	if err != nil {
		return nil, false, err
	}
	if manifest == nil || !manifest.sameRevision(admitted) {
		return nil, false, fmt.Errorf("flat manifest changed after admission")
	}

	for _, sd := range shardDirs {
		dst := filepath.Join(stage, filepath.Base(sd))
		if err := moveFlatCacheEntry(sd, dst); err != nil {
			return nil, false, fmt.Errorf("moving flat shard %s: %w", filepath.Base(sd), err)
		}
		moved = append(moved, flatCacheMove{from: sd, to: dst})
	}

	if err := writeReadySentinel(stage, gensig); err != nil {
		return nil, false, fmt.Errorf("writing READY sentinel: %w", err)
	}
	if claim {
		if reg, err = claimReader(stage, genDir); err != nil {
			return nil, false, fmt.Errorf("claiming the generation %q this migration adopted: %w", gensig, err)
		}
	}

	if err := input.checkPublication(); err != nil {
		reg.Close()
		return nil, false, migrationPublicationError(err)
	}
	reg, published, publicationLost, err = input.publishGeneration(cpath, stage, claim, reg, true)
	return reg, published, migrationPublicationError(err)
}

func migrationPublicationError(err error) error {
	if errors.Is(err, ErrDumpSourceChanged) {
		return generationSourceError{err}
	}
	return err
}

// fileExists reports whether path exists and is a regular file.
func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}
