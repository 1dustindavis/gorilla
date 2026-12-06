package subprocess

import (
	"bytes"
	"os/exec"
)

// CaptureLimit is the maximum amount retained from each output stream.
// Output beyond the limit is discarded while the process continues to run.
const CaptureLimit = 1 << 20

// Result contains the independently captured output from a process.
type Result struct {
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
}

// Run drains stdout and stderr concurrently and returns the original process
// start or exit error unchanged.
func Run(cmd *exec.Cmd) (Result, error) {
	stdout := newLimitedBuffer(CaptureLimit)
	stderr := newLimitedBuffer(CaptureLimit)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	return Result{
		Stdout:          stdout.String(),
		Stderr:          stderr.String(),
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
	}, err
}

type limitedBuffer struct {
	buffer    bytes.Buffer
	remaining int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return &limitedBuffer{remaining: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	written := len(p)
	if len(p) > b.remaining {
		b.truncated = true
		p = p[:b.remaining]
	}
	if len(p) > 0 {
		_, _ = b.buffer.Write(p)
		b.remaining -= len(p)
	}
	return written, nil
}

func (b *limitedBuffer) String() string {
	return b.buffer.String()
}
