package configure

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCodexNativePassportReadsThePublicToolContent(t *testing.T) {
	response := func(source, status string) *mcp.CallToolResult {
		const fence = "```"
		text := "# Паспорт среды\n\nНезаполненные значения недоступны. Статус относится к указанному источнику.\n\n" +
			fence + "json\n{\"configuration_status\":{\"source\":\"" + source + "\",\"status\":\"" + status + "\"}}\n" + fence
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
	}
	if !codexPassportAvailable(response("live_configuration", "available")) {
		t.Fatal("the public tool's text did not prove an available live configuration")
	}
	if codexPassportAvailable(response("dump_xml", "available")) || codexPassportAvailable(response("live_configuration", "unavailable")) {
		t.Fatal("an offline or unavailable configuration was accepted")
	}
}
