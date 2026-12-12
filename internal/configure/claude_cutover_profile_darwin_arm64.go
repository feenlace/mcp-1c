//go:build darwin && arm64

package configure

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type claudeCutoverState struct {
	server                        string
	userEnabled, effectiveEnabled bool
}

type claudeMCPRecords struct {
	McpServers map[string]json.RawMessage
}

func (cli claudeCutoverCLI) inspect(ctx context.Context, r registration, pin claudeBootstrapPin, marker string) (claudeCutoverState, error) {
	state, err := cli.readMCPEntries(r, marker)
	if err != nil {
		return state, err
	}
	var settings claudeSettings
	if err := readClaudeJSON(filepath.Join(cli.root, "settings.json"), &settings); err != nil {
		return state, errClaudeTarget
	}
	var explicit bool
	state.userEnabled, explicit = settings.EnabledPlugins[claudePackageID]
	if !explicit {
		return state, errClaudeTarget
	}
	out, _, err := cli.invoke(ctx, false, "plugin", "list", "--json")
	var entries []struct {
		ID, Version, Scope, InstallPath string
		Enabled                         bool
	}
	if err != nil || json.Unmarshal(out, &entries) != nil {
		return state, errClaudeTarget
	}
	installed := filepath.Join(cli.root, "plugins", "cache", "feenlace", claudePackageName, pin.Version)
	count := 0
	for _, entry := range entries {
		if entry.ID != claudePackageID {
			continue
		}
		if entry.Version != pin.Version || entry.Scope != "user" || entry.InstallPath != installed {
			return state, errClaudeTarget
		}
		count++
		state.effectiveEnabled = entry.Enabled
	}
	if count != 1 || !claudePinnedFiles(installed, pin) || !claudeNoPackageOverride(cli.project, cli.root) {
		return state, errClaudeTarget
	}
	return state, nil
}

func claudePinnedFiles(installed string, pin claudeBootstrapPin) bool {
	physical, err := filepath.EvalSymlinks(installed)
	if err != nil || physical != installed {
		return false
	}
	for _, item := range []struct{ folder, name, sha string }{
		{pluginMetadataDir, pluginManifestFile, pin.ManifestSHA}, {"bin", "launch.sh", pin.LauncherSHA},
	} {
		dir, err := openClientRoot(filepath.Join(installed, item.folder))
		if err != nil {
			return false
		}
		content, err := readShortcutFile(dir, item.name, 128<<10)
		dir.Close()
		if err != nil || digest(content) != item.sha {
			return false
		}
	}
	return true
}

func (cli claudeCutoverCLI) readMCPEntries(r registration, marker string) (claudeCutoverState, error) {
	var state claudeCutoverState
	var user struct {
		claudeMCPRecords
		Projects map[string]claudeMCPRecords
	}
	if cli.target != nil {
		snapshot, err := cli.target.read()
		if err != nil || snapshot.id != "" && json.Unmarshal(snapshot.data, &user) != nil {
			return state, errClaudeTarget
		}
	} else {
		path, err := claudeConfigPath(cli.home, "")
		if err != nil || readClaudeJSON(path, &user) != nil {
			return state, errClaudeTarget
		}
	}
	if user.hasHTTPAlias(r.endpoint) {
		return state, errClaudeTarget
	}
	for dir := cli.project; ; dir = filepath.Dir(dir) {
		var project claudeMCPRecords
		if err := readClaudeJSON(filepath.Join(dir, ".mcp.json"), &project); err != nil ||
			project.McpServers[claudeCutoverName] != nil || user.Projects[dir].McpServers[claudeCutoverName] != nil ||
			project.hasHTTPAlias(r.endpoint) || user.Projects[dir].hasHTTPAlias(r.endpoint) {
			return state, errClaudeTarget
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	var managed claudeMCPRecords
	if err := readClaudeJSON(filepath.Join(claudeManagedDirectory, "managed-mcp.json"), &managed); err != nil ||
		managed.McpServers[claudeCutoverName] != nil || managed.hasHTTPAlias(r.endpoint) {
		return state, errClaudeTarget
	}
	var direct bool
	if native := user.McpServers[claudeCutoverName]; native != nil {
		if marker == "" && cli.target != nil {
			entry, valid := claudeHTTPEntry(native)
			if valid && entry.URL == r.endpoint && len(entry.Headers) == 1 {
				stamp, _ := json.Marshal(entry)
				receipt, err := loadReceipt(r.claudeDirectReceipt(cli.target))
				direct = err == nil && receipt.Content == digest(stamp)
			}
		}
		if !direct && !exactClaudeHTTP(native, r.endpoint, marker) {
			return state, errClaudeTarget
		}
		state.server = claudeCutoverName
	}
	legacy, err := cli.legacyEntry(r)
	if err != nil || legacy && state.server != "" && !direct {
		return state, errClaudeTarget
	}
	if legacy && !direct {
		state.server = claudeGUIName
	}
	occupied, err := claudeNameTaken(cli.root, claudeCutoverName)
	if err != nil || occupied {
		return state, errClaudeTarget
	}
	return state, nil
}

func (records claudeMCPRecords) hasHTTPAlias(endpoint string) bool {
	for name, raw := range records.McpServers {
		if name == claudeCutoverName {
			continue
		}
		var server struct{ Type, URL string }
		if json.Unmarshal(raw, &server) == nil && server.Type == "http" && server.URL == endpoint {
			return true
		}
	}
	return false
}

func (cli claudeCutoverCLI) legacyEntry(r registration) (bool, error) {
	skills, err := openPluginDir(cli.dir, "skills")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer skills.Close()
	names, err := skills.Readdirnames(-1)
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if name == claudeCutoverName || !clientName.MatchString(name) {
			continue
		}
		candidate := r
		candidate.name = name
		if match, _ := claudeGUIManifest(skills, candidate); match {
			return false, errClaudeTarget
		}
	}
	return claudeGUIManifest(skills, r)
}

func claudeGUIManifest(skills *os.File, r registration) (bool, error) {
	plugin, err := openPluginDir(skills, r.name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer plugin.Close()
	metadata, err := openPluginDir(plugin, pluginMetadataDir)
	if err != nil {
		return false, err
	}
	defer metadata.Close()
	if _, match := manifestAt(metadata, r.manifest()); !match || !soleChild(plugin, pluginMetadataDir) || !soleChild(metadata, pluginManifestFile) {
		return false, errClaudeTarget
	}
	return true, nil
}

const claudeManagedDirectory = "/Library/Application Support/ClaudeCode"

func claudeNoPackageOverride(project, userRoot string) bool {
	userSettings := filepath.Join(userRoot, "settings.json")
	userFile, err := os.Lstat(userSettings)
	if err != nil || !userFile.Mode().IsRegular() {
		return false
	}
	check := func(path string) bool {
		if path == userSettings {
			// With HOME as the selected cwd, Claude's project and user
			// lookup reach the same settings.json. Keep checking settings.local.json.
			actual, err := os.Lstat(path)
			return err == nil && actual.Mode().IsRegular() && os.SameFile(userFile, actual)
		}
		var value claudeSettings
		if err := readClaudeJSON(path, &value); err != nil {
			return false
		}
		_, configured := value.EnabledPlugins[claudePackageID]
		return !configured && len(value.PolicyHelper) == 0
	}
	for dir := project; ; dir = filepath.Dir(dir) {
		if !check(filepath.Join(dir, ".claude", "settings.json")) || !check(filepath.Join(dir, ".claude", "settings.local.json")) {
			return false
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if !check(filepath.Join(claudeManagedDirectory, "managed-settings.json")) {
		return false
	}
	fragmentDir := filepath.Join(claudeManagedDirectory, "managed-settings.d")
	entries, err := os.ReadDir(fragmentDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".json" && !check(filepath.Join(fragmentDir, entry.Name())) {
			return false
		}
	}
	return true
}

func readClaudeJSON(path string, value any) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<20 {
		return errClaudeTarget
	}
	return readOptionalJSON(path, value)
}
