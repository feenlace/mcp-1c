package installer

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/internal/profile"
)

// The test binary also acts as DESIGNER. The fake keeps distinct editor and
// applied copies so an Apply can only use the contents from its preceding Load.

// fakeDesignerDirEnv names the directory the fake DESIGNER reads its mode from
// and writes its record of the run into. Install passes the platform path
// through to exec.Command without touching the environment, so the child
// inherits this variable and recognises itself.
const fakeDesignerDirEnv = "MCP_1C_FAKE_DESIGNER_DIR"

// The modes the fake DESIGNER understands, written into <dir>/mode.
const (
	// fakeModeOK accepts everything.
	fakeModeOK = "ok"
	// fakeModeRunModeMismatch refuses /UpdateDBCfg while the loaded
	// configuration still carries <DefaultRunMode>, and accepts it once the
	// property is gone. This is the customer's base.
	fakeModeRunModeMismatch = "runmode"
	// fakeModeRunModeAlways refuses /UpdateDBCfg unconditionally with the same
	// text, so the retry runs and still cannot save the install.
	fakeModeRunModeAlways = "runmode-always"
	// fakeModeLoadFails refuses /LoadConfigFromFiles, so nothing ever reaches
	// the apply leg.
	fakeModeLoadFails = "loadfail"
	// fakeModeInheritedOverride refuses /UpdateDBCfg while the loaded
	// configuration still carries the properties an old compat mode rejects,
	// and accepts it once they are gone. This drives the OTHER branch of the
	// apply-leg switch, so both branches are exercised end to end and not only
	// through their predicates.
	fakeModeInheritedOverride = "inherited-override"
	// fakeModeInheritedAlways refuses /UpdateDBCfg unconditionally with the
	// inherited-override text, so that branch's retry runs and still fails.
	fakeModeInheritedAlways = "inherited-always"
	// fakeModeCompatNotFound is the base whose compat mode forbids extensions
	// outright. /LoadConfigFromFiles CLAIMS success and the extension is
	// silently rejected, so /UpdateDBCfg reports it missing. Nothing is loaded.
	fakeModeCompatNotFound = "notfound"
	// fakeModeUnrelatedApplyFailure refuses /UpdateDBCfg with a failure that
	// matches no retry predicate, which is the ordinary way to reach the
	// default branch of the apply-leg switch.
	fakeModeUnrelatedApplyFailure = "unrelated"
	// fakeModeExistsThenRunModeAlways makes the FIRST load report that the
	// extension already exists, so Install deletes the old one and reloads, and
	// then refuses every apply. This is the run in which the note used to
	// promise a previous version four lines after we printed that we deleted it.
	fakeModeExistsThenRunModeAlways = "exists-runmode-always"
	// fakeModeBothPredicates emits a log carrying BOTH retry texts at once,
	// which a real /Out can do because it accumulates every message of a run.
	// Only the wide strip clears the refusal, so the order of the two cases in
	// the apply-leg switch decides whether the install is recovered.
	fakeModeBothPredicates = "both-predicates"
)

// alreadyExistsLog is the load refusal that makes Install delete the installed
// extension and load again.
const alreadyExistsLog = "Ошибка: Уже существует расширение конфигурации MCP_HTTPService"

// compatNotFoundLog is what a base whose compat mode forbids extensions reports
// from /UpdateDBCfg. classifyDesignerError recognises this text.
const compatNotFoundLog = "Не найдено: расширение конфигурации с указанным именем не найдено: " + extensionName

// unrelatedApplyLog is an apply failure no retry predicate matches.
const unrelatedApplyLog = "Ошибка: Неверный пароль базы данных"

// inheritedOverrideLog is the refusal old configurations give to an extension
// that overrides inherited properties of the base configuration.
const inheritedOverrideLog = "Ошибка: переопределение свойств заимствованных объектов не поддерживается"

// loadFailureLog is a plausible unrelated load failure, used to show that the
// apply-leg advice does NOT appear when nothing was loaded.
const loadFailureLog = "Ошибка загрузки конфигурации из файлов"

// Names of the files the fake keeps inside its directory.
const (
	fakeModeFile     = "mode"
	fakeCallsFile    = "calls.log"
	fakeInfobaseFile = "infobase.xml"
)

const fakeProtectedServer = "Test_Server:25441/Учебная База"
const fakeProtectedUser = "Учебный оператор"
const fakeProtectedPassword = " учебный пароль ! "
const fakeDirectServerEnv = "MCP_1C_FAKE_DIRECT_SERVER_ACTOR"
const fakeDirectServerAddressEnv = "MCP_1C_FAKE_DIRECT_SERVER_ADDRESS"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeDesignerDirEnv); dir != "" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "DESIGNER":
			os.Exit(serveFakeDesigner(dir, os.Args[1:], false))
		case "/@":
			if os.Getenv(fakeDirectServerEnv) != "" {
				os.Exit(2)
			}
			if len(os.Args) != 3 || os.Args[2] != "/dev/fd/3" {
				os.Exit(2)
			}
			args := readFakeProtectedArgs()
			if len(args) == 0 || args[0] != "DESIGNER" || fakeArg(args, "/S") != fakeProtectedServer ||
				fakeArg(args, "/N") != fakeProtectedUser || fakeArg(args, "/P") != fakeProtectedPassword {
				os.Exit(2)
			}
			for _, required := range []string{"/WA-", "/DisableStartupDialogs", "/DisableStartupMessages"} {
				if !slices.Contains(args, required) {
					os.Exit(2)
				}
			}
			if slices.Contains(args, "/F") {
				os.Exit(2)
			}
			os.Exit(serveFakeDesigner(dir, args, true))
		}
	}
	os.Exit(m.Run())
}

func readFakeProtectedArgs() []string {
	file := os.NewFile(3, "arguments")
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || !strings.HasSuffix(string(data), "\n") {
		return nil
	}
	var args []string
	// The independently checked encoder always surrounds complete operands with quotes.
	for i, token := range strings.Split(string(data), `"`) {
		if i%2 == 0 {
			args = append(args, strings.Fields(token)...)
		} else {
			args = append(args, token)
		}
	}
	return args
}

// designerCall is one invocation of the fake, as recorded in calls.log.
type designerCall struct {
	op   string   // "/LoadConfigFromFiles", "/UpdateDBCfg", "/ManageCfgExtensions" or "other"
	args []string // the full argument list DESIGNER was called with
}

// serveFakeDesigner answers a single DESIGNER invocation and returns the exit
// code the platform would return.
func serveFakeDesigner(dir string, args []string, protected bool) int {
	op, extDir, outPath := classifyDesignerCall(args)

	if actor := os.Getenv(fakeDirectServerEnv); actor != "" {
		expected := []string{"DESIGNER", "/S", os.Getenv(fakeDirectServerAddressEnv)}
		if actor != "anonymous" {
			expected = append(expected, "/N", fakeProtectedUser)
		}
		if actor == "password" {
			expected = append(expected, "/P", fakeProtectedPassword)
		}
		expected = append(expected, "/WA-", "/DisableStartupDialogs", "/DisableStartupMessages")
		if !slices.Equal(args[:min(len(args), len(expected))], expected) {
			return 2
		}
		root, err := profile.Directory(false)
		if err != nil {
			return 2
		}
		for _, path := range []string{outPath, fakeArg(args, "/DumpResult"), extDir,
			fakeArg(args, "/DumpCfg"), fakeArg(args, "/DumpDBCfg"), fakeArg(args, "/DumpConfigToFiles")} {
			if path == "" {
				continue
			}
			rel, err := filepath.Rel(root, path)
			if err != nil || rel == "." || !filepath.IsLocal(rel) {
				return 2
			}
		}
		recordFakeCall(dir, op, []string{"direct-target-actor-and-paths-match"})
	} else if protected {
		recordFakeCall(dir, op, []string{"protected-target-and-actor-match"})
	} else {
		recordFakeCall(dir, op, args)
	}

	mode := readFakeFile(dir, fakeModeFile)
	if mode == "" {
		mode = fakeModeOK
	}
	infobase := filepath.Join(dir, fakeInfobaseFile)

	if rc, handled := serveFakeReadback(dir, mode, op, args); handled {
		return rc
	}
	rc := fakeMutation(dir, mode, op, extDir, outPath, infobase, args)
	if result := fakeArg(args, "/DumpResult"); result != "" && (mode != "unknown-apply-result" || op != "/UpdateDBCfg") {
		value := rc
		if op == "/UpdateDBCfg" && mode == "runmode-contradicted-result" && rc == 101 {
			value = 1
		}
		writeFakeReceipt(result, strconv.Itoa(value))
	}
	return rc
}

func fakeMutation(dir, mode, op, extDir, outPath, infobase string, args []string) int {
	switch op {
	case "/LoadConfigFromFiles":
		if mode == "compat-error" {
			writeFakeLog(outPath, "Режим совместимости расширения не поддерживается")
			return 1
		}
		if mode == fakeModeCompatNotFound && fakeArg(args, "/DumpResult") != "" {
			writeFakeReceipt(outPath, "")
			return 0
		}
		if mode == "held-load" {
			holdFakeLoad(dir)
		}
		if mode == fakeModeLoadFails {
			writeFakeLog(outPath, loadFailureLog)
			return 1
		}
		attempt := countFakeCalls(dir, "/LoadConfigFromFiles")
		// The first load of this mode reports the extension as already
		// installed, which sends Install through the delete and reload.
		if mode == fakeModeExistsThenRunModeAlways && attempt == 1 {
			writeFakeLog(outPath, alreadyExistsLog)
			return 1
		}
		cfg, err := os.ReadFile(filepath.Join(extDir, "Configuration.xml"))
		if err != nil {
			writeFakeLog(outPath, "Не найдено: "+err.Error())
			return 1
		}
		// Snapshot what this load was handed, then let it become the state the
		// apply leg will read.
		snapshots, _ := filepath.Glob(filepath.Join(dir, "loaded-*.xml"))
		if err := os.WriteFile(filepath.Join(dir,
			fmt.Sprintf("loaded-%d.xml", len(snapshots)+1)), cfg, 0o644); err != nil {
			writeFakeLog(outPath, err.Error())
			return 1
		}
		if err := os.WriteFile(infobase, cfg, 0o644); err != nil {
			writeFakeLog(outPath, err.Error())
			return 1
		}
		if mode == "late-collision" {
			writeFakeReceipt(filepath.Join(dir, "applied.xml"), "late foreign state")
		}
		writeFakeLog(outPath, "Загрузка конфигурации из файлов завершена")
		return 0

	case "/UpdateDBCfg":
		loaded, err := os.ReadFile(infobase)
		if err != nil {
			// Nothing was ever loaded: the platform reports the extension as
			// missing, which is the shape classifyDesignerError already knows.
			writeFakeLog(outPath, "Не найдено: расширение конфигурации с указанным именем не найдено: "+extensionName)
			return 1
		}
		switch mode {
		case fakeModeRunModeAlways, fakeModeExistsThenRunModeAlways:
			writeFakeLog(outPath, runModeMismatchLog)
			return 101
		case fakeModeInheritedAlways:
			writeFakeLog(outPath, inheritedOverrideLog)
			return 101
		case fakeModeCompatNotFound:
			writeFakeLog(outPath, compatNotFoundLog)
			return 1
		case fakeModeUnrelatedApplyFailure:
			writeFakeLog(outPath, unrelatedApplyLog)
			return 1
		case fakeModeRunModeMismatch, "hold-after-apply", "runmode-cfe-drift", "runmode-editor-changed", "runmode-contradicted-result":
			if strings.Contains(string(loaded), "<DefaultRunMode>") {
				if mode == "runmode-editor-changed" {
					_ = os.WriteFile(infobase, append(loaded, []byte(" foreign editor change")...), 0600)
				}
				writeFakeLog(outPath, runModeMismatchLog)
				return 101
			}
		case fakeModeInheritedOverride:
			// ScriptVariant is one of the twelve stripInheritedProperties takes
			// and one defaultRunModeRe does not, so only the wide strip clears
			// this refusal.
			if strings.Contains(string(loaded), "<ScriptVariant>") {
				writeFakeLog(outPath, inheritedOverrideLog)
				return 101
			}
		case fakeModeBothPredicates:
			// One /Out carrying both refusals. Only the wide strip clears it,
			// so recovering the install depends on which case is tried first.
			if strings.Contains(string(loaded), "<ScriptVariant>") {
				writeFakeLog(outPath, inheritedOverrideLog+"\n"+runModeMismatchLog)
				return 101
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "applied.xml"), loaded, 0600); err != nil {
			return 1
		}
		writeFakeLog(outPath, "Обновление конфигурации базы данных завершено")
		return 0
	}

	writeFakeLog(outPath, "OK")
	return 0
}

// classifyDesignerCall reads the operation, the source directory of a load and
// the /Out log path back out of the argument list Install built.
func classifyDesignerCall(args []string) (op, extDir, outPath string) {
	op = "other"
	for i, a := range args {
		switch a {
		case "/LoadConfigFromFiles":
			op = a
			if i+1 < len(args) {
				extDir = args[i+1]
			}
		case "/UpdateDBCfg", "/ManageCfgExtensions", "/DumpDBCfgList", "/DumpCfg", "/DumpDBCfg", "/DumpConfigToFiles":
			op = a
		case "/Out":
			if i+1 < len(args) {
				outPath = args[i+1]
			}
		}
	}
	return op, extDir, outPath
}

func recordFakeCall(dir, op string, args []string) {
	f, err := os.OpenFile(filepath.Join(dir, fakeCallsFile),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\n", op, strings.Join(args, "\t"))
}

// countFakeCalls returns how many invocations of the given operation have been
// recorded so far, including the one being served.
func countFakeCalls(dir, op string) int {
	raw, err := os.ReadFile(filepath.Join(dir, fakeCallsFile))
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, op+"\t") {
			n++
		}
	}
	return n
}

func readFakeFileExists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func readFakeFile(dir, name string) string {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// writeFakeLog writes the DESIGNER log the way the platform does: to the path
// given after /Out. Install reads the process exit code together with this file.
func writeFakeLog(outPath, text string) {
	if outPath == "" {
		return
	}
	os.WriteFile(outPath, []byte(text+"\n"), 0o644) //nolint:errcheck // best effort, mirrors DESIGNER
}

// newFakeDesigner prepares a directory for the fake, points the environment at
// it and returns the directory. The platform path callers should pass to Install
// is the test binary itself.
func newFakeDesigner(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fakeModeFile), []byte(mode), 0o644); err != nil {
		t.Fatalf("write fake mode: %v", err)
	}
	t.Setenv(fakeDesignerDirEnv, dir)
	// Each fake DESIGNER call re-executes the test binary. Skip the race runtime's
	// per-process exit sleep so multi-stage scenarios can reach their synchronization points.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	t.Setenv("HOME", filepath.Join(dir, "test-profile"))
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "test-profile"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "test-profile"))
	return dir
}

// fakePlatformExe returns the path Install should be given as the platform
// binary: this very test binary, which TestMain turns into the fake DESIGNER.
func fakePlatformExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate the test binary to use as the fake platform: %v", err)
	}
	return exe
}

// fakeCalls reads back the invocations the fake recorded, in order.
func fakeCalls(t *testing.T, dir string) []designerCall {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, fakeCallsFile))
	if err != nil {
		return nil
	}
	var calls []designerCall
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		calls = append(calls, designerCall{op: fields[0], args: fields[1:]})
	}
	return calls
}

// callOps reduces the recorded calls to the sequence of operations.
func callOps(calls []designerCall) []string {
	ops := make([]string, 0, len(calls))
	for _, c := range calls {
		ops = append(ops, c.op)
	}
	return ops
}

// captureStdout runs fn with os.Stdout replaced by a pipe and returns
// everything fn printed. Install reports progress and its notes with fmt.Println,
// so this is the only place those lines can be read back.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	saved := os.Stdout
	os.Stdout = w

	done := make(chan string, 1)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, readErr := r.Read(buf)
			if n > 0 {
				sb.Write(buf[:n])
			}
			if readErr != nil {
				break
			}
		}
		done <- sb.String()
	}()

	func() {
		defer func() {
			os.Stdout = saved
			w.Close()
		}()
		fn()
	}()

	out := <-done
	r.Close()
	return out
}

// lastLoadedConfiguration returns what the FINAL /LoadConfigFromFiles of the run
// was handed, which is what the platform ends up applying. Everything the
// customer is told about access has to agree with this file and with nothing
// else.
func lastLoadedConfiguration(t *testing.T, dir string) string {
	t.Helper()
	snapshots, err := filepath.Glob(filepath.Join(dir, "loaded-*.xml"))
	if err != nil || len(snapshots) == 0 {
		t.Fatalf("the run left no load snapshot, so there is nothing to compare the note against")
	}
	return loadedConfiguration(t, dir, len(snapshots))
}

// loadedConfiguration returns the Configuration.xml the n-th (1-based)
// /LoadConfigFromFiles call was handed.
func loadedConfiguration(t *testing.T, dir string, n int) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("loaded-%d.xml", n)))
	if err != nil {
		t.Fatalf("load #%d left no snapshot: %v", n, err)
	}
	return string(data)
}
