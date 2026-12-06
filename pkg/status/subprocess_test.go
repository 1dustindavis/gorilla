package status

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/subprocess"
)

func TestCheckAppxRejectsTruncatedVersionOutput(t *testing.T) {
	previous := runProcess
	runProcess = func(*exec.Cmd) (subprocess.Result, error) {
		return subprocess.Result{Stdout: "1.2", StdoutTruncated: true}, nil
	}
	t.Cleanup(func() { runProcess = previous })

	_, _, err := checkAppxEvidence(appxCheckInstalled, "install")
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("error = %v, want clear truncation error", err)
	}
}
