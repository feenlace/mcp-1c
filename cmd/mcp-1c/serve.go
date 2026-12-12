package main

import (
	"context"
	"io"

	"github.com/feenlace/mcp-1c/dump"
)

// Observe the raw input ending while leaving the SDK in charge of framing.
type serveInput struct {
	io.ReadCloser
	stopRefresh context.CancelFunc
}

func (input serveInput) Read(buf []byte) (int, error) {
	n, err := input.ReadCloser.Read(buf)
	if err != nil {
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
