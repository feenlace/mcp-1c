package tools

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net"
	"regexp"
	"strings"
	"unicode"
)

type PassportMode string

const (
	ModeLive    PassportMode = "live"
	ModeOffline PassportMode = "offline"
)

type PassportContext struct {
	Mode                                           PassportMode
	ProductVersion, Edition, Transport, SourceRoot string
}
type PassportFieldStatus struct {
	Source     string `json:"source"`
	Status     string `json:"status"`
	ActionCode string `json:"action_code,omitempty"`
}
type EnvironmentPassport struct {
	ProductVersion          string              `json:"product_version,omitempty"`
	Edition                 string              `json:"edition,omitempty"`
	Transport               string              `json:"transport,omitempty"`
	ConfigurationName       string              `json:"configuration_name,omitempty"`
	ConfigurationVersion    string              `json:"configuration_version,omitempty"`
	Vendor                  string              `json:"vendor,omitempty"`
	PlatformVersion         string              `json:"platform_version,omitempty"`
	DatabaseMode            string              `json:"database_mode,omitempty"`
	ExtensionVersion        string              `json:"extension_version,omitempty"`
	NativeConnectorVersion  string              `json:"native_connector_version,omitempty"`
	NativeConnectorProtocol int                 `json:"native_connector_protocol,omitempty"`
	ConfigurationStatus     PassportFieldStatus `json:"configuration_status"`
	VersionStatus           PassportFieldStatus `json:"version_status"`
}

var passportVersion = regexp.MustCompile(`^[vV]?([0-9]+(\.[0-9]+){1,3})([+-][a-zA-Z0-9.-]+)?$`)

func safePassportVersion(s string) string {
	if len(s) > 80 {
		return ""
	}
	match := passportVersion.FindStringSubmatch(s)
	if match == nil {
		return ""
	}
	// Opaque version suffixes can contain host names or tokens; publish only numeric components.
	return match[1]
}
func passportText(s string) string {
	if len(s) > 256 || strings.ContainsAny(s, "\r\n\t\\/@:=") {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return s
}
func passportStatus(source, status string) PassportFieldStatus {
	action := ""
	switch status {
	case "publication_redirect":
		action = "use_final_service_url"
	case "denied":
		action = "check_current_read_rights"
	case "unsupported":
		action = "update_extension"
	case "timeout":
		action = "retry_with_connection_available"
	case "cancelled":
		action = "retry_if_needed"
	case "unavailable":
		action = "check_declared_source_or_connection"
	}
	return PassportFieldStatus{source, status, action}
}
func classifyPassportError(source string, err error) PassportFieldStatus {
	status := "unavailable"
	switch {
	case errors.Is(err, onec.ErrPublicationRedirect):
		status = "publication_redirect"
	case errors.Is(err, context.Canceled):
		status = "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		status = "timeout"
	default:
		var se *onec.StatusError
		var ne net.Error
		if errors.As(err, &se) {
			switch se.StatusCode {
			case 401, 403:
				status = "denied"
			case 404, 405, 501:
				status = "unsupported"
			case 408, 504:
				status = "timeout"
			}
		} else if errors.As(err, &ne) && ne.Timeout() {
			status = "timeout"
		}
	}
	return passportStatus(source, status)
}

// ReadEnvironmentPassport discards upstream errors before returning. Its error chain never retains a URL, body or credentials.
// Offline mode performs zero client calls, even when a client is supplied.
func ReadEnvironmentPassport(ctx context.Context, client *onec.Client, pc PassportContext) (EnvironmentPassport, error) {
	return ReadEnvironmentPassportWithSource(ctx, client, pc, nil)
}

// ReadEnvironmentPassportWithSource accepts the already selected XML reader
// for offline mode and retains the typed passport for either presentation.
func ReadEnvironmentPassportWithSource(ctx context.Context, client *onec.Client, pc PassportContext, read func(context.Context) (dump.MetadataSummary, error)) (EnvironmentPassport, error) {
	p, _, err := readEnvironmentPassport(ctx, client, pc, read)
	return p, err
}

func readEnvironmentPassport(ctx context.Context, client *onec.Client, pc PassportContext, read func(context.Context) (dump.MetadataSummary, error)) (EnvironmentPassport, string, error) {
	p := passportIdentity(pc)
	p.ConfigurationStatus = passportStatus("live_configuration", "unavailable")
	p.VersionStatus = passportStatus("live_extension", "unavailable")
	switch pc.Transport {
	case "http", "polling", "proxy", "offline", "epf":
		p.Transport = pc.Transport
	}
	if p.Transport == "epf" {
		p.VersionStatus = passportStatus("live_connector", "unavailable")
	}
	if pc.Mode == ModeOffline {
		var summary dump.MetadataSummary
		var err error
		if read == nil {
			summary, err = dump.ReadMetadataSummary(ctx, pc.SourceRoot, dump.MetadataSelection{Kind: "configuration"})
		} else {
			summary, err = read(ctx)
		}
		p = OfflineEnvironmentPassport(pc, summary, err)
		if err != nil {
			return p, "", nil
		}
		var notices []string
		if summary.Version != "" && p.ConfigurationVersion == "" {
			notices = append(notices, "Версия конфигурации (`configuration_version`) указана в выгрузке, но скрыта в паспорте.")
		}
		if summary.Vendor != "" && p.Vendor == "" {
			notices = append(notices, "Поставщик (`vendor`) указан в выгрузке, но скрыт в паспорте.")
		}
		return p, strings.Join(notices, " "), nil
	}
	if pc.Mode != ModeLive {
		return p, "", errors.New("passport mode must be live or offline")
	}
	if client == nil {
		return p, "", nil
	}
	var conf onec.ConfigurationInfo
	if err := client.Get(ctx, "/configuration", &conf); err != nil {
		p.ConfigurationStatus = classifyPassportError("live_configuration", err)
	} else {
		p.ConfigurationName = passportText(client.SafePublicationText(conf.Name))
		p.ConfigurationVersion = safePassportVersion(client.SafePublicationText(conf.Version))
		p.Vendor = passportText(client.SafePublicationText(conf.Vendor))
		p.PlatformVersion = safePassportVersion(client.SafePublicationText(conf.PlatformVersion))
		if conf.Mode == "file" || conf.Mode == "server" {
			p.DatabaseMode = conf.Mode
		}
		if p.ConfigurationName != "" {
			p.ConfigurationStatus = passportStatus("live_configuration", "available")
		}
	}
	var ver onec.VersionInfo
	var connector struct {
		Version  string `json:"connector_version"`
		Protocol int    `json:"protocol"`
	}
	var target any = &ver
	if p.Transport == "epf" {
		target = &connector
	}
	if err := client.Get(ctx, "/version", target); err != nil {
		p.VersionStatus = classifyPassportError(p.VersionStatus.Source, err)
		if p.Transport == "epf" && p.VersionStatus.Status == "unsupported" {
			p.VersionStatus.ActionCode = "update_connector"
		}
	} else if p.Transport == "epf" {
		// Transport is configured by the server. Adapter versions never claim an
		// installed CFE, grant capabilities, or authorize paid/native operations.
		if connector.Protocol == 1 && safePassportVersion(connector.Version) != "" {
			p.NativeConnectorVersion = safePassportVersion(connector.Version)
			p.NativeConnectorProtocol = connector.Protocol
			p.VersionStatus = passportStatus("live_connector", "available")
		} else if connector.Protocol != 0 && connector.Protocol != 1 {
			p.VersionStatus = PassportFieldStatus{"live_connector", "unsupported", "update_connector"}
		}
	} else {
		p.ExtensionVersion = safePassportVersion(client.SafePublicationText(ver.Version))
		if p.ExtensionVersion != "" {
			p.VersionStatus = passportStatus("live_extension", "available")
		}
	}
	return p, "", nil
}

// OfflineEnvironmentPassport formats a typed configuration read without accessing a live client.
func OfflineEnvironmentPassport(pc PassportContext, summary dump.MetadataSummary, sourceErr error) EnvironmentPassport {
	p := passportIdentity(pc)
	p.Transport = "offline"
	p.VersionStatus = passportStatus("offline", "unavailable")
	if sourceErr != nil {
		p.ConfigurationStatus = classifyPassportError("dump_xml", sourceErr)
		return p
	}
	p.ConfigurationName = passportText(summary.Name)
	p.ConfigurationVersion = safePassportVersion(summary.Version)
	p.Vendor = passportText(summary.Vendor)
	p.ConfigurationStatus = passportStatus("dump_xml", "available")
	return p
}

func passportIdentity(pc PassportContext) EnvironmentPassport {
	p := EnvironmentPassport{ProductVersion: safePassportVersion(pc.ProductVersion)}
	switch pc.Edition {
	case "Community", "Advanced", "Professional", "Pro":
		p.Edition = pc.Edition
	}
	return p
}

func EnvironmentPassportTool() *mcp.Tool {
	return &mcp.Tool{Name: "environment_passport", Title: "Безопасный паспорт среды", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}, Description: "Краткий паспорт выбранной среды: конфигурация, версия платформы, расширения или EPF-коннектора, редакция и явно объявленный транспорт. Без адресов, учётных данных, лицензий и сведений о машине. Каждый источник имеет отдельный статус; offline читает только XML.", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`)}
}
func NewEnvironmentPassportHandler(client *onec.Client, pc PassportContext) mcp.ToolHandler {
	return NewObservedEnvironmentPassportHandler(client, pc, nil)
}

// NewObservedEnvironmentPassportHandler reports the structured passport to the service that ran it.
func NewObservedEnvironmentPassportHandler(client *onec.Client, pc PassportContext, observe func(context.Context, *mcp.CallToolRequest, *onec.Client, EnvironmentPassport)) mcp.ToolHandler {
	return WithToolErrors("Паспорт среды не получен", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := refuseRequestArguments(req); err != nil {
			return nil, InvalidParams(err)
		}
		p, notice, err := readEnvironmentPassport(ctx, client, pc, nil)
		if err != nil {
			return nil, err
		}
		if observe != nil {
			observe(ctx, req, client, p)
		}
		if notice == "" {
			notice = "Незаполненные значения недоступны."
		}
		return textResult("# Паспорт среды\n\n" + notice + " Статус относится к указанному источнику.\n\n```json\n" + readableJSON(p) + "\n```"), nil
	})
}
