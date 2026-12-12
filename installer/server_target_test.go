package installer

import (
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestServerInstallTargetKeepsTheSelectedDesignerAddress(t *testing.T) {
	for _, tc := range []struct{ endpoint, ref string }{
		{"Srv-1C", "TestInfobase"},
		{"Test_Server:1541", "Base"},
		{"node1.Example.Invalid:1541", "Учебная база-2"},
		{"127.0.0.1:25441", "McpGuiOpen_R7_Test"},
	} {
		target, field := ParseServerInstallTarget(tc.endpoint, tc.ref)
		if field != nil {
			t.Fatal(field)
		}
		address := tc.endpoint + "/" + tc.ref
		args := buildDesignerArgs(target.DesignerAddress(), true, "", "", "/tmp/out", "/DumpDBCfgList", "-AllExtensions")
		if !slices.Equal(args[:3], []string{"DESIGNER", "/S", address}) || slices.Contains(args, "/F") {
			t.Fatal("server address did not reach Designer as exactly one /S operand")
		}
		if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
			continue
		}
		file, err := protectedDesignerArgs(t.TempDir(), args)
		if err != nil {
			t.Fatal(err)
		}
		line, err := io.ReadAll(file)
		file.Close()
		if err != nil || !strings.HasPrefix(string(line), `DESIGNER /S "`+address+`" /WA- `) {
			t.Fatal("the protected argument encoder did not preserve the /S operand")
		}
	}
}

func TestServerInstallTargetRejectsAnAmbiguousAddressOrRef(t *testing.T) {
	for _, tc := range []struct{ endpoint, ref, wantField string }{
		{"https://unsafe.example/base", "Test", "server"},
		{"unsafe.example/base", "Test", "server"},
		{`C:\unsafe`, "Test", "server"},
		{"unsafe.example,other.example", "Test", "server"},
		{"unsafe.example:0", "Test", "server"},
		{"unsafe.example:65536", "Test", "server"},
		{"unsafe.example:01541", "Test", "server"},
		{"unsafe.example:", "Test", "server"},
		{"unsafe.example:1541:1542", "Test", "server"},
		{"[::1]:1541", "Test", "server"},
		{"999.0.0.1", "Test", "server"},
		{"example.invalid", "", "ref"},
		{"example.invalid", "unsafe ", "ref"},
		{"example.invalid", "unsafe/", "ref"},
		{"example.invalid", `unsafe\`, "ref"},
		{"example.invalid", `unsafe"`, "ref"},
		{"example.invalid", "unsafe;Usr=other", "ref"},
		{"example.invalid", "unsafe?ref=other", "ref"},
		{"example.invalid", "unsafe%2Fname", "ref"},
		{"example.invalid", "unsafe|name", "ref"},
		{"example.invalid", "unsafe<name>", "ref"},
		{"example.invalid", "unsafe[name]", "ref"},
		{"example.invalid", "unsafe{name}", "ref"},
		{"example.invalid", "unsafe^name`", "ref"},
		{"example.invalid", "unsafe\r\n", "ref"},
		{"example.invalid", "unsafe\u2028name", "ref"},
		{"example.invalid", "unsafe\u2029name", "ref"},
		{"example.invalid", "unsafe\xffname", "ref"},
	} {
		target, field := ParseServerInstallTarget(tc.endpoint, tc.ref)
		if field == nil || field.Field != tc.wantField || strings.Contains(field.Message, "unsafe") || target != (ServerInstallTarget{}) {
			t.Fatalf("expected a safe %s validation error for endpoint %q and ref %q", tc.wantField, tc.endpoint, tc.ref)
		}
	}
}

func TestEquivalentServerInstallAddressesShareTheCLILock(t *testing.T) {
	host := "Test_Server-" + filepath.Base(t.TempDir()) + ".invalid"
	legacy := host + `\Учебная База`
	if got := serverInstallLockIdentity(legacy); got != strings.ToLower(legacy) {
		t.Fatal("ordinary CLI address lost its previous lock key")
	}
	lock, err := lockInstallDatabase(legacy, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, address := range []string{
		strings.ToUpper(host) + "/учебная база",
		host + ":1541/Учебная База",
		host + `:1541\Учебная База`,
	} {
		if held, err := lockInstallDatabase(address, true); err == nil {
			held.Close()
			t.Fatal("equivalent address acquired an independent lock")
		} else if !strings.Contains(err.Error(), "уже выполняется установка") {
			t.Fatal(err)
		}
	}
	for _, address := range []string{host + "/Другая база", host + ":25441/Учебная База", "other-" + host + "/Учебная База"} {
		independent, err := lockInstallDatabase(address, true)
		if err != nil {
			t.Fatal(err)
		}
		independent.Close()
	}
	for _, address := range []string{`C:\legacy\ib`, `host\ref\other`, `host:01541/ref`, `tcp://host/base`} {
		if got := serverInstallLockIdentity(address); got != strings.ToLower(address) {
			t.Fatal("an unqualified CLI target lost its previous key")
		}
	}
}
