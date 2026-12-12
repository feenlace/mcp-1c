package configure

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const pluginMetadataDir = ".claude-plugin"
const pluginManifestFile = "plugin.json"

type claudeSettings struct {
	EnabledPlugins      map[string]bool
	Customization       json.RawMessage `json:"strictPluginOnlyCustomization"`
	StrictMarketplaces  *[]marketSource `json:"strictKnownMarketplaces"`
	BlockedMarketplaces []marketSource
	PolicyHelper        json.RawMessage
}

type marketSource struct {
	Source string
}

func readOptionalJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil
	}
	if data[0] != '{' {
		return errors.New("expected a JSON object")
	}
	return json.Unmarshal(data, value)
}

func skillsSource(sources []marketSource) bool {
	for _, source := range sources {
		if source.Source == "skills-dir" {
			return true
		}
	}
	return false
}

func claudeNameTaken(root, name string) (bool, error) {
	skills := filepath.Join(root, "skills")
	entries, err := os.ReadDir(skills)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() == name || strings.HasPrefix(entry.Name(), ".") || (!entry.IsDir() && entry.Type()&os.ModeSymlink == 0) {
			continue
		}
		same, err := claudeManifestHasName(filepath.Join(skills, entry.Name()), name)
		if same || err != nil {
			return same, err
		}
	}
	var installed struct {
		Plugins map[string][]struct{ InstallPath string }
	}
	if err := readOptionalJSON(filepath.Join(root, "plugins", "installed_plugins.json"), &installed); err != nil {
		return false, err
	}
	for id, entries := range installed.Plugins {
		if pluginName, _, _ := strings.Cut(id, "@"); pluginName == name {
			return true, nil
		}
		for _, entry := range entries {
			if !filepath.IsAbs(entry.InstallPath) {
				continue
			}
			same, err := claudeManifestHasName(entry.InstallPath, name)
			if same || err != nil {
				return same, err
			}
		}
	}
	return false, nil
}

func claudeManifestHasName(root, name string) (bool, error) {
	var manifest struct{ Name string }
	err := readOptionalJSON(filepath.Join(root, pluginMetadataDir, pluginManifestFile), &manifest)
	return manifest.Name == name, err
}

func claudePolicy(dir, name string, user map[string]bool) (bool, error) {
	key := name + "@skills-dir"
	enabled, explicit := user[key]
	var strictListed, strictAllows, blocked, pluginOnly bool
	var rawCustomization, policyHelper json.RawMessage

	read := func(path string) error {
		var policy claudeSettings
		if err := readOptionalJSON(path, &policy); err != nil {
			return err
		}
		if value, ok := policy.EnabledPlugins[key]; ok {
			enabled, explicit = value, true
		}
		if policy.StrictMarketplaces != nil {
			strictListed = true
			strictAllows = strictAllows || skillsSource(*policy.StrictMarketplaces)
		}
		blocked = blocked || skillsSource(policy.BlockedMarketplaces)
		if len(policy.PolicyHelper) != 0 {
			policyHelper = policy.PolicyHelper
		}
		if value := policy.Customization; len(value) != 0 {
			if len(rawCustomization) != 0 && rawCustomization[0] == '[' && value[0] == '[' {
				var previous, next []string
				if json.Unmarshal(rawCustomization, &previous) != nil || json.Unmarshal(value, &next) != nil {
					return errors.New("invalid plugin-only customization policy")
				}
				rawCustomization, _ = json.Marshal(append(previous, next...))
			} else {
				rawCustomization = value
			}
		}
		return nil
	}
	if err := read(filepath.Join(dir, "managed-settings.json")); err != nil {
		return false, err
	}
	fragments := filepath.Join(dir, "managed-settings.d")
	entries, err := os.ReadDir(fragments)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := read(filepath.Join(fragments, entry.Name())); err != nil {
			return false, err
		}
	}
	if len(policyHelper) != 0 && !bytes.Equal(policyHelper, []byte("null")) {
		return false, errors.New("external policy helper determines effective Claude settings")
	}
	if len(rawCustomization) != 0 && json.Unmarshal(rawCustomization, &pluginOnly) != nil {
		var restricted []string
		if err := json.Unmarshal(rawCustomization, &restricted); err != nil {
			return false, err
		}
		pluginOnly = len(restricted) != 0
	}
	return (explicit && !enabled) || blocked || (strictListed && !strictAllows) || pluginOnly, nil
}
