package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssue106PathDiagnostics(t *testing.T) {
	absolute, err := filepath.Abs(filepath.Join("private", "secret"))
	if err != nil || !filepath.IsAbs(absolute) {
		t.Fatalf("cannot construct absolute path: %v", err)
	}
	cases := []struct{ value, reason string }{
		{absolute, "абсолютный путь"},
		{"../secret", "выходит за пределы проекта"}, {"./secret", "лишние разделители"}, {"a//secret", "лишние разделители"},
		{"a/../secret", "лишние разделители"}, {`sub\secret`, "прямой косой чертой"},
	}
	for _, tool := range []string{"grid", "schema"} {
		for _, field := range []int{0, 1} {
			name := []string{"input_path", "output_path"}[field]
			if tool == "schema" {
				name = []string{"xsd_path", "manifest_path"}[field]
			}
			for _, tc := range cases {
				t.Run(tool+"/"+name+"/"+tc.reason+tc.value, func(t *testing.T) {
					paths := []string{"input", "output"}
					paths[field] = tc.value
					var err error
					if tool == "grid" {
						_, err = CreateImageGrid(context.Background(), "", ImageGridRequest{paths[0], paths[1], 16})
					} else {
						_, err = RegisterSchema(context.Background(), "", SchemaRegistrationRequest{XSDPath: paths[0], ManifestPath: paths[1], Version: "1"})
					}
					if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "secret") {
						t.Fatalf("unexpected error: %v", err)
					}
				})
			}
		}
		var err error
		if tool == "grid" {
			_, err = CreateImageGrid(context.Background(), "", ImageGridRequest{"same", "same", 16})
		} else {
			_, err = RegisterSchema(context.Background(), "", SchemaRegistrationRequest{XSDPath: "same", ManifestPath: "same", Version: "1"})
		}
		if err == nil || !strings.Contains(err.Error(), "разные пути") {
			t.Fatalf("same path: %v", err)
		}
	}
}

func TestIssue106PathDescriptions(t *testing.T) {
	for _, tc := range []struct {
		schema any
		names  []string
	}{{ImageGridTool().InputSchema, []string{"input_path", "output_path"}}, {SchemaRegistrationTool().InputSchema, []string{"xsd_path", "manifest_path"}}} {
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tc.schema.(json.RawMessage), &schema); err != nil {
			t.Fatal(err)
		}
		for _, name := range tc.names {
			d := schema.Properties[name].Description
			if !strings.Contains(d, "--project-root") || !strings.Contains(d, "--dump") || !strings.Contains(d, "относительно") {
				t.Errorf("%s description: %q", name, d)
			}
		}
	}
}
