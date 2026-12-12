package configure

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

var errClaudeJSON = errors.New("invalid or ambiguous Claude Code MCP configuration")

type claudeJSONMember struct {
	start, end, valueAt, before, after int
	value                              json.RawMessage
}

type claudeJSONObject struct {
	member  claudeJSONMember
	insert  int
	members int
}

// Read only the chosen member. Other values stay as raw bytes, including numbers.
func claudeObject(data []byte, key string) (claudeJSONObject, error) {
	var object claudeJSONObject
	d := json.NewDecoder(bytes.NewReader(data))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return object, errClaudeJSON
	}
	object.insert = int(d.InputOffset())
	for d.More() {
		start := claudeJSONSpace(data, object.insert)
		comma := -1
		if object.members > 0 {
			comma = start
			start = claudeJSONSpace(data, start+1)
		}
		token, err := d.Token()
		if err != nil {
			return object, errClaudeJSON
		}
		name, ok := token.(string)
		if !ok {
			return object, errClaudeJSON
		}
		colon := claudeJSONSpace(data, int(d.InputOffset()))
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return object, errClaudeJSON
		}
		if object.member.value != nil && object.member.after < 0 {
			object.member.after = comma
		}
		if name == key {
			if object.member.value != nil {
				return object, errClaudeJSON
			}
			object.member = claudeJSONMember{
				start: start, end: int(d.InputOffset()), valueAt: claudeJSONSpace(data, colon+1),
				before: comma, after: -1, value: raw,
			}
		}
		object.insert = int(d.InputOffset())
		object.members++
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || claudeJSONSpace(data, int(d.InputOffset())) != len(data) {
		return object, errClaudeJSON
	}
	return object, nil
}

func claudeJSONSpace(data []byte, at int) int {
	for at < len(data) && (data[at] == ' ' || data[at] == '\t' || data[at] == '\r' || data[at] == '\n') {
		at++
	}
	return at
}

func (object claudeJSONObject) add(data []byte, key string, value json.RawMessage) []byte {
	encoded, _ := json.Marshal(key)
	member := slices.Concat(encoded, []byte{':'}, value)
	if object.members > 0 {
		member = append([]byte{','}, member...)
	}
	return slices.Concat(data[:object.insert], member, data[object.insert:])
}

func (member claudeJSONMember) remove(data []byte) []byte {
	switch {
	case member.after >= 0:
		return slices.Concat(data[:member.start], data[member.end:member.after], data[member.after+1:])
	case member.before >= 0:
		return slices.Concat(data[:member.before], data[member.before+1:member.start], data[member.end:])
	default:
		return slices.Concat(data[:member.start], data[member.end:])
	}
}

type claudeServerEntry struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

func claudeHTTPEntry(raw json.RawMessage) (claudeServerEntry, bool) {
	var entry claudeServerEntry
	if json.Unmarshal(raw, &entry) != nil || entry.Type != "http" || entry.URL == "" {
		return entry, false
	}
	for _, key := range []string{"type", "url", "headers"} {
		object, err := claudeObject(raw, key)
		if err != nil {
			return entry, false
		}
		if key != "headers" {
			if object.member.value == nil {
				return entry, false
			}
			continue
		}
		if object.member.value == nil {
			return entry, object.members == 2
		}
		headers, err := claudeObject(object.member.value, claudeConnectionHeader)
		return entry, err == nil && object.members == 3 && headers.members == 1 &&
			len(entry.Headers[claudeConnectionHeader]) == tokenLength
	}
	return entry, false
}

func exactClaudeHTTP(raw json.RawMessage, endpoint, marker string) bool {
	entry, ok := claudeHTTPEntry(raw)
	return ok && entry.URL == endpoint && entry.Headers[claudeConnectionHeader] == marker
}
