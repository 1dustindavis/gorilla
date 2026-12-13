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
)

func TestServiceRejectsConcurrentManagedExecution(t *testing.T) {
	t.Run("queued run", func(t *testing.T) {
		called := false
		sr := newBusyServiceRunner(t, func(config.Configuration) (managedrun.RunResult, error) {
			called = true
			return managedrun.RunResult{}, nil
		})

		result := sr.executeQueuedCommand(queuedCommand{ctx: context.Background(), cmd: Command{Action: actionRun}})
		if !errors.Is(result.err, executionlock.ErrActive) {
			t.Fatalf("queued run error = %v, want active execution", result.err)
		}
		if called {
			t.Fatal("managed callback ran without cross-process ownership")
		}
	})

	for _, action := range []string{actionInstallItem, actionRemoveItem} {
		t.Run(action+" admission", func(t *testing.T) {
			cfg := config.Configuration{AppDataPath: t.TempDir()}
			if action == actionRemoveItem {
				if err := addServiceManagedInstalls(cfg, []string{"Example"}); err != nil {
					t.Fatal(err)
				}
			}
			sr := newServiceRunner(cfg, func(config.Configuration) (managedrun.RunResult, error) {
				return managedrun.RunResult{}, nil
			})
			sr.acquireExecutionLock = busyExecutionLock

			result := sr.executeQueuedCommand(queuedCommand{
				ctx: context.Background(),
				cmd: Command{Action: action, Items: []string{"Example"}, MutationID: action + "-busy"},
			})
			if !errors.Is(result.err, executionlock.ErrActive) {
				t.Fatalf("admission error = %v, want active execution", result.err)
			}
			selected, err := listServiceManagedInstalls(cfg)
			if err != nil {
				t.Fatal(err)
			}
			wantSelections := 0
			if action == actionRemoveItem {
				wantSelections = 1
			}
			if len(selected) != wantSelections {
				t.Fatalf("busy admission changed persistent selection: %v", selected)
			}
			sr.operationsMu.Lock()
			tracked := len(sr.operations)
			sr.operationsMu.Unlock()
			if tracked != 0 {
				t.Fatalf("busy admission registered %d operations", tracked)
			}
			if _, err := os.Stat(filepath.Join(cfg.AppDataPath, "operations")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("busy admission created one-time state: %v", err)
			}
		})
	}

	t.Run("targeted run", func(t *testing.T) {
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
	})

	t.Run("catalog refresh", func(t *testing.T) {
		sr := newBusyServiceRunner(t, func(config.Configuration) (managedrun.RunResult, error) {
			return managedrun.RunResult{}, nil
		})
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
	})

	t.Run("startup", func(t *testing.T) {
		t.Cleanup(gorillalog.Close)
		sr := newBusyServiceRunner(t, func(config.Configuration) (managedrun.RunResult, error) {
			return managedrun.RunResult{}, nil
		})

		if err := sr.start(context.Background()); !errors.Is(err, executionlock.ErrActive) {
			t.Fatalf("service startup error = %v, want active execution", err)
		}
	})
}

func newBusyServiceRunner(t *testing.T, run managedrun.RunFunc) *serviceRunner {
	t.Helper()
	sr := newServiceRunner(config.Configuration{AppDataPath: t.TempDir()}, run)
	sr.acquireExecutionLock = busyExecutionLock
	return sr
}

func busyExecutionLock(string) (func(), error) {
	return nil, executionlock.ErrActive
}
