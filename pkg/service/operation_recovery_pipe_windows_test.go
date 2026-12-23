//go:build windows

package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	managed "github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/status"
)

func TestNamedPipeDuplicateMutationReturnsOriginalOperation(t *testing.T) {
	stubOptionalSlack(t)
	cfg := config.Configuration{
		AppDataPath:     t.TempDir(),
		ServicePipeName: fmt.Sprintf("gorilla-stage4-recovery-%d", time.Now().UnixNano()),
		ServiceInterval: "1h",
		ServiceMode:     true,
		ServiceName:     "gorilla-test",
	}

	sr := newServiceRunner(cfg, func(config.Configuration) (managed.RunResult, error) { return managed.RunResult{}, nil })
	ctx, cancel := context.WithCancel(context.Background())
	if err := sr.start(ctx); err != nil {
		t.Fatalf("service start failed: %v", err)
	}
	defer func() {
		cancel()
		bestEffortUnblockPipeListener(cfg)
		sr.stop(context.Background())
	}()

	const mutationID = "mutation-stage4-recovery"
	request := func(requestID string) serviceEnvelope[installItemRequest] {
		return serviceEnvelope[installItemRequest]{
			Version:      pipeProtocolVersion,
			MessageType:  messageTypeRequest,
			Operation:    actionInstallItem,
			RequestID:    requestID,
			TimestampUTC: nowRFC3339UTC(),
			Payload: installItemRequest{
				ItemName:   "Slack",
				MutationID: mutationID,
			},
		}
	}

	first := sendOneRequest(t, cfg, request("req-stage4-first"))
	if first.MessageType != messageTypeResponse {
		t.Fatalf("first request: expected %s, got %s", messageTypeResponse, first.MessageType)
	}
	if strings.TrimSpace(first.OperationID) == "" {
		t.Fatal("first request returned empty operationId")
	}

	second := sendOneRequest(t, cfg, request("req-stage4-retry"))
	if second.MessageType != messageTypeResponse {
		t.Fatalf("retry request: expected %s, got %s", messageTypeResponse, second.MessageType)
	}
	if second.OperationID != first.OperationID {
		t.Fatalf("retry with same mutationId created a different operation: first=%s retry=%s", first.OperationID, second.OperationID)
	}

	sr.operationsMu.Lock()
	trackedCount := len(sr.operations)
	sr.operationsMu.Unlock()
	if trackedCount != 1 {
		t.Fatalf("expected exactly one tracked operation after duplicate mutation, got %d", trackedCount)
	}
}

func TestConcurrentCLIMutationsAtSameClockTick(t *testing.T) {
	if pipe := os.Getenv("GORILLA_TEST_MUTATION_PIPE"); pipe != "" {
		cfg := config.Configuration{ServicePipeName: pipe}
		item := os.Getenv("GORILLA_TEST_MUTATION_ITEM")
		for i, action := range []string{actionInstallItem, actionRemoveItem} {
			cmd := Command{Action: action, Items: []string{item}}
			var request serviceEnvelope[any]
			// Each process starts at exactly the same virtual time. Keep real
			// pipe I/O outside the fake clock.
			synctest.Test(t, func(t *testing.T) {
				var err error
				request, err = makeRequestEnvelope(cmd)
				if err != nil {
					t.Fatal(err)
				}
			})
			first := sendOneRequest(t, cfg, request)
			if first.MessageType != messageTypeResponse || first.OperationID == "" {
				t.Fatalf("%s %s rejected: %s", action, item, first.Payload)
			}
			// Retry the same intent as if the first acknowledgment were lost.
			if action == actionInstallItem {
				cmd.MutationID = request.Payload.(installItemRequest).MutationID
			} else {
				cmd.MutationID = request.Payload.(removeItemRequest).MutationID
			}
			retry, err := sendCommand(cfg, cmd)
			if err != nil || retry.OperationID != first.OperationID {
				t.Fatalf("retry %s %s: got %+v, %v, want %q", action, item, retry, err, first.OperationID)
			}
			mustStreamAndReceiveTerminalEvent(t, cfg, first.OperationID, i)
		}
		return
	}

	items := []string{"Editor", "Viewer"}
	apps := make(map[string]catalog.Item)
	observations := make(map[string]status.Observation)
	for _, name := range items {
		apps[name] = catalog.Item{DisplayName: name, Installer: catalog.InstallerItem{Type: "msi", Location: name + ".msi"}}
		observations[name] = status.Observation{State: status.Absent, CheckedAtUTC: time.Now().UTC()}
	}
	stubOptionalCatalog(t, []manifest.Item{{OptionalInstalls: items}}, map[int]map[string]catalog.Item{1: apps}, observations)
	sr, cfg, stop := startPipeResilienceService(t)
	defer stop()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var clients sync.WaitGroup
	for _, name := range items {
		clients.Go(func() {
			child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestConcurrentCLIMutationsAtSameClockTick$")
			child.Env = append(os.Environ(), "GORILLA_TEST_MUTATION_PIPE="+cfg.ServicePipeName, "GORILLA_TEST_MUTATION_ITEM="+name)
			if out, err := child.CombinedOutput(); err != nil {
				t.Errorf("client %s: %v\n%s", name, err, out)
			}
		})
	}
	clients.Wait()

	operations := sr.snapshotTrackedOperations()
	if len(operations) != 4 {
		t.Fatalf("expected one install and one removal per item, got %+v", operations)
	}
	var executions [][]trackedOperationEvent
	for _, op := range operations {
		events, done, ok := sr.snapshotTrackedOperation(op.OperationID)
		if !ok || !done || len(events) != 3 || events[2].State != "Completed" {
			t.Fatalf("expected one terminal event for %s: %+v", op.OperationID, events)
		}
		for _, other := range executions {
			if events[1].timestamp.Before(other[2].timestamp) && other[1].timestamp.Before(events[2].timestamp) {
				t.Fatalf("overlapping executions: %+v and %+v", events, other)
			}
		}
		executions = append(executions, events)
	}
}
