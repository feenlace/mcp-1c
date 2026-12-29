package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// exit_path_delivery_test.go covers the two exits that were still writing to
// os.Stderr AFTER the pipe-mode redirect has replaced it.
//
// startup_refusal_delivery_test.go fixed the credential refusal and explains the
// mechanism: from the redirect onward os.Stderr is the log file, or os.DevNull
// when no log could be opened, so fmt.Fprintf(os.Stderr, ...) followed by
// os.Exit(1) leaves the person who launched the server with an exit code and
// nothing to read. reportStartupFailure exists to deliver on both channels.
//
// The two survivors were the dump-open failure and the serve failure. Their
// reachability is NOT the same and the difference is recorded here, because a
// test that pretends to exercise an unreachable branch is worse than no test.

// runChildWithStdin launches the real main in a child process, feeding it stdin,
// and returns the two descriptors separately. Separately is load-bearing: a
// merged capture cannot see a fix that moved the message onto fd 1, where the
// JSON-RPC stream lives.
//
// It reuses TestStartupRefusalHelperProcess as the child entry point. That
// helper ends in an explicit os.Exit(0) when main returns, which is what keeps
// go test's own "PASS" off fd 1 and keeps the stdout assertions falsifiable.
func runChildWithStdin(t *testing.T, stdin []byte, args ...string) refusalRun {
	t.Helper()
	return runChildWithInput(t, bytes.NewReader(stdin), args...)
}

func runChildWithInput(t *testing.T, stdin io.Reader, args ...string) refusalRun {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStartupRefusalHelperProcess$", "-test.timeout=120s")
	cmd.Env = append(os.Environ(),
		refusalHelperEnv+"=1",
		"MCP_1C_REFUSAL_ARGS="+strings.Join(args, "\n"),
		"MCP_1C_CACHE_DIR=",
		"MCP_1C_NO_TTY=",
	)
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("launching the child: %v", err)
	}
	return refusalRun{exit: code, stdout: out.Bytes(), stderr: errb.Bytes()}
}

// assertStdoutIsProtocolOnly checks the property fd 1 actually has to hold: it
// carries the JSON-RPC stream, so every line on it must be a protocol frame and
// no line may be prose.
//
// Asserting instead that fd 1 is EMPTY looks stricter and is wrong. A server
// that lives long enough emits notifications/tools/list_changed and
// notifications/prompts/list_changed unprompted, which are valid frames; an
// emptiness check passes today only because these children reach EOF first, and
// would fail spuriously the day one of them is scheduled a little differently.
// A test that fails for a correct reason is as expensive as one that passes for
// a wrong one.
//
// Valid JSON is not enough either. Each line is decoded with the SDK's own
// JSON-RPC decoder, so a JSON log line is rejected, and only those two
// notifications are accepted: no child here receives a request, so any response
// answers one it never got.
func assertStdoutIsProtocolOnly(t *testing.T, stdout []byte) {
	t.Helper()
	assertStdioFrames(t, stdout, jsonrpc.ID{})
}

// A final initialize request can receive one normal reply before EOF is read.
func assertStdioFrames(t *testing.T, stdout []byte, initializeID jsonrpc.ID) {
	t.Helper()
	if len(stdout) != 0 && !bytes.HasSuffix(stdout, []byte("\n")) {
		t.Error("fd 1 ended with an unterminated JSON-RPC frame")
	}
	for _, line := range bytes.Split(bytes.TrimRight(stdout, "\n"), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		msg, err := jsonrpc.DecodeMessage(line)
		if err != nil {
			t.Errorf("fd 1 carries the JSON-RPC stream and received a line that is not a JSON-RPC "+
				"message (%v); such a line breaks the transport for every client that reads it: %q",
				err, line)
			continue
		}
		switch msg := msg.(type) {
		case *jsonrpc.Request:
			if msg.ID.IsValid() || !unpromptedNotifications[msg.Method] {
				t.Errorf("fd 1 received a message other than an expected notification: %q", line)
			}
		case *jsonrpc.Response:
			if !initializeID.IsValid() || msg.ID != initializeID || msg.Error != nil {
				t.Errorf("fd 1 received an unexpected response: %.200s", line)
				continue
			}
			initializeID = jsonrpc.ID{}
			var result mcp.InitializeResult
			if err := json.Unmarshal(msg.Result, &result); err != nil || result.ServerInfo == nil || result.ServerInfo.Name != "mcp-1c" {
				t.Errorf("fd 1 did not receive a valid initialize result: %.200s", line)
			}
		}
	}
}

// unpromptedNotifications are the frames a server whose stdin carries no request
// may still write: go-sdk sends list_changed for each feature kind registered
// while a session is connected, and mcp-1c registers tools and prompts.
var unpromptedNotifications = map[string]bool{
	"notifications/tools/list_changed":   true,
	"notifications/prompts/list_changed": true,
}

// malformedFrame is a byte sequence the JSON-RPC transport cannot decode. It is
// the input that makes s.Run return an error, which is how the serve-failure
// exit is reached. No network and no 1C involved.
var malformedFrame = []byte("this is not json\n")

// TestAssertStdoutHelperFiresOnProse is the control for the guard above. Every
// stdout assertion in this package routes through that helper, so if it could
// not fail, none of them would be evidence of anything. Valid JSON that is not
// one of the unprompted notifications must fail it too: a JSON log line, and a
// response, which answers a request these children never receive.
func TestAssertStdoutHelperFiresOnProse(t *testing.T) {
	rejected := map[string]string{
		"prose":              "mcp-1c error: boom\n",
		"JSON log":           `{"time":"2026-12-07T10:00:00Z","level":"INFO","msg":"index ready"}` + "\n",
		"error response":     `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"method not found"}}` + "\n",
		"parse error":        `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"parse error"}}` + "\n",
		"result response":    `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n",
		"call":               `{"jsonrpc":"2.0","id":1,"method":"notifications/tools/list_changed"}` + "\n",
		"other notification": `{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"x"}}` + "\n",
		"frame, then prose":  `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\nmcp-1c error: boom\n",
	}
	for name, out := range rejected {
		fake := &testing.T{}
		assertStdoutIsProtocolOnly(fake, []byte(out))
		if !fake.Failed() {
			t.Errorf("the stdout guard accepted %s, so it cannot fail on it: %q", name, out)
		}
	}
	// And it must NOT fire on what the server really writes, or it would reject
	// correct output and the assertions would be failing for the wrong reason.
	// These are the bytes of a run that wrote both notifications.
	clean := &testing.T{}
	assertStdoutIsProtocolOnly(clean, []byte(
		`{"jsonrpc":"2.0","method":"notifications/prompts/list_changed","params":{}}`+"\n"+
			`{"jsonrpc":"2.0","method":"notifications/tools/list_changed","params":{}}`+"\n"))
	assertStdoutIsProtocolOnly(clean, nil)
	if clean.Failed() {
		t.Error("the stdout guard rejected the list_changed frames the server emits unprompted, or an empty fd 1")
	}
}

const initializeBeforeEOF = `{"jsonrpc":"2.0","id":19,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"eof-check","version":"1"}}}` + "\n"

func TestServeInitializeBeforeEOF(t *testing.T) {
	initializeID, _ := jsonrpc.MakeID(float64(19))
	for _, dump := range []string{"no-dump", "good-dump", "missing-dump"} {
		t.Run(dump, func(t *testing.T) {
			root := t.TempDir()
			args := []string{"--project-root", root, "--cache-dir", filepath.Join(root, "cache")}
			switch dump {
			case "good-dump":
				args = append(args, "--dump", root)
			case "missing-dump":
				args = append(args, "--dump", filepath.Join(root, "missing"))
			}
			run := runChildWithStdin(t, []byte(initializeBeforeEOF), args...)
			if run.exit != 0 || len(run.stderr) != 0 {
				t.Errorf("initialize then EOF: exit=%d, fd2=%q; want exit 0 and zero bytes", run.exit, run.stderr)
			}
			assertStdioFrames(t, run.stdout, initializeID)
		})
	}
}

func TestStdioFrameLimitCountsJSONBytes(t *testing.T) {
	const prefix = "{\n  \"a\": [\"escaped \\\"[} "
	const suffix = "\"]\n}"
	const limit = 64
	frame := func(bytes int) string {
		return prefix + strings.Repeat("x", bytes-len(prefix)-len(suffix)) + suffix
	}
	exact, over := frame(limit), frame(limit+1)
	for _, sep := range []struct {
		name, bytes string
		split       bool
	}{
		{name: "first"},
		{name: "after LF", bytes: exact + "\n"},
		{name: "after split CRLF", bytes: exact + "\r\n", split: true},
	} {
		t.Run(sep.name, func(t *testing.T) {
			for _, data := range []struct {
				name, frame string
				wantErr     error
			}{
				{"exact", exact, nil},
				{"over", over, errStdioFrameTooLarge},
			} {
				t.Run(data.name, func(t *testing.T) {
					var reader io.Reader = strings.NewReader(sep.bytes + data.frame)
					if sep.split {
						reader = iotest.OneByteReader(reader)
					}
					capped := &stdioFrameLimit{ReadCloser: io.NopCloser(reader), limit: limit}
					got, err := io.ReadAll(capped)
					want := sep.bytes + data.frame[:limit]
					if string(got) != want || err != data.wantErr {
						t.Fatalf("read = %q, %v, want %q, %v", got, err, want, data.wantErr)
					}
					if data.wantErr != nil {
						if n, err := capped.Read(make([]byte, 1)); n != 0 || err != data.wantErr {
							t.Fatalf("read after refusal = %d, %v, want the same size error", n, err)
						}
					}
				})
			}
		})
	}
}

func TestIsStdioClientEOF(t *testing.T) {
	closing := &jsonrpc.Error{Code: -32004, Message: "server is closing"}
	ordinary := fmt.Errorf("%w: %v", closing, io.EOF)
	connectionClosing := &jsonrpc.Error{Code: -32004, Message: "connection is closing"}
	writer := &os.PathError{Op: "write", Path: "/dev/stdout", Err: os.ErrPermission}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"SDK refused to write after EOF", ordinary, true},
		{"SDK connection closed after EOF", fmt.Errorf("%w: %w", connectionClosing, io.EOF), true},
		{"SDK connection canceled", fmt.Errorf("%w: %w", connectionClosing, context.Canceled), false},
		{"SDK connection truncated frame", fmt.Errorf("%w: %w", connectionClosing, io.ErrUnexpectedEOF), false},
		{"SDK connection closing joined with EOF", errors.Join(connectionClosing, io.EOF), false},
		{"SDK connection closes with wrapped EOF", fmt.Errorf("%w: %w", connectionClosing, fmt.Errorf("other reader: %w", io.EOF)), false},
		{"nil", nil, false},
		{"bare EOF", io.EOF, false},
		{"same text only", errors.New("server is closing: EOF"), false},
		{"same text wrong code", fmt.Errorf("%w: %v", &jsonrpc.Error{Code: -32001, Message: "server is closing"}, io.EOF), false},
		{"wrong closing message", fmt.Errorf("%w: %v", &jsonrpc.Error{Code: -32004, Message: "client is closing"}, io.EOF), false},
		{"different read failure", fmt.Errorf("%w: %v", closing, io.ErrUnexpectedEOF), false},
		{"truncated frame", io.ErrUnexpectedEOF, false},
		{"stdout failure", writer, false},
		{"extra wrapper", fmt.Errorf("outer: %w", ordinary), false},
		{"joined error", errors.Join(ordinary, writer), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isStdioClientEOF(tc.err); got != tc.want {
				t.Errorf("isStdioClientEOF(%v) = %t, want %t", tc.err, got, tc.want)
			}
		})
	}
}

func TestServeTruncatedFrameRemainsAnError(t *testing.T) {
	initializeID, _ := jsonrpc.MakeID(float64(19))
	for _, prefix := range []struct {
		name, frame string
		responseID  jsonrpc.ID
	}{
		{name: "first frame"},
		{name: "after initialize", frame: initializeBeforeEOF, responseID: initializeID},
	} {
		t.Run(prefix.name, func(t *testing.T) {
			root := t.TempDir()
			input := []byte(prefix.frame + `{"jsonrpc":"2.0"`)
			run := runChildWithStdin(t, input, "--project-root", root, "--cache-dir", filepath.Join(root, "cache"))
			if run.exit != 1 || string(run.stderr) != "mcp-1c error: unexpected EOF\n" {
				t.Errorf("truncated frame: exit=%d, fd2=%q; want exit 1 and unexpected EOF", run.exit, run.stderr)
			}
			assertStdioFrames(t, run.stdout, prefix.responseID)
		})
	}
}

// TestServeFailureReachesTheUserInPipeMode is the reachable half of the defect.
//
// A single undecodable byte on stdin ends the session with an error, and the
// process then reported it with a direct write to os.Stderr, which by that point
// in main is no longer file descriptor 2. Gate B could not trigger this and
// marked it NOT RUN; the input above triggers it every time.
func TestServeFailureReachesTheUserInPipeMode(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")

	run := runChildWithStdin(t, malformedFrame,
		"--project-root", filepath.Dir(cacheDir), "--cache-dir", cacheDir)

	t.Logf("EXIT=%d  stdout=%d bytes  stderr=%d bytes", run.exit, len(run.stdout), len(run.stderr))

	if run.exit != 1 {
		t.Fatalf("premise broken: a malformed frame exited %d, not 1, so this case is not "+
			"measuring the serve-failure exit.\nstderr: %s", run.exit, run.stderr)
	}

	if len(run.stderr) == 0 {
		logged, _ := os.ReadFile(filepath.Join(cacheDir, "stderr.log"))
		t.Errorf("the serve failure put 0 bytes on fd 2; the user sees exit 1 and nothing else.\n"+
			"the message went to %s instead (%d bytes): %s",
			filepath.Join(cacheDir, "stderr.log"), len(logged), logged)
	}

	// A fix that moved the message onto fd 1 would be worse than the defect it
	// repaired.
	assertStdoutIsProtocolOnly(t, run.stdout)
}

// TestServeFailurePositiveControl proves the redirect is what silences fd 2 in
// the case above. Same binary, same input, one flag: --verbose keeps
// effectiveTTY true so the redirect never runs. If this case were silent too,
// the cause would be something else and the case above would be measuring the
// wrong thing.
func TestServeFailurePositiveControl(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	run := runChildWithStdin(t, malformedFrame,
		"--project-root", filepath.Dir(cacheDir), "--cache-dir", cacheDir, "--verbose")

	t.Logf("EXIT=%d  stdout=%d bytes  stderr=%d bytes", run.exit, len(run.stdout), len(run.stderr))
	if run.exit != 1 {
		t.Fatalf("control broken: --verbose changed the exit code to %d", run.exit)
	}
	if len(run.stderr) == 0 {
		t.Fatalf("control broken: even with --verbose the serve failure reached fd 2 with 0 " +
			"bytes, so the redirect is not what the main case is measuring")
	}
}

// TestServeFailureNegativeControl proves exit 1 above comes from the malformed
// frame and not from the launch itself. Same arguments, clean EOF on stdin:
// s.Run returns nil and the process exits 0 with both descriptors empty.
func TestServeFailureNegativeControl(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	run := runChildWithStdin(t, nil,
		"--project-root", filepath.Dir(cacheDir), "--cache-dir", cacheDir)

	t.Logf("EXIT=%d  stdout=%d bytes  stderr=%d bytes", run.exit, len(run.stdout), len(run.stderr))
	if run.exit != 0 {
		t.Errorf("control broken: a clean EOF exited %d, so exit 1 above is not attributable "+
			"to the malformed frame.\nstderr: %s", run.exit, run.stderr)
	}
	if len(run.stderr) != 0 {
		t.Errorf("a clean shutdown wrote %d bytes to fd 2, so a non-empty fd 2 no longer means "+
			"a failure: %q", len(run.stderr), run.stderr)
	}
}

// TestNoDirectStderrWriteAfterTheRedirect is the guard that covers BOTH exits,
// including the one no input can reach.
//
// The dump-open failure at the top of the serving path cannot currently be
// triggered: openServeIndexLocal returns an error only by returning
// dump.NewIndex's, and NewIndex has exactly three return statements, all of them
// "return idx, nil". So that branch is dead today, which is precisely why a
// runtime test for it would be a test that cannot fail. It is still wrong to
// leave it writing to a descriptor that is not there, because the day NewIndex
// grows an error return the message disappears silently.
//
// This guard PARSES main.go rather than grepping it, and states the property
// directly: inside func main, no direct write to os.Stderr may appear after the
// statement that reassigns os.Stderr. Writes BEFORE the redirect are legitimate
// and plentiful (install mode, build-index mode) and are deliberately allowed.
//
// It is scoped to func main on purpose. reportStartupFailure itself writes to
// os.Stderr, and that write is the dual-channel delivery this whole design is
// built on, not a violation of it.
func TestNoDirectStderrWriteAfterTheRedirect(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parsing main.go: %v", err)
	}

	var mainFn *ast.FuncDecl
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "main" && fn.Recv == nil {
			mainFn = fn
			break
		}
	}
	if mainFn == nil {
		t.Fatal("func main not found in main.go")
	}

	// Where os.Stderr stops being file descriptor 2.
	redirect := token.NoPos
	ast.Inspect(mainFn, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, lhs := range as.Lhs {
			if isOSStderr(lhs) && (redirect == token.NoPos || as.Pos() < redirect) {
				redirect = as.Pos()
			}
		}
		return true
	})
	if redirect == token.NoPos {
		t.Fatal("premise broken: no assignment to os.Stderr found in func main, so this guard " +
			"is not measuring the redirect it was written for")
	}
	t.Logf("os.Stderr is reassigned at %s", fset.Position(redirect))

	var offenders []string
	ast.Inspect(mainFn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || call.Pos() <= redirect {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "fmt" || !strings.HasPrefix(sel.Sel.Name, "Fprint") {
			return true
		}
		if len(call.Args) > 0 && isOSStderr(call.Args[0]) {
			offenders = append(offenders, fset.Position(call.Pos()).String())
		}
		return true
	})

	if len(offenders) > 0 {
		t.Errorf("func main writes directly to os.Stderr after the redirect at %s, so the "+
			"message lands in the log file (or in os.DevNull) instead of reaching the person "+
			"who launched the server. Route it through reportStartupFailure(realStderr, err).\n"+
			"offending call sites: %s",
			fset.Position(redirect), strings.Join(offenders, ", "))
	}
}

// isOSStderr reports whether an expression is the selector os.Stderr.
func isOSStderr(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Stderr" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "os"
}
