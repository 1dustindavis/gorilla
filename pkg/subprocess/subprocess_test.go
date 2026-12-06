package subprocess

import (
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestRunDrainsLongAndInterleavedOutput(t *testing.T) {
	cmd := helperCommand(t, "interleaved")
	result, err := Run(cmd)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}

	wantStdout := strings.Repeat("o", 70*1024)
	wantStderr := strings.Repeat("e", 70*1024)
	if result.Stdout != wantStdout || result.Stderr != wantStderr {
		t.Fatalf("captured lengths = stdout %d, stderr %d; want %d each", len(result.Stdout), len(result.Stderr), 70*1024)
	}
	if result.StdoutTruncated || result.StderrTruncated {
		t.Fatalf("unexpected truncation: %+v", result)
	}
}

func TestRunContinuesDrainingAfterCaptureLimit(t *testing.T) {
	cmd := helperCommand(t, "truncate")
	result, err := Run(cmd)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if len(result.Stdout) != CaptureLimit || len(result.Stderr) != CaptureLimit {
		t.Fatalf("captured lengths = stdout %d, stderr %d; want %d each", len(result.Stdout), len(result.Stderr), CaptureLimit)
	}
	if !result.StdoutTruncated || !result.StderrTruncated {
		t.Fatalf("truncation not exposed: %+v", result)
	}
}

func TestRunPreservesStartError(t *testing.T) {
	cmd := exec.Command("gorilla-definitely-missing-subprocess-test-command")
	_, err := Run(cmd)
	if _, ok := err.(*exec.Error); !ok {
		t.Fatalf("error = %T %v, want *exec.Error", err, err)
	}
}

func TestRunPreservesExitError(t *testing.T) {
	cmd := helperCommand(t, "exit")
	_, err := Run(cmd)
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 23 {
		t.Fatalf("error = %T %v, want exit code 23", err, err)
	}
}

func TestPowerShellArguments(t *testing.T) {
	base := []string{"-NoProfile", "-NoLogo", "-NonInteractive", "-ExecutionPolicy", "Bypass"}
	if got, want := PowerShellFileArguments(`C:\cache\check.ps1`), append(append([]string(nil), base...), "-File", `C:\cache\check.ps1`); !reflect.DeepEqual(got, want) {
		t.Fatalf("file arguments = %#v, want %#v", got, want)
	}
	if got, want := PowerShellCommandArguments("Get-AppxPackage"), append(append([]string(nil), base...), "-Command", "Get-AppxPackage"); !reflect.DeepEqual(got, want) {
		t.Fatalf("command arguments = %#v, want %#v", got, want)
	}
}

func helperCommand(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestSubprocessHelper", "--", mode)
	cmd.Env = append(os.Environ(), "GO_WANT_SUBPROCESS_HELPER=1")
	return cmd
}

func TestSubprocessHelper(t *testing.T) {
	if os.Getenv("GO_WANT_SUBPROCESS_HELPER") != "1" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	switch mode {
	case "interleaved":
		for i := 0; i < 70; i++ {
			_, _ = fmt.Fprint(os.Stdout, strings.Repeat("o", 1024))
			_, _ = fmt.Fprint(os.Stderr, strings.Repeat("e", 1024))
		}
	case "truncate":
		chunk := strings.Repeat("x", 16*1024)
		for i := 0; i < CaptureLimit/(16*1024)+2; i++ {
			_, _ = fmt.Fprint(os.Stdout, chunk)
			_, _ = fmt.Fprint(os.Stderr, chunk)
		}
	case "exit":
		os.Exit(23)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}
