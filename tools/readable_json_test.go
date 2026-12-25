package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReadableJSONPreservesTextAndFormatting(t *testing.T) {
	value := "& <> \" \\u0026\n"
	data := readableJSON(map[string]string{"label": value})
	if !strings.Contains(data, `"label": "& <> \" \\u0026\n"`) || strings.HasSuffix(data, "\n") {
		t.Fatalf("unexpected JSON text %q", data)
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(data), &decoded); err != nil || decoded["label"] != value {
		t.Fatalf("JSON round trip = %q, error %v", decoded["label"], err)
	}
}
