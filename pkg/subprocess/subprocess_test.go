package subprocess

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLimitedBufferBoundaries(t *testing.T) {
	t.Run("exact limit", func(t *testing.T) {
		buffer := newLimitedBuffer(4)
		if n, err := buffer.Write([]byte("1234")); n != 4 || err != nil {
			t.Fatalf("Write = %d, %v; want 4, nil", n, err)
		}
		if got := buffer.String(); got != "1234" || buffer.truncated {
			t.Fatalf("buffer = %q, truncated = %v", got, buffer.truncated)
		}
	})

	t.Run("one byte over", func(t *testing.T) {
		buffer := newLimitedBuffer(4)
		if n, err := buffer.Write([]byte("12345")); n != 5 || err != nil {
			t.Fatalf("Write = %d, %v; want 5, nil", n, err)
		}
		if got := buffer.String(); got != "1234" || !buffer.truncated {
			t.Fatalf("buffer = %q, truncated = %v", got, buffer.truncated)
		}
	})

	t.Run("successive writes after limit", func(t *testing.T) {
		var forwarded bytes.Buffer
		buffer := newLimitedBufferWithWriter(4, &forwarded)
		_, _ = buffer.Write([]byte("1234"))
		_, _ = buffer.Write([]byte("56"))
		_, _ = buffer.Write([]byte("7"))
		if got := buffer.String(); got != "1234" || !buffer.truncated {
			t.Fatalf("buffer = %q, truncated = %v", got, buffer.truncated)
		}
		if got := forwarded.String(); got != "1234" {
			t.Fatalf("forwarded = %q, want retained output only", got)
		}
	})
}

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

func TestRunTracksStreamTruncationIndependently(t *testing.T) {
	for _, tc := range []struct {
		mode            string
		stdoutTruncated bool
		stderrTruncated bool
	}{
		{mode: "stdout-truncate", stdoutTruncated: true},
		{mode: "stderr-truncate", stderrTruncated: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			result, err := Run(helperCommand(t, tc.mode))
			if err != nil {
				t.Fatalf("Run returned error: %v", err)
			}
			if result.StdoutTruncated != tc.stdoutTruncated || result.StderrTruncated != tc.stderrTruncated {
				t.Fatalf("truncation = stdout %v, stderr %v", result.StdoutTruncated, result.StderrTruncated)
			}
		})
	}
}

func TestRunWithWritersForwardsOutputWhileProcessRuns(t *testing.T) {
	cmd := helperCommand(t, "live")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	cmd.Stdin = reader
	observed := make(chan struct{}, 1)
	liveWriter := writerFunc(func(p []byte) (int, error) {
		if strings.Contains(string(p), "ready") {
			select {
			case observed <- struct{}{}:
			default:
			}
		}
		return len(p), nil
	})
	type runResult struct {
		result Result
		err    error
	}
	done := make(chan runResult, 1)
	go func() {
		result, err := RunWithWriters(cmd, liveWriter, nil)
		done <- runResult{result: result, err: err}
	}()

	select {
	case <-observed:
	case <-time.After(5 * time.Second):
		t.Fatal("output was not forwarded while the process was running")
	}
	_, _ = writer.Write([]byte("x"))
	_ = writer.Close()

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("RunWithWriters returned error: %v", got.err)
		}
		if got.result.Stdout != "ready\ndone\n" {
			t.Fatalf("stdout = %q", got.result.Stdout)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("process did not finish")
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

func TestPowerShellSingleQuote(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"plain value", "Gorilla.Test.App", "'Gorilla.Test.App'"},
		{"empty value", "", "''"},
		{"spaces are kept", "Contoso Video Editor", "'Contoso Video Editor'"},
		{"windows path", `C:\ProgramData\gorilla\cache\app.msix`, `'C:\ProgramData\gorilla\cache\app.msix'`},
		{"single quote is doubled", "Bob's Editor", "'Bob''s Editor'"},
		{"repeated quotes", "a'b'c", "'a''b''c'"},
		{"quote only", "'", "''''"},
		{"statement separator stays literal", "app'; Remove-Item C:\\ -Recurse #", "'app''; Remove-Item C:\\ -Recurse #'"},
		{"variables are not expanded", "$(Get-Date)", "'$(Get-Date)'"},
		{"right curly quote is doubled", "Bob\u2019s Editor", "'Bob\u2019\u2019s Editor'"},
		{"left curly quote is doubled", "Bob\u2018s Editor", "'Bob\u2018\u2018s Editor'"},
		{"low-9 quote is doubled", "Bob\u201as Editor", "'Bob\u201a\u201as Editor'"},
		{"high-reversed-9 quote is doubled", "Bob\u201bs Editor", "'Bob\u201b\u201bs Editor'"},
		{"mixed quote styles", "a'b\u2018c\u2019d\u201ae\u201bf", "'a''b\u2018\u2018c\u2019\u2019d\u201a\u201ae\u201b\u201bf'"},
		{"curly quote statement separator stays literal", "app\u2019; Remove-Item C:\\ -Recurse #", "'app\u2019\u2019; Remove-Item C:\\ -Recurse #'"},
		{"non-quote unicode is untouched", "Caf\u00e9 \u65e5\u672c\u8a9e", "'Caf\u00e9 \u65e5\u672c\u8a9e'"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := PowerShellSingleQuote(tt.value); got != tt.want {
				t.Fatalf("PowerShellSingleQuote(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

// A quoted value must always be a single balanced literal, otherwise the rest
// of the command could be reinterpreted as PowerShell code.
func TestPowerShellSingleQuoteStaysOneLiteral(t *testing.T) {
	for _, value := range []string{
		"plain",
		"Bob's Editor",
		"'",
		"''",
		"a'b'c'",
		"x'; Write-Output pwned; '",
		"Bob\u2019s Editor",
		"\u2018",
		"\u2019",
		"\u201a",
		"\u201b",
		"a\u2018b\u2019c\u201ad\u201be",
		"x\u2019; Write-Output pwned; \u2018",
	} {
		quoted := PowerShellSingleQuote(value)
		if !strings.HasPrefix(quoted, "'") || !strings.HasSuffix(quoted, "'") {
			t.Fatalf("quoted %q = %q, want surrounding single quotes", value, quoted)
		}
		// Every delimiter in the body must be part of a doubled pair, for any of
		// the quote characters PowerShell accepts, otherwise the literal could be
		// closed early.
		body := []rune(quoted[1 : len(quoted)-1])
		for i := 0; i < len(body); i++ {
			if !isPowerShellSingleQuote(body[i]) {
				continue
			}
			if i+1 >= len(body) || body[i+1] != body[i] {
				t.Fatalf("quoted %q = %q has an unpaired quote at %d", value, quoted, i)
			}
			i++
		}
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
		writePastLimit(os.Stdout)
		writePastLimit(os.Stderr)
	case "stdout-truncate":
		writePastLimit(os.Stdout)
		_, _ = fmt.Fprint(os.Stderr, "short")
	case "stderr-truncate":
		_, _ = fmt.Fprint(os.Stdout, "short")
		writePastLimit(os.Stderr)
	case "live":
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		_, _ = os.Stdin.Read(make([]byte, 1))
		_, _ = fmt.Fprintln(os.Stdout, "done")
	case "exit":
		os.Exit(23)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func writePastLimit(writer io.Writer) {
	chunk := strings.Repeat("x", 16*1024)
	for i := 0; i < CaptureLimit/(16*1024)+2; i++ {
		_, _ = fmt.Fprint(writer, chunk)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) {
	return f(p)
}
