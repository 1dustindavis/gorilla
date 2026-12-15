//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/appcatalog"
	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/status"
	"golang.org/x/sys/windows/svc"
)

func TestCatalogRefreshPanicRetainsSnapshotAndCanRetry(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	sr := newServiceRunner(cfg, nil)
	sr.catalogSnapshot = testSnapshot(t, cfg, "Old")

	stubOptionalCatalog(t, nil, nil, nil)
	var attempts atomic.Int32
	manifestGet = func(config.Configuration) ([]manifest.Item, []string, error) {
		if attempts.Add(1) == 1 {
			panic("repository accessor panicked")
		}
		return nil, nil, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	sr.wg.Go(func() { sr.catalogRefreshWorker(ctx) })
	t.Cleanup(func() {
		cancel()
		sr.wg.Wait()
	})

	sr.requestCatalogRefresh()
	waitForRefreshStatus(t, sr, catalogRefreshFailed)
	snapshot, ok := sr.currentCatalogSnapshot()
	if !ok || len(snapshot.Items) != 1 || snapshot.Items[0].ItemName != "Old" {
		t.Fatalf("panic replaced last-known-good snapshot: %+v", snapshot)
	}

	sr.requestCatalogRefresh()
	waitForRefreshStatus(t, sr, catalogRefreshIdle)
	snapshot, ok = sr.currentCatalogSnapshot()
	if !ok || len(snapshot.Items) != 0 || attempts.Load() != 2 {
		t.Fatalf("retry did not publish an authoritative empty snapshot: %+v, attempts=%d", snapshot, attempts.Load())
	}
}

func TestTargetedExecutionPanicCompletesTrackedOperationAndCleansUp(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	cleanupPath := filepath.Join(cfg.AppDataPath, "operation.yaml")
	if err := os.WriteFile(cleanupPath, []byte("temporary"), 0600); err != nil {
		t.Fatal(err)
	}
	runner := newServiceRunner(cfg, nil, func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
		panic("operation panicked")
	})
	const opID = "panic-operation"
	runner.registerTrackedOperation(opID, "Example", actionRemoveItem)
	runner.scheduleRunAfterMutation(context.Background(), actionRemoveItem, CommandResponse{
		OperationID: opID,
		CleanupPath: cleanupPath,
	}, "Example")
	runner.wg.Wait()

	events, done, ok := runner.snapshotTrackedOperation(opID)
	if !ok || !done || len(events) != 3 {
		t.Fatalf("operation did not complete: found=%v done=%v events=%+v", ok, done, events)
	}
	if result := events[len(events)-1].Result; result == nil || result.Outcome != appcatalog.Failed || result.Code != "execution_failed" {
		t.Fatalf("execution panic produced incorrect terminal result: %+v", result)
	}
	if _, err := os.Stat(cleanupPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary removal manifest was not cleaned up: %v", err)
	}
	if !runner.execMutex.TryLock() {
		t.Fatal("execution lock remained held after panic")
	}
	runner.execMutex.Unlock()
}

func TestTargetedVerificationPanicPreservesExecutionEvidence(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	stubOptionalCatalog(t, nil, nil, nil)
	statusObserve = func(catalog.Item, string, string, string) (status.Observation, error) {
		panic("observation panicked")
	}

	for _, test := range []struct {
		execution installer.Result
		want      appcatalog.Outcome
	}{
		{installer.Result{Outcome: installer.OutcomeSucceeded}, appcatalog.Unverified},
		{installer.Result{Outcome: installer.OutcomeFailed, ErrorCode: "installer_failed"}, appcatalog.Failed},
	} {
		t.Run(string(test.want), func(t *testing.T) {
			runner := newServiceRunner(cfg, nil, func(config.Configuration, string, string) (managedrun.ItemRunResult, error) {
				return managedrun.ItemRunResult{ExecutionPrepared: preparedInstallContext(cfg), Execution: test.execution}, nil
			})
			result, err := runner.executeManagedItemOperation(context.Background(), actionInstallItem, "Example", CommandResponse{})
			if err != nil || result.Outcome != test.want {
				t.Fatalf("verification panic returned %+v, %v, want %s", result, err, test.want)
			}
			if test.want == appcatalog.Failed && result.DetailCode != test.execution.ErrorCode {
				t.Fatalf("original execution failure detail was lost: %+v", result)
			}
		})
	}
}

func TestWindowsServiceDoesNotReportRunningWhenPipeCannotBeCreated(t *testing.T) {
	cfg := config.Configuration{
		AppDataPath:     t.TempDir(),
		ServiceInterval: "1h",
		ServicePipeName: "invalid\x00name",
	}
	service := gorillaWindowsService{cfg: cfg}
	changes := make(chan svc.Status, 3)
	_, exitCode := service.Execute(nil, nil, changes)
	if exitCode == 0 {
		t.Fatal("service accepted an invalid endpoint")
	}
	if got := <-changes; got.State != svc.StartPending {
		t.Fatalf("startup state = %+v, want StartPending", got)
	}
	select {
	case got := <-changes:
		t.Fatalf("service emitted another status after failed startup: %+v", got)
	default:
	}
}

func TestWindowsServiceStopsAfterRuntimeListenerFailure(t *testing.T) {
	cfg := config.Configuration{
		AppDataPath:     t.TempDir(),
		ServiceInterval: "1h",
		ServicePipeName: fmt.Sprintf("gorilla-pipe-failure-%d", time.Now().UnixNano()),
	}
	sr := newServiceRunner(cfg, func(config.Configuration) (managedrun.RunResult, error) {
		return managedrun.RunResult{}, errors.New("startup failure")
	})
	requests := make(chan svc.ChangeRequest)
	defer close(requests)
	changes := make(chan svc.Status, 3)
	exit := make(chan uint32, 1)
	go func() {
		_, code := sr.runService(requests, changes)
		exit <- code
	}()

	checkState := func(want svc.State) {
		t.Helper()
		select {
		case got := <-changes:
			if got.State != want {
				t.Fatalf("service state = %+v, want %v", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("service did not report state %v", want)
		}
	}
	checkState(svc.StartPending)
	checkState(svc.Running)

	// Exercise the runtime listener's failure path after registering a real
	// endpoint, without relying on timing to make a second handle creation fail.
	sr.runPipeEndpoint(context.Background(), servicePipePath("invalid\x00name"), 0)
	checkState(svc.StopPending)
	select {
	case code := <-exit:
		if code == 0 {
			t.Fatal("service exited successfully after terminal listener failure")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("service did not exit after terminal listener failure")
	}
}

func TestServiceRejectsNonpositiveInterval(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir(), ServiceInterval: "0s"}
	sr := newServiceRunner(cfg, nil)
	err := sr.start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "duration must be positive") {
		t.Fatalf("invalid interval returned %v", err)
	}
}

func TestServiceLogsStartupAndPeriodicConvergenceFailures(t *testing.T) {
	cfg := config.Configuration{
		AppDataPath:     t.TempDir(),
		ServiceInterval: "20ms",
		ServicePipeName: fmt.Sprintf("gorilla-scheduled-errors-%d", time.Now().UnixNano()),
	}
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer repo.Close()
	sr := newServiceRunner(cfg, func(config.Configuration) (managedrun.RunResult, error) {
		_, err := download.Get(repo.URL + "/?token=secret-value")
		return managedrun.RunResult{}, fmt.Errorf("repository download: %w", err)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sr.start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		sr.stop(stopCtx)
	}()

	deadline := time.Now().Add(3 * time.Second)
	var contents []byte
	for time.Now().Before(deadline) {
		var err error
		contents, err = os.ReadFile(filepath.Join(cfg.AppDataPath, "gorilla.log"))
		if err != nil {
			t.Fatal(err)
		}
		logText := string(contents)
		if strings.Contains(logText, "trigger= startup stage= execution repository HTTP status 401") &&
			strings.Contains(logText, "trigger= periodic stage= execution repository HTTP status 401") {
			if strings.Contains(logText, "secret-value") {
				t.Fatalf("service logged a raw repository URL: %s", logText)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("convergence failures were missing from the service log: %s", contents)
}
