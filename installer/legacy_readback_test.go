package installer

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/feenlace/mcp-1c/extension"
)

func TestBundledExtensionVersionMatchesInstallerTarget(t *testing.T) {
	version := extractXMLTag(shippedConfiguration(t), "Version")
	if target := currentExtension(false, false).version; version != target {
		t.Fatalf("embedded extension %s does not match installer target %s", version, target)
	}
}

func TestProtectedDesignerArguments(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("the protected Designer descriptor is qualified on macOS arm64")
	}
	dir := t.TempDir()
	args := buildDesignerArgs("/tmp/file", false, "FixtureAdmin", "", "/tmp/out", "/DumpDBCfgList", "-AllExtensions", "/DumpResult", "/tmp/result")
	file, err := protectedDesignerArgs(dir, args)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := os.Stat(file.Name()); !os.IsNotExist(err) {
		t.Fatal("arguments still have a filesystem name")
	}
	info, err := file.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("arguments file is inaccessible or not private")
	}
	got, err := io.ReadAll(file)
	const expected = `DESIGNER /F "/tmp/file" /N "FixtureAdmin" /WA- /DisableStartupDialogs /DisableStartupMessages /DumpDBCfgList -AllExtensions /DumpResult "/tmp/result" /Out "/tmp/out"` + "\n"
	if err != nil || string(got) != expected {
		t.Fatal("arguments are not the complete rewound UTF-8 command")
	}
	for _, value := range []string{"bad\rvalue", "bad\nvalue", "bad\x00value", "bad\xffvalue", "bad\u2028value", "bad\u2029value", `bad"value`, `bad\value`} {
		if f, err := protectedDesignerArgs(dir, []string{"DESIGNER", "/P", value}); err == nil {
			f.Close()
			t.Fatal("accepted an argument without a qualified representation")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("left a named arguments file")
	}
}

func TestProtectedDesignerPreparationFailureSurvivesReadback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the protected Designer route is for macOS")
	}
	const marker = "private\u2028path"
	dir := filepath.Join(t.TempDir(), marker)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	d := legacyDesigner{platform: "/bin/false", database: t.TempDir(), dir: dir, limitReads: true, protectedArgs: true, user: "synthetic-user"}
	if receipt := d.read(t.Context(), "/DumpDBCfgList", "", "-AllExtensions"); receipt.started || receipt.preparation != designerProtectedPreparation {
		t.Fatal("an unrepresentable temporary path reached Designer or lost its preparation failure")
	}
	_, err := d.initialState(t.Context())
	var failure designerPreparationFailure
	if !errors.As(err, &failure) || failure != designerProtectedPreparation || strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), d.user) {
		t.Fatal("preview did not preserve the safe typed preparation failure")
	}
}

func TestNativeXMLFormatChangesOnlyTheExpectedRootVersion(t *testing.T) {
	for _, format := range []string{"2.8", "2.20"} {
		for _, version := range []string{"0.4.8", "0.4.10", "0.4.11", "0.4.12", bundledExtensionVersion} {
			t.Run(format+"-"+version, func(t *testing.T) {
				config, err := fakeConfiguration(version)
				if err != nil {
					t.Fatal(err)
				}
				dir := t.TempDir()
				if !fakeExport(dir, config, format) || knownExport(dir, format).version != version {
					t.Fatalf("did not recognize %s native export from format %s", version, format)
				}
				other := "2.20"
				if format == other {
					other = "2.8"
				}
				if got := knownExport(dir, other); got.version != "" {
					t.Fatal("accepted XML format from a different selected platform")
				}
			})
		}
	}
	mutations := []struct{ file, old, updated string }{
		{"Configuration.xml", "http://v8.1c.ru/8.3/MDClasses", "http://v8.1c.ru/8.3/not-MDClasses"},
		{"Configuration.xml", ` version="2.8"`, ` app:version="2.8"`},
		{"Configuration.xml", `<MetaDataObject `, `<Unexpected `},
		{"Configuration.xml", `uuid="a433a1ba`, `uuid="b433a1ba`},
		{"Configuration.xml", `<Version>` + bundledExtensionVersion + `</Version>`, `<Version>9.9.9</Version>`},
		{"Roles/MCP_ОсновнаяРоль/Ext/Rights.xml", "<value>true</value>", "<value>false</value>"},
		{"HTTPServices/MCPService/Ext/Module.bsl", "", "// version=\"2.8\"\n"},
	}
	for _, mutation := range mutations {
		t.Run(mutation.file+mutation.old, func(t *testing.T) {
			dir := t.TempDir()
			if !fakeExport(dir, []byte(shippedConfiguration(t)), "2.8") {
				t.Fatal("fixture did not export")
			}
			path := filepath.Join(dir, filepath.FromSlash(mutation.file))
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			changed := bytes.Replace(original, []byte(mutation.old), []byte(mutation.updated), 1)
			if bytes.Equal(changed, original) {
				t.Fatal("test did not change the fixture")
			}
			if err := os.WriteFile(path, changed, 0600); err != nil {
				t.Fatal(err)
			}
			if got := knownExport(dir, "2.8"); got.version != "" {
				t.Fatal("format normalization accepted a metadata or BSL change")
			}
		})
	}
}

func TestKnownExportRecognizesAllCurrentAnd0412Variants(t *testing.T) {
	variants := []struct {
		name                       string
		stripRoles, withoutRunMode bool
	}{
		{"declared-managed", false, false},
		{"stripped-managed", true, false},
		{"declared-omitted", false, true},
		{"stripped-omitted", true, true},
	}
	for _, version := range []string{"0.4.12", bundledExtensionVersion} {
		for _, variant := range variants {
			t.Run(version+"/"+variant.name, func(t *testing.T) {
				config, err := fakeConfiguration(version)
				if err != nil {
					t.Fatal(err)
				}
				if variant.stripRoles {
					config = defaultRolesRe.ReplaceAll(config, nil)
				}
				if variant.withoutRunMode {
					config = defaultRunModeRe.ReplaceAll(config, nil)
				}
				dir := t.TempDir()
				if !fakeExport(dir, config, "2.20") {
					t.Fatal("could not read the native fixture")
				}
				want := extensionContent{version, variant.stripRoles, variant.withoutRunMode}
				if got := knownExport(dir, "2.20"); got != want {
					t.Fatalf("classified native fixture as %+v, want %+v", got, want)
				}
			})
		}
	}
}

func TestKnownExportRejectsMixedVersions(t *testing.T) {
	const format = "2.20"
	const modulePath = "HTTPServices/MCPService/Ext/Module.bsl"
	oldConfig, err := fakeConfiguration("0.4.12")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name          string
		base, replace []byte
		intermediate  bool
	}{
		{"old module", []byte(shippedConfiguration(t)), oldConfig, false},
		{"new module", oldConfig, []byte(shippedConfiguration(t)), false},
		{"intermediate 0.4.12 module", oldConfig, []byte(shippedConfiguration(t)), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, replacement := t.TempDir(), t.TempDir()
			if !fakeExport(dir, test.base, format) || !fakeExport(replacement, test.replace, format) {
				t.Fatal("could not read native fixtures of both versions")
			}
			module, err := os.ReadFile(filepath.Join(replacement, modulePath))
			if err != nil {
				t.Fatal(err)
			}
			if test.intermediate {
				module = bytes.ReplaceAll(module, []byte("0.4.13"), []byte("0.4.12"))
			}
			if err := os.WriteFile(filepath.Join(dir, modulePath), module, 0600); err != nil {
				t.Fatal(err)
			}
			if got := knownExport(dir, format); got.version != "" {
				t.Fatalf("classified the mixed export as %+v", got)
			}
		})
	}
}

func TestKnownExportRejectsMissingDesignerIndex(t *testing.T) {
	dir := t.TempDir()
	if !fakeExport(dir, []byte(shippedConfiguration(t)), "2.20") {
		t.Fatal("could not read the native fixture")
	}
	if err := os.Remove(filepath.Join(dir, "ConfigDumpInfo.xml")); err != nil {
		t.Fatal(err)
	}
	if got := knownExport(dir, "2.20"); got.version != "" {
		t.Fatalf("classified a six-file export as %+v", got)
	}
}

// TestKnownExportHoldsTheShippedModule: Designer exports the module as it was loaded, with
// a BOM. A module changed without its hash would be installed and then reported as foreign.
func TestKnownExportHoldsTheShippedModule(t *testing.T) {
	const modulePath = "HTTPServices/MCPService/Ext/Module.bsl"
	module, err := extension.Source.ReadFile("src/" + modulePath)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if !fakeExport(dir, []byte(shippedConfiguration(t)), "2.20") {
		t.Fatal("could not read the native fixture")
	}
	exported, err := os.ReadFile(filepath.Join(dir, modulePath))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(exported, append([]byte("\uFEFF"), module...)) {
		t.Fatal("the shipped module differs from the export the installer expects")
	}
}
