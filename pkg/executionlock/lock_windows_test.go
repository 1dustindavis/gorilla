//go:build windows

package executionlock

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	lockHelperEnv       = "GORILLA_EXECUTION_LOCK_HELPER"
	lockPathEnv         = "GORILLA_EXECUTION_LOCK_PATH"
	lockModeEnv         = "GORILLA_EXECUTION_LOCK_MODE"
	lockBusyExitCode    = 23
	lockFailureExitCode = 24
)

func TestLockHelper(t *testing.T) {
	if os.Getenv(lockHelperEnv) != "1" {
		return
	}

	release, err := Acquire(os.Getenv(lockPathEnv))
	if err != nil {
		if errors.Is(err, ErrActive) {
			os.Exit(lockBusyExitCode)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(lockFailureExitCode)
	}
	defer release()

	if os.Getenv(lockModeEnv) != "hold" {
		return
	}
	if _, err := fmt.Fprintln(os.Stdout, "locked"); err != nil {
		os.Exit(lockFailureExitCode)
	}
	_ = os.Stdout.Sync()
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestAcquireCoordinatesProcesses(t *testing.T) {
	appDataPath := t.TempDir()
	owner := startLockOwner(t, appDataPath)

	started := time.Now()
	err := runLockAttempt(t, appDataPath)
	if !isHelperExitCode(err, lockBusyExitCode) {
		t.Fatalf("contending process error = %v, want active-execution exit", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("contending process did not fail promptly")
	}

	owner.release(t)
	if err := runLockAttempt(t, appDataPath); err != nil {
		t.Fatalf("lock remained held after owner release: %v", err)
	}
}

func TestAcquireRecoversAfterProcessTermination(t *testing.T) {
	appDataPath := t.TempDir()
	owner := startLockOwner(t, appDataPath)
	owner.kill(t)
	assertProcessLockEventuallyAvailable(t, appDataPath)
}

func TestAcquireScopesApplicationDataPath(t *testing.T) {
	owner := startLockOwner(t, t.TempDir())
	defer owner.release(t)

	if err := runLockAttempt(t, t.TempDir()); err != nil {
		t.Fatalf("distinct app data paths contended: %v", err)
	}
}

func TestAcquireRejectsReparseLockFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, ".gorilla-execution.lock")
	if err := os.Symlink(target, lockPath); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("creating a Windows symlink requires developer mode or elevated privilege")
		}
		t.Fatal(err)
	}

	release, err := Acquire(dir)
	if release != nil {
		release()
	}
	if err == nil || !strings.Contains(err.Error(), "must not be a reparse point") {
		t.Fatalf("Acquire error = %v, want reparse-point rejection", err)
	}
}

func TestAcquireOpensReadOnlyLockFile(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, ".gorilla-execution.lock")
	if err := os.WriteFile(lockPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockPath, 0400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockPath, 0600) })

	release, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Acquire read-only lock file: %v", err)
	}
	release()
}

type lockOwner struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func startLockOwner(t *testing.T, appDataPath string) *lockOwner {
	t.Helper()

	cmd := lockHelperCommand(appDataPath, "hold")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	ready := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err == nil && strings.TrimSpace(line) != "locked" {
			err = fmt.Errorf("unexpected helper readiness %q", line)
		}
		ready <- err
	}()
	select {
	case err := <-ready:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("lock owner failed to start: %v; stderr=%s", err, stderr.String())
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("timed out waiting for lock owner")
	}

	owner := &lockOwner{cmd: cmd, stdin: stdin}
	t.Cleanup(func() {
		if owner.cmd.ProcessState == nil {
			owner.killBestEffort()
		}
	})
	return owner
}

func (o *lockOwner) release(t *testing.T) {
	t.Helper()
	if o.cmd.ProcessState != nil {
		return
	}
	if err := o.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := o.cmd.Wait(); err != nil {
		t.Fatalf("lock owner exit: %v", err)
	}
}

func (o *lockOwner) kill(t *testing.T) {
	t.Helper()
	if err := o.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := o.cmd.Wait(); err == nil {
		t.Fatal("terminated lock owner exited successfully")
	}
}

func (o *lockOwner) killBestEffort() {
	_ = o.cmd.Process.Kill()
	_ = o.cmd.Wait()
}

func runLockAttempt(t *testing.T, appDataPath string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(),
		lockHelperEnv+"=1",
		lockPathEnv+"="+appDataPath,
		lockModeEnv+"=try",
	)
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("lock attempt did not return promptly: %v", ctx.Err())
	}
	return err
}

func lockHelperCommand(appDataPath, mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(),
		lockHelperEnv+"=1",
		lockPathEnv+"="+appDataPath,
		lockModeEnv+"="+mode,
	)
	return cmd
}

func isHelperExitCode(err error, code int) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == code
}

func assertProcessLockEventuallyAvailable(t *testing.T, appDataPath string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := runLockAttempt(t, appDataPath)
		if err == nil {
			return
		}
		if !isHelperExitCode(err, lockBusyExitCode) || time.Now().After(deadline) {
			t.Fatalf("managed execution lock remained unavailable: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
