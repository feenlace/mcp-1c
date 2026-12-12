package configure

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaudePolicyReadsManagedFragments(t *testing.T) {
	root := t.TempDir()
	fragments := filepath.Join(root, "managed-settings.d")
	if err := os.Mkdir(fragments, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "managed-settings.json"), `{"enabledPlugins":{"fixture@skills-dir":true},"cleanupPeriodDays":7}`)
	write(filepath.Join(fragments, ".ignored.json"), `{"blockedMarketplaces":[{"source":"skills-dir"}]}`)
	write(filepath.Join(fragments, "10-unrelated.json"), `{"permissions":{"deny":["Read(./synthetic)"]}}`)
	blocked, err := claudePolicy(root, "fixture", nil)
	if blocked || err != nil {
		t.Fatalf("unrelated and hidden policy docs prevented installation: %v", err)
	}
	restriction := filepath.Join(fragments, "20-marketplace.json")
	write(restriction, `{"strictKnownMarketplaces":[{"source":"github","repo":"example/fixture"}]}`)
	blocked, err = claudePolicy(root, "fixture", nil)
	if !blocked || err != nil {
		t.Fatalf("file fragment did not block skills-dir: %v", err)
	}
	write(filepath.Join(fragments, "30-skills.json"), `{"strictKnownMarketplaces":[{"source":"skills-dir"}]}`)
	blocked, err = claudePolicy(root, "fixture", nil)
	if blocked || err != nil {
		t.Fatalf("merged file allowlist did not preserve the later source: %v", err)
	}
	write(restriction, `{"policyHelper":{"path":"/synthetic-policy-helper"}}`)
	if _, err := claudePolicy(root, "fixture", nil); err == nil {
		t.Fatal("external policy silently treated as known")
	}
}
