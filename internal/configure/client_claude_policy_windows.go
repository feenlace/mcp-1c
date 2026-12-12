package configure

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const claudePolicyDenied = "Политика Claude Code запрещает это подключение. Обратитесь к администратору."
const claudePolicyUnknown = "Не удалось проверить разрешение Claude Code. Обратитесь к администратору."

func claudeDirectPolicy(home, override, server, endpoint string) string {
	managed := filepath.Join(os.Getenv("ProgramFiles"), "ClaudeCode")
	if !filepath.IsAbs(managed) {
		return claudePolicyUnknown
	}
	root := override
	if root == "" {
		root = filepath.Join(home, ".claude")
	}
	return windowsClaudeMCPPolicy(managed, root, server, endpoint)
}

type claudeMCPPolicyRule struct {
	ServerName, ServerURL string
	ServerCommand         []string
}

type claudeMCPPolicyRules struct {
	AllowedMcpServers          *[]claudeMCPPolicyRule
	DeniedMcpServers           []claudeMCPPolicyRule
	AllowManagedMcpServersOnly bool
	PolicyHelper               json.RawMessage
}

func windowsClaudeMCPPolicy(managed, root, server, endpoint string) string {
	exclusive, err := os.ReadFile(filepath.Join(managed, "managed-mcp.json"))
	if err == nil {
		var document struct{ MCPServers map[string]json.RawMessage }
		if json.Unmarshal(exclusive, &document) != nil || document.MCPServers == nil {
			return claudePolicyUnknown
		}
		return claudePolicyDenied
	}
	if !errors.Is(err, os.ErrNotExist) {
		return claudePolicyUnknown
	}
	for _, hive := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		key, err := registry.OpenKey(hive, `SOFTWARE\Policies\ClaudeCode`, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return claudePolicyUnknown
		}
		value, _, err := key.GetStringValue("Settings")
		key.Close()
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return claudePolicyUnknown
		}
		var settings map[string]json.RawMessage
		if json.Unmarshal([]byte(value), &settings) != nil || len(settings) != 0 {
			// Registry policy can change which local sources apply. Leave its effective
			// combination to the installed client when it has active settings.
			return claudePolicyUnknown
		}
	}
	paths := []string{filepath.Join(root, "settings.json"), filepath.Join(managed, "managed-settings.json")}
	fragments := filepath.Join(managed, "managed-settings.d")
	entries, err := os.ReadDir(fragments)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return claudePolicyUnknown
	}
	for _, entry := range entries {
		if !entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && strings.HasSuffix(entry.Name(), ".json") {
			paths = append(paths, filepath.Join(fragments, entry.Name()))
		}
	}
	var allowSet, hasURL, allowURL, allowName, denied bool
	for _, path := range paths {
		var rules claudeMCPPolicyRules
		if err := readWindowsClaudePolicyRules(path, &rules); err != nil || rules.AllowManagedMcpServersOnly ||
			len(rules.PolicyHelper) != 0 && string(rules.PolicyHelper) != "null" {
			return claudePolicyUnknown
		}
		for _, rule := range rules.DeniedMcpServers {
			name, url, err := rule.matches(server, endpoint)
			if err != nil {
				return claudePolicyUnknown
			}
			denied = denied || name || url
		}
		if rules.AllowedMcpServers == nil {
			continue
		}
		allowSet = true
		for _, rule := range *rules.AllowedMcpServers {
			name, url, err := rule.matches(server, endpoint)
			if err != nil {
				return claudePolicyUnknown
			}
			hasURL = hasURL || rule.ServerURL != ""
			allowURL = allowURL || url
			allowName = allowName || name
		}
	}
	if denied || allowSet && !(allowURL || !hasURL && allowName) {
		return claudePolicyDenied
	}
	return ""
}

func readWindowsClaudePolicyRules(path string, rules *claudeMCPPolicyRules) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return os.ErrInvalid
	}
	return json.Unmarshal(data, rules)
}

func (r claudeMCPPolicyRule) matches(server, endpoint string) (bool, bool, error) {
	if r.ServerURL == "" {
		if r.ServerName == "" && len(r.ServerCommand) == 0 {
			return false, false, os.ErrInvalid
		}
		return r.ServerName == server, false, nil
	}
	if strings.Contains(r.ServerURL, "${") || r.ServerName != "" || len(r.ServerCommand) != 0 {
		return false, false, os.ErrInvalid
	}
	match, err := regexp.MatchString("^"+strings.ReplaceAll(regexp.QuoteMeta(r.ServerURL), `\*`, ".*")+"$", endpoint)
	return false, match, err
}
