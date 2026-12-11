package dump

import (
	"cmp"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// bslWalkWorkers bounds the concurrent os.ReadDir calls of walkBSLFiles. On a
// 131 915-directory dump (Windows, NTFS, NVMe) 4 readers had the lowest median
// walk time of 2, 3, 4, 6, 8, 16 and 32; 3, 6 and 8 were close, 2 and 16 or
// more 50-80 % slower.
const bslWalkWorkers = 4

// bslFile is one .bsl file found by walkBSLFiles.
type bslFile struct {
	path  string      // root joined with the names, as filepath.WalkDir builds it
	rel   string      // slash-separated path relative to root
	entry fs.DirEntry // from the parent directory's read, as WalkDir passes it
}

// walkBSLFiles lists the .bsl files under root (name suffix, any case) in the
// order filepath.WalkDir visits them. A configuration dump has about one
// directory per file, so a sequential walk spends its time waiting for one
// os.ReadDir after another; here several directories are read at once, taken
// in WalkDir's order.
//
// It keeps WalkDir's rules: the root is Lstat'ed and a root that is not a
// directory is not entered (it is listed itself if its name ends in .bsl); a
// symlink to a directory is not entered either (listed if named *.bsl).
//
// On a read error it returns the error of the directory WalkDir would have
// reached first and no files, as soon as no directory before that one is still
// queued or being read. A failed directory is not entered, and no directory
// after a known failure is read; reads of such directories already started are
// not waited for and finish on their own.
//
// Once ctx is done no reader starts another directory read, entries read after
// it are dropped, the queued directories are discarded, and ctx's error is
// returned when the walk would return otherwise: once the reads already started
// have finished or, with a read failure known, once nothing before it is left.
func walkBSLFiles(ctx context.Context, root string) ([]bslFile, error) {
	files, err := walkBSLFilesWith(ctx, root, readDumpDir)
	if err != nil {
		return nil, err
	}
	return files, nil
}

// readDumpDir reads the directories of walkBSLFiles; tests replace it to watch
// what the callers do with the entries.
var readDumpDir = os.ReadDir

// walkBSLFilesWith is walkBSLFiles reading directories with readDir, except
// that on a read error it also returns the files WalkDir would have visited
// before the failed directory: the signature reports an error of one of them
// first, as it did when the walk called Info on each file in turn.
func walkBSLFilesWith(ctx context.Context, root string, readDir func(string) ([]fs.DirEntry, error)) ([]bslFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	// A cancellation that came during Lstat wins over its result.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if !isBSLName(info.Name()) {
			return nil, nil
		}
		return []bslFile{{path: root, rel: ".", entry: fs.FileInfoToDirEntry(info)}}, nil
	}

	type dirJob struct{ path, rel string }
	var (
		mu   sync.Mutex
		cond = sync.NewCond(&mu)
		// A stack: subdirectories are pushed last name first, so readers take
		// directories in WalkDir's order and an early failure is met before
		// its later siblings are read.
		queue   = []dirJob{{path: root}}
		reading []string // relative paths of the directories being read
		pending = 1      // directories queued or being read
		files   []bslFile
		failed  *readErr // of the failed directory first in WalkDir's order so far
	)
	// beforeFailure reports whether WalkDir would visit rel before the first
	// failed directory known so far.
	beforeFailure := func(rel string) bool {
		return failed == nil || compareWalkOrder(rel, failed.rel) < 0
	}
	for range bslWalkWorkers {
		go func() {
			mu.Lock()
			defer mu.Unlock()
			for {
				for len(queue) == 0 && pending > 0 {
					cond.Wait()
				}
				if pending == 0 {
					return
				}
				if ctx.Err() != nil {
					pending -= len(queue)
					queue = queue[:0]
					cond.Broadcast()
					continue
				}
				job := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				reading = append(reading, job.rel)
				mu.Unlock()

				entries, err := readDir(job.path)
				var subdirs []dirJob
				var found []bslFile
				// The entries of a failed read are not walked, as WalkDir does
				// not enter a directory it failed to read, nor those of a read
				// that returned after the cancellation.
				if err == nil && ctx.Err() == nil {
					for _, e := range entries {
						if !e.IsDir() && !isBSLName(e.Name()) {
							continue
						}
						rel := e.Name()
						if job.rel != "" {
							rel = job.rel + "/" + rel
						}
						path := filepath.Join(job.path, e.Name())
						if e.IsDir() {
							subdirs = append(subdirs, dirJob{path, rel})
						} else {
							found = append(found, bslFile{path, rel, e})
						}
					}
				}

				mu.Lock()
				i := slices.Index(reading, job.rel)
				reading = slices.Delete(reading, i, i+1)
				pending--
				switch {
				case ctx.Err() != nil:
					pending -= len(queue)
					queue = queue[:0]
				case !beforeFailure(job.rel):
					// WalkDir stops at the failed directory before this one.
				case err != nil:
					failed = &readErr{job.rel, err}
					kept := queue[:0]
					for _, j := range queue {
						if beforeFailure(j.rel) {
							kept = append(kept, j)
						} else {
							pending--
						}
					}
					queue = kept
				default:
					files = append(files, found...)
					for _, d := range slices.Backward(subdirs) {
						if beforeFailure(d.rel) {
							queue = append(queue, d)
							pending++
						}
					}
				}
				// Wakes readers for the new directories, all of them to exit
				// once pending is zero, and the caller to check for its result.
				cond.Broadcast()
			}
		}()
	}

	mu.Lock()
	defer mu.Unlock()
	// After a failure the queue holds only directories before it.
	for pending > 0 && (failed == nil || len(queue) > 0 || slices.ContainsFunc(reading, beforeFailure)) {
		cond.Wait()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if failed != nil {
		var before []bslFile
		for _, f := range files {
			if beforeFailure(f.rel) {
				before = append(before, f)
			}
		}
		files = before
	}
	slices.SortFunc(files, func(a, b bslFile) int { return compareWalkOrder(a.rel, b.rel) })
	if failed != nil {
		return files, failed.err
	}
	return files, nil
}

// readErr is a failed directory read of walkBSLFilesWith.
type readErr struct {
	rel string
	err error
}

func isBSLName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".bsl")
}

// compareWalkOrder orders slash-separated relative paths as filepath.WalkDir
// visits them: os.ReadDir sorts each directory by name, so the walk order is the
// order of the name sequences, which is byte order with '/' sorting below every
// byte a name can hold.
func compareWalkOrder(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] == b[i] {
			continue
		}
		if a[i] == '/' {
			return -1
		}
		if b[i] == '/' {
			return 1
		}
		return cmp.Compare(a[i], b[i])
	}
	return cmp.Compare(len(a), len(b))
}
