package profile

import (
	"encoding/json"
	"time"
)

// ServiceLogKind identifies only the diagnostic events the GUI service emits.
type ServiceLogKind string

const (
	ServiceStarted     ServiceLogKind = "service_started"
	ServiceStopped     ServiceLogKind = "service_stopped"
	ServiceInitialized ServiceLogKind = "client_initialized"
	ServiceSourceApply ServiceLogKind = "source_apply"
	ServiceIndex       ServiceLogKind = "index_prepare"
	ServiceRequest     ServiceLogKind = "request"
	ServiceSDK         ServiceLogKind = "sdk"
	ServiceHTTP        ServiceLogKind = "http"
)

type ServiceLogOutcome string

const (
	ServiceOK            ServiceLogOutcome = "ok"
	ServiceFailed        ServiceLogOutcome = "failed"
	ServiceUnavailable   ServiceLogOutcome = "unavailable"
	ServiceProtocolError ServiceLogOutcome = "protocol_error"
	ServiceToolError     ServiceLogOutcome = "tool_error"
	ServiceCancelled     ServiceLogOutcome = "cancelled"
)

type ServiceLogVerbosity string

const (
	ServiceDefault ServiceLogVerbosity = "default"
	ServiceVerbose ServiceLogVerbosity = "verbose"
	ServiceQuiet   ServiceLogVerbosity = "quiet"
)

// ServiceLogEvent has no field for messages, arguments, or client identifiers.
type ServiceLogEvent struct {
	Kind      ServiceLogKind    `json:"event"`
	Outcome   ServiceLogOutcome `json:"outcome"`
	Client    string            `json:"client,omitempty"`
	Transport string            `json:"transport,omitempty"`
	Operation string            `json:"operation,omitempty"`
	Millis    int64             `json:"elapsed_ms,omitempty"`
}

// Visible reports whether to include a diagnostic event in the editor. Connection
// state, index progress and validation errors have their own presentation.
func (e ServiceLogEvent) Visible(verbosity ServiceLogVerbosity) bool {
	if !e.valid() {
		return false
	}
	if e.Outcome != ServiceOK {
		return true
	}
	if verbosity == ServiceVerbose {
		return true
	}
	return verbosity != ServiceQuiet && (e.Kind == ServiceStarted || e.Kind == ServiceStopped || e.Kind == ServiceSourceApply)
}

func (e ServiceLogEvent) valid() bool {
	switch e.Kind {
	case ServiceStarted, ServiceStopped, ServiceInitialized, ServiceSourceApply, ServiceIndex, ServiceRequest, ServiceSDK, ServiceHTTP:
	default:
		return false
	}
	switch e.Outcome {
	case ServiceOK, ServiceFailed, ServiceUnavailable, ServiceProtocolError, ServiceToolError, ServiceCancelled:
		return true
	}
	return false
}

type serviceLogRecord struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	ServiceLogEvent
}

func (l *ServiceLog) safeRecord(record serviceLogRecord) ([]byte, bool) {
	e := &record.ServiceLogEvent
	if !e.valid() || record.Time.IsZero() {
		return nil, false
	}
	record.Time = record.Time.UTC()
	record.Level = "info"
	if e.Outcome != ServiceOK {
		record.Level = "error"
	} else if e.Kind == ServiceRequest {
		record.Level = "debug"
	}
	switch e.Client {
	case "", "codex", "claude-code", "other":
	default:
		e.Client = "other"
	}
	switch e.Transport {
	case "", "http", "epf", "dump", "streamable-http":
	default:
		e.Transport = ""
	}
	if e.Kind != ServiceRequest {
		e.Operation = ""
	} else if e.Operation != "" && !l.knownOperation(e.Operation) {
		e.Operation = "unknown"
	}
	if e.Millis < 0 {
		e.Millis = 0
	}
	data, err := json.Marshal(record)
	return data, err == nil
}

func (l *ServiceLog) knownOperation(name string) bool {
	switch name {
	case "initialize", "notifications/initialized", "ping", "tools/list", "tools/call", "prompts/list", "prompts/get", "resources/list", "resources/templates/list", "resources/read":
		return true
	}
	_, ok := l.tools[name]
	return ok
}
