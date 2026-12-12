package installer

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWindowsServerPrepareRejectsUnqualifiedInputs(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the Windows GUI installer supports amd64")
	}
	fake := filepath.Join(t.TempDir(), "Подмена Designer.exe")
	if err := os.WriteFile(fake, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		input FirstInstallInput
		field string
	}{
		{"file", FirstInstallInput{Folder: t.TempDir(), Platform: fake}, ""},
		{"update", FirstInstallInput{Server: "localhost", Ref: "Учебная База", Intent: InstallUpdateIntent, Platform: fake}, ""},
		{"role", FirstInstallInput{Server: "localhost", Ref: "Учебная База", Intent: InstallRoleIntent, Platform: fake}, ""},
		{"foreign exe", FirstInstallInput{Server: "localhost", Ref: "Учебная База", Platform: fake}, "platform"},
		{"thin client", FirstInstallInput{Server: "localhost", Ref: "Учебная База", Platform: `C:\Program Files (x86)\1cv8t\8.3.27.2342\bin\1cv8t.exe`}, "platform"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preview, err := PrepareInstall(t.Context(), tc.input)
			if err == nil || preview.Target != nil || preview.PlatformPath != "" {
				t.Fatal("an unqualified target reached the Designer")
			}
			var invalid InvalidFirstInstallInput
			if errors.As(err, &invalid) != (tc.field != "") || invalid.Field != tc.field {
				t.Fatal("the target was refused at the wrong boundary")
			}
		})
	}
}
