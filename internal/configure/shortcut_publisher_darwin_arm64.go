package configure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Local acceptance builds pin their frozen publisher at link time.
var shortcutPublisherAPI = "https://api.github.com/repos/feenlace/mcp-1c"
var shortcutPublisherGit = "https://github.com/feenlace/mcp-1c.git"

var errShortcutPublisher = errors.New("Не удалось подтвердить обновление в официальном каталоге Feenlace. Ярлык сохранён")
var errShortcutCurrent = errors.New("В установленном пакете Codex уже используется текущая версия ярлыка")
var publisherCommit = regexp.MustCompile(`^[a-f0-9]{40}$`)
var publisherTagLine = regexp.MustCompile(`(?m)^tag='(v[0-9]+\.[0-9]+\.[0-9]+)'$`)
var publisherSHALine = regexp.MustCompile(`(?m)^expected='([a-f0-9]{64})'$`)

func installedCodexUpdateVersion(ctx context.Context, cli installedCLI) string {
	out, _, err := cli.call(ctx, false, "plugin", "list", "--marketplace", "feenlace", "--json")
	if err != nil {
		return ""
	}
	var result struct {
		Installed []struct {
			PluginID, Version, MarketplaceName string
			Installed, Enabled                 bool
			Source                             struct{ Source, Path string }
			MarketplaceSource                  struct{ SourceType, Source string }
		}
	}
	if json.Unmarshal(out, &result) != nil {
		return ""
	}
	packageSource := filepath.Join(cli.root, ".tmp", "marketplaces", "feenlace", "plugins", codexMarketplacePlugin)
	var version string
	for _, plugin := range result.Installed {
		if plugin.PluginID != codexMarketplacePlugin+"@feenlace" {
			continue
		}
		if version != "" || !plugin.Enabled || !plugin.Installed || plugin.MarketplaceName != "feenlace" ||
			!codexPackageVersion.MatchString(plugin.Version) || plugin.Source.Source != "local" ||
			plugin.Source.Path != packageSource || plugin.MarketplaceSource.SourceType != "git" ||
			plugin.MarketplaceSource.Source != shortcutPublisherGit {
			return ""
		}
		version = plugin.Version
	}
	return version
}

func readPublisherJSON(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, shortcutPublisherAPI+path, nil)
	if err != nil {
		return errShortcutPublisher
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Feenlace-mcp-1c")
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(req)
	if err != nil {
		return errShortcutPublisher
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(dst) != nil {
		return errShortcutPublisher
	}
	return nil
}

// Verify the exact installed bytes against one independently pinned publisher tree.
func verifiedShortcutCandidate(ctx context.Context, cli installedCLI, current shortcutPackage) (shortcutPackage, []byte, error) {
	version := installedCodexUpdateVersion(ctx, cli)
	var head struct {
		Ref    string
		Object struct{ Type, SHA string }
	}
	if version == "" || readPublisherJSON(ctx, "/git/ref/heads/main", &head) != nil ||
		head.Ref != "refs/heads/main" || head.Object.Type != "commit" || !publisherCommit.MatchString(head.Object.SHA) {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	published := func(path string) ([]byte, error) {
		var file struct {
			Type, Encoding string
			Content        []byte
		}
		if readPublisherJSON(ctx, "/contents/"+path+"?ref="+head.Object.SHA, &file) != nil ||
			file.Type != "file" || file.Encoding != "base64" || len(file.Content) > 64<<10 {
			return nil, errShortcutPublisher
		}
		return file.Content, nil
	}
	catalog, err := published(".claude-plugin/marketplace.json")
	var marketplace struct {
		Name    string
		Plugins []struct{ Name, Source, Version string }
	}
	if err != nil || json.Unmarshal(catalog, &marketplace) != nil || marketplace.Name != "feenlace" {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	packageRoot := "plugins/" + codexMarketplacePlugin
	matches := 0
	for _, plugin := range marketplace.Plugins {
		if plugin.Name == codexMarketplacePlugin && plugin.Source == "./"+packageRoot && plugin.Version == version {
			matches++
		}
	}
	dir := filepath.Join(codexPackageCache(cli.root), version)
	if physical, err := filepath.EvalSymlinks(dir); matches != 1 || err != nil || physical != dir {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	var launcher []byte
	for _, path := range []string{".codex-plugin/plugin.json", ".claude-plugin/plugin.json", "bin/launch.sh"} {
		ref, a := published(packageRoot + "/" + path)
		installed, b := readCodexPackageFile(filepath.Join(dir, filepath.Dir(path)), filepath.Base(path))
		if a != nil || b != nil || !bytes.Equal(ref, installed) {
			return shortcutPackage{}, nil, errShortcutPublisher
		}
		if path == "bin/launch.sh" {
			launcher = installed
		}
	}
	tag := publisherTagLine.FindSubmatch(launcher)
	hash := publisherSHALine.FindSubmatch(launcher)
	if len(tag) != 2 || len(hash) != 2 {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	p := shortcutPackage{Tag: string(tag[1]), SHA: string(hash[1])}
	before, err := readCodexConfig(cli.dir)
	verified, pinned := pinnedCodexPackage(cli.root, version, p)
	if err != nil || !pinned || verified.launcherHash != digest(launcher) {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	if _, _, installed := verified.installed(before, cli.root); !installed {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	if !newerShortcutRelease(p.Tag, current.Tag) {
		return shortcutPackage{}, nil, errShortcutCurrent
	}
	var release struct {
		TagName           string `json:"tag_name"`
		Draft, Prerelease bool
		Assets            []struct{ Name, Digest string }
	}
	if readPublisherJSON(ctx, "/releases/tags/"+url.PathEscape(p.Tag), &release) != nil ||
		release.TagName != p.Tag || release.Draft || release.Prerelease {
		return shortcutPackage{}, nil, errShortcutPublisher
	}
	for _, asset := range release.Assets {
		if asset.Name == packageAsset && asset.Digest == "sha256:"+p.SHA {
			return p, launcher, nil
		}
	}
	return shortcutPackage{}, nil, errShortcutPublisher
}

func newerShortcutRelease(candidate, installed string) bool {
	a := strings.Split(strings.TrimPrefix(candidate, "v"), ".")
	b := strings.Split(strings.TrimPrefix(installed, "v"), ".")
	for i := range a {
		next, first := strconv.ParseUint(a[i], 10, 64)
		current, second := strconv.ParseUint(b[i], 10, 64)
		if first != nil || second != nil {
			return false
		}
		if next != current {
			return next > current
		}
	}
	return false
}
