package server

import (
	"context"
	"log/slog"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/internal/instructions"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/feenlace/mcp-1c/prompts"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// New creates an MCP server with basic configuration and registers tools.
// If dumpIndex is provided, the search_code tool will be registered.
type Options struct {
	SourceRoot      string
	ProjectRoot     string
	ProjectReadOnly bool // Disallows project changes, including native help builds.
	Passport        tools.PassportContext
	HelpCheck       *tools.HelpCheckConfig
	Offline         bool
	AcquireDump     AcquireDump

	LiveClient     func() (*onec.Client, error)
	LiveConnection func(context.Context) (context.Context, *onec.Client, string, error)
	PassportRead   func(context.Context, *mcp.CallToolRequest, *onec.Client, tools.EnvironmentPassport)
	Initialized    func(context.Context, *mcp.InitializedRequest)
	Logger         *slog.Logger
	RegisteredTool func(string)
	AllowTool      func(string) bool // Optional filter applied before publishing a tool.
}

func New(version string, onecClient *onec.Client, dumpIndex *dump.Index) *mcp.Server {
	opts := Options{Passport: tools.PassportContext{Mode: tools.ModeLive, ProductVersion: version, Edition: "Community", Transport: "http"}}
	if dumpIndex != nil {
		opts.SourceRoot = dumpIndex.Dir()
		opts.ProjectRoot = dumpIndex.Dir()
	}
	return NewWithOptions(version, onecClient, dumpIndex, opts)
}

// NewWithOptions adds explicit source/project roots without requiring a code index.
func NewWithOptions(version string, onecClient *onec.Client, dumpIndex *dump.Index, opts Options) *mcp.Server {
	s := mcp.NewServer(
		&mcp.Implementation{
			Name:    "mcp-1c",
			Version: version,
		},
		// Instructions is server-level prose the model reads once, in the
		// initialize result. It is passed HERE and can be passed nowhere else:
		// mcp/server.go:NewServer copies the options value and then drops the
		// caller's pointer (`options = nil // prevent reuse`), the field lives on
		// ServerOptions rather than on Server, and the only read of it is the
		// InitializeResult built by mcp/server.go:ServerSession.initialize.
		&mcp.ServerOptions{Instructions: instructions.Text, InitializedHandler: opts.Initialized, Logger: opts.Logger},
	)
	register := func(tool *mcp.Tool, handler mcp.ToolHandler) {
		if !opts.allowsTool(tool.Name) {
			return
		}
		if opts.AcquireDump != nil || opts.Offline || opts.LiveConnection != nil || opts.LiveClient != nil {
			if check := tools.ArgumentCheckBeforeConnection(tool.Name); check != nil {
				route := handler
				handler = tools.WithToolErrors("", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					if err := check(req.Params.Arguments); err != nil {
						return nil, tools.InvalidParams(err)
					}
					return route(ctx, req)
				})
			}
		}
		s.AddTool(tool, handler)
		if opts.RegisteredTool != nil {
			opts.RegisteredTool(tool.Name)
		}
	}
	initial := DumpSource{Index: dumpIndex, MetadataRoot: opts.SourceRoot, Offline: opts.Offline}
	if dumpIndex != nil {
		initial.Root = dumpIndex.Dir()
	}
	bound := func(factory func(DumpSource) mcp.ToolHandler) mcp.ToolHandler {
		return withDump(opts.AcquireDump, initial, factory)
	}
	connect := liveConnection(onecClient, opts)
	offline := func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return toolError(offlineError(req.Params.Name))
	}
	bind := func(factory func(*onec.Client) mcp.ToolHandler) mcp.ToolHandler {
		return bound(func(src DumpSource) mcp.ToolHandler {
			if src.Offline {
				return offline
			}
			return bindLive(onecClient, opts, func(client *onec.Client, _ string) mcp.ToolHandler { return factory(client) })
		})
	}
	register(tools.MetadataTool(), bind(tools.NewMetadataHandler))
	register(tools.ObjectStructureTool(), bound(func(src DumpSource) mcp.ToolHandler {
		return tools.NewObjectStructureHandlerWithConnection(tools.DumpObjectStructFunc(src.Root),
			func(ctx context.Context) (context.Context, *onec.Client, error) {
				if src.Offline {
					return ctx, nil, offlineError(tools.ObjectStructureTool().Name)
				}
				ctx, client, _, err := connect(ctx)
				return ctx, client, err
			})
	}))
	register(tools.QueryTool(), bind(tools.NewQueryHandler))
	if dumpIndex != nil {
		opts.addDumpTools(s, initial)
	}

	register(tools.FormStructureTool(), bound(func(src DumpSource) mcp.ToolHandler {
		if src.Offline {
			return tools.NewOfflineFormStructureHandler(src.Root)
		}
		if opts.AcquireDump != nil && src.Root != "" {
			return tools.NewFormStructureHandlerWithConnection(src.Root, func(ctx context.Context) (context.Context, *onec.Client, error) {
				ctx, client, _, err := connect(ctx)
				return ctx, client, err
			})
		}
		return bindLive(onecClient, opts, func(client *onec.Client, _ string) mcp.ToolHandler {
			return tools.NewFormStructureHandler(client, src.Root)
		})
	}))

	register(tools.ValidateQueryTool(), bind(tools.NewValidateQueryHandler))
	register(tools.EventLogTool(), bind(tools.NewEventLogHandler))
	register(tools.ConfigurationInfoTool(), bind(tools.NewConfigurationInfoHandler))
	register(tools.StorageStructureTool(), bind(tools.NewStorageStructureHandler))
	register(tools.RecordCountTool(), bind(tools.NewRecordCountHandler))
	register(tools.MetadataSummaryTool(), bound(func(src DumpSource) mcp.ToolHandler {
		return tools.NewMetadataSummaryHandler(src.MetadataRoot)
	}))
	register(tools.FindEventSubscriptionsTool(), bound(func(src DumpSource) mcp.ToolHandler {
		return tools.NewFindEventSubscriptionsHandler(src.MetadataRoot)
	}))
	passport := opts.Passport
	if passport.Mode == "" {
		passport.Mode = tools.ModeLive
	}
	if passport.ProductVersion == "" {
		passport.ProductVersion = version
	}
	register(tools.EnvironmentPassportTool(), bound(func(src DumpSource) mcp.ToolHandler {
		pc := passport
		pc.SourceRoot = src.MetadataRoot
		if src.Offline {
			pc.Mode, pc.Transport = tools.ModeOffline, "offline"
			return tools.NewObservedEnvironmentPassportHandler(nil, pc, opts.PassportRead)
		}
		return bindLive(onecClient, opts, func(client *onec.Client, transport string) mcp.ToolHandler {
			current := pc
			if transport != "" {
				current.Transport = transport
			}
			return tools.NewObservedEnvironmentPassportHandler(client, current, opts.PassportRead)
		})
	}))
	register(tools.FormPatternsTool(), tools.NewFormPatternsHandler())
	projectRoot, helpCheck := opts.ProjectRoot, opts.HelpCheck
	if opts.ProjectReadOnly {
		projectRoot, helpCheck = "", nil
	}
	register(tools.SchemaRegistrationTool(), tools.NewSchemaRegistrationHandler(projectRoot))
	register(tools.ImageGridTool(), tools.NewImageGridHandler(projectRoot))
	register(tools.HelpAddTool(), tools.NewHelpAddHandler(projectRoot, helpCheck))
	register(tools.AnalyzeSubsystemsTool(), bound(func(src DumpSource) mcp.ToolHandler {
		if src.Root != "" {
			return tools.NewAnalyzeSubsystemsHandlerWithSources(nil, nil, src.Root)
		}
		if src.Offline {
			return offline
		}
		return bindLive(onecClient, opts, func(client *onec.Client, _ string) mcp.ToolHandler {
			return tools.NewAnalyzeSubsystemsHandler(client)
		})
	}))
	bslHelp := tools.BSLHelpTool()
	if opts.allowsTool(bslHelp.Name) {
		mcp.AddTool(s, bslHelp, tools.HandleBSLHelp)
		if opts.RegisteredTool != nil {
			opts.RegisteredTool(bslHelp.Name)
		}
	}
	prompts.RegisterAll(s)
	return s
}

// bindLive keeps static callers on their original handler and selects one client per live call.
func liveConnection(client *onec.Client, opts Options) func(context.Context) (context.Context, *onec.Client, string, error) {
	if opts.LiveConnection != nil {
		return opts.LiveConnection
	}
	return func(ctx context.Context) (context.Context, *onec.Client, string, error) {
		if opts.LiveClient == nil {
			return ctx, client, "", nil
		}
		client, err := opts.LiveClient()
		return ctx, client, "", err
	}
}

// bindLive keeps static callers on their original handler and selects one client per live call.
func bindLive(client *onec.Client, opts Options, factory func(*onec.Client, string) mcp.ToolHandler) mcp.ToolHandler {
	if opts.LiveConnection == nil && opts.LiveClient == nil {
		return factory(client, "")
	}
	connect := liveConnection(client, opts)
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, client, transport, err := connect(ctx)
		if err != nil {
			return toolError(err)
		}
		return factory(client, transport)(ctx, req)
	}
}
