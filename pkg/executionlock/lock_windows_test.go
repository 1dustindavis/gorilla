//go:build windows

package executionlock

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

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
