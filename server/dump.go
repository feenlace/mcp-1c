package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var ErrOffline = errors.New("Используется режим «Только выгрузка». Для этого инструмента выберите подключение к базе 1С")
var errDumpUnavailable = errors.New("Откройте настройки, выберите папку на странице «Выгрузка» и дождитесь завершения индексации")

// offlineError is ErrOffline with the named tool's own note on what the dump offers
// instead, so the refusal does not end at the advice to connect a base.
func offlineError(tool string) error {
	if hint := tools.DumpHint(tool); hint != "" {
		return fmt.Errorf("%w. %s", ErrOffline, hint)
	}
	return ErrOffline
}

// DumpSource is a consistent snapshot of the active source for one tool call.
type DumpSource struct {
	Root, MetadataRoot string
	Index              *dump.Index
	Offline            bool
	Reload             func(context.Context) (dump.ReloadReport, error)
}

type AcquireDump func(context.Context) (context.Context, DumpSource, func())

func toolError(err error) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
}

func withDump(acquire AcquireDump, initial DumpSource, factory func(DumpSource) mcp.ToolHandler) mcp.ToolHandler {
	if acquire == nil {
		return factory(initial)
	}
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, current, release := acquire(ctx)
		defer release()
		return factory(current)(ctx, req)
	}
}

// SetDumpTools publishes the search/reload pair on the existing MCP server.
func SetDumpTools(s *mcp.Server, acquire AcquireDump, enabled bool) {
	Options{AcquireDump: acquire}.SetDumpTools(s, enabled)
}

// SetDumpTools updates the dump tools using the same filter and source
// acquisition as the initial server registration.
func (opts Options) SetDumpTools(s *mcp.Server, enabled bool) {
	if !enabled {
		s.RemoveTools(tools.SearchCodeTool().Name, tools.ReloadDumpTool().Name)
		return
	}
	opts.addDumpTools(s, DumpSource{})
}

func (opts Options) allowsTool(name string) bool {
	return opts.AllowTool == nil || opts.AllowTool(name)
}

func (opts Options) addDumpTools(s *mcp.Server, initial DumpSource) {
	missing := func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return toolError(errDumpUnavailable)
	}
	search := tools.SearchCodeTool()
	if opts.allowsTool(search.Name) {
		s.AddTool(search, withDump(opts.AcquireDump, initial, func(current DumpSource) mcp.ToolHandler {
			if current.Index == nil {
				return missing
			}
			return tools.NewSearchCodeHandler(current.Index)
		}))
	}
	reload := tools.ReloadDumpTool()
	if opts.allowsTool(reload.Name) {
		s.AddTool(reload, withDump(opts.AcquireDump, initial, func(current DumpSource) mcp.ToolHandler {
			if current.Index == nil {
				return missing
			}
			if current.Reload != nil {
				return tools.NewObservedReloadDumpHandler(current.Index, current.Reload)
			}
			return tools.NewReloadDumpHandler(current.Index)
		}))
	}
}
