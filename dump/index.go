package dump

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	stdunicode "unicode"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
	"github.com/blevesearch/bleve/v2/search/query"
	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

// utf8BOM is the 3-byte UTF-8 Byte Order Mark (U+FEFF) that 1C DumpConfigToFiles
// prepends to BSL files. It must be stripped before indexing or returning content.
const utf8BOM = "\xEF\xBB\xBF"

// showProgress controls whether this package prints progress and info messages
// to stderr. When false (the default, matching the cautious v1.6.1 behaviour),
// no stderr writes are performed, so strict MCP clients do not see them as
// errors. When true, the v1.6.0 progress ticker and informational lines are
// restored for interactive terminal launches.
var showProgress atomic.Bool

// SetShowProgress toggles progress output on stderr. Called from main once the
// effective TTY mode is known (pipe/terminal plus --quiet/--verbose overrides).
func SetShowProgress(v bool) { showProgress.Store(v) }

// stripBOM removes the UTF-8 BOM prefix from s if present.
func stripBOM(s string) string {
	return strings.TrimPrefix(s, utf8BOM)
}

// readErrLogInterval bounds how often module-read-error warnings are emitted, so
// a broadly unreadable dump (a locked directory, an antivirus quarantine, a
// paused cloud-sync folder) cannot flood the log with one line per file.
const readErrLogInterval = 5 * time.Second

// readRetryDelay is the pause before the single retry readModuleContent makes
// when a file read fails. Transient Windows file locks (antivirus / OneDrive /
// the OS search indexer briefly holding the handle) usually clear within it.
const readRetryDelay = 50 * time.Millisecond

var (
	readErrLogLast       atomic.Int64 // UnixNano of the last emitted read-error warning
	readErrLogSuppressed atomic.Int64 // read-error warnings suppressed since the last emit
)

// warnModuleReadErr emits a rate-limited warning that a module file could not be
// read, so its exclusion from a build or a search result is observable instead of
// a silent false-negative. At most one warning per readErrLogInterval is emitted;
// the number suppressed in between is folded into the next emitted line.
func warnModuleReadErr(path string, err error) {
	now := time.Now().UnixNano()
	prev := readErrLogLast.Load()
	if now-prev < int64(readErrLogInterval) || !readErrLogLast.CompareAndSwap(prev, now) {
		readErrLogSuppressed.Add(1)
		return
	}
	slog.Warn("dump: module file unreadable, excluded from this result "+
		"(check file lock / antivirus / cloud-sync)",
		"path", path,
		"error", err,
		"suppressed_since_last", readErrLogSuppressed.Swap(0))
}

// readModuleContent reads a BSL module's source from disk and strips the UTF-8
// BOM. It retries once after a short pause on failure, because module files are
// occasionally locked for a moment by antivirus / cloud-sync / the OS search
// indexer (common on Windows). If the read still fails the module is reported as
// unavailable (so callers exclude it) and a rate-limited warning is logged — the
// file does not silently disappear from results without a trace.
func readModuleContent(path string) (string, bool) {
	content, err := readModuleContentErr(path)
	return content, err == nil
}

// readModuleContentErr is readModuleContent with the failure kept, so a caller
// that draws a CONCLUSION from the failure can see what the failure was.
func readModuleContentErr(path string) (string, error) {
	data, err := retryModuleRead(path, func() ([]byte, error) { return os.ReadFile(path) })
	if err != nil {
		return "", err
	}
	return stripBOM(string(data)), nil
}

type sampledModule struct {
	data  []byte
	stamp fileStamp
}

// readStampedModule takes the manifest stamp from the same open file as its
// bytes. Retrying an interrupted open/read samples the revision again.
func readStampedModule(path string, open func(string) (*os.File, error), expected *fileStamp) (sampledModule, error) {
	return retryModuleRead(path, func() (sampledModule, error) {
		file, err := open(path)
		if err != nil {
			return sampledModule{}, err
		}
		defer file.Close()
		stamp, err := moduleReadStamp(file, expected)
		if err != nil {
			return sampledModule{}, err
		}
		if stamp.size < 0 || stamp.size >= int64(math.MaxInt) {
			return sampledModule{}, fmt.Errorf("invalid size %d for module %q", stamp.size, path)
		}
		// Read one extra byte to detect growth without retaining it.
		data := make([]byte, int(stamp.size)+1)
		n, err := io.ReadFull(file, data)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return sampledModule{}, err
		}
		if int64(n) != stamp.size {
			return sampledModule{}, fmt.Errorf("%w: size of %q changed during indexing", ErrGenerationSourceMoved, path)
		}
		return sampledModule{data: data[:n], stamp: stamp}, nil
	})
}

func moduleReadStamp(file *os.File, expected *fileStamp) (fileStamp, error) {
	info, err := file.Stat()
	if err != nil {
		return fileStamp{}, err
	}
	stamp := stampOf(info)
	if expected != nil && stamp != *expected {
		return fileStamp{}, fmt.Errorf("%w: revision of %q changed before reading", ErrGenerationSourceMoved, file.Name())
	}
	return stamp, nil
}

func retryModuleRead[T any](path string, read func() (T, error)) (T, error) {
	data, err := read()
	// A temporary access error can clear. Confirmed movement invalidates
	// the sampled revision even if the next read would succeed.
	if err == nil || errors.Is(err, ErrGenerationSourceMoved) {
		return data, err
	}
	time.Sleep(readRetryDelay)
	data, err = read()
	if err != nil && !errors.Is(err, ErrGenerationSourceMoved) {
		warnModuleReadErr(path, err)
	}
	return data, err
}

// readFailureSaysSomethingAboutTheFile reports whether a failed module read is
// evidence ABOUT THAT FILE, which is the only kind of failure the negative set may
// record.
//
// EMFILE AND ENFILE ARE FACTS ABOUT THE PROCESS AND THE MACHINE. "too many open
// files" means this process (EMFILE) or the whole system (ENFILE) has no file
// descriptor left; the path in the error is simply whichever open happened to be
// the one that ran out. Recording it in a per-key set turns a momentary resource
// state into a permanent verdict on an arbitrary file, and the scan that produces
// it opens candidates in parallel chunks, so a single burst can condemn a whole
// chunk of the index at once. Every mode then refuses those modules until a
// reload, over a condition that cleared the instant the descriptors came back.
// They are the loudest members of a wider class; see the last two paragraphs for
// the rest of it and for why this is still a denylist.
//
// EVERYTHING ELSE IS KEPT. A permission that was taken away, a sharing violation
// from antivirus, an I/O error: those are properties of the file or of its
// storage, they do not clear because some other work finished, and refusing them
// for the rest of the generation is what the set was measured and built for. A
// hold that outlasts the single retry therefore still costs one reload_dump; that
// is a stale conclusion rather than an unfounded one, the remedy is the one the
// product already offers, and a consumer's answer now names the modules it could
// not open (SearchStats.Unscanned) instead of losing them in silence.
//
// AN EXPIRY WAS CONSIDERED AND NOT ADDED. It would clear the stale case too, but
// it buys that with a clock and a tuning constant on a path whose whole job is to
// avoid one readRetryDelay pause, and it would not fix the case above: a descriptor
// burst would still condemn a chunk of the index, just for a shorter while. The
// wrong entry is better not written than written and later forgotten.
//
// THE TRANSIENT CLASS IS THE STANDARD LIBRARY'S, NOT A LIST KEPT HERE. Two errnos
// was never the whole class: a kernel that cannot allocate (ENOMEM), an
// interrupted read (EINTR), a mount that did not answer (ETIMEDOUT) and a handle
// that went stale (ESTALE) are all states of the process, the machine or the
// transport, and each was recorded as a durable verdict on a file nothing had
// learned anything about. syscall.Errno.Temporary() already names that class and
// is maintained per platform by the toolchain, so it is asked rather than copied;
// a transient errno added upstream is then excluded without this file being
// edited. The gaps Temporary() does not cover are named explicitly, and they are
// namedTransientErrnos in full: ENFILE, which unix includes and WINDOWS DOES NOT
// (syscall/syscall_windows.go's Temporary is EINTR || EMFILE || Timeout); ENOMEM,
// which no platform includes; and ESTALE, which no platform includes either.
//
// THIS PARAGRAPH USED TO COUNT TWO OF THEM and set ESTALE apart as «excluded on
// its own footing», which read as a different kind of entry. ESTALE does have a
// second reason - a remount clears it with nothing about the file having changed
// - but it is uncovered by Temporary() exactly as ENOMEM is, so it is named for
// the same reason as the other two and the list is the count.
//
// AND IT IS STILL A DENYLIST, which is a decision and not an omission. The
// alternative was an allowlist of file-shaped errnos, defaulting to «do not
// record», which is the safer default in the abstract: a wrong record removes the
// module from every mode until reload_dump, a wrong non-record costs one
// readRetryDelay. It was rejected on WINDOWS EVIDENCE. The commonest real hold on
// this product's dumps is antivirus or cloud sync keeping the file open, and
// Windows delivers that as ERROR_SHARING_VIOLATION, which the standard syscall
// package does not export and which fs.ErrPermission does not match: that arm of
// syscall/syscall_windows.go's Errno.Is lists ERROR_ACCESS_DENIED, EACCES and
// EPERM and nothing else. A portable allowlist would therefore have stopped
// recording precisely the case the set was built for, on the platform it matters
// most on, and would have replaced a correct verdict with a readRetryDelay on
// every call for every held file. An unrecognised failure keeps recording.
func readFailureSaysSomethingAboutTheFile(err error) bool {
	if errors.Is(err, ErrGenerationSourceMoved) {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno.Temporary() {
		return false
	}
	return !isNamedTransient(err)
}

// namedTransientErrnos are the errnos this file names for itself, because
// syscall.Errno.Temporary() does not answer for them on every platform.
var namedTransientErrnos = []syscall.Errno{syscall.ENFILE, syscall.ENOMEM, syscall.ESTALE}

// isNamedTransient is the arm of readFailureSaysSomethingAboutTheFile that does
// NOT consult Temporary(), split out so it can be tested where its effect is
// invisible.
//
// ENFILE IS DECIDED HERE ONLY ON WINDOWS, and that used to make it undefended.
// Unix Temporary() already returns true for ENFILE, so on every machine this
// project's tests run on, the first arm of the predicate answers first and
// deleting ENFILE from namedTransientErrnos changed no result: the dump suite
// stayed green and GOOS=windows go vet exited 0, because vet does not run tests.
// CI does not close that gap: .github/workflows/release.yml holds the only job in
// this repository that runs tests, `runs-on: ubuntu-latest` with
// `go test ./... -v -race`, and windows appears in that file only as a value of
// the BUILD job's goos matrix. `windows-latest` appears in no revision of
// .github/ in this repository's history, so NO TEST HERE RUNS ON WINDOWS.
//
// What can be tested anywhere is this function, because it is the same code on
// every platform: only Temporary() differs. It is called directly by
// dump/unreadable_read_failure_kind_test.go:TestTheNamedArmAnswersWithoutAskingTemporary,
// so the entry Windows depends on is pinned by a run on the machine the tests do
// happen on. That is the whole of the protection claimed for it; the Windows path
// itself remains untested.
func isNamedTransient(err error) bool {
	for _, transient := range namedTransientErrnos {
		if errors.Is(err, transient) {
			return true
		}
	}
	return false
}

// refusedAsUnreadable reports whether this key is already known to name a file
// that is there and cannot be opened. See Index.unreadable.
//
// A HIT HERE RETURNS BEFORE readModuleContentErr, SO IT DOES NOT LOG, and that is
// accepted rather than overlooked. warnModuleReadErr fires inside the read, so a
// module that stays locked is warned about ONCE per generation and then silently
// for the rest of it. Three things make that the right trade rather than a lost
// signal: the warning is globally rate limited to one line per readErrLogInterval
// anyway, so repetition was never going to be visible; the fact now travels in the
// ANSWER instead of only in the log, because every literal search counts the
// candidates it could not open into SearchStats.Unscanned and a consumer names
// them; and the failures that are worth seeing REPEATED are the transient ones,
// which readFailureSaysSomethingAboutTheFile keeps out of this set, so they reach
// the read and the log on every call.
func (idx *Index) refusedAsUnreadable(id string) bool {
	idx.contentMu.RLock()
	_, refused := idx.unreadable[id]
	idx.contentMu.RUnlock()
	return refused
}

// noteUnreadable records that this key's file could not be opened, so the next
// caller is refused without spending readRetryDelay again.
func (idx *Index) noteUnreadable(id string) {
	idx.contentMu.Lock()
	if idx.unreadable == nil {
		idx.unreadable = make(map[string]struct{})
	}
	idx.unreadable[id] = struct{}{}
	idx.contentMu.Unlock()
}

// forgetUnreadable drops the whole set, so every key is tried against the disk
// again. It is called wherever a generation is swapped AND on every reload,
// including the reload that finds nothing to do; see Index.unreadable for why the
// second one is not redundant.
func (idx *Index) forgetUnreadable() {
	idx.contentMu.Lock()
	idx.unreadable = nil
	idx.contentMu.Unlock()
}

// fileStamp identifies a revision of a file by its modification time (in
// milliseconds since the epoch) and its size. It is deliberately the same pair
// Manifest.Diff compares to decide that a .bsl changed on disk (manifest.go), so
// the in-memory content cache and the incremental indexer agree on what "the
// file changed" means instead of each carrying its own notion.
//
// Two edits that land in the same millisecond AND keep the byte count identical
// are indistinguishable by this pair; that limit is inherited from the manifest
// and is not introduced here.
type fileStamp struct {
	modTime int64
	size    int64
}

// stampOf builds the stamp of an already-stat'ed file.
func stampOf(info os.FileInfo) fileStamp {
	return fileStamp{modTime: info.ModTime().UnixMilli(), size: info.Size()}
}

// statStamp stats path and returns its stamp. ok is false when the file cannot
// be stat'ed at all (removed, permission denied, a racing rename), so callers
// fail closed and treat the revision as unknown rather than as unchanged.
func statStamp(path string) (fileStamp, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}, false
	}
	return stampOf(info), true
}

// cachedModule is one entry of the lazy content cache.
//
// fromFile marks an entry that was read from a file under the dump root and can
// therefore be revalidated against stamp. It is false for documents ingested at
// runtime through IndexDoc / IndexDocWithMeta: those have no file behind them,
// so there is nothing to compare against and they are always served as stored.
type cachedModule struct {
	content  string
	stamp    fileStamp
	fromFile bool
	source   moduleFileSource
	revision uint64
	methods  *smartMethodIndex
}

type moduleFileSource struct {
	path   string
	notice *attachmentNotice
}

// resolveReal returns the absolute, fully symlink-resolved form of p. It returns
// ok=false when the path cannot be resolved (missing file, dangling symlink, or a
// race), so callers fail closed rather than trusting an unresolved path.
func resolveReal(p string) (string, bool) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	return real, true
}

// pathWithinRoot reports whether the file at path, with every symlink resolved,
// lies inside root (also resolved). It mirrors the EvalSymlinks containment used
// by the depgraph / compat dump-path validators: an in-root file — including an
// in-root symlink whose target stays under root — is contained and served, while
// a symlink whose real target escapes root is refused. Both sides are resolved so
// a symlinked root (e.g. macOS /var -> /private/var) does not cause a false
// mismatch. Anything that fails to resolve is treated as NOT contained.
//
// This guards against a malicious dump smuggling an outside host file in as a
// .bsl symlink (e.g. CommonModules/X/Ext/Module.bsl -> /etc/passwd), which would
// otherwise be read verbatim and exposed through search_code / GetContent.
func pathWithinRoot(root, path string) bool {
	rootReal, ok := resolveReal(root)
	if !ok {
		return false
	}
	pathReal, ok := resolveReal(path)
	if !ok {
		return false
	}
	return withinResolvedRoot(rootReal, pathReal)
}

func withinResolvedRoot(rootReal, pathReal string) bool {
	return rootReal != "" && (pathReal == rootReal || strings.HasPrefix(pathReal, rootReal+string(filepath.Separator)))
}

// Match represents a single search hit in a BSL module.
type Match struct {
	Module string // Human-readable module path (e.g. "Документ.РеализацияТоваров.МодульОбъекта")
	// Line is the 1-based line number of the match, or 0 when the module matched
	// but no line of its current content could be identified as the hit (smart
	// mode only; regex and exact always report a real line). Context is empty
	// whenever Line is 0, because there is no line to quote.
	Line    int
	Context string  // Surrounding lines for context, each cut at MaxContextLineLength
	Score   float64 // BM25 relevance score (smart mode only)
	// LinesMatched is how many lines of this module carry the query, of which
	// Line is the one shown. SMART MODE ONLY, and it is the answer to a customer
	// report: smart ranks MODULES and returns one line from each, so a call site
	// on line 199 was in the answer while the definition on line 1198 of the same
	// module was not, and nothing said the rest existed. It is 0 in regex and
	// exact, where every matching line is its own Match and the number would be
	// the same 1 on every row.
	//
	// It is counted by the scan that already runs to choose Line, so it costs
	// nothing extra, and it counts by the SAME rule that scan uses: a line carries
	// the query when it holds a word of it as a word of the index, or several words of
	// it as written inside a dotted name, and, if the line shown holds a part of the
	// query as it is written, holds one that way too. When no line does, a synonym and
	// a substring are tried in turn, see chooseLine.
	// Queries expanded for a synonym collision count both forms together.
	LinesMatched int
}

// splitLines splits module text into lines without their terminators. Designer's
// DumpConfigToFiles writes modules with CRLF, so splitting on "\n" alone leaves a
// trailing "\r" on every line: a regex anchored with `$` then matches nothing and
// the carriage return leaks into the context shown to the client.
func splitLines(content string) []string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// extractContext returns lines around the given index with a context window, each
// cut at MaxContextLineLength. The match in the line at idx starts at character first
// and is length characters long, both are needed only when that line has to be cut.
func extractContext(lines []string, idx, window, first, length int) string {
	start := max(idx-window, 0)
	end := min(idx+window+1, len(lines))
	shown := slices.Clone(lines[start:end])
	for i, line := range shown {
		if start+i == idx {
			shown[i] = clipLine(line, first, length)
		} else {
			shown[i] = clipLine(line, 0, 0)
		}
	}
	return strings.Join(shown, "\n")
}

// moduleNameSuffixes maps BSL file names to their module type suffix.
// The lookup key is the bare file name (last path segment), so each entry
// covers both the XML dump layout (.../Ext/<File>.bsl) and the EDT layout
// (.../<File>.bsl).
var moduleNameSuffixes = map[string]string{
	"ObjectModule.bsl":       "МодульОбъекта",
	"ManagerModule.bsl":      "МодульМенеджера",
	"Module.bsl":             "МодульФормы",
	"RecordSetModule.bsl":    "МодульНабораЗаписей",
	"CommandModule.bsl":      "МодульКоманды",
	"ValueManagerModule.bsl": "МодульМенеджераЗначения",
}

// subdirSegmentNames maps a dump path subdirectory to the Russian segment that
// names its child in a module name. A path passing through such a subdirectory
// gets an extra ".<segment>.<childName>." inserted (e.g. Forms/ФормаДок ->
// ".Форма.ФормаДок.").
//
// The four kinds below Commands are NESTED KINDS: they have no top-level dump
// directory, so their only home is inside the parent's, and a path through one
// carries the extra pair whether or not this table knows it.
//
// Every Russian name here is the one testdata/nested_kind_dirs.txt cites from the
// platform type reference, and TestNestedKindNamesAreCitedAndOwnedByTheirParent
// compares the two.
var subdirSegmentNames = map[string]string{
	"Forms":           "Форма",
	"Commands":        "Команда",
	"Recalculations":  "Перерасчет",
	"Tables":          "Таблица",
	"Cubes":           "Куб",
	"DimensionTables": "ТаблицаИзмерения",
}

// plainModuleDirs lists the dump directories whose object stores its OWN module
// in a file literally named Module.bsl. moduleNameSuffixes maps "Module.bsl" to
// "МодульФормы" because that is what the name means for every kind that has
// forms; for these kinds the same file name is the object module and the suffix
// must be "Модуль" instead.
//
// MEMBERSHIP IS A RULE NOW, NOT A LIST OF THREE THINGS THAT TURNED UP. The three
// original members were added one at a time as each was noticed, which is a
// process with no end and no way to tell whether it has one. The property that
// actually decides it is in the platform's own type reference: a metadata object
// gets a plain "Модуль" here exactly when its ОбъектМетаданных page carries a
// «Модуль» property and no «Формы» property.
//
//	ОбщийМодуль  Модуль yes  Формы no      HTTPСервис  Модуль yes  Формы no
//	WebСервис    Модуль yes  Формы no      Бот         Модуль yes  Формы no
//	Справочник   Модуль no   Формы yes     Обработка   Модуль no   Формы yes
//
// The property tables those rows are read from are snapshotted in
// testdata/metadata_kind_properties.txt and checked against this map by
// TestPlainModuleDirsIsTheKindsWithAModuleAndNoForms, so the fourth member is not
// a fourth thing that turned up either.
//
// Bots is that fourth member. «Объект метаданных: Бот» has properties Имя,
// Комментарий, ОбъектРасширяемойКонфигурации, ПринадлежностьОбъекта, Синоним,
// СтандартныеРеквизиты, Картинка, МОДУЛЬ, Предопределенный, and no Формы; the
// platform also documents a «Модуль бота» type with five handler methods. Without
// this entry Bots/<Имя>/Ext/Module.bsl keyed as "Бот.<Имя>.МодульФормы", a wrong
// module type on the half of the key a user reads.
//
// NOT EXERCISED AGAINST A REAL ARTEFACT, and that is stated rather than left out.
// No dump on this machine contains a Bots directory and dumps/dump_2's
// Configuration.xml does not declare the kind, so the evidence is the platform type
// reference and nothing else.
//
// CommonForms is deliberately NOT here, and the reason is the path and not the
// property: its module is Ext/FORM/Module.bsl, one segment deeper, and it really
// is a form module.
//
// Membership here only ever narrows a suffix from "МодульФормы" to "Модуль"; the
// prefix is unaffected.
// IntegrationServices and WebSocketClients are the fifth and sixth members, and
// they arrive by the rule rather than by being noticed: «ОбъектМетаданных:
// СервисИнтеграции» carries Модуль and no Формы, and so does «ОбъектМетаданных:
// WebSocketКлиент». Both pages are snapshotted in the fixture the rule test reads.
//
// ExternalDataSources is deliberately NOT here, and by the same rule: its kind has
// no «Модуль» property, so its Ext/Module.bsl is not an object module and the entry
// would be an invention. It gets a dumpDirNames prefix and nothing else.
var plainModuleDirs = map[string]bool{
	"CommonModules":       true,
	"HTTPServices":        true,
	"WebServices":         true,
	"Bots":                true,
	"IntegrationServices": true,
	"WebSocketClients":    true,
}

// ownModuleType is the module type of the Module.bsl an object of a kind in
// plainModuleDirs holds outside a form: the object's own module.
const ownModuleType = "Модуль"

// configModuleDirName is the top-level dump directory that holds the modules of
// the CONFIGURATION itself. Unlike every other top-level directory it is not a
// metadata kind: its .bsl files sit directly inside it, with no <objectName>
// level in between, so it must never get a dumpDirNames entry.
const configModuleDirName = "Ext"

// configModulePrefix is the key prefix for those modules. It stands in the slot
// a metadata kind occupies for every other module, because the owner of these
// four files is the configuration as a whole.
const configModulePrefix = "Конфигурация"

// configModuleSuffix is the module type of those modules, the third and last
// segment of their key. Both consumers that split a docID (parseModuleName and
// PathIndex.AddEntry) fill the module-type slot only from three segments up, so
// a shorter key would leave that slot empty and no module-type filter could ever
// select these four. Inside an extension the "ext.<ext>." prefix pushes the same
// key past that threshold, so a shorter shape would also make one logical module
// answer filters differently depending on where it lives.
//
// "Модуль" is not new vocabulary invented for this slot: moduleNameSuffixes and
// the plainModuleDirs rule above already give exactly this type to an object's
// own Module.bsl (ОбщийМодуль.ОбщегоНазначения.Модуль), and it is already one of
// the values documented for the "module" filter in tools/search.go.
const configModuleSuffix = "Модуль"

// configModuleNames maps the file names found directly under configModuleDirName
// to the Russian names of the configuration modules they hold. They are the .bsl
// files that directory holds; it is NOT limited to them, and saying that it was
// limited to them was wrong: a real dump keeps XML descriptions, sub-directories
// and .bin files beside them. The map is keyed by name, so the extra entries never
// reach it.
//
// HOW MANY ENTRIES THAT DIRECTORY HAS IS DELIBERATELY NOT WRITTEN DOWN. It is a
// property of one machine's dumps, nothing in this tree resolves it, and the
// figure that stood here disagreed with the breakdown printed beside it in both
// directions at once: it counted a macOS .DS_Store as a dump entry, and its own
// list left a sub-directory out. Neither figure is restated.
//
// The Russian names are the property names of the platform type
// ОбъектМетаданныхКонфигурация, recorded in
// testdata/config_metadata_properties.txt (lines 49-52). The English-to-Russian
// pairing is by literal component correspondence, which is unambiguous here:
// each English name shares exactly one Russian counterpart (session -> Сеанс,
// managed application -> УправляемоеПриложение, external connection ->
// ВнешнееСоединение, ordinary application -> ОбычноеПриложение).
var configModuleNames = map[string]string{
	"ManagedApplicationModule.bsl":  "МодульУправляемогоПриложения",
	"SessionModule.bsl":             "МодульСеанса",
	"ExternalConnectionModule.bsl":  "МодульВнешнегоСоединения",
	"OrdinaryApplicationModule.bsl": "МодульОбычногоПриложения",
}

// moduleFileByStem maps a module file name without ".bsl", in lowercase, to the
// platform's spelling of the file ("objectmodule" -> "ObjectModule.bsl"). It is
// the one table both sides read a module file name through: the type of a dump
// module (moduleFileOf) and the module filter (ModuleNameRu, moduleTypesOf), so
// a file and a filter name a module the same way whatever their case.
var moduleFileByStem = func() map[string]string {
	m := make(map[string]string, len(moduleNameSuffixes))
	for file := range moduleNameSuffixes {
		m[strings.ToLower(strings.TrimSuffix(file, ".bsl"))] = file
	}
	return m
}()

// ModuleNameRu resolves a module type name to the Russian module type the index
// stores. It is the one translation of a module type: a module filter is
// recognised through it (moduleTypesOf). An English module name
// ("ObjectModule", "ManagerModule") is mapped case-insensitively; anything else,
// including a Russian name, "FormModule" and the configuration modules
// ("SessionModule"), is returned unchanged. So is "Module", which names a file
// and not one type: see moduleTypesOf. configModuleNames is left out on
// purpose: a configuration module is keyed Конфигурация.МодульСеанса.Модуль, its
// name stands in the object slot and its module type is configModuleSuffix.
func ModuleNameRu(module string) string {
	if file, ok := moduleFileByStem[strings.ToLower(module)]; ok && file != "Module.bsl" {
		return moduleNameSuffixes[file]
	}
	return module
}

// moduleFileName is the English name ModuleNameRu leaves alone, lowercase: the
// name of the file Module.bsl.
const moduleFileName = "module"

// moduleFileTypes are the two module types a file named Module.bsl is stored
// under: a form module, and for the kinds in plainModuleDirs the object's own
// module.
var moduleFileTypes = []string{moduleNameSuffixes["Module.bsl"], ownModuleType}

// moduleTypeNames is the set of module types a key carries: the types of
// moduleNameSuffixes, ownModuleType and configModuleSuffix.
var moduleTypeNames = func() map[string]bool {
	m := make(map[string]bool, len(moduleNameSuffixes)+2)
	for _, ru := range moduleNameSuffixes {
		m[ru] = true
	}
	m[ownModuleType] = true
	m[configModuleSuffix] = true
	return m
}()

// moduleTypesOf returns the module types a module filter names, or nil when it
// names none. It is the one place a module filter is recognised: the filter is
// composed (NFC) and the spaces around it are ignored, and then every name
// stands for the one type ModuleNameRu resolves it to, except "Module" in any
// case, which is a file name and stands for both types that file holds. A value
// it does not recognise is no alias and selects by its exact spelling alone.
func moduleTypesOf(filter string) []string {
	name := strings.TrimSpace(NFC(filter))
	if strings.ToLower(name) == moduleFileName {
		return moduleFileTypes
	}
	if ru := ModuleNameRu(name); moduleTypeNames[ru] {
		return []string{ru}
	}
	return nil
}

// bslStem returns a file name without its ".bsl" extension, which is matched in
// any case, as the dump walk matches it.
func bslStem(fileName string) string {
	if n := len(fileName) - len(".bsl"); n >= 0 && strings.EqualFold(fileName[n:], ".bsl") {
		return fileName[:n]
	}
	return fileName
}

// moduleFileOf returns the platform's spelling of a module file name given in
// any case ("objectmodule.bsl", "MODULE.BSL"), and false when it names no module
// file.
func moduleFileOf(fileName string) (string, bool) {
	file, ok := moduleFileByStem[strings.ToLower(bslStem(fileName))]
	return file, ok
}

// plainModuleKind reports whether a kind directory or a stored category names
// one of the kinds of plainModuleDirs, in whichever number and case it is
// spelled (categoryKind): CommonModule of an older dump is the kind
// CommonModules is.
func plainModuleKind(category string) bool {
	kind, ok := categoryKind(category)
	if !ok {
		return false
	}
	for dir := range plainModuleDirs {
		if dumpDirNames[dir] == kind {
			return true
		}
	}
	return false
}

// moduleTypeOfFile returns the module type a module file holds, and false when
// the name, in any case, is not a module file name. plainKind reports whether
// the object is of a kind in plainModuleDirs (plainModuleKind) and inForm
// whether the file sits in one of its forms: Module.bsl is the object's own
// module (ownModuleType) of a plain kind outside a form, and a form module
// otherwise. baseConfigModuleName keys a module file spelled the platform's way
// by it, and the path index types every dump module by it (fileModuleType).
func moduleTypeOfFile(fileName string, plainKind, inForm bool) (string, bool) {
	file, ok := moduleFileOf(fileName)
	if !ok {
		return "", false
	}
	if file == "Module.bsl" && plainKind && !inForm {
		return ownModuleType, true
	}
	return moduleNameSuffixes[file], true
}

// fileModuleType returns the module type of the module a dump file holds, or ""
// when the file is no module file: its module slot is then a name, not a type.
// The type is read from the file's own name, in any case, and from what the key
// derived from its path keeps of that path: the kind the category names, and
// whether the module sits in a form; a configuration module is of the type its
// key gives it. The kind of an extension's module is the one past the
// extension's name, the slot its category is read from in either layout of the
// extension. The key's pairs are the path's kind pairs read by position, so a
// form is a "Форма" pair at a pair position, or the key of a standalone form.
// The key itself is not changed: a Module.bsl of the older layout's
// CommonModule directory keeps its key CommonModule.X.МодульФормы and is of the
// type Модуль, and module.bsl keeps its literal key and is of the type its place
// gives it.
func fileModuleType(docID, category, fileName string) string {
	if category == configModulePrefix {
		return configModuleSuffix
	}
	parts := strings.Split(docID, ".")
	if strings.HasPrefix(docID, extKeyPrefix) && len(parts) >= 5 {
		category = parts[2]
	}
	form := subdirSegmentNames["Forms"]
	inForm := category == form
	for i := 2; !inForm && i+1 < len(parts)-1; i += 2 {
		inForm = parts[i] == form
	}
	moduleType, _ := moduleTypeOfFile(fileName, plainModuleKind(category), inForm)
	return moduleType
}

// extensionDirName is the top-level dump directory that holds configuration
// extensions ("Расширения"). Inside it each extension owns a subtree that
// mirrors the base-config layout: Расширения/<ext>/<Kind>/<name>/Ext/<File>.bsl.
const extensionDirName = "Расширения"

// formSubdirName is the SINGULAR directory 1C writes between an object's "Ext"
// and its form module (.../Forms/<f>/Ext/Form/Module.bsl, and
// CommonForms/<f>/Ext/Form/Module.bsl). It is deliberately not an entry in
// subdirSegmentNames: that table holds the PLURAL "Forms"/"Commands" segments
// which insert a ".Форма.<имя>." infix into a key, and this one contributes
// nothing to the key at all. It is named here because the anchor shape check
// below has to allow it as the one segment that may sit inside a module's tail.
const formSubdirName = "Form"

// ---------------------------------------------------------------------------
// Anchor scan: surviving a dump root pointed one level too high.
//
// THE DEFECT. A customer pointed --dump at the directory ABOVE the dump root.
// Every relative path then carries one or more extra leading segments, and the
// derivation below reads the WRAPPER as the metadata kind and the first real
// directory as the object name. The keyspace collapses: measured on that
// customer-shaped corpus of 13575 files wrapped in "Documents/dumps/", 2736
// distinct keys with a worst bucket of 3396. The collapse is not cosmetic.
// loadBSLFiles writes plain maps (contentByName[m.name], pathByName[m.name]), so
// the second file under a key silently overwrites the first and its content is
// genuinely lost, while ModuleCount() still counts every file it walked.
//
// THE RULE. anchorIndex returns the smallest index whose segment both NAMES a
// dump root and has a dump-SHAPED path below it; the derivation then runs
// unchanged on parts[anchorIndex:]. Nothing else about the derivation changes,
// and baseConfigModuleName is untouched.
//
// WHY THE SHAPE CHECK CARRIES THE WHOLE THING. A root-marker test on its own is
// nearly useless here: 13571 of those same 13575 real paths contain a marker name
// at some index > 0, because every object subtree carries an inner "Ext"
// directory. Anchoring on the first marker alone would re-key almost the entire
// corpus. With the shape check, anchorIndex is 0 on all 13575 — the scan is a
// measured no-op at a correctly pointed root, and adding it moved no pinned key.
//
// bslUnwrappedCorpusDigest HAS moved since, and it was not this scan that moved
// it: completing dumpDirNames re-keyed one synthetic corpus row. The no-op claim
// above is still checked, by the anchorIndex assertion inside
// TestUnwrappedCorpusDigestDidNotMoveWithTheAnchorScan rather than by the digest
// number, which is why that assertion is in the test beside the digest and not
// folded into it.
//
// EVERY PREDICATE READS THE PACKAGE'S EXISTING TABLES (dumpDirNames,
// configModuleDirName, extensionDirName, configModuleNames, moduleNameSuffixes,
// subdirSegmentNames). A private mirror of any of them would drift the day a kind
// is added to metadata_types.go and nobody would notice.
//
// TWO ACCEPTED BEHAVIOURS, stated because silence about them would be a claim
// this code cannot support:
//
//  1. An extension subtree whose container is NOT named "Расширения" (say
//     ext/<Имя>/Catalogs/Ном/Ext/ObjectModule.bsl) now anchors on the kind and
//     merges into the BASE configuration, so it can collide with a same-named
//     configuration module. Today the same layout yields a mangled key
//     ("ext.<Имя>.МодульОбъекта") that buckets every module of that extension by
//     suffix alone.
//
//     Measured, with the 13575-path corpus wrapped in "ext/Имя/": that tree ALONE
//     goes from 2736 distinct keys / worst bucket 3396 / 10839 files lost to
//     overwrite, to 13575 distinct / worst bucket 1 / none lost. A large gain.
//
//     But it is NOT a gain on every measure, and the losing one is stated rather
//     than left out. Put a base configuration and such a tree in ONE keyspace
//     (27150 paths) and the numbers go from 16311 distinct / worst 3396 / 10839
//     lost, to 13575 distinct / worst 2 / 13575 lost: after the change the
//     extension's modules land exactly on the base configuration's keys, so each
//     one overwrites its twin instead of collapsing onto a suffix bucket. That
//     union is the pathological case — it requires an extension carrying a full
//     copy of the whole configuration — but the direction is real, and the merge
//     was accepted deliberately with it in view.
//
//     The alternative — synthesising a namespace from whatever directory sits
//     above the kind — was rejected: it fabricates an "ext.<name>." prefix out of
//     any directory that merely looks the part, including a CommonForm that
//     happens to be named "Расширения".
//
//  2. Two residual classes change key. Neither occurs in the 13575 real paths and
//     neither is a shape 1C emits.
//     (a) A .bsl named after one of the four configModuleNames files but sitting
//     inside a NON-root "Ext" (Catalogs/Ном/Ext/ManagedApplicationModule.bsl)
//     anchors on that inner "Ext" and is read as a configuration module. An
//     object's Ext holds ObjectModule/ManagerModule/RecordSetModule/..., never
//     one of those four.
//     (b) A directory named "Расширения" that is NOT the extension container,
//     with a full dump shape starting two segments below it
//     (Catalogs/Расширения/Y/Catalogs/Ном/Ext/ObjectModule.bsl), anchors there
//     and fabricates an "ext.Y." prefix. It needs an object literally named
//     "Расширения" whose own subtree is a second dump.
//     Both are pinned in module_key_anchor_test.go so a later change to them is
//     visible rather than silent.
// ---------------------------------------------------------------------------

// dumpRootMarker reports whether a segment NAMES something that can legitimately
// sit at the top of a dump: a metadata kind directory, the configuration's own
// "Ext" directory, or the extension container. It is the cheap half of the test;
// on its own it accepts almost every path's inner "Ext" too, which is why no
// caller may use it without anchorShapeOK.
func dumpRootMarker(s string) bool {
	if _, ok := dumpDirNames[s]; ok {
		return true
	}
	return s == configModuleDirName || s == extensionDirName
}

// anchorKindOK reports whether r is a complete base-configuration module path:
// a kind directory, an object name, the object's "Ext", and a module file — or
// the configuration-module root form "Ext/<one of the four files>".
//
// The distance d from the kind to the object's "Ext" is the discriminator. It is 2
// for a plain object module (Kind/Имя/Ext/File.bsl) and grows by two for each
// nested kind on the way down (Kind/Имя/Forms/Ф/Ext/Form/Module.bsl at 4,
// ExternalDataSources/И/Cubes/К/DimensionTables/Т/Ext/ManagerModule.bsl at 6). An
// odd distance is not a dump shape, and neither is an even one whose pairs do not
// all open with a subdirectory subdirSegmentNames knows. The last segment must be a
// module file name the package already knows.
func anchorKindOK(r []string) bool {
	if len(r) == 0 {
		return false
	}
	// The extension container is handled one level up, by anchorShapeOK. It can
	// never stand in the kind slot itself.
	if r[0] == extensionDirName {
		return false
	}
	_, isKind := dumpDirNames[r[0]]
	if !isKind && r[0] != configModuleDirName {
		return false
	}

	// The configuration's own modules: no object level at all, and the file name
	// must be one of the four the platform defines. That last condition is what
	// stops "Ext" being read as a root wherever an object's inner Ext appears —
	// it holds ObjectModule.bsl and friends, none of which is in configModuleNames.
	if r[0] == configModuleDirName {
		if len(r) != 2 {
			return false
		}
		_, ok := configModuleNames[r[1]]
		return ok
	}

	// d: index of the first "Ext" below the kind, measured from r[0].
	d := -1
	for i := 1; i < len(r); i++ {
		if r[i] == configModuleDirName {
			d = i
			break
		}
	}
	// Every segment between the object and its Ext arrives in PAIRS, one nested
	// kind plus one child name, so an odd distance is not a dump shape at all. Each
	// pair must open with a subdirectory this package can name; anything else is a
	// directory that merely happens to sit there, and reading it as a kind is how a
	// wrapper above the root gets mistaken for one.
	if d < 2 || d%2 != 0 {
		return false
	}
	for i := 2; i < d; i += 2 {
		if _, ok := subdirSegmentNames[r[i]]; !ok {
			return false
		}
	}

	// The tail is "Ext/<File>.bsl", or "Ext/Form/<File>.bsl" for a form module.
	tail := r[d:]
	if len(tail) != 2 && !(len(tail) == 3 && tail[1] == formSubdirName) {
		return false
	}

	_, ok := moduleNameSuffixes[r[len(r)-1]]
	return ok
}

// anchorShapeOK reports whether rest, taken as a whole, is a dump-shaped path
// starting at a root. It differs from anchorKindOK only by admitting the
// extension container, whose own two leading segments ("Расширения/<ext>/") are
// skipped before the base-configuration shape below them is checked.
func anchorShapeOK(rest []string) bool {
	if len(rest) == 0 {
		return false
	}
	if rest[0] == extensionDirName {
		return len(rest) >= 4 && anchorKindOK(rest[2:])
	}
	return anchorKindOK(rest)
}

// anchorIndex returns the index at which the real dump root begins, or 0 when no
// segment qualifies. 0 is both "the root is already correct" and "nothing here
// looks like a dump", and the two want the same answer: derive from the path as
// given rather than guess.
//
// The shortest shape anchorShapeOK accepts is two segments ("Ext/<file>.bsl"), so
// a non-zero result always leaves at least two segments behind — which is what
// lets bslPathToModuleName keep its len(parts) < 2 early return after the scan.
// That invariant is pinned by TestAnchorScanNeverLeavesFewerThanTwoSegments.
func anchorIndex(parts []string) int {
	for i := range parts {
		if dumpRootMarker(parts[i]) && anchorShapeOK(parts[i:]) {
			return i
		}
	}
	return 0
}

// bslPathToModuleName converts a relative file path from the dump to a human-readable module name.
// Example: "Documents/РеализацияТоваров/Ext/ObjectModule.bsl" -> "Документ.РеализацияТоваров.МодульОбъекта"
//
// Extension modules live under "Расширения/<ext>/" and mirror the base-config
// layout below that prefix. They are keyed as "ext.<ext>.<base-config name>",
// e.g. "Расширения/Доработки3D/CommonModules/WA_ПовтИсп/Ext/Module.bsl" ->
// "ext.Доработки3D.ОбщийМодуль.WA_ПовтИсп.Модуль". This matches the storage key
// the module resolver derives from a normalised user path
// (ext.<extension>.<Normalize(module)>), so code_read/module_code can find
// extension modules in a Hierarchical dump.
func bslPathToModuleName(relPath string) string {
	return deriveBSLModuleName(relPath, true)
}

func deriveBSLModuleName(relPath string, standaloneForms bool) string {
	// Normalise separators.
	relPath = filepath.ToSlash(relPath)
	parts := strings.Split(relPath, "/")

	// Skip whatever sits ABOVE the real dump root, so a --dump pointed one level
	// too high derives the same keys as a correctly pointed one instead of
	// collapsing the keyspace. A no-op (anchorIndex == 0) at a correct root, on
	// all 13575 paths of the measured corpus; see the anchor-scan block above.
	anchor := anchorIndex(parts)
	parts = parts[anchor:]

	// Use NFC for the key so lookups match decomposed names on macOS.
	// The raw path stays separate for file I/O and collision qualification.
	if len(parts) < 2 {
		return NFC(relPath)
	}

	// Extension subtree: Расширения/<ext>/<Kind>/<name>/.../<File>.bsl. Strip the
	// two leading segments and run the base-config parser on the remainder so the
	// CommonModules->Модуль special-case and the dumpDirNames/moduleNameSuffixes
	// maps apply exactly as for base config, then prefix with "ext.<ext>.".
	// A path too short to carry a full <Kind>/<name>/<File> remainder
	// (len(parts) < 4) falls through to the base parser unchanged, which keeps
	// the previous behaviour and never panics.
	//
	// AND IT DELIBERATELY DOES NOT RUN validExtensionName OVER parts[1]. That gate
	// exists for a name a MANIFEST declares, where accepting one is a claim this
	// server makes about a whole tree from the contents of a single file, and the
	// contract at the top of extlayout.go turns on refusing to invent such a claim.
	// A directory name is not a claim; it is the path, and this function keys every
	// other path segment off the disk without asking permission: baseConfigModuleName
	// validates no object name either, so «Справочник.Доработки — копия.МодульОбъекта»
	// is an ordinary key today. tools/search.go says why in as many words, that the
	// тире in such a name is the CUSTOMER'S DATA and that stripping it would be
	// corruption dressed as compliance, and it contains the name rather than
	// correcting it.
	//
	// Gating this branch was tried and MEASURED, and it does not do what it looks
	// like it does: a refused name falls through to baseConfigModuleName over the
	// whole path, which yields «Расширения.Доработки — копия.МодульОбъекта». The тире
	// is still in the key. Validation here does not remove the offending rune, it
	// relabels the slot it sits in, and it pays for that by moving keys and by
	// treating one path segment differently from its neighbours.
	//
	// The residual is real and is NOT closed here: an invisible name, the class
	// extlayout.go's own validator now refuses, still reaches a served key through a
	// directory called «ㅤ» — and equally through a CATALOG called «ㅤ», which is the
	// same defect at base-configuration scope and older than any of this. Closing it
	// belongs where every path-derived component is made, not in this one branch.
	if parts[0] == extensionDirName && len(parts) >= 4 {
		extName := parts[1]
		return NFC("ext." + extName + "." + baseConfigModuleName(parts[2:]))
	}

	if n := len(parts); standaloneForms && anchor == 0 && !(dumpRootMarker(parts[0]) && anchorShapeOK(parts)) && n >= 6 &&
		parts[n-5] == "Forms" && parts[n-4] != "" && parts[n-6] != "" &&
		parts[n-3] == "Ext" && parts[n-2] == "Form" && parts[n-1] == "Module.bsl" {
		return "Форма." + encodeKeyPath(NFC(strings.Join(parts[:n-3], "/"))) + ".МодульФормы"
	}
	return NFC(baseConfigModuleName(parts))
}

// baseConfigModuleName maps the path segments of a base-configuration BSL file
// to its human-readable module name (e.g. ["Documents","РеализацияТоваров",
// "Ext","ObjectModule.bsl"] -> "Документ.РеализацияТоваров.МодульОбъекта").
// It is also reused for the per-extension subtree by bslPathToModuleName, which
// passes the segments below "Расширения/<ext>/" and adds the "ext.<ext>." prefix.
//
// parts must have at least two segments; callers guarantee this.
func baseConfigModuleName(parts []string) string {
	// The configuration's own modules live directly under the root "Ext"
	// directory, so the path carries no object name and the generic mapping
	// misreads it: the file name lands in the object-name slot and the key ends
	// up carrying a literal ".bsl" in the middle with the name repeated as the
	// suffix ("Ext.SessionModule.bsl.SessionModule").
	//
	// The key keeps the generic three-slot <prefix>.<objectName>.<suffix> shape
	// and every slot means something: the owner is the configuration itself
	// (configModulePrefix), the module's own Russian name stands where an object
	// name stands, and the type is configModuleSuffix — the same "Модуль" an
	// object's own Module.bsl gets. Three segments is also the threshold below
	// which parseModuleName and PathIndex.AddEntry stop filling the module-type
	// slot, so a shorter key would be unreachable by any module-type filter, and
	// would behave differently inside an extension, where the "ext.<ext>." prefix
	// pushes the same key past that threshold on its own.
	//
	// The branch is deliberately narrow: exactly two segments AND a file name the
	// platform defines. Anything else directly under the root "Ext" keeps the old
	// fallback, so an unexpected file stays visibly odd instead of being silently
	// relabelled as a configuration module.
	//
	// bslPathToModuleName strips "Расширения/<ext>/" before calling this, so the
	// same branch covers an extension's own configuration modules: an extension
	// root mirrors the configuration root, Ext directory included.
	if len(parts) == 2 && parts[0] == configModuleDirName {
		if ru, ok := configModuleNames[parts[1]]; ok {
			return configModulePrefix + "." + ru + "." + configModuleSuffix
		}
	}

	// First part is the category directory.
	category := parts[0]
	prefix, ok := dumpDirNames[category]
	if !ok {
		prefix = category
	}

	objectName := parts[1]

	// Determine suffix from the file name: the module type of a file spelled
	// the platform's way, the name itself of any other.
	fileName := parts[len(parts)-1]
	suffix := strings.TrimSuffix(fileName, ".bsl")

	// Fix: the kinds in plainModuleDirs use "Модуль", not "МодульФормы", for
	// Module.bsl — that file is their object module, not a form module. The
	// Forms guard is the original one and keeps its intent: a path passing
	// through a plural "Forms" segment IS a form module and must stay
	// "МодульФормы" regardless of the kind. moduleTypeOfFile holds the rule.
	if _, ok := moduleNameSuffixes[fileName]; ok {
		suffix, _ = moduleTypeOfFile(fileName, plainModuleDirs[category], slices.Contains(parts, "Forms"))
	}

	// Every nested kind on the way down contributes its own ".<Вид>.<Имя>." to the
	// key (e.g. ".Форма.ФормаДок." or ".Куб.К.ТаблицаИзмерения.Т."). The pairs are
	// ACCUMULATED rather than returned on the first one: a path can carry two of
	// them, and stopping at the first re-creates the very collapse this loop exists
	// to prevent, one level further down. Two forms of one external data source
	// table would then key alike.
	//
	// THE SCAN IS POSITIONAL AND THAT IS A SAFETY CONDITION, NOT A TIDINESS. A pair
	// can only begin at an even offset from the kind, because parts[1] is the object
	// name and every pair below it is two segments long. Scanning every index instead
	// reads an OBJECT whose own name happens to be Tables or Forms as a nested kind
	// and mints "Справочник.Forms.Форма.Ext.МодульОбъекта" for
	// Catalogs/Forms/Ext/ObjectModule.bsl, where the object's Ext lands in the child
	// slot. The loop stops at the first segment that is not a known kind, which for
	// a well-formed path is the object's own "Ext".
	var infix strings.Builder
	for i := 2; i+1 < len(parts); i += 2 {
		kind, ok := subdirSegmentNames[parts[i]]
		if !ok {
			break
		}
		infix.WriteString("." + kind + "." + parts[i+1])
	}

	return prefix + "." + objectName + infix.String() + "." + suffix
}

// SearchMode determines the search strategy.
type SearchMode string

const (
	SearchModeSmart SearchMode = "smart"
	SearchModeRegex SearchMode = "regex"
	SearchModeExact SearchMode = "exact"
)

// SearchStats reports how the matches a search hands back relate to the number
// it counted, so a caller can render an answer that does not contradict itself.
//
// It exists because the two numbers are produced by different halves of the
// search. Total comes from the index, which counts documents; the matches come
// from the render path, which re-reads each hit's module and refuses to serve
// content the file no longer holds. A dump rewritten under a live server (the
// normal middle state of a re-dump followed by reload_dump) makes the second
// number smaller than the first while nothing about it is an error, and the
// difference has to travel with the result rather than be inferred from it.
type SearchStats struct {
	// ScopedModules is the number of indexed modules the path and the filters
	// selected. Smart search counts them only when nothing matched, to tell a
	// query without matches from filters that select no module.
	ScopedModules int

	// Total is the number of matches the index counts for the query. It is what
	// the search would return if every module behind it could still be read; for
	// regex and exact search it is the number of matching lines actually read.
	Total int

	// Unreadable is the number of hits this answer selected and then dropped
	// because the module's content could no longer be read: the file changed,
	// moved or vanished after it was indexed, and GetContent refuses to serve a
	// revision the dump does not hold. It counts hits WITHIN the answer the limit
	// selected, never the whole corpus: a search that never looked at the rest of
	// the index cannot know how many of those are readable.
	//
	// It is always 0 for regex and exact search, where an unreadable module drops
	// out of the scan before it can contribute to Total, so those two numbers
	// cannot disagree in the first place.
	Unreadable int

	// Unscanned is how many CANDIDATE modules this scan could not open, so their
	// lines were never examined. Regex and exact only; searchSmart leaves it 0,
	// because it has no candidate scan and its own shortfall is Unreadable.
	//
	// IT IS NOT A SECOND SPELLING OF Unreadable AND THE DIFFERENCE IS THE WHOLE
	// REASON IT IS A SEPARATE FIELD. Unreadable is a gap between a count and a
	// body: hits this answer selected and then dropped. The line scan has no such
	// gap — a candidate it cannot open contributes neither matches nor count, so
	// the two halves of its answer agree with each other — and that is what the
	// doc on Unreadable and searchLineByLine both state. What they do not state is
	// that the answer is smaller than the CORPUS the caller asked about, and that
	// is this number.
	//
	// IT IS A BOUND AND NEVER A LOSS. Whether an unopened file holds a match is not
	// knowable from an unopened file. A renderer may say «these N modules were not
	// examined»; it may not say «their matching lines are missing from the total»,
	// which asserts a match that was never observed. MEASURED on the consumer that
	// shipped the second wording: a query matching nothing anywhere printed a
	// header of 0 beside a sentence claiming that header understated the truth, and
	// sent the reader to re-dump the whole configuration.
	//
	// TWO STATES REACH IT and they cost three orders of magnitude apart: a DELETED
	// file is refused at the dump-root containment check for ~44 µs, and a file that
	// is PRESENT and cannot be opened pays readRetryDelay once for ~50 ms and is
	// then in the per-generation negative set. Both were not examined, so both are
	// counted; see unreadable_negative_cache_test.go for the figures.
	//
	// IT COSTS NOTHING TO PRODUCE. contentForScan already returns the refusal on
	// the path that discards it, and the counter rides the same per-candidate
	// result the match count rides. No extra syscall, no second pass, and the
	// ordered merge keeps it deterministic under the parallel chunking.
	//
	// IT IS NEVER NON-ZERO ON THE SAME ANSWER AS Unreadable, AND THAT IS A CONTRACT
	// OF THIS TYPE RATHER THAN A COINCIDENCE OF ITS TWO PRODUCERS. Only searchSmart
	// writes Unreadable and only searchLineByLine writes this, so a consumer may
	// choose its wording from whichever is non-zero without arbitrating between
	// them. Consumers outside this module do exactly that, and they are the ones a
	// change here would break rather than this package: «совпадения потеряны» is
	// sound on a gap between a count and a body and is FALSE about candidates
	// nothing opened. A change that lets both fire is a change to this contract and
	// must be made deliberately, with every consumer's wording revisited.
	// TestNoAnswerCarriesBothShortfallCounters drives all three modes over a dump
	// from which both shortfalls are reachable and fails if any mode reports both.
	Unscanned int

	// Unit says WHAT Total counted. It is not decoration and it is not derivable
	// by the caller without repeating a mapping that would then be free to drift:
	// the three modes count two different things and used to hand all three back
	// as one unlabelled int under one label. Measured on a 13575-file dump with a
	// single query «Процедура» and limit 500: smart 11788, regex 203718, exact
	// 204795. A customer read the first kind of number off the header and went
	// looking for the second kind of thing.
	//
	// The zero value is the empty string, which specifies no unit. A caller that
	// receives one (only through a SearchStats it built itself, never from a
	// search) must resolve it with SearchUnitFor rather than assume a default,
	// because assuming is what produced the shared label.
	Unit SearchUnit
}

// SearchUnit names what a search's Total counted.
//
// The empty string leaves the unit unspecified:
// a SearchStats that nobody filled in reads as "not stated" instead of silently
// reading as "modules", which is exactly the kind of default that let one label
// stand over three different quantities.
type SearchUnit string

const (
	// SearchUnitModules: Total is the number of MODULES that match. Smart search
	// is a BM25 ranking over documents; its total comes from the index and one
	// module contributes 1 to it however many of its lines carry the query.
	SearchUnitModules SearchUnit = "modules"
	// SearchUnitLines: Total is the number of matching LINES actually read. Regex
	// and exact scan line by line and count each matching line once, however many
	// times the query occurs within it.
	SearchUnitLines SearchUnit = "lines"
	// SearchUnitFragments counts fragments within the selected ranked window.
	SearchUnitFragments SearchUnit = "fragments"
)

// SearchUnitFor is the ONE mapping from mode to unit.
//
// It exists so the engine and any renderer answer the question from the same
// place. searchSmart and searchLineByLine stamp their own results, so a mode
// whose counting changes changes its stamp at the source; this function is what
// a caller holding only a mode (the legacy two-value formatter entry point) uses
// instead of writing the mapping out a second time.
func SearchUnitFor(mode SearchMode) SearchUnit {
	switch mode {
	case SearchModeRegex, SearchModeExact:
		return SearchUnitLines
	default:
		return SearchUnitModules
	}
}

// SearchParams holds all parameters for a search query.
//
// Namespace and Category are DIFFERENT questions and both are answerable. A key
// carries a metadata type ("Справочник") and, separately, whether it belongs to a
// configuration extension. Filtering by category reaches into both namespaces,
// filtering by namespace reaches across every category, and setting both
// intersects them. See splitModuleKey.
type SearchParams struct {
	Query string
	// Namespace filters by the key's namespace: "ext" selects exactly the modules
	// that belong to a configuration extension. Empty = both namespaces. It does
	// NOT name one particular extension; the value is the namespace token.
	Namespace string
	// Category filters by metadata kind and Module by module type; empty = all.
	// Either is given as the caller typed it and is not trimmed: a module is
	// selected when its stored value is the filter exactly, or when it is of the
	// kind or the module type the filter names (PathIndex.categoryIdxs,
	// moduleIdxs), in every search mode.
	Category string
	Module   string
	Mode     SearchMode // default: SearchModeSmart
	Limit    int        // default: 50, max: 500
}

const (
	liveOverlayField = "live_overlay"
	liveOverlayTerm  = "live"
)

// bslDocument is the struct indexed by Bleve. Field names must match mapping keys.
// Implements mapping.Classifier so Bleve routes it to the "module" document mapping.
//
// Namespace is its own field rather than a second value of Category, and that is
// forced by the engine as much as by the vocabulary. A bleve KEYWORD field bound to
// a Go string emits exactly ONE term: MEASURED against bleve v2.5.7, a document
// indexed with Category "ОбщийМодуль" answers a TermQuery for "ОбщийМодуль" and
// does not answer one for "ext", and joining the two into "ОбщийМодуль ext" answers
// neither of them and only the joined string. Filing both in the category field
// would therefore mean making Category a []string — a change to the indexed
// document shape, costing the same schema bump as a new field, in exchange for a
// category slot that no longer means what search_code documents it to mean
// («Фильтр по типу метаданных») and that cannot express "common modules that live
// in extensions" at all.
type bslDocument struct {
	Name           string  `json:"name"`
	Namespace      string  `json:"namespace"`
	Category       string  `json:"category"`
	Module         string  `json:"module"`
	Content        string  `json:"content"`
	SmartTerms     string  `json:"smart_terms"`
	SmartExact     string  `json:"smart_exact"`
	SmartPositions string  `json:"smart_positions"`
	Overlay        *string `json:"live_overlay"` // set only when indexing into memory
}

func (bslDocument) Type() string { return "module" }

// bslDocumentFor builds the indexed document for a key whose slots have already
// been split.
//
// It is the ONE place the mapping from key slots to indexed fields is written.
// Seven functions wrote this literal out by hand: index.go:buildIndexBuilder,
// index.go:buildIndexBatch, index.go:IndexDoc, index.go:loadFromManifestAndDiff,
// index.go:applyIncrementalUpdate, shard.go:buildShardOffline and
// shard.go:buildShardInMemory. A field added to bslDocument that any one of them
// forgot would make the same module answer the same filter differently depending
// on which build path happened to index it. That is the identical failure mode
// splitModuleKey was consolidated to end, on the write side instead of the read
// side.
//
// The count is SEVEN CALL SITES and the command that resolves it is anchored to
// the start of a code line, so this comment naming the function cannot inflate its
// own figure. The unanchored form DID: it counted itself and reported eight.
//
//	/usr/bin/grep -rnE "^[[:space:]]*doc := bslDocumentFor\(" --include='*.go' .
//
// IndexDocWithMeta supplies the caller's category and module type in these slots.
func bslDocumentFor(parts moduleNameParts, content string) bslDocument {
	return (*smartTermMemo)(nil).document(parts, content)
}

func (memo *smartTermMemo) document(parts moduleNameParts, content string) bslDocument {
	smart := memo.indexedSmartFields(content)
	return bslDocument{
		Name:           parts.name,
		Namespace:      parts.namespace,
		Category:       parts.category,
		Module:         parts.module,
		Content:        content,
		SmartTerms:     smart.terms,
		SmartExact:     smart.exact,
		SmartPositions: smart.positions,
	}
}

// docMeta is the category and the module type a caller gave a document it
// ingested (IndexDocWithMeta).
type docMeta struct {
	category, module string
}

// Index provides full-text search over BSL modules using Bleve.
type Index struct {
	progress *IndexProgress
	source   DumpSource
	dir      string
	alias    bleve.IndexAlias
	shards   []bleve.Index
	overlay  bleve.Index // per-process in-memory bleve overlay for runtime extension ingest when base is read-only; merged into alias for smart search; nil in RW mode (writes go to shards as before)
	// overlayMeta holds the category and the module the caller gave each document
	// in the overlay. The overlay outlives a reload and the generation's names and
	// path index do not, so swapGeneration puts these documents back from it.
	// Guarded by mu.
	overlayMeta map[string]docMeta
	names       []string
	// contentByName caches module source keyed by docID, populated lazily by
	// GetContent and eagerly by the incremental updater. Every file-backed entry
	// carries the mtime+size of the revision it was read from and is discarded on
	// the next read once either moves, so an edited module is never served from a
	// copy the dump no longer holds.
	//
	// The cache is deliberately UNBOUNDED: no size cap, no TTL, no eviction. A
	// long-lived process that eventually reads every module ends up holding the
	// whole corpus. That is the accepted trade-off today, because entries are only
	// created on demand: a cold build leaves the map empty (see buildShards) and
	// regex/exact scans stream instead of caching (see contentForScan), so the map
	// grows only to what was actually requested rather than to dump size. Revisit
	// if a deployment reports resident memory tracking the corpus.
	contentByName    map[string]cachedModule
	contentRevision  uint64 // guarded by contentMu
	smartMethodBytes int    // guarded by contentMu
	// unreadable is the set of module keys whose file IS THERE and cannot be
	// opened. It is guarded by contentMu, the same lock as contentByName, because
	// the two are read and written in the same passes.
	//
	// WHAT IT BUYS. readModuleContent pauses readRetryDelay before its single
	// retry, and that retry is worth having: a module file on Windows is routinely
	// held for a moment by antivirus, cloud-sync or the OS search indexer, and the
	// retry is what turns that moment into a served file. Nothing recorded that the
	// pause had already been spent, so it was re-paid on every call. MEASURED per
	// call on a 3-module fixture: 2.30 µs for a readable module served from cache,
	// 44.33 µs for a DELETED one, and 50.66 ms for one that is present and cannot
	// be opened. Only the third arm pays the pause.
	//
	// AND ONLY A FAILURE ABOUT THE FILE IS RECORDED. The set was written from ANY
	// read failure, including EMFILE and ENFILE, which say that the process or the
	// machine is out of descriptors and say nothing at all about the path in the
	// error. See readFailureSaysSomethingAboutTheFile for what that cost and why an
	// expiry was rejected in favour of not writing the entry.
	//
	// A MISSING FILE IS DELIBERATELY NOT RECORDED. GetContent resolves the path
	// through EvalSymlinks for the dump-root containment check, that resolution
	// fails when the file is not there, and the call is refused before any read is
	// attempted — which is why the deleted arm costs microseconds. Recording it
	// would mean a file the user puts back is not served until a reload, a
	// restriction bought for 44 µs.
	//
	// IT IS PER GENERATION, and it is cleared in TWO places for one reason. The
	// obvious place is swapGeneration, where the dump underneath changes. That
	// alone is not enough: making a file readable again changes neither its
	// modification time nor its size, GenSig hashes exactly those per .bsl, so the
	// signature is unchanged and Reload returns at its "nothing on disk moved"
	// check without swapping anything. Cleared only at the swap, this set would
	// survive the very command the product tells the user to run and the recovered
	// file would stay refused for the life of the process. Reload therefore clears
	// it too, on every path, before it decides whether there is work to do.
	unreadable  map[string]struct{}
	pathByName  map[string]string // docID -> absolute file path (always populated)
	pathToDocID map[string]string // relative path (ToSlash) -> module name
	pathIndex   *PathIndex        // decomposed path index for fast category/module filtering
	lockDir     string            // cache dir whose serve-lock this index holds (empty = none); released in Close
	readOnly    bool              // true when shards were opened read-only (immutable generation serve); runtime base writes are rejected
	// readerReg is the live reader-registry handle for the served generation (nil =
	// none); it is deregistered in Close. It is written and read under mu, by
	// adoptClaim / dropClaim / swapGeneration and by noteClaimState, which is what
	// lets a heartbeat report be checked for identity against the generation
	// currently published rather than against one that has been retired.
	readerReg *readerRegistration
	// unprotected carries WHY the attached generation is being served without a
	// reader claim, or the zero value while it is protected. It is what
	// UnprotectedReason and Unprotected surface into the MCP tool response.
	//
	// It is an atomic and not a plain field guarded by mu because of who writes it
	// and who reads it: adoptClaim writes it from the background open goroutine,
	// swapGeneration replaces it, the heartbeat replaces it when a claim is lost or
	// comes back, and every tool call reads it on the request goroutine. An atomic
	// keeps the READ off mu, so a tool call never contends with a reload for it.
	unprotected atomic.Pointer[UnprotectedState]
	// collapsed carries how much of the dump was lost to module-name collisions in
	// the load currently published, or the zero value before anything is loaded.
	//
	// It is an atomic for the same reason unprotected is: it is written by the
	// background build goroutine and by a reload's generation swap, and read on
	// every MCP tool request goroutine. An atomic keeps that read off mu, so a tool
	// call never contends with a reload for it. See collapsed_keys.go.
	//
	// The pointee is collapseRecord and not CollapsedKeyState directly: it also
	// carries the per-key multiplicity map KeyMultiplicity reads. Both are derived
	// from the SAME names slice in one pass and published together as ONE value,
	// so a reader between two separate stores could never see the new report
	// paired with the old map (or vice versa) the way two atomics would allow.
	collapsed atomic.Pointer[collapseRecord]
	// wrapped carries how many indexed files were keyed from a path carrying
	// directory levels above the dump root, in the load currently published. Same
	// atomic, same reason, same recompute-never-persist argument; see
	// wrapped_paths.go for why it is a separate number from collapsed and not a
	// second field of it.
	wrapped atomic.Pointer[indexedLayoutState]
	// cacheDir is the cache location this index was opened with, in NewIndex
	// semantics (empty = the platform cache dir). Reload needs it to build the
	// replacement generation under the SAME cache the current one lives in;
	// re-resolving it from the environment could pick a different directory.
	cacheDir string
	metadata *DumpInfoMetadata // retains supplemental fields until Close
	// gensig names the immutable generation currently attached, or "" when the
	// index serves a legacy flat cache or an in-memory build (those have no
	// generation). Reload compares it against a freshly computed dump signature
	// to tell "nothing changed on disk" from "a rebuild is needed"; an empty
	// value therefore always rebuilds. Written under mu by the swap.
	gensig string
	// serveStartedAt records when a serve placeholder was created so its mapping
	// metadata can report the full cold-open duration once the index is ready.
	serveStartedAt time.Time
	// reloadMu serialises Reload against itself and against Close, so two
	// reloads never race to swap the shards and Close never frees shards a
	// reload is publishing. It is NOT taken by any read path.
	reloadMu         sync.Mutex
	attachmentNotice *attachmentNotice // guarded by mu, selected with the shards or names
	refreshDone      chan struct{}     // guarded by mu, installed before Community serves
	// reloadState serializes admissions, including probe invalidation and joining.
	// Keep it separate from the mutex held through a Bleve search.
	reloadState      sync.Mutex
	probeToken       uint64
	manualReload     bool
	automaticReload  *automaticReload
	lastManualReload time.Time
	closed           atomic.Bool // set by Close; Reload refuses afterwards
	ready            atomic.Bool
	mu               sync.RWMutex
	contentMu        sync.RWMutex // protects lazy content loading
	buildErr         atomic.Pointer[error]
	options          IndexOptions
	// extLayout is how this dump root relates to configuration extensions, read
	// from the manifests ONCE and then reused for every key derived from it. See
	// extlayout.go; the zero value is an ordinary dump and changes no key.
	//
	// Behind a sync.Once because the file loaders derive names from a pool of
	// goroutines, so the first one to need it computes it and the rest observe the
	// finished value through the Once's happens-before. Reading the manifests per
	// file instead would put a file open on every .bsl in the dump.
	extLayout     extensionLayout
	extLayoutOnce sync.Once
	reloadLayout  atomic.Pointer[extensionLayout]
	ctx           context.Context
	cancel        context.CancelFunc
	done          chan struct{}
}

// moduleKeyFor derives the index key for a dump-relative path, applying whatever
// extension layout this dump root has.
//
// It is the single chokepoint for deriving a key FROM A PATH, so a file cannot be
// keyed one way by the cold build and another by the warm incremental diff.
// Bulk loaders resolve namespaces against their BSL inventory before using
// extensionLayout.moduleKey.
//
// What does NOT go through it is a key that was already derived once and written
// down: readGenerationNames and the unchanged half of a manifest diff take the
// DocID straight out of the generation manifest, because re-deriving it there
// would let one generation disagree with itself about a file nobody touched.
func (idx *Index) moduleKeyFor(relPath string) string {
	return idx.layout().moduleKey(relPath)
}

// Ready reports whether the index has finished building and is available for search.
func (idx *Index) Ready() bool {
	return idx.ready.Load()
}

// Done returns a channel that is closed when the background index build completes.
// This allows waiting for readiness without polling: <-index.Done()
func (idx *Index) Done() <-chan struct{} {
	return idx.done
}

// GetContent returns the BSL source code for the given module ID.
// Returns empty string and false if the module is not found or index is not ready.
//
// Content is lazy-loaded from disk on first access and cached. The cached copy is
// NOT served unconditionally: on every call the backing file is stat'ed and the
// entry is used only while its modification time and size both still match the
// revision it was read from — the same pair Manifest.Diff uses to detect a
// changed .bsl. When either moves, or the file can no longer be stat'ed, the
// entry counts as a miss and the file is re-read, so a module edited after
// indexing is never served stale. The invalidation is per read; there is no
// background watcher.
//
// Documents ingested at runtime through IndexDoc / IndexDocWithMeta have no file
// behind them and are always served exactly as stored.
func (idx *Index) GetContent(id string) (string, bool) {
	read, ok := idx.readContent(id)
	return read.entry.content, ok
}

func (idx *Index) readContent(id string) (smartContentRead, bool) {
	return idx.readContentAt(id, nil)
}

func (idx *Index) readContentAt(id string, paths *literalPaths) (smartContentRead, bool) {
	if !idx.ready.Load() {
		return smartContentRead{}, false
	}

	// Defensive: normalise the lookup key to NFC so an NFD id (e.g. copy-pasted
	// from a macOS path) resolves against the NFC-keyed maps. No-op on NFC input.
	id = NFC(id)

	source, entry, found := idx.cachedContentEntry(id, paths)
	if found {
		return smartContentRead{id, source.notice, entry}, true
	}
	path := source.path
	if path == "" {
		return smartContentRead{}, false
	}

	// Refuse to read a path whose real location escapes the dump root — a symlink
	// planted by a malicious dump pointing at an outside host file. In-root files
	// and in-root symlinks resolve within root and are served as before. This is
	// belt-and-suspenders with loadBSLPaths and the safety net for a path loaded
	// from a manifest written by a pre-fix binary. It runs before every disk read,
	// including a re-read triggered by revalidation.
	if !pathWithinRoot(idx.dir, path) {
		return smartContentRead{}, false
	}

	// Already known to be there and unopenable, so the retry pause has been spent
	// on it once already and spending it again would buy nothing until the dump is
	// reloaded.
	//
	// ITS POSITION RELATIVE TO THE CACHE LOOKUP ABOVE IS NOT LOAD-BEARING, and that
	// is stated because the obvious reading — «it is late so a cached copy still
	// wins» — describes a situation that cannot arise. A key enters this set only
	// when a read FAILED, and from then on this function refuses before reading, so
	// it can never also acquire a contentByName entry. The one order that reaches
	// both is: read succeeds and caches under stamp S, the file is rewritten to S',
	// the next call finds the stamp moved, falls through, fails, and is recorded.
	// The call after that finds S' != S either way and lands here regardless.
	// MEASURED: moving this check above the cache lookup leaves the whole dump
	// suite green, which is what a free choice looks like. It is where it is
	// because reading the cache first is the cheaper miss, not because behaviour
	// depends on it.
	if idx.refusedAsUnreadable(id) {
		return smartContentRead{}, false
	}

	// Sample the bytes and their revision on each attempt from the same
	// descriptor. The retry stays outside contentMu so other readers can proceed.
	sampled, rerr := readStampedModule(path, os.Open, nil)
	if rerr != nil {
		if readFailureSaysSomethingAboutTheFile(rerr) {
			idx.noteUnreadable(id)
		}
		return smartContentRead{}, false
	}
	entry = idx.publishFileContentEntry(id, source, stripBOM(string(sampled.data)), sampled.stamp)
	return smartContentRead{id, source.notice, entry}, true
}

func (idx *Index) cachedContent(id string) (moduleFileSource, string, bool) {
	source, entry, found := idx.cachedContentEntry(id, nil)
	return source, entry.content, found
}

func (idx *Index) cachedContentEntry(id string, paths *literalPaths) (moduleFileSource, cachedModule, bool) {
	idx.mu.RLock()
	source := moduleFileSource{path: idx.pathByName[id], notice: idx.attachmentNotice}
	idx.contentMu.RLock()
	entry, cached := idx.contentByName[id]
	idx.contentMu.RUnlock()
	idx.mu.RUnlock()
	if cached {
		if !entry.fromFile {
			return source, entry, true
		}
		if source.path != "" && entry.source == source {
			stamp, ok := paths.stamp(idx.dir, source.path)
			if !ok && paths != nil {
				return moduleFileSource{}, cachedModule{}, false
			}
			if ok && stamp == entry.stamp {
				return source, entry, true
			}
		}
	}
	return source, cachedModule{}, false
}

// publishFileContent prevents a read started under a previous attachment from
// repopulating the current cache after a reload cleared it.
func (idx *Index) publishFileContent(id string, source moduleFileSource, content string, stamp fileStamp) string {
	return idx.publishFileContentEntry(id, source, content, stamp).content
}

func (idx *Index) publishFileContentEntry(id string, source moduleFileSource, content string, stamp fileStamp) cachedModule {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	idx.contentMu.Lock()
	defer idx.contentMu.Unlock()
	entry, cached := idx.contentByName[id]
	if cached && !entry.fromFile {
		return entry
	}
	if source.path == "" || source.path != idx.pathByName[id] || source.notice != idx.attachmentNotice {
		return cachedModule{content: content}
	}
	if cached && entry.source == source && entry.stamp == stamp {
		return entry
	}
	return idx.setCachedModule(id, cachedModule{content: content, stamp: stamp, fromFile: true, source: source})
}

// loadedModule holds the result of reading a single .bsl file.
type loadedModule struct {
	name    string
	relPath string // forward-slash normalized relative path
	content string
	stamp   fileStamp // revision the content was read from, for cache revalidation
}

// NewIndex creates a new Index for the given dump directory. The index is built
// asynchronously in a background goroutine and becomes available when Ready()
// returns true. If reindex is true, any existing cache is discarded and rebuilt.
func NewIndex(dir, cacheDir string, reindex bool) (*Index, error) {
	return (IndexOptions{}).NewIndex(dir, cacheDir, reindex)
}

// NewIndex creates an index with the selected discovery and cache options.
func (opts IndexOptions) NewIndex(dir, cacheDir string, reindex bool) (*Index, error) {
	return opts.newIndex(dir, cacheDir, reindex, false)
}

func (opts IndexOptions) newIndexState(dir, cacheDir string) *Index {
	ctx, cancel := context.WithCancel(context.Background())
	return &Index{
		dir:           dir,
		cacheDir:      cacheDir,
		options:       opts,
		alias:         bleve.NewIndexAlias(),
		contentByName: make(map[string]cachedModule),
		pathByName:    make(map[string]string),
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
	}
}

func (opts IndexOptions) newIndex(dir, cacheDir string, reindex, prewarm bool) (*Index, error) {
	idx := opts.newIndexState(dir, cacheDir)

	cpath, cacheErr := opts.CacheDir(dir, cacheDir)
	useCache := cacheErr == nil
	if useCache {
		idx.metadata, _ = openDumpInfoMetadata(cpath, dir)
	}

	if !useCache {
		// No writable cache location: os.UserCacheDir() failed and no
		// MCP_1C_CACHE_DIR override is set. Shards are then built in memory and
		// NOT persisted, so every start pays the full cold build (slow and
		// memory-intensive). Make this visible instead of failing silently.
		slog.Warn("Dump index cache disabled: no writable cache directory "+
			"(os.UserCacheDir failed and MCP_1C_CACHE_DIR is unset/unwritable). "+
			"The full-text index will be rebuilt in memory on every start. Set "+
			"MCP_1C_CACHE_DIR to a writable, persistent directory to enable the "+
			"on-disk cache.", "error", cacheErr)
		if showProgress.Load() {
			fmt.Fprintf(os.Stderr, "Внимание: кэш индекса отключён — нет доступной для "+
				"записи кэш-директории. Индекс будет строиться в памяти при каждом "+
				"запуске. Задайте MCP_1C_CACHE_DIR на постоянный каталог с правом записи.\n")
		}
	}

	if useCache && reindex {
		// Generation-aware reindex. The old behavior os.RemoveAll(cpath)'d the WHOLE
		// per-dump cache dir — including g/ and any immutable generation a concurrent
		// read-only serve holds (an unlink storm on unix, a hard failure on Windows
		// mmap'd files, and corruption of the holder's view). Instead, build a fresh
		// immutable generation (temp→READY→adopt) which by construction never touches
		// a live generation's files, then serve it read-only. The heavy build runs in
		// the background (Ready() flips when done) so `serve --reindex` start never
		// blocks the MCP initialize handshake.
		go func() {
			defer close(idx.done)
			if err := idx.reindexGeneration(dir, cacheDir, prewarm); err != nil {
				idx.setBuildErr(err)
			}
		}()
		return idx, nil
	}

	// Try to open existing sharded cache.
	if useCache && !reindex {
		shardDirs, shardErr := canonicalCacheShardDirs(cpath)
		if shardErr != nil && !errors.Is(shardErr, errShardSetMismatch) {
			idx.setBuildErr(fmt.Errorf("listing flat shards: %w", shardErr))
			close(idx.done)
			return idx, nil
		}
		manifest, stale := flatCacheManifest(cpath)
		if shardErr != nil || len(shardDirs) > 0 || manifest != nil && len(manifest.Files) > 0 {
			if stale || manifest == nil {
				// Shards without a compatible stamp may have unrelated docIDs
				// and may still be open in another process.
				go func() {
					defer close(idx.done)
					if prewarm {
						if err := idx.prewarmGeneration(cpath); err != nil {
							idx.setBuildErr(err)
						}
						return
					}
					slog.Info("Building current index in memory beside a flat cache without a compatible stamp", "path", cpath)
					idx.buildShards("", false, false)
				}()
				return idx, nil
			}

			go func() {
				defer close(idx.done)
				if err := idx.openFlatCache(cpath, shardDirs, shardErr, manifest, prewarm); err != nil {
					idx.setBuildErr(err)
				}
			}()
			return idx, nil
		}
	}

	// No usable cache — full sharded build in background.
	if useCache {
		idx.acquireCacheLock(cpath)
	}
	go func() {
		defer close(idx.done)
		idx.buildShards(cpath, useCache, false)
	}()

	return idx, nil
}

// Prepare changed input before opening any writable shard. Opening and
// closing a Bleve writer can itself change the on-disk store.
func (idx *Index) openFlatCache(cpath string, shardDirs []string, shardErr error, manifest *Manifest, prewarm bool) error {
	update, err := idx.prepareFlatUpdate(manifest)
	if err != nil {
		return err
	}
	if update.rekey {
		if prewarm {
			return idx.prewarmWithLayout(cpath, update.layout)
		}
		slog.Warn("Flat cache keys changed, building the current index in memory", "path", cpath)
		idx.installBSLPaths(idx.dir, update.paths, update.ids)
		idx.buildLoadedShards("", false, nil, false, nil)
		return idx.BuildError()
	}

	var shards []bleve.Index
	openErr := shardErr
	if openErr == nil {
		openErr = checkFlatBoltFiles(shardDirs)
	}
	if openErr == nil {
		shards, openErr = openCachedShards(shardDirs, false, "")
	}
	if openErr != nil && !confirmedFlatShardDamage(openErr) {
		return flatAttachmentError(openErr)
	}
	if openErr == nil {
		validationErr := checkFlatShards(shards, manifest)
		if validationErr == nil && len(shards) > 1 {
			validationErr = checkFlatUpdatePlacement(shards, manifest, update.diff)
		}
		if validationErr != nil {
			openErr = fmt.Errorf("flat shards do not match the manifest: %w", validationErr)
			closeErr := closeCachedShards(shards)
			if closeErr != nil || !errors.Is(openErr, errShardSetMismatch) {
				return errors.Join(openErr, closeErr)
			}
			shards = nil
		}
	}

	// A writer or adopter may have taken the old stamp while we prepared or
	// opened shards. Never update or recover a flat cache on that observation.
	current, err := LoadManifest(cpath)
	if err != nil {
		return errors.Join(err, closeCachedShards(shards))
	}
	if current == nil || !current.sameRevision(manifest) {
		return errors.Join(fmt.Errorf("flat index manifest changed while opening shards"), closeCachedShards(shards))
	}
	if openErr != nil {
		// Recover the corrupt flat cache without deleting immutable generations.
		useCache, err := dropFlatCacheForRecovery(cpath, openErr.Error())
		if err != nil {
			return errors.Join(openErr, err)
		}
		if useCache {
			idx.acquireCacheLock(cpath)
		} else if prewarm {
			return fmt.Errorf("flat index cache is in use, cannot persist a rebuild: %w", openErr)
		} else {
			slog.Info("Building a temporary index in memory beside a cache held by another process", "path", cpath)
		}
		idx.buildShards(cpath, useCache, false)
		return idx.BuildError()
	}
	idx.shards = shards
	idx.alias.Add(shards...)
	idx.acquireCacheLock(cpath)
	if err := idx.loadFromManifestAndDiff(cpath, manifest, update); err != nil {
		return err
	}
	idx.pathIndex = NewPathIndexWithFiles(idx.names, idx.pathByName)
	modules := len(idx.names)
	idx.ready.Store(true)
	slog.Info("Opened cached index", "shards", len(shards), "modules", modules)
	if showProgress.Load() {
		fmt.Fprintf(os.Stderr, "[%s] Индекс загружен из кэша: %d модулей\n",
			time.Now().Format("15:04:05"), modules)
	}
	return nil
}

// reindexGeneration performs a generation-aware reindex: it builds a fresh
// immutable generation for the current dump signature and attaches it to idx
// read-only. It NEVER wipes a generation a live reader holds — that is the core
// safety property. Old generations are left on disk and reaped by the GC pass at
// the end. Runs in NewIndex's background goroutine; the caller closes idx.done.
func (idx *Index) reindexGeneration(dir, cacheDir string, prewarm bool) error {
	input, err := idx.options.observeGenerationContext(idx.ctx, dir)
	if ctxErr := idx.ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		if prewarm {
			return fmt.Errorf("reindex: computing the dump signature: %w", err)
		}

		cpath, cacheErr := idx.options.CacheDir(dir, cacheDir)
		if cacheErr == nil {
			if pid, present := readCacheLock(cpath); present && pid != os.Getpid() {
				return fmt.Errorf("reindex: computing the dump signature: %w", err)
			}
		}
		if ctxErr := idx.ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		// If the signature is unavailable, the flat rebuild preserves g/.
		slog.Warn("reindex: could not compute generation signature; falling back to a "+
			"flat rebuild (generations preserved)", "dir", dir, "error", err)
		if cacheErr == nil {
			removeFlatCacheContents(cpath)
			idx.acquireCacheLock(cpath)
		}
		idx.buildShards(cpath, cacheErr == nil, false)
		return idx.BuildError()
	}

	cpath, err := idx.options.CacheDir(dir, cacheDir)
	if err != nil {
		return fmt.Errorf("reindex: no writable cache directory: %w", err)
	}
	gensig := input.sig
	genDir := generationDir(cpath, gensig)

	// Validate the replacement before moving the old copy and carry a reader
	// claim into the published generation so GC cannot take it before attach.
	reg, err := idx.options.forceRebuildGeneration(dir, cpath, input, withClaim)
	if err != nil {
		return fmt.Errorf("reindex: building generation: %w", err)
	}

	if err := idx.attachReadOnlyShards(genDir, reg); err != nil {
		return err
	}
	idx.reloadLayout.Store(&input.layout)
	if err := idx.loadNamesReadOnly(genDir, input.hasIndexableModule, false); err != nil {
		return err
	}
	idx.pathIndex = NewPathIndexWithFiles(idx.names, idx.pathByName)
	if err := idx.ctx.Err(); err != nil {
		return err
	}
	// THE FLAT CACHE GOES TOO, and only now that the replacement is proven.
	//
	// A generation-aware reindex builds a fresh generation and never touches g/,
	// which is the safety property it exists for. What it never touched either is
	// the LEGACY FLAT CACHE beside g/ under the same per-dump cache dir, and that
	// flat cache is what NewIndex's warm-start path opens on the next start. So
	// --reindex produced a correct generation that the local open never reads and
	// left the cache the user asked to discard exactly where it was: measured, a
	// flat manifest carrying a fabricated docID is replayed again on the very next
	// start after a --reindex.
	//
	// The removal is guarded by the serve lock and preserves g/, because the reason
	// the reindex stopped doing os.RemoveAll(cpath) has not gone away: a flat cache
	// another live process has memory-mapped must not be unlinked under it. A lock
	// held by anyone but us means the flat cache stays and the reindex is simply
	// not durable for that start, which is the same outcome as today and strictly
	// better than corrupting a peer.
	//
	// It runs AFTER the attach and the name load, so a reindex that failed to
	// produce a usable generation leaves the old flat cache in place as the
	// fallback it has always been.
	pid, present := readCacheLock(cpath)
	if err := idx.ctx.Err(); err != nil {
		return err
	}
	if !present || pid == os.Getpid() {
		if _, err := removeFlatCacheContents(cpath); err != nil {
			if prewarm {
				return fmt.Errorf("reindex: removing the old flat cache: %w", err)
			}
			slog.Warn("reindex: could not fully remove the old flat cache", "path", cpath, "error", err)
		}
	} else {
		slog.Info("reindex: leaving the legacy flat cache in place because another process "+
			"holds it; the fresh generation is served, but this cache dir still carries the "+
			"old flat index", "path", cpath, "holder_pid", pid)
	}

	if err := idx.ctx.Err(); err != nil {
		return err
	}
	modules := len(idx.names)
	idx.attachmentNotice.recordCheck(input.checkTime())
	idx.ready.Store(true)

	// Now that a fresh generation is current, reap old, unheld generations.
	if dropped, gcErr := idx.options.GCGenerations(dir, cacheDir, gensig); gcErr != nil {
		slog.Warn("reindex: GC of old generations failed", "error", gcErr)
	} else if len(dropped) > 0 {
		slog.Info("reindex: GC removed old generations", "count", len(dropped))
	}

	slog.Info("Reindex built and adopted a fresh generation",
		"gen", gensig, "modules", modules)
	if showProgress.Load() {
		fmt.Fprintf(os.Stderr, "[%s] Переиндексация завершена: %d модулей (поколение %s)\n",
			time.Now().Format("15:04:05"), modules, gensig)
	}
	return nil
}

// acquireCacheLock marks cpath as in use by this process for the lifetime of the
// index (released in Close), so a concurrent `--build-index` does not clobber a
// cache the running server has memory-mapped. Best-effort: a failure to write the
// lock is logged but does not stop the server.
func (idx *Index) acquireCacheLock(cpath string) {
	if cpath == "" {
		return
	}
	if err := writeCacheLock(cpath); err != nil {
		slog.Warn("dump: could not write cache lock; a concurrent --build-index "+
			"could clobber this cache", "path", cpath, "error", err)
		return
	}
	idx.lockDir = cpath
}

// BuildCache synchronously builds (or refreshes) the on-disk search-index cache
// for dir and returns once the build has completed and been persisted. It is the
// offline pre-warm entry point behind the --build-index CLI flag: running it
// before `serve` lets the server open a warm cache instead of paying the
// expensive in-memory cold build (high transient RSS) on first start.
//
// cacheDir follows NewIndex semantics: empty selects the platform cache dir
// (os.UserCacheDir), otherwise the given directory is used. reindex forces a full
// rebuild. BuildCache returns an error if no writable cache location is available
// (nothing would be persisted, so every serve would rebuild) or if the build
// fails.
func BuildCache(dir, cacheDir string, reindex bool) error {
	return (IndexOptions{}).BuildCache(dir, cacheDir, reindex)
}

// BuildCache pre-warms the cache addressed by these index options.
func (opts IndexOptions) BuildCache(dir, cacheDir string, reindex bool) error {
	start := time.Now()
	cpath, err := opts.CacheDir(dir, cacheDir)
	if err != nil {
		return fmt.Errorf("no writable cache directory (set MCP_1C_CACHE_DIR to a writable path): %w", err)
	}

	// Refuse to rebuild a cache that a running server (or another build) has open
	// and memory-mapped: a destructive rebuild would corrupt that process's view
	// and/or race its writes. The lock is written by NewIndex while a cache is
	// open and removed on Close.
	if pid, present := readCacheLock(cpath); present {
		who := "another mcp-1c process"
		if pid > 0 {
			who = fmt.Sprintf("mcp-1c (pid %d)", pid)
		}
		return fmt.Errorf("index cache %s is in use by %s; stop the running server "+
			"before using --build-index. If no server is running this is a stale lock — "+
			"delete %s and retry", cpath, who, filepath.Join(cpath, serveLockName))
	}

	idx, err := opts.newIndex(dir, cacheDir, reindex, true)
	if err != nil {
		return err
	}
	if err := finishCacheBuild(idx); err != nil {
		return err
	}

	// Issue #26: the cache folder is named after an opaque hash of the dump's
	// absolute path, so it is not obvious which dump a folder maps to. Print the
	// folder and drop a human-readable dump.json (dump path, module count, build
	// timing) into it. Both run only after a successful build and are best-effort,
	// so a failure here never fails the build.
	fmt.Fprintf(os.Stderr, "Папка индексов: %s\n", cpath)
	writeDumpInfo(cpath, dir, idx.ModuleCount(), time.Since(start))

	return nil
}

func finishCacheBuild(idx *Index) (err error) {
	defer func() {
		if closeErr := idx.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing built index cache: %w", closeErr))
		}
	}()
	<-idx.Done()
	if err := idx.BuildError(); err != nil {
		return fmt.Errorf("building index cache: %w", err)
	}
	if !idx.Ready() {
		return fmt.Errorf("index build did not complete")
	}
	return nil
}

// BuildVersion is the mcp-1c binary version string (the same value printed by
// `mcp-1c version`, injected via -ldflags "-X main.version=..."). main sets it at
// startup, before opening any indexes, and must leave it unchanged while they
// are live. Serve opens and successful Reload calls also refresh dump.json;
// library consumers must set this once to retain their binary version in those
// mappings. The dump package cannot import main, hence this var;
// it is empty for non-main callers (e.g. tests), in which case the field is
// omitted from the JSON.
var BuildVersion string

// dumpInfo is the human-readable mapping written to <hash>/dump.json. The cache
// folder is named sha256(abs dump path)[:8], which is opaque; this file records
// the dump path and build facts so a folder can be traced back to its dump
// (issue #26). The schema field lets the format grow compatibly.
type dumpInfo struct {
	Schema       int     `json:"schema"`
	DumpPath     string  `json:"dump_path"`
	Modules      int     `json:"modules"`
	BuildSeconds float64 `json:"build_seconds"`
	BuiltAt      string  `json:"built_at"`
	Version      string  `json:"mcp_1c_version,omitempty"`
	Platform     string  `json:"platform"`
}

// writeDumpInfo writes the human-readable dump.json into the TOP-LEVEL cache
// folder cpath, mapping it to dumpDir. dumpDir is absolutized so dump_path matches
// the absolute path the folder hash is derived from (cachePath hashes the abs
// path; idx.dir is the raw, possibly relative, dir passed to NewIndex). cpath must
// be the stable top-level <hash> dir, never a per-generation dir under g/ (those
// are reaped by GCGenerations). Best-effort: any failure is logged and ignored so
// it never fails an otherwise-successful index build.
func writeDumpInfo(cpath, dumpDir string, modules int, elapsed time.Duration) {
	absDir := dumpDir
	if abs, err := filepath.Abs(dumpDir); err == nil {
		absDir = abs
	}
	err := publishDumpInfo(cpath, dumpInfo{
		Schema:       1,
		DumpPath:     absDir,
		Modules:      modules,
		BuildSeconds: elapsed.Seconds(),
		BuiltAt:      time.Now().Format(time.RFC3339),
		Version:      BuildVersion,
		Platform:     runtime.GOOS,
	})
	out := filepath.Join(cpath, "dump.json")
	// Multiple serving processes share this mapping. Replace a complete sibling
	// file so readers never observe truncated JSON and failed writes retain the
	// previous mapping. Each writer owns its unique temporary file.
	if err != nil {
		slog.Warn("dump: could not write dump.json; cache folder mapping skipped",
			"path", out, "error", err)
	}
}

func replaceDumpInfo(cpath, out string, data []byte) error {
	f, err := os.CreateTemp(cpath, ".dump-info-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), out)
}

// setBuildErr stores a build error atomically.
func (idx *Index) setBuildErr(err error) {
	idx.buildErr.Store(&err)
}

// buildShards loads BSL files and builds N shards in parallel.
func (idx *Index) buildShards(cpath string, useCache, strictRead bool) {
	idx.progress.begin(IndexWalking, 0)
	// Load module paths only (no file content). The shard builders below read
	// each .bsl from disk on demand, so the full corpus (hundreds of MB) is never
	// resident at once — the dominant cold-build memory peak. Sort names into the
	// same lexicographic order loadBSLFiles produced, which reproducible shard
	// keys and stable regex/exact scan order depend on.
	if err := idx.loadBSLPaths(idx.dir); err != nil {
		idx.setBuildErr(generationSourceError{fmt.Errorf("loading BSL paths: %w", err)})
		return
	}
	idx.buildLoadedShards(cpath, useCache, nil, strictRead, nil)
}

func (idx *Index) buildLoadedShards(cpath string, useCache bool, source *sampledGenerationSource, strictRead bool, probe *dumpSourceProbe) {
	slices.Sort(idx.names)
	total := len(idx.names)
	indexed := &idx.progress.begin(IndexBuilding, total).processed
	if total == 0 {
		if err := probe.checkCurrentRoot(); err != nil {
			idx.setBuildErr(err)
			return
		}
		idx.pathIndex = NewPathIndex(nil)
		idx.ready.Store(true)
		slog.Info("No BSL modules found, index is empty")
		if showProgress.Load() {
			fmt.Fprintf(os.Stderr, "Внимание: в директории %s не найдено .bsl файлов\n", idx.dir)
		}
		return
	}

	n := shardCount(total)
	groups := splitByHash(idx.names, n)
	slog.Info("Building index", "modules", total, "shards", n)
	if showProgress.Load() {
		fmt.Fprintf(os.Stderr, "[%s] Индексация: найдено %d модулей...\n",
			time.Now().Format("15:04:05"), total)
	}

	var basePath string
	if cpath != "" && useCache {
		os.MkdirAll(cpath, 0o755)
		basePath = cpath
	}

	// Persister nap time (favouring in-memory segment merging) is applied per-index
	// via scorchPersisterOptions inside buildShard, not by writing scorch's process
	// global DefaultPersisterNapTimeMSec. The global raced when a sibling base
	// attached read-only shards while this base was building (see scorchPersisterCfg).

	// Build the BSL mapping once and share across all shards.
	bslMapping := buildBSLMapping()

	// The map is immutable once shard builders start. Each document belongs to
	// exactly one shard, which writes only its own stamp.
	var readStamps map[string]*fileStamp
	if basePath != "" && source == nil {
		stamps := make([]fileStamp, total)
		readStamps = make(map[string]*fileStamp, total)
		for i, name := range idx.names {
			readStamps[name] = &stamps[i]
		}
	}

	// Content resolver: shard builders read each module's source from disk on
	// demand (bounded memory) instead of from a fully-resident content map.
	// pathByName is only read during the build, so concurrent access from the
	// shard goroutines needs no lock.
	pathByName := idx.pathByName
	getContent := func(name string) (string, error) {
		if err := idx.ctx.Err(); err != nil {
			return "", err
		}
		var content string
		var err error
		switch {
		case source != nil:
			content, err = source.read(name)
		case readStamps != nil:
			var sampled sampledModule
			sampled, err = readStampedModule(pathByName[name], os.Open, nil)
			if err == nil {
				*readStamps[name] = sampled.stamp
				content = stripBOM(string(sampled.data))
			}
		default:
			content, err = readModuleContentErr(pathByName[name])
		}
		if err != nil {
			return "", generationSourceError{err}
		}
		return content, nil
	}

	if basePath == "" && !strictRead {
		resolve := getContent
		getContent = func(name string) (string, error) {
			content, _ := resolve(name)
			return content, nil
		}
	}

	// Tighten GC for the parallel build instead of disabling it. Previously the
	// whole build ran with GC OFF (debug.SetGCPercent(-1)), so tokenization and
	// analysis transients accumulated across every shard and inflated peak RSS
	// many-fold on a cold build — the serve-time OOM. A lower-than-default GC
	// target keeps heap headroom small during this allocation-heavy phase and is
	// restored afterwards. It is relative (no fixed byte budget), so it adapts to
	// any config size. With GC enabled, a process memory limit set via
	// debug.SetMemoryLimit (e.g. the Advanced --memory-limit flag) is now also
	// honoured — it was a no-op while GC was disabled.
	oldGC := debug.SetGCPercent(buildGCPercent)
	defer debug.SetGCPercent(oldGC)

	start := time.Now()

	type shardResult struct {
		index bleve.Index
		id    int
		err   error
	}
	results := make(chan shardResult, n)

	// Progress ticker: only active for interactive terminal launches. Writing to
	// stderr in pipe/MCP mode can trigger restart loops in strict MCP clients.
	stopProgress := make(chan struct{})
	tickerActive := showProgress.Load()
	if tickerActive {
		ticker := time.NewTicker(500 * time.Millisecond)
		go func() {
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					done := indexed.Load()
					pct := done * 100 / int64(total)
					fmt.Fprintf(os.Stderr, "\rИндексация: %d/%d (%d%%)   ", done, total, pct)
				case <-stopProgress:
					fmt.Fprintf(os.Stderr, "\r%80s\r", "")
					return
				}
			}
		}()
	}

	for i := range n {
		go func(shardID int) {
			select {
			case <-idx.ctx.Done():
				results <- shardResult{id: shardID, err: idx.ctx.Err()}
				return
			default:
			}

			var shardPath string
			if basePath != "" {
				shardPath = filepath.Join(basePath, fmt.Sprintf("shard_%d", shardID))
			}

			shard, err := buildShard(shardPath, groups[shardID], getContent, shardID, n, bslMapping, indexed)
			results <- shardResult{index: shard, id: shardID, err: err}
		}(i)
	}

	// Collect. Always receive all n to avoid goroutine leak.
	shards := make([]bleve.Index, n)
	var firstErr error
	for range n {
		res := <-results
		if res.err != nil && firstErr == nil {
			firstErr = res.err
			idx.cancel()
		}
		if res.index != nil {
			shards[res.id] = res.index
		}
	}
	if tickerActive {
		close(stopProgress)
	}
	if firstErr == nil && basePath != "" && source == nil {
		firstErr = idx.saveManifest(basePath, readStamps)
	}
	if firstErr == nil {
		firstErr = probe.checkCurrentRoot()
	}

	if firstErr != nil {
		for _, s := range shards {
			if s != nil {
				s.Close()
			}
		}
		// Clean up after THIS build and nothing else. Two bounds, both of them
		// corrections. basePath rather than cpath: a build that never used the cache
		// (the in-memory degrade, or no writable cache at all) wrote nothing there
		// and has nothing to clean up, yet this branch used to delete the directory
		// anyway. And removeFlatCacheContents rather than os.RemoveAll: the partial
		// shards this build left are the flat cache's, while the immutable
		// generations beside them were written by other runs, are sealed, and may be
		// memory-mapped by a live reader right now.
		if basePath != "" {
			removed, cleanupErr := removeFlatCacheContents(basePath)
			slog.Error("index build failed; removed the partial flat index cache it had "+
				"written. The immutable generations under g/ were kept",
				"path", basePath, "removed", strings.Join(removed, " "), "error", firstErr, "cleanup_error", cleanupErr)
		}
		idx.setBuildErr(firstErr)
		return
	}

	idx.shards = shards
	idx.alias.Add(shards...)
	idx.pathIndex = NewPathIndexWithFiles(idx.names, idx.pathByName)

	// contentByName is intentionally left empty: the cold build streamed content
	// from disk (see getContent above) and never populated it. GetContent lazily
	// loads individual modules from disk via pathByName, and regex/exact scans
	// stream content (see searchLineByLine/contentForScan), so the full corpus is
	// never resident after the build either.

	idx.ready.Store(true)

	slog.Info("Index ready", "modules", total, "shards", n, "elapsed", time.Since(start))
	if showProgress.Load() {
		fmt.Fprintf(os.Stderr, "Индексация завершена за %.1fс: %d модулей готово к поиску\n",
			time.Since(start).Seconds(), total)
	}
}

// scorchPersisterNapTimeMSec is the persister nap time (milliseconds) applied
// per-index via the "scorchPersisterOptions" scorch config to favour in-memory
// segment merging during indexing. It replaces a write to scorch's process-global
// DefaultPersisterNapTimeMSec, which raced when one base built shards while a
// sibling base concurrently attached read-only shards (parsePersisterOptions reads
// that global on every index open). Keeping the value out of the shared global
// removes the race while preserving the same 500ms nap behaviour.
const scorchPersisterNapTimeMSec = 500

// scorchPersisterCfg returns a fresh per-index persister-options map (a new map on
// every call so concurrently opened indexes never share one instance). Use it as
// the "scorchPersisterOptions" entry of a bleve scorch config map; scorch
// JSON-decodes it into persisterOptions.PersisterNapTimeMSec.
func scorchPersisterCfg() map[string]any {
	return map[string]any{"PersisterNapTimeMSec": scorchPersisterNapTimeMSec}
}

// openCachedShards opens pre-built Bleve shard indexes from disk.
// On any error, all previously opened shards are closed.
//
// When readOnly is true the shards are opened with scorch's read_only mode
// (bleve.OpenUsing(..., {"read_only": true})), which takes a bbolt LOCK_SH on
// each shard's root.bolt instead of the default exclusive LOCK_EX. That lets N
// processes open the SAME generation concurrently — the core of concurrent
// same-dump serve. boltTimeout bounds how long a conflicting open waits for the
// flock before failing; it MUST be a Go duration STRING (e.g. "5s"): scorch
// reads bolt_timeout via config["bolt_timeout"].(string)+time.ParseDuration, so
// a wrong type (int / time.Duration) is silently dropped and the open reverts to
// the wait-forever default (Timeout=0) — the original infinite hang. An empty
// boltTimeout leaves scorch's default (wait indefinitely); pass a non-empty
// value whenever a conflicting holder is possible.
func openCachedShards(dirs []string, readOnly bool, boltTimeout string) ([]bleve.Index, error) {
	shards := make([]bleve.Index, len(dirs))
	for i, dir := range dirs {
		var (
			blevIdx bleve.Index
			err     error
		)
		if readOnly {
			cfg := map[string]any{
				"read_only":              true,
				"scorchPersisterOptions": scorchPersisterCfg(),
			}
			if boltTimeout != "" {
				cfg["bolt_timeout"] = boltTimeout // MUST be a duration STRING — see doc above
			}
			blevIdx, err = openShard(dir, boltTimeout, cfg)
		} else {
			blevIdx, err = openShard(dir, boltTimeout, map[string]any{
				"scorchPersisterOptions": scorchPersisterCfg(),
			})
		}
		if err != nil {
			if errors.Is(err, bleve.ErrorIndexMetaMissing) {
				// Bleve uses this error for every metadata read failure. Keep the
				// filesystem cause so a permission error cannot authorize removal.
				if _, readErr := os.ReadFile(filepath.Join(dir, "index_meta.json")); readErr != nil {
					err = errors.Join(err, readErr)
				}
			}
			return nil, errors.Join(cachedShardOpenError{number: i, cause: err}, closeCachedShards(shards[:i]))
		}
		shards[i] = blevIdx
	}
	return shards, nil
}

var (
	errDamagedShard   = errors.New("damaged index shard")
	errTruncatedStore = fmt.Errorf("%w: truncated store", errDamagedShard)
)

// openShard reports as an error the damage on which Bleve panics. After a panic
// the files of the shard stay open until the process exits.
func openShard(dir, boltTimeout string, cfg map[string]any) (shard bleve.Index, err error) {
	if err := checkBoltSize(dir, boltTimeout); err != nil {
		return nil, err
	}
	defer func() {
		if recover() != nil {
			shard, err = nil, fmt.Errorf("%w: internal error while opening the index", errDamagedShard)
		}
	}()
	return bleve.OpenUsing(dir, cfg)
}

// checkBoltSize compares root.bolt with the number of pages it says it has.
// Reading a missing page through the memory mapping ends the process, and
// recover does not catch it. Here Bolt reads only the first two pages, after
// checking that the file has them. Any other failure is left for Bleve to report.
func checkBoltSize(dir, boltTimeout string) error {
	path := filepath.Join(dir, "store", "root.bolt")
	timeout, _ := time.ParseDuration(boltTimeout) // empty waits for the lock, as in Bleve
	db, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true, Timeout: timeout})
	if errors.Is(err, bolterrors.ErrTimeout) {
		return err // Bleve would wait for the same lock again
	}
	if err != nil {
		return nil
	}
	defer db.Close()
	return db.View(func(tx *bolt.Tx) error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.Size() < tx.Size() {
			return fmt.Errorf("%w: %s/store/root.bolt has %d bytes instead of at least %d",
				errTruncatedStore, filepath.Base(dir), info.Size(), tx.Size())
		}
		return nil
	})
}

// A writable Bolt open creates a missing store and initializes an empty one.
// Observe this evidence before opening any flat shard for writing.
func checkFlatBoltFiles(dirs []string) error {
	var damage error
	for _, dir := range dirs {
		path := filepath.Join(dir, "store", "root.bolt")
		info, err := os.Stat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			damage = err
		case err != nil:
			return err
		case info.Mode().IsRegular() && info.Size() == 0:
			damage = fmt.Errorf("%w: empty flat shard store %q", errShardSetMismatch, path)
		}
	}
	return damage
}

type cachedShardOpenError struct {
	number int
	cause  error
}

func (e cachedShardOpenError) Error() string {
	return fmt.Sprintf("opening shard %d: %v", e.number, e.cause)
}
func (e cachedShardOpenError) Unwrap() error { return e.cause }

type cachedShardCloseError struct{ error }

func (e cachedShardCloseError) Unwrap() error { return e.error }

func closeCachedShards(shards []bleve.Index) error {
	var closeErr error
	for i, shard := range shards {
		if err := shard.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("closing shard %d: %w", i, err))
		}
	}
	if closeErr == nil {
		return nil
	}
	return cachedShardCloseError{closeErr}
}

func confirmedFlatShardDamage(err error) bool {
	var closeErr cachedShardCloseError
	if errors.As(err, &closeErr) {
		return false
	}
	return errors.Is(err, errShardSetMismatch) ||
		errors.Is(err, errTruncatedStore) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, bleve.ErrorIndexPathDoesNotExist) ||
		errors.Is(err, bleve.ErrorIndexMetaCorrupt) ||
		errors.Is(err, bolterrors.ErrInvalid) ||
		errors.Is(err, bolterrors.ErrChecksum)
}

// buildIndexBuilder creates a Bleve index using the offline builder (bleve.NewBuilder).
// This approach bypasses Scorch persister/merger goroutines and is faster for bulk loading.
// The builder writes segments to disk, merges them, and produces a ready-to-open index.
// After builder.Close(), the index is opened with bleve.Open().
// Requires a non-empty indexPath (cannot work in-memory).
func buildIndexBuilder(indexPath string, names []string, contentByName map[string]string) (bleve.Index, error) {
	bslMapping := buildBSLMapping()

	// Co-locate the offline builder's scratch on the destination filesystem so its
	// final segment rename never crosses devices (EXDEV). See coLocateBuildScratch.
	scratchPrefix, cleanupScratch, err := coLocateBuildScratch(indexPath)
	if err != nil {
		return nil, err
	}
	defer cleanupScratch()

	builder, err := bleve.NewBuilder(indexPath, bslMapping, map[string]any{
		"forceSegmentType":    "zap",
		"forceSegmentVersion": zapSegmentVersion, // folded into GenSig — see BUMP PROTOCOL
		"batchSize":           5000,
		"buildPathPrefix":     scratchPrefix,
	})
	if err != nil {
		return nil, fmt.Errorf("creating bleve builder: %w", err)
	}

	total := len(names)

	for _, name := range names {
		parts := parseModuleName(name)

		doc := bslDocumentFor(parts, contentByName[name])

		if err := builder.Index(name, doc); err != nil {
			builder.Close()
			return nil, fmt.Errorf("builder indexing doc %q: %w", name, err)
		}
	}
	if total > 0 {
		slog.Info("Indexing BSL modules done", "count", total)
	}

	if err := builder.Close(); err != nil {
		return nil, fmt.Errorf("closing bleve builder: %w", err)
	}

	blevIdx, err := bleve.OpenUsing(indexPath, map[string]any{
		"scorchPersisterOptions": scorchPersisterCfg(),
	})
	if err != nil {
		return nil, fmt.Errorf("opening built index: %w", err)
	}

	return blevIdx, nil
}

// buildIndexBatch creates a Bleve index using NewUsing + manual batch operations.
// This is the fallback for in-memory builds where NewBuilder cannot be used.
func buildIndexBatch(indexPath string, names []string, contentByName map[string]string) (bleve.Index, error) {
	bslMapping := buildBSLMapping()

	// Persister nap time favours in-memory segment merging with unsafe_batch. Set
	// per-index via scorchPersisterOptions instead of scorch's process-global
	// DefaultPersisterNapTimeMSec, so it never races a concurrent attach.
	blevIdx, err := bleve.NewUsing(indexPath, bslMapping, "scorch", "scorch", map[string]any{
		"unsafe_batch":           true,
		"scorchPersisterOptions": scorchPersisterCfg(),
	})
	if err != nil {
		return nil, fmt.Errorf("creating bleve index: %w", err)
	}

	total := len(names)
	const batchSize = 5000

	batch := blevIdx.NewBatch()
	for i, name := range names {
		parts := parseModuleName(name)

		doc := bslDocumentFor(parts, contentByName[name])

		batch.Index(name, doc)

		if (i+1)%batchSize == 0 || i+1 == total {
			if err := blevIdx.Batch(batch); err != nil {
				blevIdx.Close()
				return nil, fmt.Errorf("indexing batch: %w", err)
			}
			batch = blevIdx.NewBatch()
		}

	}
	if total > 0 {
		slog.Info("Indexing BSL modules done", "count", total)
	}

	return blevIdx, nil
}

// loadBSLFiles walks the dump directory and reads all .bsl files in parallel,
// populating idx.names and idx.contentByName.
func (idx *Index) loadBSLFiles(dir string) error {
	// Phase 1: collect all .bsl file paths (fast directory walk, no file I/O).
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".bsl") {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return fmt.Errorf("walking dump directory: %w", err)
	}

	relPaths := func(yield func(string) bool) {
		for _, path := range paths {
			if rel, err := filepath.Rel(dir, path); err == nil && !yield(filepath.ToSlash(rel)) {
				return
			}
		}
	}
	layout := idx.layout().finalizeNamespaces(relPaths)

	// Phase 2: read files in parallel using a worker pool.
	results := make(chan loadedModule, len(paths))
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.NumCPU())

	for _, p := range paths {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			// Stamp before reading so the cached entry can never claim a revision
			// newer than the bytes it holds (see GetContent for why the order
			// matters). A file that cannot be stat'ed is skipped like an
			// unreadable one.
			stamp, stamped := statStamp(path)
			if !stamped {
				return
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return // skip unreadable files
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return
			}
			relSlash := filepath.ToSlash(rel)
			name := layout.moduleKey(rel)
			results <- loadedModule{name: name, relPath: relSlash, content: stripBOM(string(data)), stamp: stamp}
		}(p)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	// Collect results from workers.
	if idx.pathToDocID == nil {
		idx.pathToDocID = make(map[string]string, len(paths))
	}
	for m := range results {
		idx.names = append(idx.names, m.name)
		idx.pathToDocID[m.relPath] = m.name
		// Also store absolute path for lazy-load compatibility.
		absPath := filepath.Join(dir, filepath.FromSlash(m.relPath))
		idx.pathByName[m.name] = absPath
		idx.setCachedModule(m.name, cachedModule{content: m.content, stamp: m.stamp, fromFile: true, source: moduleFileSource{path: absPath}})
	}

	// Workers finish in nondeterministic timing order, so the resulting
	// idx.names slice depends on goroutine scheduling. Sort lexicographically
	// to guarantee a stable enumeration order across runs on the same dump,
	// which is required for reproducible cache keys, chunking, vocabulary
	// and TF-IDF downstream. Maps (contentByName, pathToDocID, pathByName)
	// are unaffected because they are keyed by name/relPath.
	slices.Sort(idx.names)

	// Count what the map writes above silently swallowed. Every duplicate name in
	// idx.names is one file whose content the previous line's maps no longer hold.
	idx.noteCollapsedKeys(idx.names)

	return nil
}

// loadBSLPaths walks the dump directory and collects file paths without reading content.
// Populates idx.names, idx.pathByName, and idx.pathToDocID.
// This is the fast startup path (~0.5s) used when cached shards exist.
func (idx *Index) loadBSLPaths(dir string) error {
	return idx.loadBSLPathsWithSource(dir, nil)
}

func (idx *Index) loadBSLPathsWithSource(dir string, probe *dumpSourceProbe) error {
	var paths []string
	var inspectXML func(string)
	if probe != nil {
		inspectXML = probe.inspectXML
	}
	err := visitDumpFiles(idx.ctx, dir, readDumpDir, func(f bslFile) error {
		if err := idx.ctx.Err(); err != nil {
			return err
		}
		// Directory symlinks are not walked. Include a linked BSL leaf only
		// when its target remains inside the dump.
		eligible := indexableBSLPath(dir, f.path, f.entry.Type())
		if probe != nil {
			eligible = selectedBSLPath(dir, f.path, f.entry.Type())
		}
		if eligible {
			paths = append(paths, f.rel)
		}
		return nil
	}, inspectXML)
	if err != nil {
		return err
	}
	ids := assignBSLDocIDs(paths, idx.layout())
	// A cancelled load keeps the list already installed.
	if err := idx.ctx.Err(); err != nil {
		return err
	}
	idx.installBSLPaths(dir, paths, ids)
	return nil
}

func indexableBSLPath(dir, path string, mode fs.FileMode) bool {
	return mode&fs.ModeSymlink == 0 || pathWithinRoot(dir, path)
}

func selectedBSLPath(dir, path string, mode fs.FileMode) bool {
	if mode.IsRegular() {
		return true
	}
	if mode&fs.ModeSymlink == 0 || !pathWithinRoot(dir, path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// assignBSLDocIDs keeps unambiguous keys and assigns every member of a
// collision a key carrying its complete raw relative path.
func assignBSLDocIDs(paths []string, layout extensionLayout) map[string]string {
	layout = layout.finalizeNamespaces(slices.Values(paths))
	ids := make(map[string]string, len(paths))
	counts := make(map[string]int, len(paths))
	for _, path := range paths {
		key := layout.moduleKey(path)
		ids[path] = key
		counts[key]++
	}
	for _, path := range paths {
		key := ids[path]
		if counts[key] == 1 {
			continue
		}
		prefix, suffix := collisionKeyParts(key, path)
		// The path encoding cannot contain '@', so distinct paths have
		// distinct qualifiers. Reserve all original keys, even old ambiguous ones.
		for counts[prefix+suffix] != 0 {
			prefix += "@"
		}
		ids[path] = prefix + suffix
	}
	return ids
}

func collisionKeyParts(key, path string) (prefix, suffix string) {
	prefix = key
	if dot := strings.LastIndexByte(key, '.'); dot >= 0 {
		prefix, suffix = key[:dot], key[dot:]
	}
	return prefix + extensionRootSeparator + encodeKeyPath(path), suffix
}

// isAssignedBSLKey also recognizes a base key qualified because it collided.
func isAssignedBSLKey(id, key, path string) bool {
	if id == key {
		return true
	}
	prefix, suffix := collisionKeyParts(key, path)
	rest, matched := strings.CutPrefix(id, prefix)
	if !matched {
		return false
	}
	return strings.TrimLeft(rest, "@") == suffix
}

func (idx *Index) installBSLPaths(dir string, paths []string, ids map[string]string) {
	names := make([]string, 0, len(paths))
	pathByName := make(map[string]string, len(paths))
	pathToDocID := make(map[string]string, len(paths))
	for _, rel := range paths {
		absPath, err := filepath.Abs(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		name := ids[rel]
		names = append(names, name)
		pathByName[name] = absPath
		pathToDocID[rel] = name
	}
	idx.mu.Lock()
	idx.names, idx.pathByName, idx.pathToDocID = names, pathByName, pathToDocID
	idx.noteCollapsedKeys(names)
	idx.mu.Unlock()
}

// contentForScan returns the BSL source for name for a full-index scan. It uses
// the in-memory content cache when the module is present there, otherwise it
// reads the file from disk via pathByName WITHOUT caching the result.
//
// Regex/exact search scans every candidate module, so caching here would re-grow
// contentByName to the full corpus size — the very allocation the cold-build fix
// drops after building (see buildShards). Streaming instead keeps a full scan's
// memory bounded to one file at a time, reclaimed by the GC. A cached entry is
// used only while its modification time and size still match the file it was read
// from (same rule as GetContent), so a scan never matches against a revision the
// dump no longer holds.
//
// A module already known to be unopenable is skipped here as well as in
// GetContent, and this path is where it costs the most: a regex or exact scan
// visits EVERY candidate, so one locked file used to add readRetryDelay to every
// scan of the whole dump rather than to one lookup.
func (idx *Index) contentForScan(name string) (string, bool) {
	source, content, found := idx.cachedContent(name)
	return idx.scanContent(name, source, content, found)
}

func (idx *Index) scanContent(name string, source moduleFileSource, content string, found bool) (string, bool) {
	if found {
		return content, true
	}
	if !idx.scanAllowed(name, source.path) {
		return "", false
	}
	content, rerr := readModuleContentErr(source.path)
	if rerr != nil {
		idx.scanFailed(name, source, rerr)
		return "", false
	}
	return content, true
}

// Use the same dump-root and negative-cache rules for every streaming scan.
func (idx *Index) scanAllowed(name, path string) bool {
	return path != "" && pathWithinRoot(idx.dir, path) && !idx.refusedAsUnreadable(name)
}

func (idx *Index) scanFailed(name string, source moduleFileSource, err error) {
	// A failure that says nothing about the file is not evidence that
	// the file cannot be opened.
	if readFailureSaysSomethingAboutTheFile(err) {
		idx.noteScanUnreadable(name, source)
	}
}

// Only publish a read failure to the inventory that supplied its source.
func (idx *Index) noteScanUnreadable(name string, source moduleFileSource) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if source.notice == idx.attachmentNotice && source.path == idx.pathByName[name] {
		idx.noteUnreadable(name)
	}
}

// moduleNameParts holds the parsed components of a human-readable module name.
type moduleNameParts struct {
	namespace string // "ext" for a module belonging to an extension, else ""
	category  string // e.g. "Справочник"
	name      string // e.g. "Номенклатура"
	module    string // e.g. "МодульОбъекта"
}

// extKeyNamespace is the first segment of every key that belongs to a
// configuration extension: "ext.<Имя>." followed by the ordinary base-config key.
// The deriver has produced that shape since the Расширения layout existed.
const extKeyNamespace = "ext"

// extKeyPrefix is the string test for membership of the extension namespace, and
// it is deliberately the WHOLE test. A consumer downstream of this package already
// decides «is this an extension» with exactly this prefix, on every module id it
// handles, and it is the same test that draws the [Расш] marker. Two predicates for
// one question inside one process is how a listing, a marker and a filter came to
// disagree about the same module; there is one predicate, and this is it.
//
// The trailing dot is load-bearing. Without it the bare token "ext" would be in the
// namespace here and out of it downstream, which is the divergence in miniature.
const extKeyPrefix = extKeyNamespace + "."

// splitModuleKey is the ONE place a docID is taken apart into the four slots a
// caller can filter on.
//
// WHY IT IS ONE PLACE. This switch used to be written out three times, in
// parseModuleName, in NewPathIndex and in PathIndex.AddEntry, and three copies
// drift: the same filter would answer differently depending on which of them
// built the entry. Everything that splits a key now goes through here.
//
// THE NAMESPACE IS RETURNED, NOT ONLY CONSUMED. Deriving the real category of an
// extension module is what lets a caller filtering by «Справочник» reach an
// extension at all, and that is the whole reason the namespace is stripped here.
// But stripping it and reporting nothing in its place made «every module that
// belongs to an extension» a set no caller could name: it had been addressable
// only for as long as the literal "ext" was sitting in the CATEGORY slot, where it
// did not belong and where it displaced the two segments that carry the meaning.
// The namespace is its own slot in the grammar, so it is its own return value: the
// category still selects across both namespaces, the namespace selects across
// every category, and a caller can intersect them.
//
// The value is the namespace TOKEN ("ext"), not the extension's name. Selecting
// one named extension is a different question from selecting the namespace, and
// only the second one is offered here.
//
// THE NAMESPACE IS PART OF THE GRAMMAR, not something to be skipped over blindly.
// Taken naively, "ext.МоёРасш.Справочник.Ном.МодульОбъекта" put the literal "ext"
// in the category slot and the EXTENSION's name where an object's name belongs,
// and dropped the two segments that carry the meaning. A caller filtering by
// «Справочник», which is the vocabulary tools/search.go documents, got nothing
// back for any extension in any dump.
//
// MEMBERSHIP AND CATEGORY DERIVATION ARE TWO RULES, AND THEY USED TO BE ONE.
//
// Membership of the namespace is the "ext." prefix, extKeyPrefix, and nothing else.
// Deriving the REAL category needs more: five segments with a category this package
// emits (categoryNames, derived from dumpDirNames) sitting after the extension
// name. The condition below decides the SECOND question only. A key it rejects
// keeps whatever category the plain split gives it and stays in the namespace.
//
// THE TWO WERE WELDED TOGETHER AND THAT COST A WHOLE PRODUCER. Keys reach this
// package from two of them. The dump deriver mints five segments,
// "ext.<Расш>.<Категория>.<Объект>.<ТипМодуля>". A live .cfe ingest mints its id
// from the extension's name and the module's container path inside the .cfe, and
// the documented container path leaves FOUR — "ext.Расш.MCP_HTTPService.<uuid>".
// While one condition answered both questions, every such module was outside the
// namespace: MEASURED, a namespace filter returned three of four extension modules
// on a fixture holding both producers, in smart, exact and regex alike, while the
// consumer's own prefix predicate accepted all four. Silently dropping live
// extension modules from an extensions-only search is not a narrower answer, it is
// a wrong one, and nothing in the answer said so.
//
// THE PRICE, STATED RATHER THAN HIDDEN. A dump root can hold a directory literally
// named «ext» — the customer whose tree started all of this had one — and
// "ext/Ном/Forms/Ф/Ext/Module.bsl" derives "ext.Ном.Форма.Ф.МодульФормы" with
// no extension anywhere in it. That key is now in the namespace. It is the same
// answer the consumer's predicate has always given for it, on the marker, in the
// inventory and in the listing, so this makes those surfaces agree rather than
// making a new mistake; and because the category condition is untouched, «Форма» is
// still not a category, the split is still not shifted, and a caller filtering by
// «Справочник» is unaffected either way.
//
// Five segments is the minimum for the CATEGORY because two are consumed and three
// are needed to fill every slot, and no real key falls under it: every path a dump
// can produce derives at least three segments, which is what
// TestNoTwoSegmentKeysInCorpus pins over the whole key corpus. The one exception
// that test states, a .bsl lying directly in the dump root, is not a shape 1C emits
// and keeps the behaviour it already had.
func splitModuleKey(docID string) (namespace, category, objectName, moduleType string) {
	parts := strings.Split(docID, ".")
	if strings.HasPrefix(docID, extKeyPrefix) {
		namespace = extKeyNamespace
	}
	if len(parts) >= 5 && parts[0] == extKeyNamespace {
		if _, ok := categoryNames[parts[2]]; ok {
			parts = parts[2:]
		}
	}
	switch {
	case len(parts) >= 3:
		return namespace, parts[0], parts[1], parts[len(parts)-1]
	case len(parts) == 2:
		return namespace, parts[0], parts[1], ""
	default:
		return namespace, "", docID, ""
	}
}

// parseModuleName splits "Справочник.Номенклатура.МодульОбъекта" into parts.
// For form paths like "Документ.Док.Форма.ФормаДок.МодульФормы", the module type
// is the last dot-separated segment ("МодульФормы"), not the third segment.
func parseModuleName(fullName string) moduleNameParts {
	namespace, category, name, module := splitModuleKey(fullName)
	return moduleNameParts{namespace: namespace, category: category, name: name, module: module}
}

// dynamicWriteShard locates an existing file-backed ID in a writable flat
// cache. Legacy flat updates could leave it outside its normal FNV shard.
func dynamicWriteShard(shards []bleve.Index, id string, fileKey bool) (int, error) {
	expected := shardForID(id, len(shards))
	if len(shards) == 1 || !fileKey {
		return expected, nil
	}
	doc, err := shards[expected].Document(id)
	if err != nil {
		return 0, fmt.Errorf("locating doc %q in shard %d: %w", id, expected, err)
	}
	if doc != nil {
		return expected, nil
	}

	found := -1
	for i, shard := range shards {
		if i == expected {
			continue
		}
		doc, err := shard.Document(id)
		if err != nil {
			return 0, fmt.Errorf("locating doc %q in shard %d: %w", id, i, err)
		}
		if doc == nil {
			continue
		}
		if found != -1 {
			return 0, fmt.Errorf("cannot write doc %q: present in shards %d and %d", id, found, i)
		}
		found = i
	}
	if found != -1 {
		return found, nil
	}
	return expected, nil
}

// IndexDoc adds or replaces a document in the index at runtime.
// New documents are routed to a shard by FNV-1a hash of the id.
// It updates contentByName and names (with dedup), so ModuleCount and all
// search modes (regex, exact, smart) reflect the new document immediately.
// Requires Ready() == true.
func (idx *Index) IndexDoc(id string, content string) error {
	if !idx.ready.Load() {
		return fmt.Errorf("index not ready: cannot IndexDoc while building")
	}
	// Snapshot the write target under mu: Reload replaces readOnly and the shard
	// slice together while readers run, so reading them unlocked would race it.
	// The bleve write below then goes to the snapshotted shard rather than to
	// whatever the field points at by the time it runs; if a reload retired that
	// shard meanwhile, bleve returns ErrorIndexClosed (its Index() checks an open
	// flag under its own lock) and the caller can retry. It never panics, and a
	// half-written shard is impossible because a retired shard is closed only
	// after the swap has published its replacement.
	readOnly, shards, fileKey := idx.writeTarget(id)
	if readOnly {
		return fmt.Errorf("index opened read-only: cannot IndexDoc (extension overlay not yet available)")
	}
	if len(shards) == 0 {
		return fmt.Errorf("index has no shards")
	}

	parts := parseModuleName(id)
	doc := bslDocumentFor(parts, content)

	si, err := dynamicWriteShard(shards, id, fileKey)
	if err != nil {
		return err
	}
	if err := shards[si].Index(id, doc); err != nil {
		return fmt.Errorf("indexing doc %q in shard %d: %w", id, si, err)
	}

	// Check existence under both locks to decide whether this is a new doc.
	idx.contentMu.RLock()
	_, inContent := idx.contentByName[id]
	idx.contentMu.RUnlock()

	idx.mu.Lock()
	path, inPath := idx.pathByName[id]
	if !inContent && !inPath {
		idx.names = append(idx.names, id)
	}
	// The document replaces whatever this ID held, so does its entry: a path index
	// keeping the values of the document replaced would filter by them.
	if idx.pathIndex != nil {
		idx.pathIndex.setEntry(derivedEntry(id, path))
	}
	idx.mu.Unlock()

	// fromFile stays false: the caller supplied this source, it was not read from
	// a file under the dump root, so there is no revision to revalidate against
	// and GetContent must keep serving exactly what was ingested.
	idx.contentMu.Lock()
	idx.setCachedModule(id, cachedModule{content: content})
	idx.contentMu.Unlock()

	return nil
}

// ensureOverlay lazily creates the per-process in-memory bleve overlay used for
// runtime extension ingest when the base shards are read-only (immutable
// generation serve). The overlay is added to the search alias so smart search
// merges base (read-only, shared) + overlay (in-memory, per-process). Created at
// most once per Index with idx.mu held. It is closed in Close.
func (idx *Index) ensureOverlayLocked() (bleve.Index, error) {
	if idx.overlay != nil {
		return idx.overlay, nil
	}
	overlayMapping := buildBSLMapping()
	originField := bleve.NewKeywordFieldMapping()
	originField.Store = false
	originField.DocValues = false
	originField.IncludeInAll = false
	overlayMapping.TypeMapping["module"].AddFieldMappingsAt(liveOverlayField, originField)
	ov, err := bleve.NewUsing("", overlayMapping, "scorch", "scorch", map[string]any{
		"unsafe_batch":           true,
		"scorchPersisterOptions": scorchPersisterCfg(),
	})
	if err != nil {
		return nil, fmt.Errorf("creating extension overlay: %w", err)
	}
	if idx.alias != nil {
		idx.alias.Add(ov)
	}
	idx.overlay = ov
	return ov, nil
}

// IndexDocWithMeta adds or replaces a document in the index with explicit metadata.
// Unlike IndexDoc, the CATEGORY and MODULE are the caller's and are not derived
// from the id. New documents are routed like IndexDoc.
// Requires Ready() == true.
//
// The NAMESPACE is derived from the id even here, exactly as PathIndex.AddEntryWithMeta
// derives it. It is a property of the key, readable from the key alone, and the
// bleve document and the path index must agree about it or the namespace filter
// would select a runtime-ingested extension module in one search mode and not in
// the other.
func (idx *Index) IndexDocWithMeta(id, content, category, module string) error {
	if !idx.ready.Load() {
		return fmt.Errorf("index not ready: cannot IndexDocWithMeta while building")
	}

	// Keys are NFC (bslPathToModuleName), and so are the caller's values the
	// index keeps beside them, so a filter compares them in one form.
	category, module = NFC(category), NFC(module)
	namespace, _, _, _ := splitModuleKey(id)
	doc := bslDocumentFor(moduleNameParts{name: id, namespace: namespace, category: category, module: module}, content)

	// Publish the live Bleve document and its filter metadata together.
	idx.mu.Lock()
	defer idx.mu.Unlock()
	readOnly, shards := idx.readOnly, idx.shards
	if readOnly {
		// Base shards are immutable (read-only generation serve). Live
		// extensions are per-process, so they go to an in-memory overlay that
		// is merged into the search alias; the immutable base is never written.
		// The overlay is NOT touched by a reload, so an ingested extension
		// survives one.
		ov, err := idx.ensureOverlayLocked()
		if err != nil {
			return err
		}
		origin := liveOverlayTerm
		doc.Overlay = &origin
		if err := ov.Index(id, doc); err != nil {
			return fmt.Errorf("indexing doc %q in overlay: %w", id, err)
		}
	} else {
		if len(shards) == 0 {
			return fmt.Errorf("index has no shards")
		}
		_, fileKey := idx.pathByName[id]
		si, err := dynamicWriteShard(shards, id, fileKey)
		if err != nil {
			return err
		}
		if err := shards[si].Index(id, doc); err != nil {
			return fmt.Errorf("indexing doc %q in shard %d: %w", id, si, err)
		}
	}

	idx.contentMu.Lock()
	_, inContent := idx.contentByName[id]
	// A live document has no file revision to revalidate.
	idx.setCachedModule(id, cachedModule{content: content})
	idx.contentMu.Unlock()

	_, inPath := idx.pathByName[id]
	if !inContent && !inPath {
		idx.names = append(idx.names, id)
	}
	if idx.pathIndex != nil {
		idx.pathIndex.setEntry(entryWithMeta(id, category, module))
	}
	if readOnly {
		if idx.overlayMeta == nil {
			idx.overlayMeta = make(map[string]docMeta)
		}
		idx.overlayMeta[id] = docMeta{category: category, module: module}
	}

	return nil
}

// DeleteDoc removes a document from the index at runtime.
// It locates the document with the same routing as IndexDoc.
// It removes from both contentByName and names, so ModuleCount and all search
// modes (regex, exact, smart) no longer see the deleted document.
// Requires Ready() == true.
func (idx *Index) DeleteDoc(id string) error {
	if !idx.ready.Load() {
		return fmt.Errorf("index not ready: cannot DeleteDoc while building")
	}

	readOnly, shards, fileKey := idx.writeTarget(id) // snapshot under mu; see IndexDoc
	if readOnly {
		// Extension docs live only in the in-memory overlay (base is immutable,
		// and DeleteDoc is only ever called with ext.-prefixed IDs). Remove from
		// the overlay if one exists; if nothing was ever ingested there is
		// nothing to delete.
		idx.mu.RLock()
		ov := idx.overlay
		idx.mu.RUnlock()
		if ov != nil {
			if err := ov.Delete(id); err != nil {
				return fmt.Errorf("deleting doc %q from overlay: %w", id, err)
			}
		}
	} else {
		if len(shards) == 0 {
			return fmt.Errorf("index has no shards")
		}
		si, err := dynamicWriteShard(shards, id, fileKey)
		if err != nil {
			return err
		}
		if err := shards[si].Delete(id); err != nil {
			return fmt.Errorf("deleting doc %q from shard %d: %w", id, si, err)
		}
	}

	idx.mu.Lock()
	idx.contentMu.Lock()
	delete(idx.contentByName, id)
	idx.contentMu.Unlock()

	delete(idx.pathByName, id)
	delete(idx.overlayMeta, id)
	if idx.pathIndex != nil {
		idx.pathIndex.RemoveEntry(id)
	}
	for i, n := range idx.names {
		if n == id {
			idx.names = append(idx.names[:i], idx.names[i+1:]...)
			break
		}
	}
	idx.mu.Unlock()

	return nil
}

// Search finds matches in indexed BSL modules. Dispatches by mode.
func (idx *Index) Search(params SearchParams) ([]Match, int, error) {
	matches, stats, err := idx.SearchWithStats(params)
	return matches, stats.Total, err
}

// SearchWithStats is Search with the shortfall between the count and the
// returned matches attached. Search is kept as the two-value form for callers
// outside this module; every caller that renders the count for a human or an
// LLM should use this one, because the count alone cannot be presented honestly
// when part of the dump has moved out from under the index.
func (idx *Index) SearchWithStats(params SearchParams) ([]Match, SearchStats, error) {
	matches, stats, _, err := idx.SearchWithSelection(params)
	return matches, stats, err
}

// SearchWithSelection preserves the attachment selected by the search for callers
// that format results after a concurrent reload.
func (idx *Index) SearchWithSelection(params SearchParams) ([]Match, SearchStats, SearchSelection, error) {
	return idx.SearchPageWithSelection(params, "", 0)
}

// SearchWithAllowedModuleIDs also returns all distinct module IDs selected by the
// smart filters, from the same index state as BM25 and independently of its limit.
func (idx *Index) SearchWithAllowedModuleIDs(params SearchParams) ([]Match, SearchStats, SearchSelection, []string, error) {
	var selection SearchSelection
	if params.Mode != "" && params.Mode != SearchModeSmart {
		return nil, SearchStats{}, selection, nil, fmt.Errorf("module IDs require smart search")
	}
	var allowed []string
	matches, stats, err := idx.searchWithSelection(params, "", 0, &selection, &allowed)
	return matches, stats, selection, allowed, err
}

// SearchPageWithSelection scans a page of matching lines, optionally narrowed to
// a dump-relative file or a directory prefix ending in a slash.
func (idx *Index) SearchPageWithSelection(params SearchParams, path string, offset int) ([]Match, SearchStats, SearchSelection, error) {
	var selection SearchSelection
	matches, stats, err := idx.searchWithSelection(params, path, offset, &selection, nil)
	return matches, stats, selection, err
}

// SearchResultPaths returns unambiguous dump-relative file paths for shown
// matches from a search on this index. A retired selection has no paths.
func (idx *Index) SearchResultPaths(selection SearchSelection, matches []Match) map[string]string {
	if len(matches) == 0 {
		return nil
	}
	root, err := filepath.Abs(idx.dir)
	if err != nil {
		return nil
	}

	idx.mu.RLock()
	if selection.notice != idx.attachmentNotice {
		idx.mu.RUnlock()
		return nil
	}
	idx.contentMu.RLock()
	paths := make(map[string]string, len(matches))
	for _, match := range matches {
		id := match.Module
		if _, seen := paths[id]; seen {
			continue
		}
		paths[id] = idx.searchResultPathLocked(id, root)
	}
	idx.contentMu.RUnlock()
	idx.mu.RUnlock()

	for id, rel := range paths {
		if rel == "" || !pathWithinRoot(root, filepath.Join(root, filepath.FromSlash(rel))) {
			delete(paths, id)
		}
	}
	return paths
}

// searchResultPathLocked requires mu and contentMu read locks.
func (idx *Index) searchResultPathLocked(id, root string) string {
	path := idx.pathByName[id]
	if path == "" || idx.KeyMultiplicity(id) != 1 {
		return ""
	}
	if entry, ok := idx.contentByName[id]; ok && !entry.fromFile {
		return ""
	}
	base := idx.dir
	if filepath.IsAbs(path) {
		base = root
	}
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	rel = filepath.ToSlash(rel)
	if validSearchResultPath(rel) && idx.pathToDocID[rel] == id {
		return rel
	}
	return ""
}

func validSearchResultPath(rel string) bool {
	return isBSLName(rel) && validRelativeSearchPath(rel)
}

func validRelativeSearchPath(rel string) bool {
	// Reject drive spellings even on hosts where filepath treats them as names.
	drive := len(rel) >= 2 && rel[1] == ':' && ('a' <= rel[0] && rel[0] <= 'z' || 'A' <= rel[0] && rel[0] <= 'Z')
	return !drive && rel != "." && fs.ValidPath(rel) && !strings.ContainsAny(rel, "\\\u2028\u2029") &&
		strings.IndexFunc(rel, stdunicode.IsControl) < 0
}

func validSearchPath(path string) bool {
	if dir, ok := strings.CutSuffix(path, "/"); ok {
		return validRelativeSearchPath(dir)
	}
	return validSearchResultPath(path)
}

func (idx *Index) searchWithSelection(params SearchParams, path string, offset int, selection *SearchSelection, allowed *[]string) ([]Match, SearchStats, error) {
	if path != "" && !validSearchPath(path) {
		return nil, SearchStats{}, fmt.Errorf("path: укажите относительный путь к файлу .bsl или каталогу с завершающим / в выгрузке")
	}
	if offset < 0 {
		return nil, SearchStats{}, fmt.Errorf("offset: укажите целое число не меньше 0")
	}
	if (path != "" || offset != 0) && params.Mode != SearchModeExact && params.Mode != SearchModeRegex {
		return nil, SearchStats{}, fmt.Errorf("path и offset доступны только в режимах exact и regex")
	}
	if !idx.ready.Load() {
		if errPtr := idx.buildErr.Load(); errPtr != nil {
			return nil, SearchStats{}, fmt.Errorf("index build failed: %w", *errPtr)
		}
		return nil, SearchStats{}, fmt.Errorf("search index is building, please retry")
	}

	if params.Mode == "" {
		params.Mode = SearchModeSmart
	}
	if params.Limit <= 0 {
		params.Limit = 50
	}
	if params.Limit > 500 {
		params.Limit = 500
	}

	// A query copied from macOS or a PDF may spell short I and IO as two runes,
	// while modules normally hold one. Each mode looks for the composed spelling
	// (NFC) beside the query as written, so a module holding two runes is still found.
	switch params.Mode {
	case SearchModeSmart:
		// The line is chosen by the query as written, where both spellings are one word.
		written := params.Query
		params.Query = addComposedWords(written)
		return idx.searchSmart(params, written, selection, allowed)
	case SearchModeRegex:
		re, err := compileSearchRegex(params.Query)
		if err != nil {
			return nil, SearchStats{}, fmt.Errorf("invalid regex %q: %w", params.Query, err)
		}
		return idx.searchLines(params, findRegex(re), path, offset, selection)
	case SearchModeExact:
		return idx.searchLineByLine(params, exactMatcher(params.Query), true, path, offset, selection)
	default:
		return nil, SearchStats{}, fmt.Errorf("unknown search mode: %q", params.Mode)
	}
}

func exactMatcher(text string) func(string) (int, int) {
	lower := strings.ToLower(text)
	composed := NFC(lower)
	return func(line string) (from, to int) {
		from, to = findText(line, lower)
		if composed != lower {
			if at, end := findText(line, composed); at >= 0 && (from < 0 || at < from) {
				return at, end
			}
		}
		return from, to
	}
}

// beforeSmartSearch runs in searchSmart after the filter values are taken from
// the path index and before the shards are searched. A test sets it to land a
// reload exactly there; production leaves it empty.
var beforeSmartSearch = func() {}

// keywordFilter builds the full-text half of a category or module type filter:
// a document passes when its keyword field holds any spelling of what the filter
// names. stored are the values the path index keeps the selected modules under
// (PathIndex.fullTextFilter), so the full-text path selects the modules the path
// index selects for regex and exact, from an index built before the filter
// learned those spellings too. When the path index is unavailable, the filter
// as given is the one term.
//
// The terms depend on the kind and never on how the caller spelled it, so every
// spelling builds one query and gets one answer, ranking included. With one
// stored spelling, which is every dump of a single layout, that query is the
// plain term query this filter has always been.
//
// With several, the terms carry no weight. A term's score grows with its
// rarity, so a module stored under the rare spelling (the older layout's
// "Document" beside "Документ") would outrank a better content match and take
// its place under the limit. A filter selects; the ranking stays the content's.
func keywordFilter(field, filter string, stored []string) query.Query {
	if len(stored) == 0 {
		stored = []string{filter}
	}
	if len(stored) == 1 {
		tq := bleve.NewTermQuery(stored[0])
		tq.SetField(field)
		return tq
	}
	disjuncts := make([]query.Query, len(stored))
	for i, term := range stored {
		tq := bleve.NewTermQuery(term)
		tq.SetField(field)
		tq.SetBoost(0)
		disjuncts[i] = tq
	}
	return bleve.NewDisjunctionQuery(disjuncts...)
}

// smartFilter prepares the filter values once for this search. The caller
// holds idx.mu until all queries have run. Each call to the returned function
// builds fresh clauses for the namespace, category, module, and exclusions.
//
// A stored value can be shared by modules the filter selects and modules it
// does not (a caller's name beside a type of the same spelling): those are cut
// out by ID, and the query becomes a BooleanQuery. A must-not clause adds
// nothing to the score, so the ranking stays the content's.
func (idx *Index) smartFilter(params SearchParams) func(query.Query) query.Query {
	if params.Namespace == "" && params.Category == "" && params.Module == "" && len(idx.overlayMeta) == 0 {
		return func(mq query.Query) query.Query { return mq }
	}
	pi := idx.pathIndex
	categories, moduleTypes, others := pi.fullTextFilter(params.Category, params.Module)
	if pi != nil && (params.Category != "" && len(categories) == 0 || params.Module != "" && len(moduleTypes) == 0) {
		return func(query.Query) query.Query { return bleve.NewMatchNoneQuery() }
	}

	var moduleIDs []string
	moduleByID := slices.Contains(moduleTypes, "")
	if moduleByID {
		// A root-level file can have no module keyword in v12.
		moduleIDs = pi.FilterDocIDs("", params.Module)
	}
	liveIDs := make([]string, 0, len(idx.overlayMeta))
	for id := range idx.overlayMeta {
		liveIDs = append(liveIDs, id)
	}

	return func(mq query.Query) query.Query {
		queries := []query.Query{mq}
		if params.Namespace != "" {
			tq := bleve.NewTermQuery(params.Namespace)
			tq.SetField("namespace")
			queries = append(queries, tq)
		}
		if params.Category != "" {
			queries = append(queries, keywordFilter("category", params.Category, categories))
		}
		if params.Module != "" {
			if moduleByID {
				ids := bleve.NewDocIDQuery(moduleIDs)
				ids.SetBoost(0)
				queries = append(queries, ids)
			} else {
				queries = append(queries, keywordFilter("module", params.Module, moduleTypes))
			}
		}
		q := bleve.NewConjunctionQuery(queries...)
		var obsolete []query.Query
		if len(others) > 0 {
			obsolete = append(obsolete, bleve.NewDocIDQuery(others))
		}
		if len(liveIDs) > 0 {
			// A file shard can still hold a copy after DeleteDoc and re-ingest.
			stale := bleve.NewBooleanQuery()
			stale.AddMust(bleve.NewDocIDQuery(liveIDs))
			live := bleve.NewTermQuery(liveOverlayTerm)
			live.SetField(liveOverlayField)
			stale.AddMustNot(live)
			obsolete = append(obsolete, stale)
		}
		if len(obsolete) == 0 {
			return q
		}
		bq := bleve.NewBooleanQuery()
		bq.AddMust(q)
		bq.AddMustNot(obsolete...)
		return bq
	}
}

func originalSmartQuery(text string) (*query.MatchQuery, bool) {
	initSearchSynonyms()
	queryTokens := indexWords(text)
	expanded := false
	for _, token := range queryTokens {
		if len(missingSynonyms[NFC(string(token.Term))]) > 0 {
			expanded = true
			break
		}
	}
	queryText := text
	if expanded {
		// One ordered query gives both spellings the same scoring on old indexes.
		var queryTerms []string
		for _, token := range queryTokens {
			term := string(token.Term)
			choices := append([]string{term}, missingSynonyms[NFC(term)]...)
			slices.Sort(choices)
			queryTerms = append(queryTerms, choices...)
		}
		queryText = strings.Join(queryTerms, " ")
	}
	mq := bleve.NewMatchQuery(queryText)
	mq.SetField("content")
	mq.Analyzer = analyzerBSL
	return mq, expanded
}

// searchSmart performs full-text search via Bleve with its default TF-IDF scores.
//
// The hits Bleve returns are re-read through GetContent, which refuses to serve
// a module whose file has changed or vanished since it was indexed. Every hit
// refused that way is counted into SearchStats.Unreadable: the refusal is right,
// but it makes the answer smaller than result.Total, and a count that outruns the
// answer silently is what turns a moved dump into "N совпадений" over an empty
// body.
func (idx *Index) searchSmart(params SearchParams, written string, selection *SearchSelection, allowed *[]string) ([]Match, SearchStats, error) {
	mq, expanded := originalSmartQuery(params.Query)

	// THE TIE-BREAK IS ASKED FOR, not left to the engine's internal numbering.
	//
	// Without a Sort, bleve orders equal scores by internal document number. Those
	// numbers are assigned in the order documents reach the segment builder, and
	// bleve's Builder.executeBatchLOCKED ranges index.Batch.IndexOps — a MAP —
	// directly. Go randomises map iteration, so the numbering is a fresh permutation
	// on every build, and a corpus with tied scores answered the same question
	// differently in every process. MEASURED on a 12-module corpus with byte-identical
	// content, limit 5, comparing the FULL rendered answer byte for byte across 12
	// separate processes each doing a fresh build: 12 distinct answers out of 12.
	// The shortfall note hid it, because each answer was internally consistent and
	// only disagreed with the others.
	//
	// SortDocID is the second key because the document ID is the module key, which is
	// derived from the path and is therefore stable across builds and total over the
	// corpus: no two documents share one, so the order is fully determined. It costs
	// no stored field and no extra read — SortDocID.Value returns the DocumentMatch's
	// own ID, RequiresFields is empty and RequiresScoring is false — so the sort is
	// paid out of data the collector already holds.
	order := search.SortOrder{
		&search.SortScore{Desc: true},
		&search.SortDocID{Desc: false},
	}

	// The filter values are taken from the path index and the shards are searched
	// under one read lock. swapGeneration replaces both under the write lock, so
	// the values always describe the generation searched: a reload that changes
	// how a kind is stored (Documents/ to Document/) cannot leave the query
	// asking the new shards for the old spelling and answering with a false zero.
	smart := newSmartQuery(written, expanded)
	scoped := 0
	var extraWords []smartExtraWord
	if !smart.hasCodePunctuation() {
		extraWords = smartExtraWords(written)
	}
	op, probeErr := idx.prepareSmartOperation(params, written)
	var ranked smartRankedSearch
	var candidates []*methodCandidate
	unfiltered := params.Namespace == "" && params.Category == "" && params.Module == ""
	var value *valueRequest
	var declaration string
	if unfiltered && len(extraWords) > 1 {
		value = requestedValue(written)
		declaration = declarationRequest(strings.Fields(written))
	}
	ordinary := unfiltered && naturalMethods(written, extraWords)
	var prose, rowFocus *proseQuery
	if unfiltered && len(extraWords) >= 3 && len(extraWords) <= 64 && value == nil && declaration == "" {
		prose = proseWords(written, smart)
		if prose != nil && specificQuestionConcepts(written) != nil {
			prose = nil
		}
		if prose != nil && prose.pick != nil {
			rowFocus, prose = prose, nil
		}
		if prose != nil {
			prose.original, prose.order = mq, order
		}
	}
	checkMethods := value != nil || ordinary || declaration != "" || prose != nil
	err := func() error {
		idx.mu.RLock()
		defer idx.mu.RUnlock()
		methods, extension := selection.methods, selection.extension
		*selection = idx.searchSelectionLocked()
		selection.methods = methods
		beforeSmartSearch()
		if probeErr != nil {
			return probeErr
		}
		var err error
		window := params
		if checkMethods {
			window.Limit += methodProbeLimit
			if prose != nil && (prose.condition != nil || prose.moving || prose.direct["новый"]) {
				window.Limit = max(window.Limit, 2*methodProbeLimit)
			}
		}
		ranked, err = idx.smartRanks(window, mq, order, extraWords, written, op)
		if err == nil && checkMethods {
			direct := ranked.groups[smartDirect]
			named := ranked.groups[smartDirectDeclaration]
			exact := declaration != "" && strings.HasPrefix(ranked.declaration, smartNamePrefix) && named != nil && named.Total == 1 && named.Total+direct.Total == ranked.total
			if direct.Total != 0 && ranked.total <= methodProbeLimit && (exact || value != nil && direct.Total == ranked.total) {
				if exact {
					ranked.requested = declaration
					for _, hit := range named.Hits {
						candidates = append(candidates, &methodCandidate{hit: hit, class: smartDirectDeclaration})
					}
				}
				ranked.value = value
				for _, hit := range ranked.groups[smartDirect].Hits {
					candidates = append(candidates, &methodCandidate{hit: hit, class: smartDirect})
				}
				idx.methodRevisions(candidates)
			} else if ordinary && ranked.total == 0 {
				candidates, err = idx.pluralCandidates(extraWords, &ranked, order)
				if err == nil && len(candidates) == 0 && ranked.lookup != nil && len(ranked.coverage) >= 3 {
					candidates, err = idx.lookupGroup(ranked.lookup, nil, order)
					idx.methodRevisions(candidates)
				} else {
					ranked.lookup = nil
				}
			} else if ordinary {
				candidates, err = idx.methodCandidates(&ranked, mq, order)
			}
			if prose != nil && prose.declaration != "" {
				if err == nil && ranked.total == direct.Total && ranked.leaders == nil && len(candidates) == 0 && direct.Total <= methodProbeLimit {
					if direct.Total == 0 {
						term := smartTermWord(prose.declaration)
						exact := smartPostingFilter{query: bleve.NewConjunctionQuery(bleve.NewDocIDQuery([]string{prose.module}), smartTerm(smartExactField, smartNamePrefix+term))}
						named := idx.smartFilter(params)(smartTerm("content", term))
						hits, e := idx.searchSmartRequest(smartQueryWithPostings(named, exact, nil, smartGroup{}), 1, order)
						if e != nil {
							return e
						}
						if hits.Total == 1 && len(hits.Hits) == 1 {
							candidates = []*methodCandidate{{hit: hits.Hits[0], class: smartSupplemental, tentative: true}}
							ranked.groups[smartSupplemental] = &bleve.SearchResult{}
						}
					} else {
						for _, h := range direct.Hits {
							if h.ID == prose.module {
								candidates = []*methodCandidate{{hit: h, class: smartDirect}}
								break
							}
						}
					}
					if len(candidates) != 0 {
						ranked.prose = prose
						idx.methodRevisions(candidates)
					}
				}
				prose = nil
			}
			small := prose != nil && (prose.condition != nil || prose.moving && direct.Total > 0)
			if small && (direct.Total == 0 || direct.Total > 2*methodProbeLimit || direct.Total != uint64(len(direct.Hits)) || ranked.leaders != nil) {
				prose = nil
			}
			if prose != nil && prose.boundary && direct.Total != 0 {
				prose = nil
			}
			if err == nil && prose != nil && len(candidates) == 0 && direct.Total > 2*methodProbeLimit && ranked.total == direct.Total && ranked.anchor.id == "" && ranked.leaders == nil {
				var h *search.DocumentMatch
				h, err = idx.rareDirect(prose, direct)
				if err == nil && h != nil {
					ranked.prose = prose
					prose.rare = &methodCandidate{hit: h, class: smartDirect}
					idx.methodRevisions([]*methodCandidate{prose.rare})
				}
			}
			// The ordinary fallback may still prove a calculation on the
			// same direct candidates. Give it priority before checking syntax.
			if err == nil && prose != nil && (len(candidates) == 0 || ranked.calculation && ranked.fieldRequest == nil) && ranked.total == direct.Total && ranked.groups[smartSupplemental] != nil && (small || direct.Total == 0 || prose.probes != nil && direct.Total < methodProbeLimit || prose.direct["и"] || prose.direct["или"] || prose.direct["новый"]) {
				ranked.prose = prose
				if direct.Total == 0 {
					candidates, err = idx.proseCandidates(prose, 2)
				} else if len(candidates) == 0 {
					count := min(len(direct.Hits), methodProbeLimit)
					if small {
						count = len(direct.Hits)
					}
					for _, h := range direct.Hits[:count] {
						candidates = append(candidates, &methodCandidate{hit: h, class: smartDirect})
					}
					idx.methodRevisions(candidates)
					if prose.probes != nil && !prose.moving && count < methodProbeLimit {
						var more []*methodCandidate
						more, err = idx.proseCandidates(prose, min(2, methodProbeLimit-count))
						candidates = append(candidates, more...)
					}
				}
			}
			remaining := params.Limit
			if ranked.prose != nil {
				remaining = window.Limit
			}
			for i, g := range ranked.groups {
				if g == nil {
					continue
				}
				if smartClass(i) == smartSupplemental && remaining == 0 && ranked.leaders != nil {
					ranked.probe = true
					remaining = 1
				}
				g.Hits = g.Hits[:min(remaining, len(g.Hits))]
				remaining -= len(g.Hits)
			}
		}
		if err != nil {
			return err
		}
		if allowed != nil || ranked.total == 0 {
			ids := distinctNames(idx.filterModulesLocked(params.Namespace, params.Category, params.Module))
			if allowed != nil {
				*allowed = ids
			}
			if ranked.total == 0 {
				scoped = len(ids)
				if extension != nil && scoped > 0 && selection.Freshness() == SearchCurrent {
					extension.capture(idx, ids)
					selection.extension = extension
				}
			}
		}
		return nil
	}()
	if err != nil {
		// AN INDEX WITH NOTHING IN IT IS NOT A FAILED SEARCH. bleve refuses to search
		// an alias holding no indexes, and an empty dump legitimately produces exactly
		// that: MEASURED, a dump directory with no .bsl builds a generation with ZERO
		// shard directories and its READY sentinel in place, which the attach serves on
		// purpose (see attachReadOnlyShards and TestReadOnlyCache_AnEmptyDumpIsStillServed).
		// So the first search a new user ran against the wrong --dump answered with
		// "bleve search: cannot perform operation on empty alias", an internal
		// search-engine string, at the worst possible moment. Regex and exact never did:
		// they scan a candidate list and a scan of nothing is zero matches, no error.
		// Reporting nothing found is what the other two modes already report and what is
		// actually true.
		//
		// THE MODULE COUNT IS THE DISCRIMINATOR, and it is the whole of the guard. An
		// empty alias on an index that ALSO knows about no modules is an empty dump. An
		// empty alias on an index that LISTS modules is the "lists N modules and holds no
		// shards" state — the one Reload refuses to swap in and the one a generation
		// reaped mid-open produces — and that must keep surfacing as the error it is
		// rather than be dressed up as an empty configuration.
		if errors.Is(err, bleve.ErrorAliasEmpty) && selection.Empty() {
			return nil, SearchStats{}, nil
		}
		return nil, SearchStats{}, fmt.Errorf("bleve search: %w", err)
	}

	var paths *literalPaths
	if runtime.GOOS == "darwin" && len(candidates) > 0 && candidates[0].class == smartLiteral {
		paths = &literalPaths{files: make(map[string]os.FileInfo)}
		defer paths.close()
	}
	focus, err := idx.resolveMethods(candidates, &ranked, extraWords, written, params.Limit, selection, paths)
	if paths != nil && paths.changed {
		return nil, SearchStats{}, ErrDumpSourceChanged
	}
	if err != nil {
		return nil, SearchStats{}, err
	}
	if ranked.prose != nil && ranked.total == 0 && scoped == 0 {
		idx.mu.RLock()
		scoped = len(distinctNames(idx.filterModulesLocked("", "", "")))
		idx.mu.RUnlock()
	}
	if focus != nil && len(focus.order) > 0 {
		scoped = 0
		ranked.probe = false
	}
	type renderedMatch struct {
		match   Match
		window  lexicalWindow
		quality smartQuality
		single  *methodSource
	}
	unreadable, groups := 0, 0
	for _, result := range ranked.groups {
		if result != nil && len(result.Hits) != 0 {
			groups++
		}
	}
	var matches []Match
	protected := true
	pair := ranked.leaders
	var exchange *declarationExchange
	for class, result := range ranked.groups {
		if result == nil || len(result.Hits) == 0 {
			continue
		}
		probe := smartClass(class) == smartSupplemental && ranked.probe
		if probe && (pair == nil || pair.direct.id == "") {
			continue
		}
		hits := len(result.Hits)
		workers := min(2, runtime.GOMAXPROCS(0), hits)
		shown := make([]renderedMatch, hits)
		formatRange := func(start, end int) {
			extra := smartClass(class) == smartSupplemental
			var coverage []string
			if extra {
				coverage = ranked.coverage
			}
			selector := newSmartLineSelector(extraWords, coverage)
			// A question about a full name can split the direct results
			// into singletons. Keep the same bounded row memo across
			// repeated lines within each of those modules.
			if hits > 1 || len(smart.parts) > 1 && strings.HasPrefix(ranked.declaration, smartNamePrefix) {
				share := groups * workers
				selector.memo = newSmartRowMemo(smartMemoEntries/share, smartMemoBytes/share)
			}
			for i := start; i < end; i++ {
				hit := result.Hits[i]
				read := ranked.anchor
				var lines []string
				var c *methodCandidate
				if focus != nil {
					c = focus.checks[hit.ID]
				}
				if hit.ID != read.id {
					var ok bool
					if c != nil {
						read, lines = c.read, c.lines
						ok = read.id != ""
					} else {
						read, ok = idx.readContent(hit.ID)
					}
					if !ok {
						continue
					}
				}
				content := stripBOM(read.entry.content)
				if lines == nil {
					lines = splitLines(content)
				}
				var parsed *smartMethodIndex
				layout := func() *smartMethodIndex {
					if parsed == nil {
						parsed = idx.scanSmartMethods(content, len(lines), read)
					}
					return parsed
				}
				var best smartLineChoice
				if read.notice == selection.notice {
					compare := ranked.declaration != "" || len(ranked.phrase) != 0 || hits > 1
					if ranked.eventModule != "" {
						selector.eventDirect = hit.ID == ranked.eventModule
					}
					var anchor int
					if p := ranked.prose; p != nil {
						if p.promoted(read.id) {
							anchor = p.rare.evidence.Anchor
						} else if c != nil && (p.module == hit.ID || !extra && c.implementation || (p.condition != nil || p.moving) && !c.evidence.Confirmed) {
							anchor = c.evidence.Anchor
						}
					}
					if anchor > 0 {
						best = smartLineChoice{line: anchor, matches: selector.directLineCount(lines, smart, expanded, anchor), anchorName: true}
					} else if ranked.prose != nil && extra && c != nil {
						best = smartLineChoice{line: c.evidence.Anchor, matches: c.statementLines, anchorName: true}
					} else {
						best = selector.classLine(lines, smart, expanded, compare, smartClass(class), ranked, layout)
						if ranked.prose != nil && c != nil && c.evidence.Anchor > 0 && !c.evidence.Confirmed {
							best.line = c.evidence.Anchor
						}
					}
					if rowFocus != nil && focus == nil && smartClass(class) == smartDirect && i < methodProbeLimit && best.line > 0 && best.quality[1] <= 1 {
						if n := rowFocus.pickedLine(lines, layout()); n > 0 {
							best.line, best.matches = n, selector.directLineCount(lines, smart, expanded, n)
							best.anchorName, best.first, best.length = true, 0, 0
						}
					}
					if focus != nil && len(focus.order) > 0 && smartClass(class) >= smartDirect {
						if c != nil && c.adviceAnchor != 0 && best.line == c.adviceLine {
							best.line = c.adviceAnchor
						} else if c != nil && (c.evidence.Strength > 0 || c.linked) {
							line := c.evidence.Anchor
							if c.linked {
								best.matches = 1
							}
							if c.tentative {
								scratch := make([]bool, len(ranked.coverage))
								best.matches = 0
								for n, row := range lines[c.evidence.StartLine-1 : c.evidence.EndLine] {
									if (c.plural || ranked.lookup != nil) && c.evidence.StartLine+n == line || selector.evidence(row, scratch).end != 0 {
										best.matches++
									}
								}
							}
							if line != best.line {
								best.line = line
								best.anchorName = true
								best.first = 0
								best.length = 0
								if line == c.evidence.StartLine {
									best = best.atDeclaration(lines, layout().uniqueNamedMethod(c.evidence.Name), true)
								}
								if smartClass(class) == smartDirect {
									best.matches = selector.directLineCount(lines, smart, expanded, line)
								}
							}
						}
					}
					if pair != nil && i == 0 && best.line > 0 {
						switch smartClass(class) {
						case smartDirect:
							if pair.comment(lines, layout(), best) {
								pair.direct = read
							}
						case smartSupplemental:
							if pair.direct.id != "" && pair.declaration(layout(), best.line) {
								pair.extra = read
								pair.independent = pair.unrelated(lines)
							}
						}
					}
				}
				match := Match{Module: hit.ID, Line: best.line, Score: hit.Score, LinesMatched: best.matches}
				var window lexicalWindow
				if best.line != 0 {
					first, length := best.first, best.length
					if smartClass(class) == smartDirect && !best.anchorName {
						first, length = locateSmart(params.Query, lines[best.line-1])
					}
					match.Context = extractContext(lines, best.line-1, 2, first, length)
					if parsed != nil || smartWindowMayCrossMethod(lines, best.line) {
						visible, contextStart := smartContext(lines, best.line, match.Context, layout())
						if visible != match.Context {
							window = lexicalWindow{context: match.Context, start: contextStart}
							match.Context = visible
						}
					}
				}
				shown[i] = renderedMatch{match: match, window: window, quality: best.quality}
				// A sole declaration can have a real line without a method
				// vote. Bind the very bytes quoted, without inventing a vote.
				if ranked.total == 1 && selection.methods != nil && selection.methods.hybrid && (focus == nil || len(focus.order) == 0) && !ranked.filtered && (len(extraWords) == 3 || compositeName(written)) && read.entry.fromFile {
					shown[i].single = &methodSource{read.entry.revision, rankedSourceDigest(read.entry.content)}
				}
			}
		}
		if workers == 1 {
			formatRange(0, hits)
		} else {
			var wg sync.WaitGroup
			middle := (hits + 1) / 2
			wg.Go(func() { formatRange(middle, hits) })
			formatRange(0, middle)
			wg.Wait()
		}
		if ranked.declaration == "" && len(ranked.phrase) == 0 && smartClass(class) == smartDirect {
			// Keep the previous direct path for qualified or syntactic requests.
			rest := shown
			if ranked.prose != nil && ranked.prose.promoted(shown[0].match.Module) {
				rest = shown[1:]
			} else if ranked.prose != nil && (ranked.prose.condition != nil || ranked.prose.moving) && focus != nil {
				for len(rest) > 0 {
					c := focus.checks[rest[0].match.Module]
					if c == nil || c.evidence.Anchor == 0 {
						break
					}
					rest = rest[1:]
				}
			}
			slices.SortStableFunc(rest, func(a, b renderedMatch) int { return slices.Compare(b.quality[:], a.quality[:]) })
		}
		if probe && pair.extra.id == "" {
			continue
		}
		for i, result := range shown {
			if result.match.Module == "" {
				unreadable++
				continue
			}
			if result.single != nil {
				selection.methods.single = result.single
			}
			if result.window.start != 0 {
				selection.rememberLexicalWindow(result.match.Module, result.window)
			}
			if smartClass(class) == smartSupplemental {
				if i == 0 && pair != nil && pair.extra.id != "" {
					// D and S stay primary. Restore D for source verification even
					// when its new position lies outside the visible window.
					matches[0], result.match = result.match, matches[0]
					exchange = pair.exchange()
					exchange.excluded, exchange.probe = pair.independent, probe
					if exchange.excluded {
						ranked.total--
					}
					if probe || exchange.excluded {
						hidden := result.match
						exchange.hidden = &hidden
						continue
					}
				} else {
					selection.supplementalMatches++
				}
			}
			protected = protected && smartClass(class) < smartEvent && result.match.Line != 0
			if protected {
				selection.protectedMatches++
			}
			matches = append(matches, result.match)
		}
	}

	if focus != nil && (len(focus.order) > 0 || selection.methods != nil || ranked.prose != nil) {
		if !focus.current(idx) {
			return nil, SearchStats{}, ErrDumpSourceChanged
		}
		matches = focus.finish(selection, matches, params.Limit, &ranked)
		selection.bindOperations(written, focus, ranked.prose, matches)
	}
	if ranked.anchor.id != "" || pair != nil && pair.extra.id != "" {
		idx.mu.RLock()
		var current bool
		if pair != nil {
			current = pair.current(idx)
		} else {
			current = idx.smartAnchorCurrentLocked(ranked.anchor)
		}
		idx.mu.RUnlock()
		if !current {
			return nil, SearchStats{}, ErrDumpSourceChanged
		}
		selection.exchange = exchange
	}
	return matches, SearchStats{
		Total:         int(ranked.total),
		Unreadable:    unreadable,
		Unit:          SearchUnitModules,
		ScopedModules: scoped,
	}, nil
}

// searchLineByLine is searchLines for a match that is a plain text, the exact mode.
// The match function returns the bytes of the line it matched, so a line is cut around
// the text that was found, or a negative from. When preLower is true, each line is
// pre-lowered once and the lowered version is passed to the match function (avoids
// redundant ToLower per line).
func (idx *Index) searchLineByLine(params SearchParams, match func(line string) (from, to int), preLower bool, path string, offset int, selection *SearchSelection) ([]Match, SearchStats, error) {
	return idx.searchLines(params, func(line string) (first, length int, ok bool) {
		long := longLine(line)
		if preLower {
			line = strings.ToLower(line)
		}
		from, to := match(line)
		if from < 0 {
			return 0, 0, false
		}
		if long {
			first, length = runeSpan(line, from, to)
		}
		return first, length, true
	}, path, offset, selection)
}

// searchLines performs line-by-line search using a function that checks one line
// and, for a line that has to be cut, tells the first character and the length of
// the match. Used for regex and exact modes. Optionally pre-filters modules via Bleve.
//
// SearchStats.Unreadable stays 0 here, and that is a statement about this scan
// rather than an omission: a module whose content cannot be read contributes
// neither matches nor count, because both are produced from the same content in
// the same pass. There is no shortfall between the two to report. Counting the
// skipped candidates INTO THAT FIELD would invent one and send the caller
// re-dumping over an answer that is already complete.
//
// The skipped candidates are counted into SearchStats.Unscanned instead, which is
// a different statement and the one that is true: the count and the body agree
// with each other, and both are about a corpus this scan could not see all of.
// See the doc on that field for why the two must not be merged.
func (idx *Index) searchLines(params SearchParams, find func(line string) (first, length int, ok bool), path string, offset int, selection *SearchSelection) ([]Match, SearchStats, error) {
	var candidates []string
	var sources map[string]moduleFileSource
	if path == "" {
		candidates = distinctNames(idx.filterModulesForSearch(params.Namespace, params.Category, params.Module, selection))
	} else {
		root, err := filepath.Abs(idx.dir)
		if err != nil {
			return nil, SearchStats{}, err
		}
		idx.mu.RLock()
		*selection = idx.searchSelectionLocked()
		names := distinctNames(idx.filterModulesLocked(params.Namespace, params.Category, params.Module))
		idx.contentMu.RLock()
		sources = make(map[string]moduleFileSource)
		directory := strings.HasSuffix(path, "/")
		for _, name := range names {
			rel := idx.searchResultPathLocked(name, root)
			if rel == path || directory && strings.HasPrefix(rel, path) {
				candidates = append(candidates, name)
				sources[name] = moduleFileSource{path: idx.pathByName[name], notice: selection.notice}
			}
		}
		idx.contentMu.RUnlock()
		idx.mu.RUnlock()
	}

	var matches []Match
	total, unscanned := 0, 0
	skip := offset
	type candResult struct {
		matches   []Match
		content   string
		count     int
		unscanned int
	}
	// A second scan is needed only for modules crossing the start of the page.
	// It uses the same text sampled during the counting pass.
	scan := func(name, content string, drop, take int, countAll bool) ([]Match, int) {
		lines := splitLines(content)
		var ms []Match
		count := 0
		for li, line := range lines {
			if first, length, ok := find(line); ok {
				count++
				if count > drop && len(ms) < take {
					ms = append(ms, Match{Module: name, Line: li + 1, Context: extractContext(lines, li, 2, first, length)})
					if !countAll && len(ms) == take {
						break
					}
				}
			}
		}
		return ms, count
	}
	workers := max(1, runtime.NumCPU())
	for start := 0; start < len(candidates); {
		counting := skip > 0
		chunkSize := workers * 8
		take := params.Limit - len(matches)
		if counting {
			chunkSize = workers // retain text from at most one worker group
			take = 0
		}
		end := min(start+chunkSize, len(candidates))
		chunk := candidates[start:end]
		results := make([]candResult, len(chunk))
		var wg sync.WaitGroup
		sem := make(chan struct{}, workers)
		for i, name := range chunk {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int, name string) {
				defer wg.Done()
				defer func() { <-sem }()
				var content string
				var ok bool
				if path == "" {
					content, ok = idx.contentForScan(name)
				} else {
					content, ok = idx.scanContent(name, sources[name], "", false)
				}
				if !ok {
					results[i].unscanned = 1
					return
				}
				ms, count := scan(name, content, 0, take, true)
				results[i] = candResult{matches: ms, count: count}
				if counting && count > 0 {
					results[i].content = content
				}
			}(i, name)
		}
		wg.Wait()

		for i, r := range results {
			total += r.count
			unscanned += r.unscanned
			drop := min(skip, r.count)
			skip -= drop
			take := min(r.count-drop, params.Limit-len(matches))
			if take > 0 {
				if counting {
					r.matches, _ = scan(chunk[i], r.content, drop, take, false)
				}
				matches = append(matches, r.matches[:take]...)
			}
		}
		start = end
	}

	return matches, SearchStats{Total: total, Unscanned: unscanned, Unit: SearchUnitLines, ScopedModules: len(candidates)}, nil
}

// distinctNames drops repeats from a candidate list, keeping first-seen order.
//
// WHY A SCAN LIST MUST NOT CARRY REPEATS. idx.names holds ONE ENTRY PER DUMP FILE,
// including the files whose derived module name was already taken by another file;
// that is how the collapse report counts them (collapsed_keys.go), and it is right.
// But every map the scan reads through is keyed by the NAME: pathByName holds the
// path of the file that won the key, and contentForScan can only ever return that
// one file's bytes. So a collided name in the candidate list made the scan open the
// SURVIVING file once per collided entry: it counted the survivor's matching lines
// once per entry and appended the same Match once per entry.
//
// MEASURED on a two-root fixture whose files collide on one key: exact search
// reported Total=2 and rendered the same module, the same line and the same quoted
// code twice, and both copies were the content of the file that won. The loser's
// content was in neither copy. The number and the body were both about one file and
// claimed to be about two.
//
// Deduplicating is therefore not "losing" the second file: the second file's content
// is not reachable through this index at all, which is what the collapse notice on
// every answer already says. What is dropped is a phantom repeat of the first.
//
// Order is preserved because the merge below assembles matches in candidate order
// and the first-Limit cap is applied over that order; sorting or map iteration here
// would make an unfiltered scan's output depend on hash ordering.
func distinctNames(names []string) []string {
	seen := make(map[string]struct{}, len(names))
	out := names[:0:0]
	for _, n := range names {
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

// filterModules returns the subset of module names matching the namespace,
// category and module filters.
// If no filters are set, returns a copy of all names. Uses PathIndex for fast in-memory filtering.
// The returned slice is always a fresh copy safe for concurrent use.
func (idx *Index) filterModules(namespace, category, moduleType string) ([]string, error) {
	return idx.filterModulesForSearch(namespace, category, moduleType, &SearchSelection{}), nil
}

func (idx *Index) filterModulesForSearch(namespace, category, moduleType string, selection *SearchSelection) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	*selection = idx.searchSelectionLocked()
	return idx.filterModulesLocked(namespace, category, moduleType)
}

func (idx *Index) filterModulesLocked(namespace, category, moduleType string) []string {
	if namespace == "" && category == "" && moduleType == "" {
		return slices.Clone(idx.names)
	}

	pi := idx.pathIndex
	if pi == nil {
		pi = NewPathIndexWithFiles(idx.names, idx.pathByName)
	}
	return pi.FilterDocIDsIn(namespace, category, moduleType)
}

type flatUpdate struct {
	diff   *DiffResult
	paths  []string
	ids    map[string]string
	layout extensionLayout
	rekey  bool
	files  []changedModule
}

type changedModule struct {
	rel, path, content string
	stamp              fileStamp
}

func (idx *Index) prepareFlatUpdate(manifest *Manifest) (*flatUpdate, error) {
	diff, paths, err := manifest.diffAndPaths(idx.dir)
	if err != nil {
		return nil, fmt.Errorf("computing diff: %w", err)
	}
	layout := idx.layout()
	ids := assignBSLDocIDs(paths, layout)
	update := &flatUpdate{diff: diff, paths: paths, ids: ids, layout: layout}
	for _, path := range paths {
		if prior, ok := manifest.Files[path]; ok && prior.DocID != ids[path] {
			update.rekey = true
			return update, nil
		}
	}

	// Read changed sources once, before opening writable shards or removing
	// their stamp. A later read failure must leave pending deletions unapplied.
	for _, rel := range append(diff.Added, diff.Modified...) {
		path := filepath.Join(idx.dir, filepath.FromSlash(rel))
		if !pathWithinRoot(idx.dir, path) {
			return nil, fmt.Errorf("changed BSL source %q escapes the dump root", rel)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("checking changed BSL source %q: %w", rel, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			rootReal, _ := resolveReal(idx.dir)
			link, err := observeGenerationLink(rootReal, path)
			if err != nil {
				return nil, fmt.Errorf("observing linked BSL source %q: %w", rel, err)
			}
			if link.target == "" {
				return nil, fmt.Errorf("%w: linked BSL source %q no longer resolves inside the dump", ErrGenerationSourceMoved, rel)
			}
			root, err := os.OpenRoot(idx.dir)
			if err != nil {
				return nil, err
			}
			observation, err := readStampedModule(filepath.FromSlash(link.target), root.Open, &link.stamp)
			root.Close()
			if err != nil {
				return nil, fmt.Errorf("reading linked BSL source %q: %w", rel, err)
			}
			update.files = append(update.files, changedModule{rel, path, stripBOM(string(observation.data)), observation.stamp})
		} else {
			expected := stampOf(info)
			observation, err := readStampedModule(path, os.Open, &expected)
			if err != nil {
				return nil, fmt.Errorf("reading changed BSL source %q: %w", rel, err)
			}
			update.files = append(update.files, changedModule{rel, path, stripBOM(string(observation.data)), observation.stamp})
		}
	}
	return update, nil
}

// A legacy writer or partial restore can leave the right counts but put IDs
// in different shards. Verify only the existing IDs the update would touch.
func checkFlatUpdatePlacement(shards []bleve.Index, manifest *Manifest, diff *DiffResult) error {
	for _, changed := range [][]string{diff.Modified, diff.Deleted} {
		for _, path := range changed {
			id := NFC(manifest.Files[path].DocID)
			shardNumber := shardForID(id, len(shards))
			doc, err := shards[shardNumber].Document(id)
			if err != nil {
				return fmt.Errorf("checking flat document %q in shard %d: %w", id, shardNumber, err)
			}
			if doc == nil {
				return fmt.Errorf("%w: document %q is absent from shard %d", errShardSetMismatch, id, shardNumber)
			}
		}
	}
	return nil
}

// loadFromManifestAndDiff attaches the admitted names and applies prepared edits.
func (idx *Index) loadFromManifestAndDiff(cacheDir string, manifest *Manifest, update *flatUpdate) error {
	diff := update.diff
	// Populate names, pathByName, pathToDocID from manifest (no filesystem I/O).
	// Go map iteration order is randomised, so idx.names must be sorted after
	// the loop to preserve the same lexicographic enumeration invariant as
	// loadBSLFiles. Maps (pathByName, pathToDocID) are unaffected.
	idx.mu.Lock()
	idx.pathToDocID = make(map[string]string, len(manifest.Files))
	for relPath, entry := range manifest.Files {
		absPath := filepath.Join(idx.dir, filepath.FromSlash(relPath))
		// NFC the manifest docID at this chokepoint, mirroring bslPathToModuleName on
		// the cold-build path. A manifest written by a pre-NFC-fix binary on macOS
		// stored decomposable (short-I / IO) names in NFD; loading them verbatim would
		// key idx.names / pathByName / pathToDocID — and the PathIndex built from
		// idx.names — in NFD, so an NFC GetContent/resolve query would never match.
		// NFC is an allocation-free no-op on already-NFC keys (prod/Windows/HTTP and
		// any cache this binary rebuilt). The relPath KEY is the raw on-disk path and
		// stays unchanged so file I/O and the Diff below still match.
		docID := NFC(entry.DocID)
		if _, duplicate := idx.pathByName[docID]; duplicate {
			idx.mu.Unlock()
			return fmt.Errorf("flat index manifest contains duplicate document ID %q", docID)
		}
		idx.names = append(idx.names, docID)
		idx.pathByName[docID] = absPath
		idx.pathToDocID[relPath] = docID
	}
	slices.Sort(idx.names)
	idx.noteCollapsedKeys(idx.names)
	idx.mu.Unlock()

	if diff.Empty() {
		return nil
	}

	// A failed mutation can leave a partial write. Make the admitted stamp
	// unavailable first so neither restart nor adoption can trust those shards.
	if err := os.Remove(manifestPath(cacheDir)); err != nil {
		return fmt.Errorf("invalidating flat index manifest: %w", err)
	}

	// Apply deletions.
	for _, relPath := range diff.Deleted {
		entry, ok := manifest.Files[relPath]
		if !ok {
			continue
		}
		// NFC the manifest docID for the same reason as the load loop above: the
		// in-memory maps and the PathIndex are NFC-keyed, and a current-schema cache's
		// shard docIDs are NFC too, so the shard delete and the map deletes all target
		// the right key. No-op on already-NFC keys.
		docID := NFC(entry.DocID)
		si := shardForID(docID, len(idx.shards))
		if err := idx.shards[si].Delete(docID); err != nil {
			return fmt.Errorf("deleting document %q from flat index: %w", docID, err)
		}
		delete(manifest.Files, relPath)
		idx.contentMu.Lock()
		delete(idx.contentByName, docID)
		idx.contentMu.Unlock()

		idx.mu.Lock()
		delete(idx.pathByName, docID)
		delete(idx.pathToDocID, relPath)
		for i, n := range idx.names {
			if n == docID {
				idx.names = append(idx.names[:i], idx.names[i+1:]...)
				break
			}
		}
		idx.mu.Unlock()
	}

	// Apply the exact bytes admitted before deleting the stamp.
	for _, file := range update.files {
		docID := update.ids[file.rel]
		parts := parseModuleName(docID)
		doc := bslDocumentFor(parts, file.content)

		si := shardForID(docID, len(idx.shards))
		if err := idx.shards[si].Index(docID, doc); err != nil {
			return fmt.Errorf("writing document %q to flat index: %w", docID, err)
		}

		idx.contentMu.RLock()
		_, inContent := idx.contentByName[docID]
		idx.contentMu.RUnlock()

		idx.mu.Lock()
		_, inPath := idx.pathByName[docID]
		if !inContent && !inPath {
			idx.names = append(idx.names, docID)
		}
		idx.pathByName[docID] = file.path
		idx.pathToDocID[file.rel] = docID
		idx.mu.Unlock()

		manifest.Files[file.rel] = FileEntry{ModTime: file.stamp.modTime, Size: file.stamp.size, DocID: docID}
		idx.contentMu.Lock()
		idx.setCachedModule(docID, cachedModule{content: file.content, stamp: file.stamp, fromFile: true, source: moduleFileSource{path: file.path}})
		idx.contentMu.Unlock()
	}

	if len(diff.Added) > 0 || len(diff.Modified) > 0 || len(diff.Deleted) > 0 {
		slog.Info("Incremental update", "added", len(diff.Added), "modified", len(diff.Modified), "deleted", len(diff.Deleted))
	}

	idx.mu.Lock()
	slices.Sort(idx.names)
	idx.noteCollapsedKeys(idx.names)
	idx.mu.Unlock()

	return manifest.Save(cacheDir)
}

func (idx *Index) prewarmGeneration(cpath string) error {
	return idx.prewarmWithLayout(cpath, idx.layout())
}

func (idx *Index) prewarmWithLayout(cpath string, layout extensionLayout) error {
	input := generationInput{ctx: idx.ctx, layout: layout, observedAt: time.Now()}
	var err error
	input.sig, err = signGenerationContext(idx.ctx, idx.dir, layout, dumpIndexSchemaVersion, zapSegmentVersion, &input)
	if err != nil {
		return err
	}
	reg, err := idx.options.buildGeneration(idx.dir, cpath, input, withClaim)
	if err != nil {
		return err
	}
	genDir := generationDir(cpath, input.sig)
	idx.reloadLayout.Store(&layout)
	if err := idx.attachReadOnlyShards(genDir, reg); err != nil {
		return err
	}
	if err := idx.loadNamesReadOnly(genDir, input.hasIndexableModule, false); err != nil {
		return err
	}
	idx.pathIndex = NewPathIndexWithFiles(idx.names, idx.pathByName)
	if idx.ctx.Err() == nil {
		idx.attachmentNotice.recordCheck(input.checkTime())
	}
	idx.ready.Store(true)
	return nil
}

// ModuleCount returns the number of indexed BSL modules.
func (idx *Index) ModuleCount() int {
	idx.mu.RLock()
	n := len(idx.names)
	idx.mu.RUnlock()
	return n
}

// ModuleNames returns a defensive copy of the indexed BSL module names.
// Each entry is the human-readable, russian-translated ID as produced by
// bslPathToModuleName (e.g. "Документ.РеализацияТоваров.МодульОбъекта"),
// which is the same key used by GetContent.
//
// Returns an empty slice (never nil) when no modules are indexed. The copy
// is taken under idx.mu.RLock to be safe against concurrent index updates
// (IndexDoc/DeleteDoc) — callers may modify or sort the returned slice
// without affecting the index.
func (idx *Index) ModuleNames() []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.names == nil {
		return []string{}
	}
	return slices.Clone(idx.names)
}

// BuildError returns the most recent error captured during background index
// build (loadBSLFiles failure, shard error, or manifest-fallback failure), or
// nil if no error was recorded. Safe to call after <-idx.Done() has unblocked
// to distinguish "build completed successfully" (Ready() == true, BuildError()
// == nil) from "build aborted" (Ready() == false, BuildError() != nil).
//
// Read is unconditional: consumers may observe a non-nil BuildError() even
// while Ready() is still false during the build, but the field is set exactly
// once on error paths so the return value is stable across repeated reads.
func (idx *Index) BuildError() error {
	if errPtr := idx.buildErr.Load(); errPtr != nil {
		return *errPtr
	}
	return nil
}

// Dir returns the dump directory path.
func (idx *Index) Dir() string {
	return idx.dir
}

// UnprotectedState says whether the index generation currently attached is being
// served WITHOUT a reader claim, and by which of the two routes into that state.
//
// THE TWO ROUTES ARE THE SAME FACT AND A DIFFERENT SENTENCE. Either way the
// generation is being served, is answering correctly, and can be removed by a
// co-located process while it is in use. But a claim that could never be WRITTEN is
// fixed by making the cache writable, while a claim that WAS written and has since
// stopped being refreshable is not: the cache was writable, and telling that
// operator to make it writable would be an instruction about a state they are not
// in. One flag, so the tool layer can pick the true sentence; one atomic load, so
// the flag and the reason can never describe different moments.
type UnprotectedState struct {
	// Reason is why the generation is unprotected, in English, for the log and for
	// tests. It is "" exactly when the generation IS protected, so it doubles as the
	// question "is there anything to say", which is all the tool layer asks first.
	Reason string
	// ClaimLost distinguishes the second route: a claim this process took and can no
	// longer refresh. It is false both when the serve is protected and when the claim
	// could never be written at all.
	ClaimLost bool
}

// UnprotectedReason returns why the index generation currently attached is being
// served WITHOUT a reader claim, or "" when it is protected.
//
// THIS IS THE GUARANTEE'S OTHER HALF, and it is exported for exactly one purpose:
// the server must never SILENTLY serve a generation it could not protect, and the
// log is not where a user is looking. A non-empty return means the generation is
// being served and answering correctly, and that a co-located process could remove
// it while it is in use. The MCP tool layer turns it into a notice on the response
// (see tools.withIndexProtectionNotice).
//
// "" covers both a generation held by a live claim and one on a read-only
// filesystem, where the kernel refuses every write and there is no reaper to
// protect it from. Those are not distinguished here because the user has nothing to
// do about either.
//
// It is read per call, never cached by the caller: the open finishes in the
// background after the index is handed out, Reload swaps the attached generation,
// and the claim behind a generation can be lost (or come back) mid-process, so the
// answer changes during the process's life.
func (idx *Index) UnprotectedReason() string {
	return idx.Unprotected().Reason
}

// Unprotected returns the whole protection state in one load, for the caller that
// has to choose what to SAY rather than only whether to say anything. Reading
// UnprotectedReason and a second accessor instead would let a reload land between
// the two and produce a sentence about one generation with a flag from another.
func (idx *Index) Unprotected() UnprotectedState {
	if idx == nil {
		return UnprotectedState{}
	}
	if p := idx.unprotected.Load(); p != nil {
		return *p
	}
	return UnprotectedState{}
}

// setUnprotected records the state of the attached generation. Every site that
// installs, replaces or drops idx.readerReg must call it, so the notice can never
// describe a generation that is no longer the one being served. Callers hold mu (or
// are the constructor path that nothing else can observe yet); the store itself is
// atomic so readers never take mu.
func (idx *Index) setUnprotected(st UnprotectedState) {
	idx.unprotected.Store(&st)
}

// adoptClaim makes reg the claim behind the generation idx is about to serve and
// publishes what that claim currently says about protection, both under mu.
//
// The two happen together, and under the SAME mutex swapGeneration uses, because
// they are one fact. reg's heartbeat is already running by the time this is called
// (registerReader starts it before the attach), so a claim can be lost during the
// open; adopting the registration and reading its state under one lock is what
// makes the loss either visible in the state published here or delivered by the
// heartbeat's own report afterwards, never dropped between the two.
func (idx *Index) adoptClaim(reg *readerRegistration) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.readerReg = reg
	reg.adoptedBy(idx)
	idx.setUnprotected(reg.protectionState())
}

// dropClaim forgets the claim after an open that failed. Nothing is being served,
// so nothing is being served unprotected: leaving the reason set would put a notice
// about an index in use on top of every answer of an index that never opened.
//
// It must be called AFTER the registration's own Close and never while holding mu,
// because that Close waits for the heartbeat goroutine to exit and the heartbeat
// takes mu to report.
func (idx *Index) dropClaim() {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.readerReg = nil
	idx.setUnprotected(UnprotectedState{})
}

// noteClaimState publishes a state change a registration's heartbeat observed, but
// ONLY while that registration is still the one being served.
//
// THE IDENTITY CHECK IS THE WHOLE FUNCTION, and it is what keeps an orderly
// generation retirement silent. Reload publishes the new generation and its claim
// inside swapGeneration's mu section, then closes the old registration outside it;
// between those two a beat of the old heartbeat can still run. Without the check it
// would overwrite the state of the generation that is now serving with a fact about
// the one that is not. With it, the outcome is decided by the mutex: a report that
// wins the lock first is published and then replaced by the swap, and one that
// arrives after the swap is dropped.
func (idx *Index) noteClaimState(reg *readerRegistration, st UnprotectedState) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.readerReg != reg {
		return
	}
	idx.setUnprotected(st)
}

// GetPathIndex returns the path index for fast category/module filtering.
// Returns nil if the index is not yet ready.
//
// The pointer is read under mu because Reload swaps in a new *PathIndex while
// readers run. The caller receives the instance current AT THE MOMENT OF THE
// CALL: a reload that lands afterwards leaves the caller holding the previous
// (still valid, still self-consistent) path index, not a torn one.
func (idx *Index) GetPathIndex() *PathIndex {
	if !idx.ready.Load() {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.pathIndex
}

// applyIncrementalUpdate loads the manifest, diffs against the filesystem,
// and applies IndexDoc/DeleteDoc for changed files. If no manifest exists
// (first run after upgrade), it only saves a new one for future runs.
func (idx *Index) applyIncrementalUpdate(cacheDir string) error {
	manifest, err := LoadManifest(cacheDir)
	if err != nil {
		return fmt.Errorf("loading manifest: %w", err)
	}

	if manifest == nil {
		// No manifest yet (first run with incremental support).
		// Save one now so next start can diff.
		return idx.saveManifest(cacheDir, nil)
	}

	diff, err := manifest.Diff(idx.dir)
	if err != nil {
		return fmt.Errorf("computing diff: %w", err)
	}

	if diff.Empty() {
		return nil
	}

	// Apply deletions.
	for _, relPath := range diff.Deleted {
		entry, ok := manifest.Files[relPath]
		if !ok {
			continue
		}
		docID := entry.DocID
		si := shardForID(docID, len(idx.shards))
		if err := idx.shards[si].Delete(docID); err != nil {
			slog.Warn("Failed to delete from shard", "docID", docID, "error", err)
		}
		idx.contentMu.Lock()
		delete(idx.contentByName, docID)
		idx.contentMu.Unlock()

		idx.mu.Lock()
		delete(idx.pathByName, docID)
		delete(idx.pathToDocID, relPath)
		for i, n := range idx.names {
			if n == docID {
				idx.names = append(idx.names[:i], idx.names[i+1:]...)
				break
			}
		}
		idx.mu.Unlock()
	}

	// Apply additions and modifications.
	for _, relPath := range append(diff.Added, diff.Modified...) {
		absPath := filepath.Join(idx.dir, filepath.FromSlash(relPath))
		// Skip a changed .bsl whose real path escapes the dump root (a symlink
		// planted by a malicious dump). Mirrors loadBSLPaths / GetContent and stops
		// the incremental path from re-indexing an outside host file into the
		// searchable shard + content cache on a warm re-open.
		if !pathWithinRoot(idx.dir, absPath) {
			slog.Warn("Skipping .bsl whose real path escapes the dump root", "path", relPath)
			continue
		}
		// Stamp before reading, never after, so the pre-warmed entry can never
		// claim a revision newer than the bytes it holds (see GetContent).
		stamp, stamped := statStamp(absPath)
		data, err := os.ReadFile(absPath)
		if err != nil {
			slog.Warn("Cannot read file", "path", relPath, "error", err)
			continue
		}
		docID := idx.moduleKeyFor(relPath)
		content := stripBOM(string(data))

		parts := parseModuleName(docID)
		doc := bslDocumentFor(parts, content)

		si := shardForID(docID, len(idx.shards))
		if err := idx.shards[si].Index(docID, doc); err != nil {
			slog.Warn("Failed to index in shard", "docID", docID, "error", err)
			continue
		}

		idx.contentMu.RLock()
		_, inContent := idx.contentByName[docID]
		idx.contentMu.RUnlock()

		idx.mu.Lock()
		_, inPath := idx.pathByName[docID]
		if !inContent && !inPath {
			idx.names = append(idx.names, docID)
		}
		idx.pathByName[docID] = absPath
		idx.pathToDocID[relPath] = docID
		idx.mu.Unlock()

		// Pre-warm content cache for recently changed files.
		idx.contentMu.Lock()
		if stamped {
			idx.setCachedModule(docID, cachedModule{content: content, stamp: stamp, fromFile: true, source: moduleFileSource{path: absPath}})
		} else {
			// Revision unknown, so this copy could never be revalidated: drop any
			// cached entry and let the next read go to disk.
			delete(idx.contentByName, docID)
		}
		idx.contentMu.Unlock()
	}

	slog.Info("Incremental update", "added", len(diff.Added), "modified", len(diff.Modified), "deleted", len(diff.Deleted))

	// Save updated manifest.
	return idx.saveManifest(cacheDir, nil)
}

// saveManifest builds and persists a manifest from current pathToDocID state.
func (idx *Index) saveManifest(cacheDir string, readStamps map[string]*fileStamp) error {
	idx.mu.RLock()
	pathCopy := make(map[string]string, len(idx.pathToDocID))
	for k, v := range idx.pathToDocID {
		pathCopy[k] = v
	}
	idx.mu.RUnlock()

	manifest, err := buildManifest(idx.ctx, idx.dir, pathCopy, readStamps)
	if err != nil {
		return generationSourceError{fmt.Errorf("building index manifest: %w", err)}
	}
	return manifest.Save(cacheDir)
}

// Close cancels the background context, waits for any in-progress build to
// finish, and closes all shard indexes.
//
// It takes reloadMu to wait for a reload to observe cancellation or finish a
// swap already in progress, then frees the shards that are still attached.
func (idx *Index) Close() error {
	idx.cancel()
	<-idx.done
	idx.mu.RLock()
	refreshDone := idx.refreshDone
	idx.mu.RUnlock()
	if refreshDone != nil {
		<-refreshDone
	}
	idx.reloadMu.Lock()
	defer idx.reloadMu.Unlock()
	idx.closed.Store(true)
	if idx.metadata != nil {
		idx.metadata.Close()
	}
	// Read the registration under mu (adoptClaim and swapGeneration write it there)
	// and close it OUTSIDE, because that Close waits for the heartbeat goroutine and
	// the heartbeat takes mu to report a lost claim.
	idx.mu.Lock()
	reg := idx.readerReg
	idx.mu.Unlock()
	if reg != nil {
		// Deregister from the generation's readers/ registry so GC can reclaim the
		// generation once no live reader holds it. Close stops the heartbeat and only
		// THEN removes the entry, so this orderly release is never seen as a lost
		// claim and never puts a notice on anything.
		reg.Close()
	}
	if idx.lockDir != "" {
		removeCacheLock(idx.lockDir)
	}
	var firstErr error
	for _, shard := range idx.shards {
		if err := shard.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if idx.overlay != nil {
		if err := idx.overlay.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		idx.overlay = nil
	}
	return firstErr
}
