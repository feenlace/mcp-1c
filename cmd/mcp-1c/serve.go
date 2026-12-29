package main

import (
	"context"
	"errors"
	"io"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func serveTransport(stdin io.ReadCloser, stdout io.Writer, stopRefresh context.CancelFunc) *mcp.IOTransport {
	const limit = tools.MaxMCPRequestBytes
	return &mcp.IOTransport{
		Reader: serveInput{
			ReadCloser:  &stdioFrameLimit{ReadCloser: stdin, limit: limit},
			stopRefresh: stopRefresh,
		},
		Writer:        serveOutput{Writer: stdout},
		MaxLineLength: limit + 2, // The SDK counts the preceding LF or CRLF.
	}
}

var errStdioFrameTooLarge = errors.New("inbound JSON-RPC frame exceeded the configured maximum line length")

type stdioSeparator uint8

const (
	stdioData stdioSeparator = iota
	stdioFrameEnd
	stdioPendingCR
)

// stdioFrameLimit counts bytes up to the end of each top-level object or array.
// It tracks quotes and nesting to distinguish an actual separator from
// whitespace inside a message. The SDK still parses and validates the JSON.
type stdioFrameLimit struct {
	io.ReadCloser
	limit     int
	size      int
	depth     int
	inString  bool
	escaped   bool
	separator stdioSeparator
	exceeded  bool
}

func (input *stdioFrameLimit) Read(buf []byte) (int, error) {
	if input.exceeded {
		return 0, errStdioFrameTooLarge
	}
	n, err := input.ReadCloser.Read(buf)
	for i, b := range buf[:n] {
		if !input.count(b) {
			input.exceeded = true
			return i, errStdioFrameTooLarge
		}
	}
	return n, err
}

func (input *stdioFrameLimit) count(b byte) bool {
	switch input.separator {
	case stdioFrameEnd:
		input.separator = stdioData
		if b == '\n' {
			return true
		}
		if b == '\r' {
			input.separator = stdioPendingCR
			return true
		}
	case stdioPendingCR:
		input.separator = stdioData
		if b == '\n' {
			return true
		}
		input.size++ // A lone CR counts as leading whitespace of the next value.
	}
	if input.size >= input.limit {
		return false
	}
	input.size++

	if input.inString {
		switch {
		case input.escaped:
			input.escaped = false
		case b == '\\':
			input.escaped = true
		case b == '"':
			input.inString = false
		}
		return true
	}

	switch b {
	case '"':
		input.inString = true
	case '{', '[':
		input.depth++
	case '}', ']':
		if input.depth > 0 {
			input.depth--
			if input.depth == 0 {
				input.size = 0
				input.separator = stdioFrameEnd
			}
		}
	}
	return true
}

// Observe the input ending while leaving the SDK in charge of framing.
type serveInput struct {
	io.ReadCloser
	stopRefresh context.CancelFunc
}

func (input serveInput) Read(buf []byte) (int, error) {
	n, err := input.ReadCloser.Read(buf)
	if err != nil && input.stopRefresh != nil {
		input.stopRefresh()
	}
	return n, err
}

// The stock SDK stdio transport leaves stdout open on session close.
type serveOutput struct{ io.Writer }

func (serveOutput) Close() error { return nil }

// openServeIndexLocal opens the serving index without blocking the MCP handshake.
func openServeIndexLocal(ctx context.Context, dumpDir, cacheDir string, reindex bool, opts dump.IndexOptions) (*dump.Index, error) {
	return opts.OpenServeIndex(ctx, dumpDir, cacheDir, reindex)
}
