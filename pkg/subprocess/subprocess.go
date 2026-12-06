package subprocess

import (
	"bytes"
	"io"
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
	return RunWithWriters(cmd, nil, nil)
}

// RunWithWriters also forwards retained output while the process runs.
func RunWithWriters(cmd *exec.Cmd, stdoutWriter, stderrWriter io.Writer) (Result, error) {
	stdout := newLimitedBufferWithWriter(CaptureLimit, stdoutWriter)
	stderr := newLimitedBufferWithWriter(CaptureLimit, stderrWriter)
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
	writer    io.Writer
}

func newLimitedBuffer(limit int) *limitedBuffer {
	return newLimitedBufferWithWriter(limit, nil)
}

func newLimitedBufferWithWriter(limit int, writer io.Writer) *limitedBuffer {
	return &limitedBuffer{remaining: limit, writer: writer}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	written := len(p)
	if len(p) > b.remaining {
		b.truncated = true
		p = p[:b.remaining]
	}
	if len(p) > 0 {
		_, _ = b.buffer.Write(p)
		if b.writer != nil {
			_, _ = b.writer.Write(p)
		}
		b.remaining -= len(p)
	}
	return written, nil
}

func (b *limitedBuffer) String() string {
	return b.buffer.String()
}
