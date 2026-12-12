package dump

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// cachePath returns the platform-specific cache directory for a dump index.
// Uses os.UserCacheDir():
//
//	macOS: ~/Library/Caches/mcp-1c/<hash>
//	Linux: ~/.cache/mcp-1c/<hash>  (or $XDG_CACHE_HOME)
//	Windows: %LocalAppData%/mcp-1c/<hash>
func cachePath(dumpDir, cacheDir string) (string, error) {
	return (IndexOptions{}).CacheDir(dumpDir, cacheDir)
}

// CacheDir resolves the per-dump cache directory for these index options.
func (opts IndexOptions) CacheDir(dumpDir, cacheDir string) (string, error) {
	absDir, err := filepath.Abs(dumpDir)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(absDir))
	hash := hex.EncodeToString(h[:8]) // first 16 hex chars
	if limit := opts.deepScanLimit(); limit != DefaultExtensionDeepScanLimit {
		hash += "-deep-" + strconv.Itoa(limit)
	}

	if cacheDir != "" {
		return filepath.Join(cacheDir, hash), nil
	}

	cacheBase, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cacheBase, "mcp-1c", hash), nil
}

// CacheDir resolves the per-dump cache directory for (dumpDir, cacheDir) using the
// same rules as the internal cache path: an explicit cacheDir wins, otherwise the
// platform user cache base (os.UserCacheDir). It returns an error ONLY when no cache
// location can be resolved at all — os.UserCacheDir() fails and no explicit cacheDir
// was given (a scrubbed environment with an unset HOME). That error is the canonical
// "no writable cache" signal BuildGeneration and BuildCache already report, so the
// serve coordinator can branch on it to fall back to the in-memory NewIndex path.
func CacheDir(dumpDir, cacheDir string) (string, error) {
	return cachePath(dumpDir, cacheDir)
}

// cacheShardDirs returns paths of shard_* subdirectories in cacheDir, ordered by
// shard number. The flat cache writes a document to idx.shards[shardForID(id, n)]
// and builds it into shard_<that number>, so the list must keep shard_10 after
// shard_9, not between shard_1 and shard_2 as a string sort would.
// Returns nil if the directory does not exist or contains no shards.
func cacheShardDirs(cacheDir string) []string {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if isFlatShardEntry(e) {
			dirs = append(dirs, filepath.Join(cacheDir, e.Name()))
		}
	}
	slices.SortFunc(dirs, compareShardDirs)
	return dirs
}

// canonicalCacheShardDirs verifies the numbering before any shard can be opened or moved.
// The old manifest has no shard count, so count the entries actually present.
func canonicalCacheShardDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "shard_") {
			count++
		}
	}
	paths, err := numberedShardPaths(dir, entries, count)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errShardSetMismatch, err)
	}
	return paths, nil
}

var errShardSetMismatch = errors.New("index shard set mismatch")

func numberedShardPaths(dir string, entries []os.DirEntry, count int) ([]string, error) {
	paths := make([]string, count)
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), "shard_")
		if !ok {
			continue
		}
		num, err := strconv.Atoi(suffix)
		if err != nil || num < 0 || num >= count || strconv.Itoa(num) != suffix || !entry.IsDir() {
			return nil, fmt.Errorf("invalid shard %q", entry.Name())
		}
		paths[num] = filepath.Join(dir, entry.Name())
	}
	for i, path := range paths {
		if path == "" {
			return nil, fmt.Errorf("missing shard %d", i)
		}
	}
	return paths, nil
}

// compareShardDirs orders shard_<n> directories by n; a name without a number
// sorts after the numbered ones, by name.
func compareShardDirs(a, b string) int {
	na, errA := strconv.Atoi(strings.TrimPrefix(filepath.Base(a), "shard_"))
	nb, errB := strconv.Atoi(strings.TrimPrefix(filepath.Base(b), "shard_"))
	switch {
	case errA == nil && errB != nil:
		return -1
	case errA != nil && errB == nil:
		return 1
	case errA == nil && na != nb:
		return cmp.Compare(na, nb)
	}
	return strings.Compare(a, b)
}

// isFlatShardEntry recognizes actual shard directories for the broad listing.
func isFlatShardEntry(e os.DirEntry) bool {
	return e.IsDir() && strings.HasPrefix(e.Name(), "shard_")
}

// removeFlatCacheContents removes the LEGACY flat cache artifacts directly under
// cpath (shard_* dirs, manifest.json, serve.lock, ...) WITHOUT touching the
// immutable generations subtree (g/) or the shared dump.json summary. It is the safe replacement for
// os.RemoveAll(cpath) on every path that discards a flat cache: a flat rebuild must
// never destroy a generation a concurrent read-only serve may hold. Best-effort.
//
// IT DOES NOT TOUCH THE LOGS, and this comment used to say it did. server.log and
// stderr.log are opened by openLogFile in cmd/mcp-1c against the CACHE DIRECTORY,
// while cpath is the per-dump subdirectory one level below it, so a ReadDir of
// cpath cannot see them and a recovery here has never removed one. Measured on a
// real run: the log sits beside the per-dump hash directory, not inside it.
//
// It RETURNS THE NAMES IT ACTUALLY UNLINKED, and only those: an entry whose
// removal failed is left out. That is what lets a caller report a destruction
// instead of announcing one, and it is the difference between a log line an
// operator can act on and a sentence that is true by construction. The list is
// what the callers' "removed" attribute carries.
//
// THE SHARDS GO FIRST AND THE MANIFEST GOES LAST, AND THE MANIFEST GOES ONLY IF
// EVERY SHARD WENT. Best-effort means this function can stop anywhere: a process
// killed mid-drop, or a single os.RemoveAll that fails on an open handle. What it
// leaves behind is then a state some other reader has to interpret, and only one
// of the two possible partial states is safe.
//
// os.ReadDir returns entries sorted by name, so "manifest.json" is reached before
// any "shard_*". Removing in that order leaves shards standing with no manifest
// beside them, and flatCacheSchemaStale answers "reuse" for exactly that shape,
// deliberately: shards with no manifest are what a build leaves behind before it
// writes one. So the next start opens shards written under the foreign schema,
// loadFromManifestAndDiff's manifest==nil branch walks the dump for names and
// saves a FRESH manifest stamped CURRENT without indexing anything, and from then
// on the gate has nothing left to fire on. The docIDs in those shards stay the
// ones the foreign build wrote, so a hit on a key the bump moved is a key
// GetContent cannot resolve: it is counted, dropped as unreadable, and never
// reaches the answer. Where the bump moved every key of a dump that is every hit,
// on that start and on every start after it. GetContent still serves a module
// asked for by name, so such a dump is unsearchable rather than unreadable, which
// is why nothing about the state looks broken.
//
// AND ONLY IF EVERY SHARD WENT, because ordering alone does not cover a shard
// whose removal FAILS. Removing the manifest after that would take the only
// surviving evidence that the shards beside it are foreign, which is the same end
// state by a different route.
func removeFlatCacheContents(cpath string) (removed []string, failure error) {
	if cpath == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(cpath)
	if err != nil {
		return nil, err
	}
	remove := func(name string) {
		if err := os.RemoveAll(filepath.Join(cpath, name)); err != nil {
			failure = errors.Join(failure, err)
		} else {
			removed = append(removed, name)
		}
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "shard_") {
			remove(entry.Name())
		}
	}
	if failure != nil {
		return removed, failure
	}
	for _, entry := range entries {
		switch name := entry.Name(); {
		case name == generationsDirName, name == "dump.json", name == manifestFileName, strings.HasPrefix(name, "shard_"):
			continue
		default:
			remove(name)
		}
	}
	if failure == nil {
		for _, entry := range entries {
			if entry.Name() == manifestFileName {
				remove(entry.Name())
				break
			}
		}
	}
	slices.Sort(removed)
	return removed, failure
}

// dropFlatCacheForRecovery discards a flat index cache that could not be opened,
// and SAYS WHAT IT DISCARDED. It reports whether the cache dir may now be built
// into, and returns a failed removal to the caller.
//
// TWO THINGS WERE WRONG WITH THE RECOVERY IT REPLACES, and they are independent.
//
// THE BLAST RADIUS. It was os.RemoveAll(cpath) over the whole per-dump cache
// dir, so a flat shard that would not open cost every immutable generation in
// g/ beside it. The two are different artefacts with different lifecycles: a
// generation is written once, sealed with a READY sentinel and never mutated,
// while the flat cache is opened read-write and rewritten in place by the
// warm-start diff. Nothing about a bad flat shard is evidence about a
// generation, and this branch's GCGenerations change makes the loss strictly
// larger, because the arena now retains the newest generation per foreign stamp
// instead of just this binary's own.
//
// THE SILENCE. The removal was reported by nothing at all: measured with real
// binaries, `--build-index` over a corrupt flat cache deleted the arena and
// exited 0 printing «Index cache built in 0.1s». An operator following our own
// stale-lock advice («delete serve.lock and retry») lost every generation and
// was told the build had succeeded. So the removal is announced with the names
// that were actually unlinked, and on a terminal launch in Russian too.
//
// IT IS slog.Error AND THAT IS NOT SEVERITY INFLATION, it is the only level this
// binary does not throw away. This paragraph said FOUR configurations of which TWO
// sit at LevelError, and both halves were short by one: the command in
// noteRetainedBuildDir's doc comment counts FIVE default loggers in
// cmd/mcp-1c/main.go, and THREE of them are at
// LevelError. They are the early default, which is the one `--build-index` runs
// under from start to exit; the MCP pipe launch; and the devnull fallback that
// launch takes when it cannot open its stderr log. A WARN here would be dropped by
// exactly the three configurations in which this message is the operator's only
// evidence, including the offline --build-index the loss was measured on. The
// remaining two (terminal serve, --debug) sit at LevelInfo and print it either
// way.
//
// A FOREIGN HOLDER KEEPS ITS CACHE, and keeps it whole. This is the rule
// e3f540c wrote for the --reindex flat-cache drop, applied here for the same
// reason: a flat cache another live process has memory-mapped must not be
// unlinked under it. It returns false in that case, and the caller must then
// build WITHOUT the cache rather than into it, because buildShardOffline begins
// every shard with os.RemoveAll(<cpath>/shard_N) and would destroy the peer's
// files by a different syscall. This start is simply not durable, which is the
// outcome the reindex precedent chose for the same situation and is strictly
// better than corrupting a peer.
//
// Customer-facing RU: no тире.
func dropFlatCacheForRecovery(cpath, why string) (bool, error) {
	if pid, present := readCacheLock(cpath); present && pid != os.Getpid() {
		slog.Error("dump: the flat index cache could not be opened, but another process holds "+
			"it; leaving it untouched",
			"path", cpath, "holder_pid", pid, "reason", why)
		if showProgress.Load() {
			fmt.Fprintf(os.Stderr, "Внимание: кэш индекса не открылся, но им пользуется другой процесс "+
				"(pid %d). Кэш оставлен без изменений. "+
				"Каталог: %s\n", pid, cpath)
		}
		return false, nil
	}

	removed, err := removeFlatCacheContents(cpath)
	if err != nil {
		slog.Error("dump: could not fully remove the damaged flat cache", "path", cpath,
			"removed", strings.Join(removed, " "), "error", err)
		return false, fmt.Errorf("removing damaged flat cache: %w", err)
	}
	if len(removed) == 0 {
		// THE SENTENCE MATCHES THE ATTRIBUTE OR IT IS NOT WORTH THE ATTRIBUTE. The
		// message below used to announce a removal unconditionally, so a recovery that
		// unlinked nothing at all still printed "removed a flat index cache" beside an
		// EMPTY removed= attribute. An operator reading the prose then believes the
		// cache is gone, and the whole reason removeFlatCacheContents returns the names
		// it actually unlinked is that this line must not be true by construction.
		//
		// Nothing was unlinked, and the two ways of arriving there are not
		// distinguished on purpose: a directory holding only g/ has nothing to remove,
		// and a directory whose every removal failed removed nothing. Both are "nothing
		// was unlinked", and claiming which one it was would be the same invention in a
		// smaller size.
		slog.Error("dump: the flat index cache could not be opened and nothing was unlinked; "+
			"it will be rebuilt. The immutable generations under g/ were kept",
			"path", cpath, "removed", "", "reason", why)
		if showProgress.Load() {
			fmt.Fprintf(os.Stderr, "Внимание: кэш индекса не открылся, но ничего не было "+
				"удалено. Индекс будет построен заново. Каталог: %s. Неизменяемые "+
				"поколения сохранены.\n", cpath)
		}
		return true, nil
	}
	slog.Error("dump: removed a flat index cache that could not be opened; it will be rebuilt. "+
		"The immutable generations under g/ were kept",
		"path", cpath, "removed", strings.Join(removed, " "), "reason", why)
	if showProgress.Load() {
		fmt.Fprintf(os.Stderr, "Внимание: кэш индекса не открылся и был удалён, индекс будет "+
			"построен заново. Каталог: %s. Удалено: %s. Неизменяемые поколения сохранены.\n",
			cpath, strings.Join(removed, " "))
	}
	return true, nil
}

// serveLockName is the lock file an Index writes into its cache directory while
// the cache is open. Its presence tells an offline `--build-index` run that a
// server (or another build) is using the cache, so a destructive rebuild does not
// clobber memory-mapped shard files out from under the live process.
const serveLockName = "serve.lock"

// writeCacheLock records this process as the holder of the cache at cpath by
// writing serveLockName with the current PID. Best-effort: callers log and
// continue on error rather than refusing to serve.
func writeCacheLock(cpath string) error {
	if cpath == "" {
		return nil
	}
	if err := os.MkdirAll(cpath, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(cpath, serveLockName), []byte(strconv.Itoa(os.Getpid())), 0o644)
}

// removeCacheLock removes the cache lock at cpath, but only if it still records
// this process. A foreign lock (another running server/build acquired it after
// us) is left untouched.
func removeCacheLock(cpath string) {
	if cpath == "" {
		return
	}
	lock := filepath.Join(cpath, serveLockName)
	if data, err := os.ReadFile(lock); err == nil {
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil && pid != os.Getpid() {
			return
		}
	}
	_ = os.Remove(lock)
}

// readCacheLock reports the PID recorded in the cache lock at cpath and whether a
// lock is present. A present lock means another process currently has this cache
// open; clobbering it would corrupt that process's mmap'd view and/or race its
// writes. When the lock exists but its contents are not a PID, pid is 0 and
// present is true (treated as in use).
func readCacheLock(cpath string) (pid int, present bool) {
	if cpath == "" {
		return 0, false
	}
	data, err := os.ReadFile(filepath.Join(cpath, serveLockName))
	if err != nil {
		return 0, false
	}
	pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, true
	}
	return pid, true
}
