//go:build windows

package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/executionlock"
	"github.com/1dustindavis/gorilla/pkg/manifest"
)

func TestFullAndTargetedRunsRejectOwnedExecution(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	appDataPath := t.TempDir()
	release, err := executionlock.Acquire(appDataPath)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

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

	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
		return nil, nil, errors.New("forced preparation failure")
	}
	if _, err := managedRun(cfg); err == nil {
		t.Fatal("expected managed run failure")
	}
	assertExecutionLockAvailable(t, appDataPath)

	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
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

func assertExecutionLockAvailable(t *testing.T, appDataPath string) {
	t.Helper()
	release, err := executionlock.Acquire(appDataPath)
	if err != nil {
		t.Fatalf("managed execution lock unavailable: %v", err)
	}
	release()
}
