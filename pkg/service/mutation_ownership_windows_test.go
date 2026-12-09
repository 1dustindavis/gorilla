//go:build windows

package service

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/status"
)

func TestExecuteQueuedCommandOwnsAcceptedRemoveBeforeResponseDelivery(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	stubOptionalCatalog(t,
		[]manifest.Item{{OptionalInstalls: []string{"Example"}}},
		map[int]map[string]catalog.Item{1: {"Example": {
			DisplayName: "Example",
			Installer:   catalog.InstallerItem{Type: "msi", Location: "example.msi"},
			Uninstaller: catalog.InstallerItem{Type: "msi", Location: "example.msi"},
		}}},
		map[string]status.Observation{"Example": {
			State:        status.Installed,
			ActionNeeded: false,
			CheckedAtUTC: time.Now().UTC(),
		}},
	)
	if err := addServiceManagedInstalls(cfg, []string{"Example"}); err != nil {
		t.Fatal(err)
	}

	var executions atomic.Int32
	sr := newServiceRunner(
		cfg,
		func(config.Configuration) (managedrun.RunResult, error) { return managedrun.RunResult{}, nil },
		func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
			executions.Add(1)
			return managedrun.ItemRunResult{}, errors.New("forced execution failure")
		},
	)

	// executeQueuedCommand is the ownership boundary. The pipe handler has not
	// received this result or attempted to write an acknowledgement yet.
	result := sr.executeQueuedCommand(queuedCommand{
		ctx: context.Background(),
		cmd: Command{Action: actionRemoveItem, Items: []string{"Example"}, MutationID: "remove-1"},
	})
	if result.err != nil {
		t.Fatalf("admit remove: %v", result.err)
	}
	if result.resp.CleanupPath == "" {
		t.Fatal("accepted remove did not create one-time state")
	}
	cleanupPath := result.resp.CleanupPath

	sr.wg.Wait()
	if executions.Load() != 1 {
		t.Fatalf("targeted executions = %d, want 1", executions.Load())
	}
	if _, err := os.Stat(cleanupPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("one-time removal state was not cleaned up: %v", err)
	}
}

func TestExecuteQueuedCommandSchedulesMutationOnlyOnce(t *testing.T) {
	stubOptionalSlack(t)
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	var executions atomic.Int32
	sr := newServiceRunner(
		cfg,
		func(config.Configuration) (managedrun.RunResult, error) { return managedrun.RunResult{}, nil },
		func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
			executions.Add(1)
			return managedrun.ItemRunResult{}, errors.New("forced execution failure")
		},
	)
	cmd := Command{Action: actionInstallItem, Items: []string{"Slack"}, MutationID: "install-1"}

	first := sr.executeQueuedCommand(queuedCommand{ctx: context.Background(), cmd: cmd})
	if first.err != nil {
		t.Fatalf("first admission: %v", first.err)
	}
	sr.wg.Wait()

	second := sr.executeQueuedCommand(queuedCommand{ctx: context.Background(), cmd: cmd})
	if second.err != nil {
		t.Fatalf("duplicate admission: %v", second.err)
	}
	sr.wg.Wait()

	if !second.resp.ReusedOperation || second.resp.OperationID != first.resp.OperationID {
		t.Fatalf("duplicate did not reuse operation: first=%+v second=%+v", first.resp, second.resp)
	}
	if executions.Load() != 1 {
		t.Fatalf("targeted executions = %d, want 1", executions.Load())
	}
}

func TestExecuteQueuedCommandDoesNotScheduleRejectedMutation(t *testing.T) {
	stubOptionalSlack(t)
	var executions atomic.Int32
	sr := newServiceRunner(
		config.Configuration{AppDataPath: t.TempDir()},
		func(config.Configuration) (managedrun.RunResult, error) { return managedrun.RunResult{}, nil },
		func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
			executions.Add(1)
			return managedrun.ItemRunResult{}, nil
		},
	)

	result := sr.executeQueuedCommand(queuedCommand{
		ctx: context.Background(),
		cmd: Command{Action: actionInstallItem, Items: []string{"Unknown"}, MutationID: "install-unknown"},
	})
	if result.err == nil {
		t.Fatal("expected admission to fail")
	}
	sr.wg.Wait()
	if executions.Load() != 0 {
		t.Fatalf("rejected mutation scheduled %d executions", executions.Load())
	}
}

func TestTargetedOperationRemainsQueuedWhileExecutionLockIsHeld(t *testing.T) {
	reachedExecutionLock := make(chan struct{})
	sr := newServiceRunner(
		config.Configuration{AppDataPath: t.TempDir()},
		func(config.Configuration) (managedrun.RunResult, error) { return managedrun.RunResult{}, nil },
		func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
			return managedrun.ItemRunResult{}, errors.New("forced execution failure")
		},
	)
	sr.beforeItemExecLock = func() { close(reachedExecutionLock) }
	const operationID = "waiting-operation"
	sr.registerTrackedOperation(operationID, "Example", actionInstallItem)

	sr.execMutex.Lock()
	sr.scheduleRunAfterMutation(
		context.Background(),
		actionInstallItem,
		CommandResponse{OperationID: operationID},
		"Example",
	)
	select {
	case <-reachedExecutionLock:
	case <-time.After(time.Second):
		sr.execMutex.Unlock()
		sr.wg.Wait()
		t.Fatal("targeted operation did not reach the execution lock")
	}
	events, done, ok := sr.snapshotTrackedOperation(operationID)
	sr.execMutex.Unlock()

	if !ok || done || len(events) != 1 || events[0].State != "Queued" {
		t.Fatalf("operation changed state while waiting for execution lock: ok=%v done=%v events=%+v", ok, done, events)
	}

	sr.wg.Wait()
	events, done, ok = sr.snapshotTrackedOperation(operationID)
	if !ok || !done || len(events) != 3 {
		t.Fatalf("operation did not complete after lock release: ok=%v done=%v events=%+v", ok, done, events)
	}
	if events[0].State != "Queued" || events[1].State != "Installing" || events[2].State != "Completed" {
		t.Fatalf("unexpected lifecycle after lock release: %+v", events)
	}
}
