package dump

// Reap-of-a-live-generation regression tests.
//
// THE DEFECT. Two processes sharing one cache arena could delete the index
// generation the other was actively serving. The reader registry
// (g/<gensig>/readers/) is the ONLY thing that tells a reaper "somebody is
// serving this, do not remove it", and it failed three independent ways, each of
// them silently:
//
//  1. A process that could NOT register (readers/ unwritable) logged a
//     slog.Warn and served anyway. cmd/mcp-1c/main.go pins the default handler
//     to slog.LevelError, so that warning reached nobody, and the generation
//     then looked unheld to every reaper in the arena.
//  2. A reaper could not tell "no reader ever registered" (safe to reap) from
//     "the registry is unusable, so a peer that wanted to register could not"
//     (NOT safe to reap). generationHasLiveReader returned a bare bool, so both
//     read as "unheld".
//  3. Reload registered its reader only AFTER the new generation was already
//     READY in the arena, i.e. already reapable. A reaper firing inside that
//     window removed the generation, and registerReader's os.MkdirAll then
//     RESURRECTED the directory as an empty shell, so the reload attached ZERO
//     shards (openCachedShards does not treat an empty shard list as an error)
//     and still reported success.
//
// THE PROPERTY these tests pin is the one that must never regress: a process
// that cannot establish that its generation is protected must never serve
// QUIETLY. It used to have to refuse; it does not any more, because refusing
// broke every cache a process may read but not write, permanently. What replaced
// the refusal is a report the user cannot miss, so each test asserts
// UnprotectedReason rather than an error, AND carries the invariant behind it —
// whenever a process reaches a serving state, a concurrent reaper must not be
// able to remove what it serves — which is what makes serving-without-a-claim
// survivable rather than reckless. That second half is unchanged and is what a
// future fix protecting the generation some other way still has to pass.
//
// Every "must not be removed" assertion is paired with a POSITIVE CONTROL that
// shows the reaper removing a different generation in the SAME call. Without it
// a reaper that never fires at all would pass every one of them.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// reapForeignGensig is a keepGensig no generation can ever have: it models a
// co-located process whose idea of "the current generation" differs from ours
// (it has not noticed the new dump yet, or it serves a different base out of the
// same arena). Every generation in the arena is therefore a GC candidate, and
// only the reader registry can protect one.
const reapForeignGensig = "0000000000000000000000000000000000000000000000000000000000000000"

// reapSearchTerm is present in every module these tests write, so "the index
// still answers" is one query away.
const reapSearchTerm = "ТестоваяПроцедураПоиска"

// reapWriteModules writes n distinct BSL modules under dumpDir, all sharing
// reapSearchTerm. The suffix makes each module's content, and therefore the
// dump signature, distinct.
func reapWriteModules(t *testing.T, dumpDir string, n int) {
	t.Helper()
	for i := range n {
		mkBSLFile(t, dumpDir,
			fmt.Sprintf("CommonModules/Модуль%03d/Ext/Module.bsl", i),
			fmt.Sprintf("Процедура %s%03d() Экспорт\n\tСообщить(\"привет %03d\");\nКонецПроцедуры\n",
				reapSearchTerm, i, i))
	}
}

// reapAddModule appends one more distinct module, which changes the dump
// signature and so makes the next build produce a NEW generation.
func reapAddModule(t *testing.T, dumpDir string, n int) {
	t.Helper()
	mkBSLFile(t, dumpDir,
		fmt.Sprintf("CommonModules/Добавленный%03d/Ext/Module.bsl", n),
		fmt.Sprintf("Процедура %s9%03d() Экспорт\n\tСообщить(\"добавлено %03d\");\nКонецПроцедуры\n",
			reapSearchTerm, n, n))
}

// reapBuildGen builds (or reuses) the READY generation for dumpDir's current
// content and returns its gensig.
func reapBuildGen(t *testing.T, dumpDir, cacheDir string) string {
	t.Helper()
	gensig, err := GenSig(dumpDir)
	if err != nil {
		t.Fatalf("GenSig: %v", err)
	}
	if err := BuildGeneration(dumpDir, cacheDir, gensig); err != nil {
		t.Fatalf("BuildGeneration: %v", err)
	}
	if !GenerationReady(dumpDir, cacheDir, gensig) {
		t.Fatalf("fixture: generation %s is not READY after a successful build", gensig)
	}
	return gensig
}

// reapGenDir resolves <cache>/g/<gensig>, the directory the reader registry
// lives under.
func reapGenDir(t *testing.T, dumpDir, cacheDir, gensig string) string {
	t.Helper()
	cpath, err := cachePath(dumpDir, cacheDir)
	if err != nil {
		t.Fatalf("cachePath: %v", err)
	}
	return generationDir(cpath, gensig)
}

// reapCrippleRegistry creates the generation's reader registry and takes mode
// bits away from it, restoring them at the end of the test so t.TempDir's own
// cleanup can still remove the tree.
//
// mode 0o555 is readable but not writable: a reaper sees an EMPTY registry (and
// used to read that as "unheld") while no peer can record that it is serving the
// generation. mode 0o333 is the mirror image — a claim can be written but
// nothing can list it back, so the claim is invisible to every reaper.
func reapCrippleRegistry(t *testing.T, dumpDir, cacheDir, gensig string, mode os.FileMode) string {
	t.Helper()
	genDir := reapGenDir(t, dumpDir, cacheDir, gensig)
	readersDir := filepath.Join(genDir, readersDirName)
	if err := os.MkdirAll(readersDir, 0o755); err != nil {
		t.Fatalf("creating the reader registry to cripple: %v", err)
	}
	if err := os.Chmod(readersDir, mode); err != nil {
		t.Fatalf("chmod of the reader registry: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(readersDir, 0o755) })
	_, listErr := os.ReadDir(readersDir)
	if mode&0o400 == 0 {
		requirePermissionDenied(t, "reader registry listing", listErr)
		f, err := os.CreateTemp(readersDir, ".control-")
		if err != nil {
			t.Fatalf("the unreadable registry must still allow file creation: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(f.Name()); err != nil {
			t.Fatal(err)
		}
	} else {
		if listErr != nil {
			t.Fatalf("the unwritable registry must still allow directory listing: %v", listErr)
		}
		requireDirWriteDenied(t, readersDir)
	}
	return genDir
}

// reapGCOnce runs the real old-generation GC with a keepGensig that protects
// nothing in this arena and reports the gensigs it removed. A GC error is not
// fatal: a reaper that refuses to act on a registry it cannot trust is the
// CORRECT outcome, so every caller asserts on what was removed rather than on
// what was returned.
func reapGCOnce(t *testing.T, dumpDir, cacheDir string) []string {
	t.Helper()
	removed, err := GCGenerations(dumpDir, cacheDir, reapForeignGensig)
	if err != nil {
		t.Logf("GC returned an error (acceptable as long as the right things were removed): %v", err)
	}
	return removed
}

// reapHasLiveReader answers generationHasLiveReader for a registry the caller
// expects to be readable. It fails the test on the "cannot tell" answer instead
// of folding it into "unheld" — which is exactly the conflation the returned
// error exists to prevent, so a test must never re-introduce it.
func reapHasLiveReader(t *testing.T, genDir string) bool {
	t.Helper()
	live, err := generationHasLiveReader(genDir)
	if err != nil {
		t.Fatalf("generationHasLiveReader(%s): %v", genDir, err)
	}
	return live
}

// reapOpenAndWait opens a generation read-only and waits for its asynchronous
// name load to finish.
func reapOpenAndWait(t *testing.T, dumpDir, cacheDir, gensig string) (*Index, error) {
	t.Helper()
	idx, err := OpenGenerationReadOnly(dumpDir, cacheDir, gensig)
	if err != nil {
		return nil, err
	}
	select {
	case <-idx.Done():
	case <-time.After(60 * time.Second):
		_ = idx.Close()
		t.Fatalf("the read-only open of %s did not finish within 60s", gensig)
	}
	if !idx.Ready() {
		buildErr := idx.BuildError()
		_ = idx.Close()
		return nil, fmt.Errorf("the open did not become ready: %w", buildErr)
	}
	return idx, nil
}

// reapSearchWorks reports whether the index still answers a query every
// generation in these tests can satisfy. An index whose shards were reaped away
// answers with ErrorAliasEmpty or with zero hits.
func reapSearchWorks(t *testing.T, idx *Index) error {
	t.Helper()
	_, total, err := idx.Search(SearchParams{Query: reapSearchTerm + "000", Limit: 5})
	if err != nil {
		return err
	}
	if total == 0 {
		return fmt.Errorf("the index answers nothing")
	}
	return nil
}

// TestReap_UnwritableRegistryServesAndSaysSo is defect (1), in one process and
// with no timing involved: the reader registry cannot be WRITTEN to, so this
// process cannot record that it holds the generation.
//
// IT SERVES, AND IT SAYS SO. This used to be a refusal, and the refusal was over
// applied: a cache a process may read but not write is an ordinary working setup,
// and refusing there breaks it permanently. What must never happen is serving in
// SILENCE, so the assertion here is on UnprotectedReason and not on an error.
//
// THE REAPER HALF IS UNCHANGED AND IS THE POINT: a reaper that cannot trust the
// registry must still refuse to remove this generation, while removing a healthy
// one in the same pass. That is what keeps the serve above from being the original
// defect, and it is asserted with a positive control that the reaper really ran.
func TestReap_UnwritableRegistryServesAndSaysSo(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	reapWriteModules(t, dumpDir, 3)

	victimSig := reapBuildGen(t, dumpDir, cacheDir)
	// A second, fully healthy generation. It is the positive control: the same
	// reaper call that must leave the victim alone MUST remove this one.
	reapAddModule(t, dumpDir, 1)
	controlSig := reapBuildGen(t, dumpDir, cacheDir)

	reapCrippleRegistry(t, dumpDir, cacheDir, victimSig, 0o555)

	idx, openErr := OpenGenerationReadOnly(dumpDir, cacheDir, victimSig)
	if openErr == nil {
		t.Cleanup(func() { _ = idx.Close() })
	}

	removed := reapGCOnce(t, dumpDir, cacheDir)
	if !slices.Contains(removed, controlSig) {
		t.Fatalf("POSITIVE CONTROL DID NOT FIRE: the reaper removed %v, which does not include the healthy "+
			"generation %s; a reaper that removes nothing would pass the assertion below for the wrong reason",
			removed, controlSig)
	}

	if openErr != nil {
		t.Fatalf("a generation whose registry cannot be written must still be served: %v", openErr)
	}
	if slices.Contains(removed, victimSig) {
		t.Fatalf("REAP OF A LIVE GENERATION: this process serves %s and the reaper removed it (removed=%v)",
			victimSig, removed)
	}
	if reason := idx.UnprotectedReason(); reason == "" {
		t.Fatalf("generation %s is served with no reader claim and nothing says so; a claim-less serve "+
			"that is silent is the defect this whole registry exists to prevent", victimSig)
	} else if !strings.Contains(reason, victimSig) {
		t.Fatalf("the reason must name the generation it is about; got %q", reason)
	}
}

// TestReap_UnreadableRegistryServesAndSaysSo is the other half of an unusable
// registry: the claim CAN be written but nothing can list it back (mode 0o333). A
// claim no reaper can see is not a claim, so writing one successfully is not enough
// to call the serve protected — and it is exactly the state the user must be told
// about, because from inside the process everything looks fine.
func TestReap_UnreadableRegistryServesAndSaysSo(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	reapWriteModules(t, dumpDir, 3)

	victimSig := reapBuildGen(t, dumpDir, cacheDir)
	reapCrippleRegistry(t, dumpDir, cacheDir, victimSig, 0o333)

	idx, openErr := OpenGenerationReadOnly(dumpDir, cacheDir, victimSig)
	if openErr != nil {
		t.Fatalf("a generation whose registry cannot be listed must still be served: %v", openErr)
	}
	t.Cleanup(func() { _ = idx.Close() })
	if idx.UnprotectedReason() == "" {
		t.Fatalf("generation %s is served on a claim no reaper in the arena can see, and nothing says "+
			"so; every reaper reads that registry as empty, so the claim protects nothing", victimSig)
	}
}

// TestReap_GCMustNotReapAnUntrustworthyRegistry pins the REAPER half of the same
// defect, with no serving process involved at all. An empty registry only means
// "nobody is serving this" if a process that WANTED to register could have. When
// readers/ is unwritable that inference is invalid, and a reaper that draws it
// anyway is what deleted a generation a co-located process was serving.
func TestReap_GCMustNotReapAnUntrustworthyRegistry(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	reapWriteModules(t, dumpDir, 3)

	victimSig := reapBuildGen(t, dumpDir, cacheDir)
	reapAddModule(t, dumpDir, 1)
	controlSig := reapBuildGen(t, dumpDir, cacheDir)

	reapCrippleRegistry(t, dumpDir, cacheDir, victimSig, 0o555)

	removed := reapGCOnce(t, dumpDir, cacheDir)
	if !slices.Contains(removed, controlSig) {
		t.Fatalf("POSITIVE CONTROL DID NOT FIRE: the reaper removed %v, which does not include the healthy "+
			"generation %s", removed, controlSig)
	}
	if slices.Contains(removed, victimSig) {
		t.Fatalf("the reaper removed generation %s after reading an EMPTY registry it could not have been "+
			"written to; an empty registry only means \"unheld\" when a peer could have recorded a claim in it "+
			"(removed=%v)", victimSig, removed)
	}
	if !GenerationReady(dumpDir, cacheDir, victimSig) {
		t.Fatalf("generation %s lost its READY marker although the reaper did not report removing it", victimSig)
	}
}

// TestReapServeHelperProcess is the CHILD half of
// TestReap_ForeignReaperMustNotReapWhatAnotherProcessServes. It is a no-op
// unless MCP_1C_REAPTEST_HELPER=1, so an ordinary `go test` run skips it. It
// opens the shared dump+cache through the REAL serve path and reports on stdout
// whether it reached a serving state.
func TestReapServeHelperProcess(t *testing.T) {
	if os.Getenv("MCP_1C_REAPTEST_HELPER") != "1" {
		return
	}
	dumpDir := os.Getenv("MCP_1C_REAPTEST_DUMP")
	cacheDir := os.Getenv("MCP_1C_REAPTEST_CACHE")
	readyFile := os.Getenv("MCP_1C_REAPTEST_READY")
	goFile := os.Getenv("MCP_1C_REAPTEST_GO")

	gensig, err := GenSig(dumpDir)
	if err != nil {
		fmt.Printf("HELPER_ERR gensig: %v\n", err)
		return
	}
	idx, err := OpenForServe(dumpDir, cacheDir)
	if err != nil {
		fmt.Printf("HELPER_REFUSED open: %v\n", err)
		return
	}
	defer func() { _ = idx.Close() }()

	select {
	case <-idx.Done():
	case <-time.After(90 * time.Second):
		fmt.Println("HELPER_ERR index not ready within 90s")
		return
	}
	if !idx.Ready() {
		fmt.Printf("HELPER_REFUSED build: %v\n", idx.BuildError())
		return
	}
	// unprotected is printed so the PARENT can assert the child did not serve in
	// silence. A child that served a generation nothing protects and said nothing is
	// the original defect; a child that served and said so is the current contract.
	fmt.Printf("HELPER_SERVING gensig=%s modules=%d unprotected=%v\n",
		gensig, idx.ModuleCount(), idx.UnprotectedReason() != "")
	if err := os.WriteFile(readyFile, []byte("serving\n"), 0o644); err != nil {
		fmt.Printf("HELPER_ERR ready file: %v\n", err)
		return
	}
	// Hold the generation open while the PARENT process runs its reaper.
	for range 1200 {
		if _, err := os.Stat(goFile); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stillReady := GenerationReady(dumpDir, cacheDir, gensig)
	hits := 0
	if _, total, serr := idx.Search(SearchParams{Query: reapSearchTerm + "000", Limit: 5}); serr == nil {
		hits = total
	}
	fmt.Printf("HELPER_POSTGC ready=%v hits=%d\n", stillReady, hits)
}

// TestReap_ForeignReaperMustNotReapWhatAnotherProcessServes is the same defect
// across TWO REAL OS PROCESSES, which is how it was first reproduced. One
// process serves a generation it could not register a reader for, and the OTHER
// process's reaper deletes that generation while it is being served — the child
// then keeps answering out of unlinked inodes, which is why it looks healthy
// from inside. An in-process reproduction cannot show any of that: both halves
// would share one address space, one page cache and one set of descriptors.
func TestReap_ForeignReaperMustNotReapWhatAnotherProcessServes(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a second OS process")
	}
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	signalDir := t.TempDir()
	reapWriteModules(t, dumpDir, 3)

	gensig := reapBuildGen(t, dumpDir, cacheDir)
	reapCrippleRegistry(t, dumpDir, cacheDir, gensig, 0o555)

	readyFile := filepath.Join(signalDir, "serving")
	goFile := filepath.Join(signalDir, "gc-done")

	cmd := exec.Command(os.Args[0], "-test.run=^TestReapServeHelperProcess$", "-test.timeout=180s")
	cmd.Env = append(os.Environ(),
		"MCP_1C_REAPTEST_HELPER=1",
		"MCP_1C_REAPTEST_DUMP="+dumpDir,
		"MCP_1C_REAPTEST_CACHE="+cacheDir,
		"MCP_1C_REAPTEST_READY="+readyFile,
		"MCP_1C_REAPTEST_GO="+goFile,
	)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the serve child: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	// Watch for BOTH outcomes at once: a child that refuses exits BEFORE the ready
	// file appears. The exit is remembered rather than waited on twice, because
	// waiting twice is how this shape of harness reports a phantom hang for a
	// child that has already exited cleanly.
	serving, exited := false, false
	var childErr error
	deadline := time.After(150 * time.Second)
waitLoop:
	for {
		if _, err := os.Stat(readyFile); err == nil {
			serving = true
			break waitLoop
		}
		select {
		case childErr = <-done:
			exited = true
			break waitLoop
		case <-deadline:
			_ = cmd.Process.Kill()
			t.Fatalf("timed out waiting for the serve child\n--- child output ---\n%s", out.String())
		case <-time.After(50 * time.Millisecond):
		}
	}

	// The reaper in THIS process knows nothing about the child.
	removed, gcErr := GCGenerations(dumpDir, cacheDir, reapForeignGensig)
	if err := os.WriteFile(goFile, []byte("go\n"), 0o644); err != nil {
		t.Fatalf("writing the go file: %v", err)
	}
	if !exited {
		select {
		case childErr = <-done:
		case <-time.After(120 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the serve child did not exit\n--- child output ---\n%s", out.String())
		}
	}
	if childErr != nil {
		t.Fatalf("the serve child failed: %v\n--- child output ---\n%s", childErr, out.String())
	}

	childOut := out.String()
	if !serving {
		t.Fatalf("the child refused to serve a generation it could not claim; a cache a process may "+
			"read but not write must still be served\n--- child output ---\n%s", childOut)
	}
	if gcErr != nil {
		t.Logf("GC returned an error (acceptable as long as nothing was removed): %v", gcErr)
	}
	// THE DEFECT ITSELF, unchanged: the reaper in this process must not remove a
	// generation the child is serving. It is what makes serving-without-a-claim
	// survivable rather than reckless, and it holds because the reaper refuses to
	// act on a registry it cannot trust (registryTrustworthy), not because the child
	// registered anything.
	if slices.Contains(removed, gensig) {
		t.Fatalf("REAP OF A LIVE GENERATION ACROSS PROCESSES: the child serves %s and this process removed "+
			"it (removed=%v)\n--- child output ---\n%s", gensig, removed, childOut)
	}
	if !strings.Contains(childOut, "HELPER_POSTGC ready=true") {
		t.Fatalf("the generation the child serves did not survive this process's reaper"+
			"\n--- child output ---\n%s", childOut)
	}
	// AND THE CHILD DID NOT SERVE IN SILENCE. Without this the test would pass just
	// as happily on the build where a claim-less serve told nobody, which is the
	// version that shipped.
	if !strings.Contains(childOut, "unprotected=true") {
		t.Fatalf("the child served generation %s without a reader claim and reported itself protected; "+
			"nothing would put that in front of its user\n--- child output ---\n%s", gensig, childOut)
	}
}

// TestReap_ReloadSwapsInAGenerationItCannotClaimAndSaysSo pins the reload half
// deterministically, with no racing reaper: the replacement generation is already
// built and perfectly healthy, but its reader registry cannot be written to.
//
// THE RULE IS THE SAME ON EVERY PATH, and that is deliberate. A reload that refused
// here would be the over-application again in one corner: the user asked for the
// new dump, the new dump is what they get, and the cost — that nothing records the
// serve — is reported rather than traded for silence about a stale index. The
// index's own state says so afterwards, which is what reaches the tool response.
func TestReap_ReloadSwapsInAGenerationItCannotClaimAndSaysSo(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	reapWriteModules(t, dumpDir, 5)

	gensig := reapBuildGen(t, dumpDir, cacheDir)
	idx, err := reapOpenAndWait(t, dumpDir, cacheDir, gensig)
	if err != nil {
		t.Fatalf("opening the first generation: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	before := idx.ModuleCount()

	// CONTROL — a reload onto a healthy pre-built generation succeeds AND stays
	// silent, so the report below is caused by the crippled registry and not by the
	// fixture shape or by a build that always warns.
	reapAddModule(t, dumpDir, 1)
	controlSig := reapBuildGen(t, dumpDir, cacheDir)
	rep, err := idx.Reload()
	if err != nil {
		t.Fatalf("control: a reload onto a healthy pre-built generation must succeed: %v", err)
	}
	if !rep.Changed || rep.SigAfter != controlSig || rep.ModulesAfter != before+1 {
		t.Fatalf("control: reload reported changed=%v sig=%s modules=%d; want a swap to %s with %d modules",
			rep.Changed, rep.SigAfter, rep.ModulesAfter, controlSig, before+1)
	}
	if reason := idx.UnprotectedReason(); reason != "" {
		t.Fatalf("control: a healthy reload reported the index unprotected: %q", reason)
	}

	// THE STATE UNDER TEST — build the next generation, then take away the ability
	// to claim it.
	reapAddModule(t, dumpDir, 2)
	targetSig := reapBuildGen(t, dumpDir, cacheDir)
	reapCrippleRegistry(t, dumpDir, cacheDir, targetSig, 0o555)

	rep, err = idx.Reload()
	if err != nil {
		t.Fatalf("a reload onto a generation whose registry cannot be written must still swap it in: %v", err)
	}
	if !rep.Changed || rep.SigAfter != targetSig || rep.ModulesAfter != before+2 {
		t.Fatalf("reload reported changed=%v sig=%s modules=%d; want a swap to %s with %d modules",
			rep.Changed, rep.SigAfter, rep.ModulesAfter, targetSig, before+2)
	}
	if serr := reapSearchWorks(t, idx); serr != nil {
		t.Fatalf("after the reload the index stopped serving: %v", serr)
	}
	// AND THE SWAP REPUBLISHED THE STATE. A reload that installed an unclaimable
	// generation while the index kept reporting the retired one as protected would
	// be a silent claim-less serve reached through the back door.
	if idx.UnprotectedReason() == "" {
		t.Fatalf("the reload swapped in generation %s without being able to record a reader claim on "+
			"it, and the index still reports itself protected", targetSig)
	}
}

// TestReap_ReloadRefusesAGenerationWithNoShards pins the consequence that was
// actually observed, deterministically: a generation whose manifest lists
// modules but whose directory holds no shard to open. openCachedShards returns
// no error for an empty shard list, so without an explicit guard the swap
// installs an index that reports success and then answers nothing.
func TestReap_ReloadRefusesAGenerationWithNoShards(t *testing.T) {
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	reapWriteModules(t, dumpDir, 5)

	gensig := reapBuildGen(t, dumpDir, cacheDir)
	idx, err := reapOpenAndWait(t, dumpDir, cacheDir, gensig)
	if err != nil {
		t.Fatalf("opening the first generation: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	before := idx.ModuleCount()

	// Build the replacement, then strip its shards while leaving READY and the
	// manifest in place — the exact residue a reaper leaves mid-removal.
	reapAddModule(t, dumpDir, 1)
	targetSig := reapBuildGen(t, dumpDir, cacheDir)
	targetDir := reapGenDir(t, dumpDir, cacheDir, targetSig)
	shardDirs := cacheShardDirs(targetDir)
	if len(shardDirs) == 0 {
		t.Fatalf("fixture: the target generation %s had no shard_* dirs to strip", targetSig)
	}
	for _, sd := range shardDirs {
		if err := os.RemoveAll(sd); err != nil {
			t.Fatalf("stripping shard %s: %v", sd, err)
		}
	}
	if !GenerationReady(dumpDir, cacheDir, targetSig) {
		t.Fatalf("fixture: the target generation must still look READY after its shards are stripped")
	}

	rep, reloadErr := idx.Reload()
	if reloadErr == nil {
		t.Fatalf("reload published generation %s (changed=%v modules=%d) although it contains no shards to "+
			"open; an index with an empty shard set answers nothing", targetSig, rep.Changed, rep.ModulesAfter)
	}
	if serr := reapSearchWorks(t, idx); serr != nil {
		t.Fatalf("after a refused reload the previous index stopped serving: %v", serr)
	}
	if got := idx.ModuleCount(); got != before {
		t.Fatalf("after a refused reload the index has %d modules; want the previous generation's %d", got, before)
	}
}

// TestReap_ReloadNeverPublishesAGenerationThatIsNotOnDisk is defect (3): a
// reload builds a new generation, and a co-located reaper that still thinks the
// OLD generation is current fires inside the window between "the new generation
// became READY in the arena" and "this process registered a reader on it".
//
// The invariant: a Reload that reports SUCCESS must have published a generation
// that is still on disk and whose shards are attached. A Reload that cannot do
// that must return an error and leave the previous index serving. What must
// never happen is the third outcome — success reported, READY gone from disk,
// and the index answering out of an empty shard set.
//
// The run must also make PROGRESS, and every round must. A guard that answered
// "refused" under a hammering reaper would satisfy the safety half and be
// useless, and refusing SOMETIMES is the signature of a window that was narrowed
// rather than closed: the claim has to be written into the build's private temp
// directory and adopted with it, so the reaper never sees the new generation as
// reapable and never has anything to take.
func TestReap_ReloadNeverPublishesAGenerationThatIsNotOnDisk(t *testing.T) {
	if testing.Short() {
		t.Skip("hammers a reaper against a reload for many rounds")
	}
	dumpDir := t.TempDir()
	cacheDir := t.TempDir()
	reapWriteModules(t, dumpDir, 200)

	gensig := reapBuildGen(t, dumpDir, cacheDir)
	idx, err := reapOpenAndWait(t, dumpDir, cacheDir, gensig)
	if err != nil {
		t.Fatalf("opening the first generation: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })

	// THE POSITIVE CONTROL for this test is not "the reaper removed something".
	// When the fix works the reaper correctly has nothing to take: the new
	// generation is already claimed and every older one has been GC'd by the
	// previous round's reload. What must be shown instead is that the reaper
	// actually FIRED INSIDE THE WINDOW — that it saw the new generation READY in
	// the arena and ran a real GC pass against it before the reload returned.
	// A reaper that never got there would let this test pass with nothing to
	// suppress, which is the failure mode this counter exists to rule out.
	var gcPassesAtTheWindow atomic.Int64

	const rounds = 20
	swapped := 0
	for round := range rounds {
		reapAddModule(t, dumpDir, round)

		sigAfter, err := GenSig(dumpDir)
		if err != nil {
			t.Fatalf("round %d: GenSig: %v", round, err)
		}
		keep := gensig // a co-located process that has not noticed the new dump

		// The competing reaper watches for the new generation to become READY and
		// reaps everything that is not ITS current generation the instant it
		// appears — precisely the window the reader claim used to be published after.
		stop := make(chan struct{})
		done := make(chan struct{})
		reaped := make(chan []string, 64)
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if GenerationReady(dumpDir, cacheDir, sigAfter) {
					// The reload may have returned while READY was being looked for: a
					// pass that starts after the stop signal is outside the window and
					// proves nothing. A pass started before it counts, however late it ends.
					select {
					case <-stop:
						return
					default:
					}
					removed, gcErr := GCGenerations(dumpDir, cacheDir, keep)
					if gcErr != nil {
						continue
					}
					gcPassesAtTheWindow.Add(1)
					if len(removed) > 0 {
						select {
						case reaped <- removed:
						default:
						}
					}
				}
			}
		}()

		rep, reloadErr := idx.Reload()
		close(stop)
		// The reaper may be inside a GC pass. Wait for it: what that pass reaps belongs
		// to this round, and a pass still running after the last round works in the
		// cache directory while the cleanup is removing it.
		<-done

		var allReaped []string
		for drained := false; !drained; {
			select {
			case r := <-reaped:
				allReaped = append(allReaped, r...)
			default:
				drained = true
			}
		}

		if reloadErr != nil {
			// Refused. The PREVIOUS generation must still be serving.
			if serr := reapSearchWorks(t, idx); serr != nil {
				t.Fatalf("round %d: reload refused (%v) but the previous index stopped serving: %v",
					round, reloadErr, serr)
			}
			t.Logf("round %d: reload refused: %v (reaped=%v)", round, reloadErr, allReaped)
			continue
		}
		if !rep.Changed {
			t.Fatalf("round %d: reload reported no change after a module was added", round)
		}
		if !GenerationReady(dumpDir, cacheDir, rep.SigAfter) {
			t.Fatalf("round %d: REAP OF A LIVE GENERATION: reload reported success for %s but its READY marker "+
				"is gone from disk (reaped=%v)", round, rep.SigAfter, allReaped)
		}
		if serr := reapSearchWorks(t, idx); serr != nil {
			t.Fatalf("round %d: REAP OF A LIVE GENERATION: reload reported success for %s but the index no "+
				"longer answers: %v (reaped=%v)", round, rep.SigAfter, serr, allReaped)
		}
		gensig = rep.SigAfter
		swapped++
	}
	if passes := gcPassesAtTheWindow.Load(); passes == 0 {
		t.Fatalf("POSITIVE CONTROL DID NOT FIRE: the competing reaper never saw the new generation READY in "+
			"the arena, so it never ran a GC pass against it and the %d successful reloads below prove "+
			"nothing about the race", swapped)
	} else {
		t.Logf("the competing reaper ran %d GC passes against the newly published generation", passes)
	}
	if swapped != rounds {
		t.Fatalf("only %d of %d reloads got through under a concurrent reaper; the new generation must be "+
			"published ALREADY claimed, so a reaper never has a window to take it in", swapped, rounds)
	}
}

func TestGenerationCleanupKeepsClaimedSuccessor(t *testing.T) {
	for _, stage := range []string{"gc", "orphan", "force"} {
		t.Run(stage, func(t *testing.T) {
			dir, cacheDir := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\n// CacheRaceMarker\nКонецПроцедуры\n")
			sig := mustGenSig(t, dir)
			if err := BuildGeneration(dir, cacheDir, sig); err != nil {
				t.Fatal(err)
			}
			genDir := serveClaimGenDir(t, dir, cacheDir, sig)
			cpath := filepath.Dir(filepath.Dir(genDir))
			marker := filepath.Join(genDir, "old-cache")
			if err := os.WriteFile(marker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if stage == "orphan" {
				if err := os.Remove(readySentinelPath(genDir)); err != nil {
					t.Fatal(err)
				}
				ageDirTree(t, genDir, time.Now().Add(-2*buildDirStaleAfter))
			}
			reached, resume := make(chan struct{}), make(chan struct{})
			originalDecision, originalMove := beforeGenerationDecision, moveGenerationForRemoval
			defer func() {
				beforeGenerationDecision, moveGenerationForRemoval = originalDecision, originalMove
			}()
			beforeGenerationDecision = func(op, path string) {
				if op == stage && path == genDir {
					close(reached)
					<-resume
				}
			}
			movedSuccessor := make(chan struct{}, 1)
			moveGenerationForRemoval = func(from, to string, retry bool) (bool, error) {
				moved, err := originalMove(from, to, retry)
				if stage == "gc" && from == genDir && !retry && moved {
					if live, err := generationHasLiveReader(to); err == nil && live {
						movedSuccessor <- struct{}{}
					}
				}
				return moved, err
			}
			gc := func() error {
				_, err := GCGenerations(dir, cacheDir, "other")
				return err
			}
			if stage == "orphan" {
				gc = func() error {
					_, err := ReapStaleBuildDirs(dir, cacheDir)
					return err
				}
			}
			opts := IndexOptions{}
			input, err := opts.observeGeneration(dir)
			if err != nil {
				t.Fatal(err)
			}
			build := func() (*readerRegistration, error) {
				return opts.forceRebuildGeneration(dir, cpath, input, withClaim)
			}
			type result struct {
				reg *readerRegistration
				err error
			}
			done := make(chan result, 1)
			go func() {
				if stage == "force" {
					reg, err := build()
					done <- result{reg, err}
					return
				}
				done <- result{err: gc()}
			}()
			select {
			case <-reached:
			case r := <-done:
				r.reg.Close()
				t.Fatalf("operation missed the intended decision: %v", r.err)
			}
			var reg *readerRegistration
			if stage == "force" {
				err = gc()
			} else {
				reg, err = build()
			}
			var before error
			if reg != nil && err == nil {
				before = checkServeClaimEntry(reg, genDir)
				if before == nil {
					before = searchGenerationRaceFixture(dir, cacheDir, sig)
				}
			}
			close(resume)
			r := <-done
			if stage == "force" {
				reg = r.reg
			}
			defer reg.Close()
			if err != nil || r.err != nil || before != nil {
				t.Fatalf("concurrent operations: foreground=%v background=%v claim before cleanup=%v", err, r.err, before)
			}
			select {
			case <-movedSuccessor:
				t.Fatal("GC temporarily removed the claimed successor")
			default:
			}
			if !GenerationReady(dir, cacheDir, sig) {
				t.Fatal("successful rebuild has no READY")
			}
			if err := checkServeClaimEntry(reg, genDir); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("old generation survived: %v", err)
			}
			if err := searchGenerationRaceFixture(dir, cacheDir, sig); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func searchGenerationRaceFixture(dir, cacheDir, sig string) error {
	idx, err := OpenGenerationReadOnly(dir, cacheDir, sig)
	if err != nil {
		return err
	}
	defer idx.Close()
	<-idx.Done()
	results, total, err := idx.Search(SearchParams{Query: "CacheRaceMarker", Mode: SearchModeSmart, Limit: 10})
	if err != nil || total != 1 || len(results) != 1 {
		return fmt.Errorf("search on the successor: %d/%d: %v", len(results), total, err)
	}
	return nil
}

func TestGenerationArenaAcrossProcesses(t *testing.T) {
	if gensDir := os.Getenv("MCP_TEST_GENERATION_ARENA"); gensDir != "" {
		lock, err := lockGenerationArena(t.Context(), gensDir, &generationWait{})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("generation-lock-held")
		_, readErr := io.Copy(io.Discard, os.Stdin)
		if err := errors.Join(readErr, lock.Close()); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, mode := range []os.FileMode{0o644, 0o444} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			if mode == 0o444 && runtime.GOOS == "windows" {
				t.Skip("Unix read-only lock descriptor")
			}
			dir, cacheDir := t.TempDir(), t.TempDir()
			mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\nКонецПроцедуры\n")
			sig := mustGenSig(t, dir)
			if err := BuildGeneration(dir, cacheDir, sig); err != nil {
				t.Fatal(err)
			}
			gensDir := filepath.Dir(serveClaimGenDir(t, dir, cacheDir, sig))
			lockPath := filepath.Join(gensDir, generationLockName)
			if mode == 0o444 {
				if err := os.Chmod(lockPath, mode); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(lockPath, 0o644)
				f, err := os.OpenFile(lockPath, os.O_WRONLY, 0)
				if err == nil {
					f.Close()
					t.Skip("user can open the 0444 lock for writing")
				}
				if !errors.Is(err, os.ErrPermission) {
					t.Fatal(err)
				}
			}
			before, err := generationFileInfo(lockPath)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGenerationArenaAcrossProcesses$")
			cmd.Env = append(os.Environ(), "MCP_TEST_GENERATION_ARENA="+gensDir)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					stdin.Close()
					_ = cmd.Wait()
				}
			}()
			output := bufio.NewScanner(out)
			if !output.Scan() || output.Text() != "generation-lock-held" {
				t.Fatalf("child did not acquire the generations lock: %q, %v", output.Text(), output.Err())
			}
			removed, err := GCGenerations(dir, cacheDir, "other")
			if err != nil || len(removed) != 0 || !GenerationReady(dir, cacheDir, sig) {
				t.Fatalf("GC while another process owns the lock: %v, %v", removed, err)
			}
			_ = stdin.Close()
			for output.Scan() {
				t.Log(output.Text())
			}
			err = cmd.Wait()
			waited = true
			if err != nil {
				t.Fatal(err)
			}
			removed, err = GCGenerations(dir, cacheDir, "other")
			if err != nil || len(removed) != 1 || removed[0] != sig || GenerationReady(dir, cacheDir, sig) {
				t.Fatalf("GC after the other process releases the lock: %v, %v", removed, err)
			}
			after, err := generationFileInfo(lockPath)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("the generations lock was replaced: %v", err)
			}
		})
	}
}

func generationFileInfo(path string) (os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	return info, errors.Join(err, file.Close())
}

func TestGenerationStartupWaitsForCurrentOrphan(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\n// CacheRaceMarker\nКонецПроцедуры\n")
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	genDir := serveClaimGenDir(t, dir, cacheDir, sig)
	if err := os.Remove(readySentinelPath(genDir)); err != nil {
		t.Fatal(err)
	}
	ageDirTree(t, genDir, time.Now().Add(-2*buildDirStaleAfter))
	lock, err := lockGenerationArena(t.Context(), filepath.Dir(genDir), &generationWait{})
	if err != nil {
		t.Fatal(err)
	}
	var release sync.Once
	defer release.Do(func() { _ = lock.Close() })
	reached := make(chan struct{})
	var reachedOnce sync.Once
	original := beforeGenerationDecision
	beforeGenerationDecision = func(stage, path string) {
		if stage == "orphan-busy" && path == genDir {
			reachedOnce.Do(func() { close(reached) })
		}
	}
	defer func() { beforeGenerationDecision = original }()
	idx := (IndexOptions{}).openServeIndex(t.Context(), dir, cacheDir, false, nil, serveSource)
	defer idx.Close()
	select {
	case <-reached:
	case <-idx.Done():
		t.Fatalf("opening did not wait for the current orphan: %v", idx.BuildError())
	}
	release.Do(func() { _ = lock.Close() })
	<-idx.Done()
	if err := idx.BuildError(); err != nil || !idx.Ready() || !GenerationReady(dir, cacheDir, sig) {
		t.Fatalf("opening after releasing the arena: %v", err)
	}
	if err := checkServeClaimEntry(lostClaimCurrent(idx), genDir); err != nil {
		t.Fatal(err)
	}
	results, total, err := idx.Search(SearchParams{Query: "CacheRaceMarker", Mode: SearchModeSmart, Limit: 10})
	if err != nil || total != 1 || len(results) != 1 {
		t.Fatalf("search on the successor: %d/%d: %v", len(results), total, err)
	}
}

func TestGenerationArenaRestoresLateReaderBeforeReplacement(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\n// CacheRaceMarker\nКонецПроцедуры\n")
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	genDir := serveClaimGenDir(t, dir, cacheDir, sig)
	marker := filepath.Join(genDir, "old-cache")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	moved, restore, busy := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var late *readerRegistration
	origMove, origDecision := moveGenerationForRemoval, beforeGenerationDecision
	defer func() {
		moveGenerationForRemoval, beforeGenerationDecision = origMove, origDecision
		late.Close()
	}()
	moveGenerationForRemoval = func(from, to string, retry bool) (bool, error) {
		if from != genDir || retry {
			return origMove(from, to, retry)
		}
		var err error
		late, err = registerReader(genDir)
		if err != nil {
			return false, err
		}
		ok, err := origMove(from, to, retry)
		if err == nil && ok {
			close(moved)
			<-restore
		}
		return ok, err
	}
	var busyOnce sync.Once
	beforeGenerationDecision = func(stage, _ string) {
		if stage == "lock-busy" {
			busyOnce.Do(func() { close(busy) })
		}
	}
	type reapResult struct {
		err   error
		names []string
	}
	reaped := make(chan reapResult, 1)
	go func() {
		names, err := GCGenerations(dir, cacheDir, "other")
		reaped <- reapResult{err, names}
	}()
	select {
	case <-moved:
	case result := <-reaped:
		t.Fatalf("GC did not reach the late reader restore: %v, %v", result.names, result.err)
	}
	type buildResult struct {
		gen *ServeGeneration
		err error
	}
	built := make(chan buildResult, 1)
	go func() {
		gen, err := PrepareServeGeneration(t.Context(), dir, cacheDir, true)
		built <- buildResult{gen, err}
	}()
	select {
	case result := <-built:
		close(restore)
		<-reaped
		result.gen.Release()
		t.Fatalf("attempt completed before the rollback: %v", result.err)
	case <-busy:
		close(restore)
	}
	result := <-reaped
	next := <-built
	defer next.gen.Release()
	if result.err != nil || len(result.names) != 0 || next.err != nil || next.gen.cacheUse != CacheKept {
		t.Fatalf("late claim rollback: GC %v, %v, reindex %v", result.names, result.err, next.err)
	}
	if err := checkServeClaimEntry(late, genDir); err != nil {
		t.Fatal(err)
	}
	if err := checkServeClaimEntry(next.gen.claim(), genDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("original generation was not restored: %v", err)
	}
	if err := searchGenerationRaceFixture(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
}

func TestGenerationCurrentOrphanWaitBudgetStartsAtFirstConflict(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\n// CacheRaceMarker\nКонецПроцедуры\n")
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	genDir := serveClaimGenDir(t, dir, cacheDir, sig)
	if err := os.Remove(readySentinelPath(genDir)); err != nil {
		t.Fatal(err)
	}
	ageDirTree(t, genDir, time.Now().Add(-2*buildDirStaleAfter))
	synctest.Test(t, func(t *testing.T) {
		lock, err := lockGenerationArena(t.Context(), filepath.Dir(genDir), &generationWait{})
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		didConflict := false
		original := beforeGenerationDecision
		defer func() { beforeGenerationDecision = original }()
		beforeGenerationDecision = func(stage, path string) {
			if stage == "orphan-busy" && path == genDir && !didConflict {
				didConflict = true
				_ = lock.Close()
				time.Sleep(generationWaitLimit)
			}
		}
		// synctest uses a fixed wall clock. Supply a cutoff relative to the real
		// fixture's already-aged filesystem timestamps.
		cutoff := time.Unix(1<<32, 0)
		claimed, err := reserveOrphanGeneration(t.Context(), genDir, true, cutoff)
		if !didConflict || claimed != "" || !errors.Is(err, errGenerationWait) {
			t.Fatalf("first collision did not start the budget: conflict=%t reserve=%q error=%v", didConflict, claimed, err)
		}
		if _, err := os.Stat(genDir); err != nil {
			t.Fatalf("old orphan was removed after the budget: %v", err)
		}
	})
}

func TestGenerationAbandonedReserveCleanupChecksShapeAndIdentity(t *testing.T) {
	dir, cacheDir := t.TempDir(), t.TempDir()
	mkBSLFile(t, dir, "Catalogs/Probe/Ext/ObjectModule.bsl", "Процедура Проба()\nКонецПроцедуры\n")
	sig := mustGenSig(t, dir)
	if err := BuildGeneration(dir, cacheDir, sig); err != nil {
		t.Fatal(err)
	}
	genDir := serveClaimGenDir(t, dir, cacheDir, sig)
	gensDir := filepath.Dir(genDir)
	changed := removalReservePath(gensDir, sig)
	if err := os.Rename(genDir, changed); err != nil {
		t.Fatal(err)
	}
	bogus := filepath.Join(gensDir, generationReservePrefix+sig+"-other-1234")
	unclear := removalReservePath(gensDir, sig)
	// The name ends with the time, and the Windows clock may not have ticked yet.
	for unclear == changed {
		unclear = removalReservePath(gensDir, sig)
	}
	for _, path := range []string{bogus, unclear} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(unclear, readersDirName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{bogus, unclear, changed} {
		ageDirTree(t, path, time.Now().Add(-2*buildDirStaleAfter))
	}
	prior := filepath.Join(t.TempDir(), "observed-reserve")
	original := beforeGenerationDecision
	defer func() { beforeGenerationDecision = original }()
	called := false
	beforeGenerationDecision = func(stage, path string) {
		if stage != "abandoned-reserve" || path != changed {
			return
		}
		called = true
		if err := os.Rename(changed, prior); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(changed, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := ReapStaleBuildDirs(dir, cacheDir)
	if !called || len(removed) != 0 || err != nil {
		t.Fatalf("reap with unresolved reserves: replacement observed=%t removed=%v error=%v", called, removed, err)
	}
	for _, path := range []string{bogus, unclear, changed, prior} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("unverified reserve or preserved original removed: %v", err)
		}
	}
}
