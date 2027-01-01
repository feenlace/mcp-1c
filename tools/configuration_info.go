package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ConfigurationInfoTool returns the MCP tool definition for get_configuration_info.
func ConfigurationInfoTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "get_configuration_info",
		Title:       "Информация о конфигурации",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Получить общую информацию о базе 1С: название конфигурации, версия, поставщик, платформа, режим работы. " +
			"Используй, когда нужно знать, с какой конфигурацией и версией платформы идёт работа.",
		InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`),
	}
}

// NewConfigurationInfoHandler returns a ToolHandler that fetches configuration info from 1C.
func NewConfigurationInfoHandler(client *onec.Client) mcp.ToolHandler {
	return WithToolErrors(headingConfigInfo, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := refuseRequestArguments(req); err != nil {
			return nil, InvalidParams(err)
		}
		var info onec.ConfigurationInfo
		if err := client.Get(ctx, "/configuration", &info); err != nil {
			return nil, fmt.Errorf("fetching configuration info from 1C: %w", err)
		}

		if strings.TrimSpace(info.Name) == "" {
			return nil, fmt.Errorf("Ответ 1С неполный: отсутствует имя конфигурации. Повторите вызов. Если ошибка повторится, проверьте настройки подключения к 1С.")
		}
		return textResult(formatConfigurationInfo(&info)), nil
	})
}

func formatConfigurationInfo(info *onec.ConfigurationInfo) string {
	var b strings.Builder
	b.WriteString("# Информация о конфигурации 1С\n\n")

	b.WriteString("| Параметр | Значение |\n")
	b.WriteString("|----------|----------|\n")

	writeRow := func(key, value string) {
		if value != "" {
			fmt.Fprintf(&b, "| %s | %s |\n", key, value)
		}
	}

	writeRow("Конфигурация", info.Name)
	writeRow("Версия", info.Version)
	writeRow("Поставщик", info.Vendor)
	writeRow("Платформа", info.PlatformVersion)

	mode := info.Mode
	switch mode {
	case "file":
		mode = "Файловый"
	case "server":
		mode = "Клиент-серверный"
	}
	writeRow("Режим работы", mode)

	return b.String()
}
