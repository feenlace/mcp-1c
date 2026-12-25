package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHelpAddSourceOnlyAndUnavailableCheck(t *testing.T) {
	for _, mode := range []string{"patch", "patch_and_check"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			data, err := os.ReadFile(filepath.Join("..", "dump", "testdata", "help-native", "HelpProbeReport.xml"))
			if err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(root, "HelpProbeReport.xml"), data, 0600)
			source, err := dump.InspectExternalSource(context.Background(), root, "HelpProbeReport.xml")
			if err != nil {
				t.Fatal(err)
			}
			input := HelpAddRequest{HelpPatchRequest: dump.HelpPatchRequest{ManifestPath: source.ManifestPath, ExpectedSourceSHA256: source.SourceTreeSHA256, Language: "ru", Content: "Справка"}, Mode: mode, ArtifactPath: "owned.erf"}
			args, _ := json.Marshal(input)
			result, err := NewHelpAddHandler(root, nil)(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "help_add", Arguments: args}})
			if err != nil || result == nil {
				t.Fatalf("handler %+v %v", result, err)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			if !strings.Contains(text, `"status": "patched"`) || !strings.Contains(text, `"ui_open_status": "NOT_RUN"`) {
				t.Fatal(text)
			}
			if mode != "patch_and_check" {
				return
			}
			if !result.IsError || !strings.HasPrefix(text, "Справка записана. Проверка в Конфигураторе недоступна.") ||
				!strings.Contains(text, "configure_explicit_platform_file_fixture_output_root") {
				t.Fatalf("unexpected result with unavailable check: %s", text)
			}
			source, err = dump.InspectExternalSource(t.Context(), root, "HelpProbeReport.xml")
			if err != nil {
				t.Fatal(err)
			}
			input.ExpectedSourceSHA256 = source.SourceTreeSHA256
			input.Overwrite = true
			args, _ = json.Marshal(input)
			result, err = NewHelpAddHandler(root, nil)(t.Context(), &mcp.CallToolRequest{
				Params: &mcp.CallToolParamsRaw{Name: "help_add", Arguments: args},
			})
			if err != nil {
				t.Fatal(err)
			}
			text = resultText(t, result)
			if !result.IsError || !strings.Contains(text, `"status": "unchanged"`) ||
				!strings.HasPrefix(text, "Справка уже совпадает с заданной. Проверка в Конфигураторе недоступна.") {
				t.Fatalf("unexpected result with unchanged help: %s", text)
			}
		})
	}
}

func TestHelpAddSourceDigestDescription(t *testing.T) {
	var schema struct {
		Properties map[string]struct{ Description string }
	}
	if err := json.Unmarshal(HelpAddTool().InputSchema.(json.RawMessage), &schema); err != nil {
		t.Fatal(err)
	}
	description := schema.Properties["expected_source_sha256"].Description
	for _, part := range []string{"всех исходников", "корня проекта", "UTF8(path) + NUL + fileSHA256 + LF", "по байтам UTF-8", "64 шестнадцатеричных символов в нижнем регистре"} {
		if !strings.Contains(description, part) {
			t.Errorf("expected_source_sha256 lacks %q in %q", part, description)
		}
	}
}

func TestHelpAddPartialResult(t *testing.T) {
	var result HelpAddResult
	result.Patch.Status = "partial"
	result.Patch.Warnings = []string{"conflict"}
	result.Check.NativeCheckStatus = "NOT_RUN"
	out := helpAddResult(result, true)
	text := resultText(t, out)
	if !out.IsError || !strings.HasPrefix(text, "Не удалось завершить запись справки") ||
		!strings.Contains(text, "резервные копии") || !strings.Contains(text, `"status": "partial"`) ||
		!strings.Contains(text, "conflict") || !strings.Contains(text, `"native_check_status": "NOT_RUN"`) {
		t.Fatalf("partial result must preserve the recovery warning and check status: %s", text)
	}
}
