//go:build darwin && arm64

package configure

import (
	"encoding/binary"
	"testing"
)

func TestClaudeDefaultLaunchArgv(t *testing.T) {
	const program = "/Users/fixture/.local/share/claude/versions/" + qualifiedClaudeVersion
	for _, tc := range []struct {
		name string
		argc uint32
		body string
		want bool
	}{
		{"default", 1, program + "\x00\x00claude\x00VAR=other data\x00", true},
		{"session settings", 3, program + "\x00claude\x00--settings\x00policy.json\x00", false},
		{"session settings source", 3, program + "\x00claude\x00--setting-sources\x00user\x00", false},
		{"unexpected option", 2, program + "\x00claude\x00--future-option\x00", false},
		{"unexpected executable", 1, "/tmp/claude\x00claude\x00", false},
		{"truncated record", 1, program + "\x00claude", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := binary.NativeEndian.AppendUint32(nil, tc.argc)
			if got := claudeArglessExecutable(append(data, tc.body...), program); got != tc.want {
				t.Fatalf("default launch = %t, want %t", got, tc.want)
			}
		})
	}
}
