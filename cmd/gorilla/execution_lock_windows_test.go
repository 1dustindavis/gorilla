//go:build windows

package main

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

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/executionlock"
	"github.com/1dustindavis/gorilla/pkg/manifest"
)

const (
	executionLockHelperEnv  = "GORILLA_EXECUTION_LOCK_HELPER"
	executionLockPathEnv    = "GORILLA_EXECUTION_LOCK_PATH"
	executionLockModeEnv    = "GORILLA_EXECUTION_LOCK_MODE"
	executionLockBusyExit   = 23
	executionLockFailedExit = 24
)

func TestManagedExecutionLockHelper(t *testing.T) {
	if os.Getenv(executionLockHelperEnv) != "1" {
		return
	}

	release, err := executionlock.Acquire(os.Getenv(executionLockPathEnv))
	if err != nil {
		if errors.Is(err, executionlock.ErrActive) {
			os.Exit(executionLockBusyExit)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(executionLockFailedExit)
	}
	defer release()

	if os.Getenv(executionLockModeEnv) != "hold" {
		return
	}
	if _, err := fmt.Fprintln(os.Stdout, "locked"); err != nil {
		os.Exit(executionLockFailedExit)
	}
	_ = os.Stdout.Sync()
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestManagedExecutionLockRejectsAnotherProcessAndRecovers(t *testing.T) {
	appDataPath := t.TempDir()
	owner := startExecutionLockOwner(t, appDataPath)

	started := time.Now()
	err := runExecutionLockAttempt(t, appDataPath)
	if !isHelperExitCode(err, executionLockBusyExit) {
		t.Fatalf("contending process error = %v, want active-execution exit", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("contending process did not fail promptly")
	}

	owner.release(t)
	if err := runExecutionLockAttempt(t, appDataPath); err != nil {
		t.Fatalf("lock remained held after owner release: %v", err)
	}
}

func TestManagedExecutionLockRecoversAfterOwnerTermination(t *testing.T) {
	appDataPath := t.TempDir()
	owner := startExecutionLockOwner(t, appDataPath)
	owner.kill(t)

	assertExecutionLockProcessEventuallyAvailable(t, appDataPath)
}

func TestManagedExecutionLockScopesDistinctApplicationData(t *testing.T) {
	owner := startExecutionLockOwner(t, t.TempDir())
	defer owner.release(t)

	if err := runExecutionLockAttempt(t, t.TempDir()); err != nil {
		t.Fatalf("distinct app data paths contended: %v", err)
	}
}

func TestFullAndTargetedRunsRejectCrossProcessContention(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	appDataPath := t.TempDir()
	owner := startExecutionLockOwner(t, appDataPath)
	defer owner.release(t)

	cfg := config.Configuration{
		AppDataPath: appDataPath,
		CachePath:   filepath.Join(appDataPath, "cache"),
		CheckOnly:   true,
	}

	if _, err := managedRun(cfg); !errors.Is(err, executionlock.ErrActive) {
		t.Fatalf("full managed run error = %v, want active execution", err)
	}
	if _, err := managedItemRun(cfg, "Example", "InstallItem"); !errors.Is(err, executionlock.ErrActive) {
		t.Fatalf("targeted managed run error = %v, want active execution", err)
	}
}

func TestManagedExecutionLockReleasedAfterRunFailureAndPanic(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()
	originalManifestGet := manifestGetFunc
	t.Cleanup(func() { manifestGetFunc = originalManifestGet })

	appDataPath := t.TempDir()
	cfg := config.Configuration{
		AppDataPath: appDataPath,
		CachePath:   filepath.Join(appDataPath, "cache"),
		CheckOnly:   true,
	}

	manifestGetFunc = func(config.Configuration) ([]manifest.Item, []string, error) {
		return nil, nil, errors.New("forced preparation failure")
	}
	if _, err := managedRun(cfg); err == nil {
		t.Fatal("expected managed run failure")
	}
	assertExecutionLockAvailable(t, appDataPath)

	manifestGetFunc = func(config.Configuration) ([]manifest.Item, []string, error) {
		panic("forced managed run panic")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected managed run panic")
			}
		}()
		_, _ = managedRun(cfg)
	}()
	assertExecutionLockAvailable(t, appDataPath)
}

type executionLockOwner struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func startExecutionLockOwner(t *testing.T, appDataPath string) *executionLockOwner {
	t.Helper()

	cmd := executionLockHelperCommand(appDataPath, "hold")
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

	owner := &executionLockOwner{cmd: cmd, stdin: stdin}
	t.Cleanup(func() {
		if owner.cmd.ProcessState == nil {
			owner.killBestEffort()
		}
	})
	return owner
}

func (o *executionLockOwner) release(t *testing.T) {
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

func (o *executionLockOwner) kill(t *testing.T) {
	t.Helper()
	if err := o.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := o.cmd.Wait(); err == nil {
		t.Fatal("terminated lock owner exited successfully")
	}
}

func (o *executionLockOwner) killBestEffort() {
	_ = o.cmd.Process.Kill()
	_ = o.cmd.Wait()
}

func runExecutionLockAttempt(t *testing.T, appDataPath string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagedExecutionLockHelper$")
	cmd.Env = append(os.Environ(),
		executionLockHelperEnv+"=1",
		executionLockPathEnv+"="+appDataPath,
		executionLockModeEnv+"=try",
	)
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("lock attempt did not return promptly: %v", ctx.Err())
	}
	return err
}

func executionLockHelperCommand(appDataPath, mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagedExecutionLockHelper$")
	cmd.Env = append(os.Environ(),
		executionLockHelperEnv+"=1",
		executionLockPathEnv+"="+appDataPath,
		executionLockModeEnv+"="+mode,
	)
	return cmd
}

func isHelperExitCode(err error, code int) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == code
}

func assertExecutionLockAvailable(t *testing.T, appDataPath string) {
	t.Helper()
	release, err := executionlock.Acquire(appDataPath)
	if err != nil {
		t.Fatalf("managed execution lock unavailable: %v", err)
	}
	release()
}

func assertExecutionLockProcessEventuallyAvailable(t *testing.T, appDataPath string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := runExecutionLockAttempt(t, appDataPath)
		if err == nil {
			return
		}
		if !isHelperExitCode(err, executionLockBusyExit) || time.Now().After(deadline) {
			t.Fatalf("managed execution lock remained unavailable: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
