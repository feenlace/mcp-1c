package configure

import (
	"io"
	"os"
	"os/exec"
	"testing"
)

func TestShortcutCommitDecisionSurvivesLateOpenerFailure(t *testing.T) {
	// Use a real inherited pipe and a child that deliberately returns a failing
	// exit status after reading it. Reaping cannot undo the decision on that pipe.
	for _, step := range []struct {
		confirmed, expired, committed bool
	}{
		{false, false, false},
		{true, true, false},
		{true, false, true},
	} {
		decision, acknowledge, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sh", "-c", `trap '' TERM; printf ready; answer=$(/bin/cat <&3); [ "$answer" != commit ]; exit $?`)
		cmd.ExtraFiles = []*os.File{decision}
		ready, err := cmd.StdoutPipe()
		if err != nil {
			decision.Close()
			acknowledge.Close()
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			decision.Close()
			acknowledge.Close()
			t.Fatal(err)
		}
		decision.Close()
		if _, err := io.ReadFull(ready, make([]byte, len("ready"))); err != nil {
			acknowledge.Close()
			_ = cmd.Wait()
			t.Fatal(err)
		}
		if result := finishShortcutCommit(cmd, acknowledge, step.confirmed, step.expired); result != step.committed {
			t.Fatalf("commit decision for %v became %t", step, result)
		}
		expectedExit := 0
		if step.committed {
			expectedExit = 1
		}
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != expectedExit {
			t.Fatalf("child did not observe the expected pipe decision %t", step.committed)
		}
	}
}
