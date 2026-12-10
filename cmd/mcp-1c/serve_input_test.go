package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

func TestServeInputPreservesFinalBytesAndStopsRefresh(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	input := serveInput{
		ReadCloser:  io.NopCloser(iotest.DataErrReader(strings.NewReader("last bytes"))),
		stopRefresh: stop,
	}
	buffer := make([]byte, 32)
	n, err := input.Read(buffer)
	if err != io.EOF || string(buffer[:n]) != "last bytes" {
		t.Fatalf("read returned %q, %v; want final bytes with EOF", buffer[:n], err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("read returned before signalling the end of maintenance")
	}
}

func TestServeInputKeepsOrdinaryPipeReadAndForwardsTerminalError(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	defer reader.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	input := serveInput{ReadCloser: reader, stopRefresh: stop}
	if _, err := writer.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 2)
	n, err := input.Read(buffer)
	if err != nil || string(buffer[:n]) != "ok" || ctx.Err() != nil {
		t.Fatalf("ordinary pipe read: %q, %v, cancelled=%v", buffer[:n], err, ctx.Err())
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := input.Read(buffer); n != 0 || !errors.Is(err, os.ErrClosed) || ctx.Err() != context.Canceled {
		t.Fatalf("terminal pipe read: n=%d err=%v cancelled=%v", n, err, ctx.Err())
	}
}
