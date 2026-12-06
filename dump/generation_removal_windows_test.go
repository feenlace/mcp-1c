package dump

import (
	"fmt"
	"io/fs"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestGenerationClaimBusyCode(t *testing.T) {
	tests := []struct {
		err  error
		want windows.Errno
	}{
		{windows.ERROR_ACCESS_DENIED, windows.ERROR_ACCESS_DENIED},
		{windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION},
		{windows.ERROR_FILE_NOT_FOUND, 0},
		{windows.ERROR_PATH_NOT_FOUND, 0},
		{windows.ERROR_ALREADY_EXISTS, 0},
		{fs.ErrPermission, 0},
	}
	for _, tt := range tests {
		err := fmt.Errorf("claim failed: %w", &os.LinkError{Op: "rename", Err: tt.err})
		if got := generationClaimBusyCode(err); got != tt.want {
			t.Errorf("classifying %v: got %d, want %d", tt.err, uint32(got), uint32(tt.want))
		}
	}
}
