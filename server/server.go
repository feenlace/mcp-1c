package server

import (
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
	SourceRoot  string
	ProjectRoot string
	Passport    tools.PassportContext
	HelpCheck   *tools.HelpCheckConfig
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
		&mcp.ServerOptions{Instructions: instructions.Text},
	)
	// dumpDir is the offline configuration dump directory, when one is present.
	// Several tools can answer from the dump instead of the live 1C extension; an
	// empty dumpDir selects the live path (the offline source constructors return
	// nil, making the WithSource handlers byte-identical to the live-only ones).
	var dumpDir string
	if dumpIndex != nil {
		dumpDir = dumpIndex.Dir()
	}

	s.AddTool(tools.MetadataTool(), tools.NewMetadataHandler(onecClient))
	// object_structure serves object_type=Subsystem from the dump when present and
	// falls through to live HTTP for every other type (nil source -> fully live).
	s.AddTool(tools.ObjectStructureTool(), tools.NewObjectStructureHandlerWithSource(onecClient, tools.DumpObjectStructFunc(dumpDir)))
	s.AddTool(tools.QueryTool(), tools.NewQueryHandler(onecClient))
	if dumpIndex != nil {
		s.AddTool(tools.SearchCodeTool(), tools.NewSearchCodeHandler(dumpIndex))
		// reload_dump only makes sense where search_code does: it picks the dump
		// index up from disk again so a re-run of DumpConfigToFiles becomes
		// visible without restarting the server. Registered next to search_code
		// so the pair is present or absent together.
		s.AddTool(tools.ReloadDumpTool(), tools.NewReloadDumpHandler(dumpIndex))
	}

	// Pass dump directory to form handler so it can enrich the HTTP response
	// with data from Form.xml files parsed from the dump.
	s.AddTool(tools.FormStructureTool(), tools.NewFormStructureHandler(onecClient, dumpDir))

	s.AddTool(tools.ValidateQueryTool(), tools.NewValidateQueryHandler(onecClient))
	s.AddTool(tools.EventLogTool(), tools.NewEventLogHandler(onecClient))
	s.AddTool(tools.ConfigurationInfoTool(), tools.NewConfigurationInfoHandler(onecClient))
	s.AddTool(tools.StorageStructureTool(), tools.NewStorageStructureHandler(onecClient))
	s.AddTool(tools.RecordCountTool(), tools.NewRecordCountHandler(onecClient))
	s.AddTool(tools.MetadataSummaryTool(), tools.NewMetadataSummaryHandler(opts.SourceRoot))
	s.AddTool(tools.FindEventSubscriptionsTool(), tools.NewFindEventSubscriptionsHandler(opts.SourceRoot))
	passport := opts.Passport
	if passport.Mode == "" {
		passport.Mode = tools.ModeLive
	}
	if passport.ProductVersion == "" {
		passport.ProductVersion = version
	}
	passport.SourceRoot = opts.SourceRoot
	s.AddTool(tools.EnvironmentPassportTool(), tools.NewEnvironmentPassportHandler(onecClient, passport))
	s.AddTool(tools.FormPatternsTool(), tools.NewFormPatternsHandler())
	s.AddTool(tools.SchemaRegistrationTool(), tools.NewSchemaRegistrationHandler(opts.ProjectRoot))
	s.AddTool(tools.ImageGridTool(), tools.NewImageGridHandler(opts.ProjectRoot))
	s.AddTool(tools.HelpAddTool(), tools.NewHelpAddHandler(opts.ProjectRoot, opts.HelpCheck))
	// analyze_subsystems answers from the dump when present (nil source -> live).
	s.AddTool(tools.AnalyzeSubsystemsTool(), tools.NewAnalyzeSubsystemsHandlerWithSource(onecClient, tools.DumpSubsystemForestFunc(dumpDir)))
	tools.RegisterBSLHelp(s)
	prompts.RegisterAll(s)
	return s
}
