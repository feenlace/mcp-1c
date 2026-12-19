package installer

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/feenlace/mcp-1c/extension"
)

// Native hierarchical exports used by the fake, organized by extension version.
//
//go:embed testdata/open-native-exports.zip
var fakeExports []byte

func fakeArg(args []string, name string) string {
	for i, arg := range args {
		if arg == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func writeFakeReceipt(path, data string) {
	if path != "" {
		_ = os.WriteFile(path, []byte("\xef\xbb\xbf"+data), 0600)
	}
}

func serveFakeReadback(dir, mode, op string, args []string) (int, bool) {
	outPath := fakeArg(args, "/Out")
	resultPath := fakeArg(args, "/DumpResult")
	output := fakeArg(args, op)
	finish := func(rc int, log string) (int, bool) {
		writeFakeReceipt(outPath, log)
		if mode != "missing-result" {
			writeFakeReceipt(resultPath, strconv.Itoa(rc))
		}
		return rc, true
	}
	edited, editErr := os.ReadFile(filepath.Join(dir, fakeInfobaseFile))
	switch op {
	case "/DumpDBCfgList":
		if mode == "duplicate-name" {
			return finish(0, extensionName+"\r\n"+strings.ToLower(extensionName)+"\r\n")
		}
		if mode == "catalog-error" {
			return finish(1, "Неверный пароль RELEASE_TEST_SECRET")
		}
		if mode == "catalog-access-denied" {
			return finish(1, "Недостаточно прав доступа!")
		}
		if mode == "catalog-user-unknown" {
			return finish(1, "Пользователь ИБ не идентифицирован")
		}
		if editErr == nil {
			return finish(0, "OtherExtension\r\n"+extensionName+"\r\n")
		}
		return finish(0, "OtherExtension\r\n")
	case "/DumpCfg", "/DumpDBCfg":
		content, readErr := edited, editErr
		if op == "/DumpDBCfg" {
			content, readErr = os.ReadFile(filepath.Join(dir, "applied.xml"))
			if os.IsNotExist(readErr) && editErr == nil {
				_ = os.WriteFile(output, []byte(emptyAppliedCFE), 0600)
				return finish(1, "Файл не обнаружен 'v8srvr:fixture/ConfigCAS/"+strings.Repeat("0", 40)+"'")
			}
		}
		if readErr != nil {
			switch mode {
			case "output-error":
				return finish(1, "Not a directory")
			case "mixed-absence":
				return finish(1, missingExtensionLog+"\r\nНеверный пароль RELEASE_TEST_SECRET")
			case "partial-absence":
				_ = os.WriteFile(output, []byte(emptyAppliedCFE), 0600)
			}
			return finish(1, missingExtensionLog)
		}
		if op == "/DumpCfg" && mode == "runmode-cfe-drift" &&
			countFakeCalls(dir, "/UpdateDBCfg") == 1 && !readFakeFileExists(dir, "applied.xml") {
			// Nothing in the source changed. DESIGNER reserialized the editor CFE after refusing Apply.
			content = append(content, []byte(" different container bytes")...)
		}
		if err := os.WriteFile(output, append([]byte(emptyAppliedCFE[:4]), content...), 0600); err != nil {
			return finish(1, "write failed")
		}
		return finish(0, savedExtensionLog+"\r\n")
	case "/DumpConfigToFiles":
		if mode == "hold-after-apply" && countFakeCalls(dir, "/UpdateDBCfg") > 0 {
			holdFakeLoad(dir)
		}
		if !fakeExport(output, edited, readFakeFile(dir, "native-xml-format")) {
			return finish(1, "export failed")
		}
		if mode == "remove-before-apply" {
			_ = os.Remove(os.Getenv("MCP_1C_FAKE_PLATFORM_LINK"))
		}
		return finish(0, "")
	}
	return 0, false
}

func fakeExport(dir string, edited []byte, format string) bool {
	files, err := zip.NewReader(bytes.NewReader(fakeExports), int64(len(fakeExports)))
	if err != nil {
		return false
	}
	var version string
	switch sourceVersion := extractXMLTag(string(edited), "Version"); sourceVersion {
	case "0.4.8":
		version = "published-0.4.8"
	case "0.4.10":
		version = "current"
	case "0.4.11", "0.4.12":
		version = "bundled-" + sourceVersion
	default:
		return false
	}
	roles := bytes.Contains(edited, []byte("<DefaultRoles>"))
	runMode := bytes.Contains(edited, []byte("<DefaultRunMode>"))
	for _, entry := range files.File {
		folder, name, _ := strings.Cut(entry.Name, "/")
		if folder != version {
			continue
		}
		data, err := fs.ReadFile(files, entry.Name)
		if err != nil {
			return false
		}
		if name == "Configuration.xml" {
			if (version == "bundled-0.4.11" || version == "bundled-0.4.12") && (!roles || !runMode) {
				role, mode := "declared", "managed"
				if !roles {
					role = "stripped"
				}
				if !runMode {
					mode = "omitted"
				}
				data, err = fs.ReadFile(files, version+"-variants/"+role+"-"+mode+".xml")
				if err != nil {
					return false
				}
			} else {
				if !roles {
					data = defaultRolesRe.ReplaceAll(data, nil)
				}
				if !runMode {
					data = defaultRunModeRe.ReplaceAll(data, nil)
				}
			}
		}
		if name == "HTTPServices/MCPService/Ext/Module.bsl" && bytes.Contains(edited, []byte("foreign")) {
			data = append(data, []byte("\n// foreign change\n")...)
		}
		if format != "" && strings.HasSuffix(name, ".xml") {
			data = bytes.Replace(data, []byte(` version="2.20"`), []byte(` version="`+format+`"`), 1)
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, data, 0600) != nil {
			return false
		}
	}
	return true
}

func holdFakeLoad(dir string) {
	started := filepath.Join(dir, "held-load-ready")
	_ = os.WriteFile(started, []byte("ready"), 0600)
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		if readFakeFileExists(dir, "held-load-release") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func seedFakeTarget(dir, version string, editorOnly, foreign bool) error {
	cfg, err := fakeConfiguration(version)
	if err != nil {
		return err
	}
	if foreign {
		cfg = append(cfg, []byte("\n<!-- foreign -->\n")...)
	}
	if err := os.WriteFile(filepath.Join(dir, fakeInfobaseFile), cfg, 0600); err != nil || editorOnly {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "applied.xml"), cfg, 0600)
}

func fakeConfiguration(version string) ([]byte, error) {
	cfg, err := extension.Source.ReadFile("src/Configuration.xml")
	if err != nil {
		return nil, err
	}
	initialVersion := extractXMLTag(string(cfg), "Version")
	if initialVersion == "" || version == "" {
		return nil, fmt.Errorf("fixture requires initial and target extension versions")
	}
	cfg = bytes.Replace(cfg, []byte("<Version>"+initialVersion+"</Version>"), []byte("<Version>"+version+"</Version>"), 1)
	if actual := extractXMLTag(string(cfg), "Version"); actual != version {
		return nil, fmt.Errorf("fixture version is %s, expected %s", actual, version)
	}
	return cfg, nil
}
