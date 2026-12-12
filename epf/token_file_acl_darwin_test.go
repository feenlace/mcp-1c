package epf

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setManagedCodeACL(t *testing.T, path, entry string) {
	t.Helper()
	if err := exec.Command("/bin/chmod", "+a", entry, path).Run(); err != nil {
		t.Fatalf("add synthetic ACL: %v", err)
	}
	t.Cleanup(func() {
		if err := exec.Command("/bin/chmod", "-N", path).Run(); err != nil {
			t.Errorf("clear synthetic ACL: %v", err)
		}
	})
}

func issueManagedCodeWithoutListener(t *testing.T, path string) *Bridge {
	t.Helper()
	bridge, err := NewFromFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Close)
	bridge.mu.Lock()
	err = bridge.issueCode()
	bridge.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return bridge
}

func TestManagedCodeFileDenyOnlyACLAllowsLegacyEnvelope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code")
	legacyCode := strings.Repeat("a", 64)
	if err := os.WriteFile(path, []byte(codeFileHeader+legacyCode+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	setManagedCodeACL(t, path, "everyone deny delete")
	before, err := os.Lstat(path)
	if err != nil || !privateCodeFileInfo(before) {
		t.Fatal("ACL fixture lost its intended Unix mode or ownership")
	}
	bridge := issueManagedCodeWithoutListener(t, path)
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || currentCode(t, path) == legacyCode {
		t.Fatal("the fresh code was not issued on the same legacy file")
	}
	if request(bridge, "POST", "/pair", legacyCode, `{"protocol":1,"identity":"native-owner"}`).Code != 401 {
		t.Fatal("the old code was accepted")
	}
	if pair(t, bridge) == "" {
		t.Fatal("the fresh code did not establish a session")
	}
}

func TestManagedCodeFileGrantACLRefusesBeforeWriting(t *testing.T) {
	t.Run("existing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "code")
		original := []byte(codeFileHeader + strings.Repeat("a", 64) + "\n")
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		setManagedCodeACL(t, path, "everyone allow read")
		if info, err := os.Lstat(path); err != nil || !privateCodeFileInfo(info) {
			t.Fatal("ACL fixture lost its intended Unix mode or ownership")
		}
		if b, err := NewFromFile(path, nil); err == nil {
			b.Close()
			t.Fatal("a file with an ACL that grants access was accepted")
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, original) {
			t.Fatal("refusal altered the old file")
		}
	})
	t.Run("inherited", func(t *testing.T) {
		dir := t.TempDir()
		setManagedCodeACL(t, dir, "everyone allow read,file_inherit,only_inherit")
		path := filepath.Join(dir, "new-code")
		if b, err := NewFromFile(path, nil); err == nil {
			b.Close()
			t.Fatal("an inherited grant was ignored on initial reservation")
		}
		if after, err := os.Lstat(path); err != nil || !privateCodeFileInfo(after) || after.Size() != 0 {
			t.Fatal("the refused new file has data or lacks its intended Unix mode and ownership")
		}
	})
	t.Run("next_issuance", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "code")
		bridge := issueManagedCodeWithoutListener(t, path)
		session := pair(t, bridge)
		before := currentCode(t, path)
		setManagedCodeACL(t, path, "everyone allow read")
		if request(bridge, "DELETE", "/session", session, "").Code != 503 || bridge.pairing != "" || bridge.session != "" {
			t.Fatal("Stop left authority after the ACL refusal")
		}
		if currentCode(t, path) != before {
			t.Fatal("the refused issuance altered the file")
		}
	})
}

func TestManagedCodeFileRejectsMalformedACLReply(t *testing.T) {
	reply := make([]byte, attrReferenceHeader+fileSecurityHeader+2*aclEntrySize)
	native := binary.NativeEndian
	native.PutUint32(reply[:4], uint32(len(reply)))
	native.PutUint32(reply[4:8], attrReferenceHeader-4)
	native.PutUint32(reply[8:12], uint32(len(reply)-attrReferenceHeader))
	body := reply[attrReferenceHeader:]
	native.PutUint32(body[:4], fileSecurityMagic)
	native.PutUint32(body[36:40], 2)
	first := fileSecurityHeader + aceFlagsOffset
	second := first + aclEntrySize
	native.PutUint32(body[first:first+4], aceDeny|(1<<4))
	native.PutUint32(body[second:second+4], aceDeny)
	if !denyOnlyCodeFileACL(reply) {
		t.Fatal("complete deny-only list was refused")
	}
	if denyOnlyCodeFileACL(reply[:len(reply)-1]) {
		t.Fatal("truncated reply was accepted")
	}
	native.PutUint32(body[second:second+4], 0xf)
	if denyOnlyCodeFileACL(reply) {
		t.Fatal("unknown trailing entry kind was accepted")
	}
	native.PutUint32(body[second:second+4], 1)
	if denyOnlyCodeFileACL(reply) {
		t.Fatal("trailing grant after a deny was accepted")
	}
}
