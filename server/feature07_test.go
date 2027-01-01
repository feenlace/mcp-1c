package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/onec"
	"github.com/feenlace/mcp-1c/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFeature07ProjectRootAndRecovery(t *testing.T) {
	source, project := t.TempDir(), t.TempDir()
	xsd := []byte(`<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"/>`)
	if err := os.WriteFile(filepath.Join(project, "own.xsd"), xsd, 0600); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 32, 24))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "own.png"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	session, _, cleanup := connectLoggedSession(t, NewWithOptions("1.2.3", onec.NewClient("http://must-not-call.invalid", "", ""), nil, Options{SourceRoot: source, ProjectRoot: project, Passport: tools.PassportContext{Mode: tools.ModeOffline}}), func() {})
	defer cleanup()
	ctx := context.Background()
	cases := []struct {
		name string
		args any
	}{
		{"form_patterns", map[string]any{"selection": "document"}},
		{"register_schema", tools.SchemaRegistrationRequest{XSDPath: "own.xsd", Version: "own-1", ManifestPath: "schemas.json"}},
		{"image_grid", tools.ImageGridRequest{InputPath: "own.png", OutputPath: "grid.png", Spacing: 16}},
	}
	for _, c := range cases {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: c.name, Arguments: c.args})
		if err != nil || result.IsError {
			t.Fatalf("%s: %+v %v", c.name, result, err)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(project, "schemas.json"))
	if err != nil {
		t.Fatal(err)
	}
	var registered map[string]any
	if err := json.Unmarshal(manifest, &registered); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"schemas.json", "grid.png"} {
		if _, err := os.Stat(filepath.Join(source, name)); !os.IsNotExist(err) {
			t.Fatalf("wrote SourceRoot A: %s", name)
		}
	}
	// A collision is visible; retry with a new output succeeds without overwriting the first.
	r, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "image_grid", Arguments: cases[2].args})
	if err != nil || !r.IsError {
		t.Fatalf("collision: %+v %v", r, err)
	}
	r, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "image_grid", Arguments: tools.ImageGridRequest{InputPath: "own.png", OutputPath: "retry.png", Spacing: 16}})
	if err != nil || r.IsError {
		t.Fatalf("recovery: %+v %v", r, err)
	}
}

func TestProjectReadOnlyKeepsDumpReadsAndRefusesProjectChanges(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	const manifest = "HelpProbeReport.xml"
	if err := os.CopyFS(root, os.DirFS(filepath.Join("..", "dump", "testdata", "help-native"))); err != nil {
		t.Fatal(err)
	}
	mkBSL(t, root, "Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>ReadOnlyConfig</Name></Properties><ChildObjects/></Configuration></MetaDataObject>`)
	mkBSL(t, root, "CommonModules/Example/Ext/Module.bsl", "// ReadOnlyModuleMarker\n")
	mkBSL(t, root, "own.xsd", `<xs:schema xmlns:xs="http://www.w3.org/2001/XMLSchema"/>`)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 32, 24))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "own.png"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	source, err := dump.InspectExternalSource(ctx, root, manifest)
	if err != nil {
		t.Fatal(err)
	}
	index, err := dump.NewIndex(root, cache, false)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	select {
	case <-index.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("dump index did not finish preparing")
	}
	output := t.TempDir()
	session, cleanup := connectSession(t, NewWithOptions("test", nil, index, Options{
		SourceRoot: root, ProjectRoot: root, ProjectReadOnly: true, Offline: true,
		HelpCheck: &tools.HelpCheckConfig{OutputRoot: output},
	}), func() {})
	defer cleanup()
	if metadata := callText(t, session, "metadata_summary", map[string]any{"kind": "configuration"}); !strings.Contains(metadata, "ReadOnlyConfig") {
		t.Fatal(metadata)
	}
	if search := callText(t, session, "search_code", map[string]any{"query": "ReadOnlyModuleMarker", "mode": "regex"}); !strings.Contains(search, "ОбщийМодуль.Example.Модуль") {
		t.Fatal(search)
	}
	for _, test := range []struct {
		name string
		args any
		want string
	}{
		{"register_schema", tools.SchemaRegistrationRequest{XSDPath: "own.xsd", Version: "1", ManifestPath: "schemas.json"}, "Укажите существующий каталог проекта"},
		{"image_grid", tools.ImageGridRequest{InputPath: "own.png", OutputPath: "grid.png", Spacing: 16}, "Укажите существующий каталог проекта"},
		{"help_add", tools.HelpAddRequest{HelpPatchRequest: dump.HelpPatchRequest{ManifestPath: manifest, ExpectedSourceSHA256: source.SourceTreeSHA256, Language: "ru", Content: "Справка"}, Mode: "patch_and_check", ArtifactPath: "owned.erf"}, "Укажите существующий каталог исходников проекта"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: test.name, Arguments: test.args})
		if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, test.want) {
			t.Errorf("%s: %+v %v", test.name, result, err)
		}
	}
	for _, path := range []string{filepath.Join(root, "schemas.json"), filepath.Join(root, "grid.png"), filepath.Join(output, "owned.erf")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("unexpected output at %s: %v", path, err)
		}
	}
	after, err := dump.InspectExternalSource(ctx, root, manifest)
	if err != nil || after.SourceTreeSHA256 != source.SourceTreeSHA256 {
		t.Fatalf("help source changed: %+v %v", after, err)
	}
}
