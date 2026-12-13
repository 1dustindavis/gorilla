//go:build windows

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/executionlock"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
)

func TestServiceQueuedExecutionFailsBeforeManagedCallbackWhenAnotherProcessOwnsState(t *testing.T) {
	called := false
	sr := newServiceRunner(config.Configuration{AppDataPath: t.TempDir()}, func(config.Configuration) (managedrun.RunResult, error) {
		called = true
		return managedrun.RunResult{}, nil
	})
	sr.acquireExecutionLock = busyExecutionLock

	result := sr.executeQueuedCommand(queuedCommand{
		ctx: context.Background(),
		cmd: Command{Action: actionRun},
	})
	if !errors.Is(result.err, executionlock.ErrActive) {
		t.Fatalf("queued run error = %v, want active execution", result.err)
	}
	if called {
		t.Fatal("managed callback ran without cross-process ownership")
	}
}

func TestScheduledExecutionReportsActiveOwner(t *testing.T) {
	if got := scheduledRunFailureReason(executionlock.ErrActive); got != executionlock.ErrActive.Error() {
		t.Fatalf("scheduled failure reason = %q, want %q", got, executionlock.ErrActive.Error())
	}
}

func TestServiceBusyExecutionDoesNotAdmitInstallOrRemove(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	sr := newServiceRunner(cfg, func(config.Configuration) (managedrun.RunResult, error) {
		return managedrun.RunResult{}, nil
	})
	sr.acquireExecutionLock = busyExecutionLock

	install := sr.executeQueuedCommand(queuedCommand{
		ctx: context.Background(),
		cmd: Command{Action: actionInstallItem, Items: []string{"Example"}, MutationID: "install-busy"},
	})
	if !errors.Is(install.err, executionlock.ErrActive) {
		t.Fatalf("install admission error = %v, want active execution", install.err)
	}
	selected, err := listServiceManagedInstalls(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 0 {
		t.Fatalf("busy install changed persistent selection: %v", selected)
	}
	sr.operationsMu.Lock()
	tracked := len(sr.operations)
	sr.operationsMu.Unlock()
	if tracked != 0 {
		t.Fatalf("busy install registered %d operations", tracked)
	}

	if err := addServiceManagedInstalls(cfg, []string{"Example"}); err != nil {
		t.Fatal(err)
	}
	remove := sr.executeQueuedCommand(queuedCommand{
		ctx: context.Background(),
		cmd: Command{Action: actionRemoveItem, Items: []string{"Example"}, MutationID: "remove-busy"},
	})
	if !errors.Is(remove.err, executionlock.ErrActive) {
		t.Fatalf("remove admission error = %v, want active execution", remove.err)
	}
	selected, err = listServiceManagedInstalls(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0] != "Example" {
		t.Fatalf("busy remove changed persistent selection: %v", selected)
	}
	if _, err := os.Stat(filepath.Join(cfg.AppDataPath, "operations")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("busy remove created one-time state: %v", err)
	}
}

func TestServiceTargetedExecutionStaysQueuedWhenAnotherProcessOwnsState(t *testing.T) {
	called := false
	sr := newServiceRunner(
		config.Configuration{AppDataPath: t.TempDir()},
		func(config.Configuration) (managedrun.RunResult, error) { return managedrun.RunResult{}, nil },
		func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
			called = true
			return managedrun.ItemRunResult{}, nil
		},
	)
	sr.acquireExecutionLock = busyExecutionLock
	const operationID = "busy-operation"
	sr.registerTrackedOperation(operationID, "Example", actionInstallItem)

	_, err := sr.executeManagedItemOperation(
		context.Background(),
		actionInstallItem,
		"Example",
		CommandResponse{OperationID: operationID},
	)
	if !errors.Is(err, executionlock.ErrActive) {
		t.Fatalf("targeted run error = %v, want active execution", err)
	}
	if called {
		t.Fatal("targeted callback ran without cross-process ownership")
	}
	events, done, ok := sr.snapshotTrackedOperation(operationID)
	if !ok || done || len(events) != 1 || events[0].State != "Queued" {
		t.Fatalf("busy targeted run changed lifecycle: ok=%v done=%v events=%+v", ok, done, events)
	}
}

func TestServiceCatalogRefreshFailsWithoutReplacingSnapshotWhenAnotherProcessOwnsState(t *testing.T) {
	sr := newServiceRunner(config.Configuration{AppDataPath: t.TempDir()}, func(config.Configuration) (managedrun.RunResult, error) {
		return managedrun.RunResult{}, nil
	})
	sr.acquireExecutionLock = busyExecutionLock
	sr.catalogRefresh = catalogRefreshState{
		Status:         catalogRefreshQueued,
		RequestedAtUTC: time.Now().UTC(),
	}

	sr.refreshCatalog(context.Background())

	sr.catalogRefreshMu.Lock()
	state := sr.catalogRefresh
	sr.catalogRefreshMu.Unlock()
	if state.Status != catalogRefreshFailed || state.LastError != executionlock.ErrActive.Error() {
		t.Fatalf("refresh state = %+v, want failed active execution", state)
	}
}

func TestServiceStartupRejectsConcurrentManagedExecution(t *testing.T) {
	t.Cleanup(gorillalog.Close)
	sr := newServiceRunner(config.Configuration{AppDataPath: t.TempDir()}, func(config.Configuration) (managedrun.RunResult, error) {
		return managedrun.RunResult{}, nil
	})
	sr.acquireExecutionLock = busyExecutionLock

	err := sr.start(context.Background())
	if !errors.Is(err, executionlock.ErrActive) {
		t.Fatalf("service startup error = %v, want active execution", err)
	}
}

func TestServiceExecutionOwnershipReleasedAfterFailures(t *testing.T) {
	t.Run("queued panic", func(t *testing.T) {
		releases := 0
		sr := newServiceRunner(config.Configuration{AppDataPath: t.TempDir()}, func(config.Configuration) (managedrun.RunResult, error) {
			panic("forced managed run panic")
		})
		sr.acquireExecutionLock = countingExecutionLock(&releases)

		result := sr.executeQueuedCommand(queuedCommand{ctx: context.Background(), cmd: Command{Action: actionRun}})
		if result.err == nil || releases != 1 {
			t.Fatalf("queued panic error=%v releases=%d, want error and one release", result.err, releases)
		}
	})

	t.Run("targeted failure", func(t *testing.T) {
		releases := 0
		sr := newServiceRunner(
			config.Configuration{AppDataPath: t.TempDir()},
			func(config.Configuration) (managedrun.RunResult, error) { return managedrun.RunResult{}, nil },
			func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
				return managedrun.ItemRunResult{}, errors.New("forced targeted failure")
			},
		)
		sr.acquireExecutionLock = countingExecutionLock(&releases)

		_, err := sr.executeManagedItemOperation(context.Background(), actionInstallItem, "Example", CommandResponse{})
		if err == nil || releases != 1 {
			t.Fatalf("targeted error=%v releases=%d, want error and one release", err, releases)
		}
	})

	t.Run("refresh failure", func(t *testing.T) {
		releases := 0
		originalManifestGet := manifestGet
		t.Cleanup(func() { manifestGet = originalManifestGet })
		manifestGet = func(config.Configuration) ([]manifest.Item, []string, error) {
			return nil, nil, errors.New("forced refresh failure")
		}
		sr := newServiceRunner(config.Configuration{AppDataPath: t.TempDir()}, func(config.Configuration) (managedrun.RunResult, error) {
			return managedrun.RunResult{}, nil
		})
		sr.acquireExecutionLock = countingExecutionLock(&releases)
		sr.catalogRefresh = catalogRefreshState{Status: catalogRefreshQueued, RequestedAtUTC: time.Now().UTC()}

		sr.refreshCatalog(context.Background())
		if releases != 1 {
			t.Fatalf("refresh releases=%d, want one", releases)
		}
	})
}

func busyExecutionLock(string) (func(), error) {
	return nil, executionlock.ErrActive
}

func countingExecutionLock(releases *int) func(string) (func(), error) {
	return func(string) (func(), error) {
		return func() { (*releases)++ }, nil
	}
}
