package dump

import (
	"cmp"
	"container/heap"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// bslWalkWorkers bounds concurrent BSL directory reads of the same dump. On a
// 131 915-directory dump (Windows, NTFS, NVMe) 4 readers had the lowest median
// walk time of 2, 3, 4, 6, 8, 16 and 32; 3, 6 and 8 were close, 2 and 16 or
// more 50-80 % slower.
const bslWalkWorkers = 4

// Keep a small prefix of listings ready to visit while reading deeper branches.
const bslWalkLookahead = 32

// bslFile is one .bsl file found by walkBSLFiles.
type bslFile struct {
	path  string      // root joined with the names, as filepath.WalkDir builds it
	rel   string      // slash-separated path relative to root
	entry fs.DirEntry // from the parent directory's read, as WalkDir passes it
}

// walkBSLFiles lists modules in filepath.WalkDir order. On error it returns no files.
func walkBSLFiles(ctx context.Context, root string) ([]bslFile, error) {
	files, err := walkBSLFilesWith(ctx, root, readDumpDir)
	if err != nil {
		return nil, err
	}
	return files, nil
}

// readDumpDir reads directories for the BSL walk. A walk captures it once.
var readDumpDir = os.ReadDir

// walkBSLFilesWith retains the ordered prefix on a filesystem error.
func walkBSLFilesWith(ctx context.Context, root string, readDir func(string) ([]fs.DirEntry, error)) ([]bslFile, error) {
	var files []bslFile
	err := visitBSLFiles(ctx, root, readDir, func(file bslFile) error {
		files = append(files, file)
		return nil
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return files, err
}

// visitBSLFiles reads directories ahead but calls visit in filepath.WalkDir
// order. On a decisive error it stops issuing reads and returns immediately.
func visitBSLFiles(ctx context.Context, root string, readDir func(string) ([]fs.DirEntry, error), visit func(bslFile) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	// A cancellation that came during Lstat wins over its result.
	if err := ctx.Err(); err != nil {
		return err
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if isBSLName(info.Name()) {
			return visit(bslFile{root, ".", fs.FileInfoToDirEntry(info)})
		}
		return nil
	}

	key, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	capacity := retainBSLReadCapacity(key)
	jobs := make(chan *bslWalkDir, bslWalkWorkers)
	results := make(chan bslReadResult, bslWalkWorkers)
	stopped := make(chan struct{})
	var users atomic.Int32
	users.Store(bslWalkWorkers + 1)
	release := func() {
		if users.Add(-1) == 0 {
			releaseBSLReadCapacity(key, capacity)
		}
	}
	defer func() {
		close(stopped)
		close(jobs)
		release()
	}()
	for range bslWalkWorkers {
		go func() {
			defer release()
			for dir := range jobs {
				select {
				case <-stopped:
					capacity.release(dir)
					continue
				default:
				}
				result := bslReadResult{dir: dir, err: ctx.Err()}
				if result.err == nil {
					result.entries, result.err = readDir(dir.path)
				}
				capacity.release(dir)
				if err := ctx.Err(); err != nil {
					result.err = err
				}
				if result.err == nil {
				classify:
					for i, entry := range result.entries {
						select {
						case <-stopped:
							break classify
						default:
							if result.err = ctx.Err(); result.err == nil && entry.IsDir() {
								name := entry.Name()
								result.children = append(result.children, &bslWalkDir{
									path: filepath.Join(dir.path, name), rel: dir.relative(name), index: i,
								})
							}
						}
						if result.err != nil {
							break
						}
					}
				}
				// The outstanding demand and lookahead always fit in results.
				select {
				case <-stopped:
					continue
				default:
					results <- result
				}
			}
		}()
	}
	w := bslWalk{ctx: ctx, capacity: capacity, jobs: jobs, results: results}
	return w.visit(&bslWalkDir{path: root}, visit)
}

// A walk and its readers share one registry reference until the last reader
// exits. A late ReadDir therefore keeps its own slot across subsequent walks.
var bslReadCapacity = struct {
	sync.Mutex
	roots map[string]*bslReadSlots
}{roots: make(map[string]*bslReadSlots)}

type bslReadSlots struct {
	walks int // protected by the registry mutex

	mu        sync.Mutex
	available int
	released  chan struct{}
}

func (s *bslReadSlots) admit(dir, demand *bslWalkDir, wait bool) (bool, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Demand can use the last slot. Lookahead can use it while demand owns
	// another slot, but once that read returns, its ordered child may need it.
	if s.available > 0 && (s.available > 1 || dir == demand || (demand != nil && demand.holdsSlot)) {
		s.available--
		dir.holdsSlot = true
		return true, nil
	}
	if wait && s.released == nil {
		s.released = make(chan struct{})
	}
	return false, s.released
}

func (s *bslReadSlots) release(dir *bslWalkDir) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir.holdsSlot = false
	s.available++
	if s.released != nil {
		close(s.released)
		s.released = nil
	}
}

func retainBSLReadCapacity(key string) *bslReadSlots {
	bslReadCapacity.Lock()
	defer bslReadCapacity.Unlock()
	capacity := bslReadCapacity.roots[key]
	if capacity == nil {
		capacity = &bslReadSlots{available: bslWalkWorkers}
		bslReadCapacity.roots[key] = capacity
	}
	capacity.walks++
	return capacity
}

func releaseBSLReadCapacity(key string, capacity *bslReadSlots) {
	bslReadCapacity.Lock()
	defer bslReadCapacity.Unlock()
	capacity.walks--
	if capacity.walks == 0 {
		delete(bslReadCapacity.roots, key)
	}
}

// Only the ordered consumer owns the pending heap and installs listings.
// A worker reads its assigned directory and reports its listing and children.
type bslWalk struct {
	ctx      context.Context
	capacity *bslReadSlots
	jobs     chan *bslWalkDir
	results  chan bslReadResult
	pending  bslWalkPending
	inFlight int         // assigned reads whose results have not been collected
	ahead    int         // assigned lookahead directories not yet visited
	failed   *bslWalkDir // earliest failed directory known so far
}

type bslWalkDir struct {
	path, rel      string
	index          int // position in the parent's listing
	started        bool
	childrenQueued bool
	holdsSlot      bool // protected by the capacity mutex
	ready          bool
	entries        []fs.DirEntry
	children       []*bslWalkDir
	err            error
}

type bslReadResult struct {
	dir      *bslWalkDir
	entries  []fs.DirEntry
	children []*bslWalkDir
	err      error
}

type bslWalkPending []*bslWalkDir

func (p bslWalkPending) Len() int           { return len(p) }
func (p bslWalkPending) Less(i, j int) bool { return compareWalkOrder(p[i].rel, p[j].rel) < 0 }
func (p bslWalkPending) Swap(i, j int)      { p[i], p[j] = p[j], p[i] }
func (p *bslWalkPending) Push(dir any)      { *p = append(*p, dir.(*bslWalkDir)) }
func (p *bslWalkPending) Pop() any {
	last := len(*p) - 1
	dir := (*p)[last]
	(*p)[last] = nil
	*p = (*p)[:last]
	return dir
}

func (w *bslWalk) collect(result bslReadResult, demand *bslWalkDir) {
	w.inFlight--
	dir := result.dir
	dir.ready = true
	dir.err = result.err
	if w.failed != nil && compareWalkOrder(dir.rel, w.failed.rel) >= 0 {
		return
	}
	if result.err != nil {
		w.failed = dir
		return
	}
	dir.entries, dir.children = result.entries, result.children
	// Do not fill the lookahead window with descendants of distant branches.
	parent := strings.LastIndexByte(dir.rel, '/')
	if dir == demand || (parent >= 0 && strings.HasPrefix(demand.rel, dir.rel[:parent+1])) {
		w.enqueueChildren(dir)
	}
}

func (w *bslWalk) enqueueChildren(dir *bslWalkDir) {
	if dir.childrenQueued {
		return
	}
	dir.childrenQueued = true
	for _, child := range dir.children {
		if w.ctx.Err() != nil {
			return
		}
		heap.Push(&w.pending, child)
	}
}

func (w *bslWalk) start(dir *bslWalkDir) {
	w.inFlight++
	dir.started = true
	w.jobs <- dir
}

func (w *bslWalk) canReadAhead(limit int) bool {
	if w.inFlight >= limit || w.ahead >= bslWalkLookahead || w.ctx.Err() != nil {
		return false
	}
	for len(w.pending) != 0 {
		next := w.pending[0]
		if !next.started {
			return w.failed == nil || compareWalkOrder(next.rel, w.failed.rel) < 0
		}
		// Demand can jump the heap to use its reserved lane.
		heap.Pop(&w.pending)
	}
	return false
}

func (w *bslWalk) startAhead() {
	dir := heap.Pop(&w.pending).(*bslWalkDir)
	w.ahead++
	w.start(dir)
}

func (w *bslWalk) prefetch() {
	for w.canReadAhead(bslWalkWorkers - 1) {
		if admitted, _ := w.capacity.admit(w.pending[0], nil, false); !admitted {
			return
		}
		w.startAhead()
	}
}

func (w *bslWalk) read(dir *bslWalkDir) error {
	if dir.started {
		// The demanded directory takes over its existing lookahead read.
		w.ahead--
	} else {
		for {
			if err := w.ctx.Err(); err != nil {
				return err
			}
			admitted, released := w.capacity.admit(dir, dir, true)
			if admitted {
				w.start(dir)
				break
			}
			select {
			case <-w.ctx.Done():
				return w.ctx.Err()
			case <-released:
			}
		}
	}
	for !dir.ready {
		// Take ready results first so a newly known failure cuts off lookahead.
		select {
		case result := <-w.results:
			w.collect(result, dir)
			continue
		default:
		}
		var released <-chan struct{}
		if w.canReadAhead(bslWalkWorkers) {
			admitted, available := w.capacity.admit(w.pending[0], dir, true)
			if admitted {
				w.startAhead()
				continue
			}
			released = available
		}
		select {
		case <-w.ctx.Done():
			return w.ctx.Err()
		case result := <-w.results:
			w.collect(result, dir)
		case <-released:
		}
	}
	if err := w.ctx.Err(); err != nil {
		return err
	}
	w.enqueueChildren(dir)
	return dir.err
}

func (w *bslWalk) visit(dir *bslWalkDir, visit func(bslFile) error) error {
	if err := w.read(dir); err != nil {
		return err
	}
	entries, children := dir.entries, dir.children
	dir.entries, dir.children = nil, nil
	for i, entry := range entries {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if len(children) != 0 && i == children[0].index {
			if err := w.visit(children[0], visit); err != nil {
				return err
			}
			children = children[1:]
		} else if name := entry.Name(); isBSLName(name) {
			w.prefetch()
			if err := visit(bslFile{filepath.Join(dir.path, name), dir.relative(name), entry}); err != nil {
				return err
			}
		}
	}
	return w.ctx.Err()
}

func (dir *bslWalkDir) relative(name string) string {
	if dir.rel == "" {
		return name
	}
	return dir.rel + "/" + name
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
