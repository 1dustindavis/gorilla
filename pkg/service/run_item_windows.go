//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/1dustindavis/gorilla/pkg/managedrun"

	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
)

// executeManagedItemOperation keeps requested execution and postcondition
// verification inside the same serialization boundary as every other managed
// run. This prevents a queued startup/periodic run from changing catalog state
// between the requested action and the observation used to classify its result.
func (sr *serviceRunner) executeManagedItemOperation(ctx context.Context, action, itemName string, resp CommandResponse) (verified operationResultPayload, err error) {
	return sr.executeManagedItemOperationWithOwnership(ctx, action, itemName, resp, false)
}

func (sr *serviceRunner) executeManagedItemOperationWithOwnership(ctx context.Context, action, itemName string, resp CommandResponse, executionOwned bool) (verified operationResultPayload, err error) {
	runCfg := sr.cfg
	if resp.RunConfig != nil {
		runCfg = *resp.RunConfig
	}

	if sr.beforeItemExecLock != nil {
		sr.beforeItemExecLock()
	}
	if !executionOwned {
		sr.execMutex.Lock()
		defer sr.execMutex.Unlock()
	}

	var execution installer.Result
	managedCompleted := false
	defer func() {
		if recover() == nil {
			return
		}
		panicErr := logServicePanic("targeted managed operation")
		if verified.Outcome != "" {
			// A publication panic cannot erase an already classified result.
			return
		}
		if managedCompleted {
			verified = verifyManagedItemResultFromDetails(sr.cfg, action, itemName, execution, nil, panicErr)
			return
		}
		err = panicErr
	}()

	if err := ctx.Err(); err != nil {
		return operationResultPayload{}, err
	}
	if !executionOwned {
		releaseExecution, err := sr.acquireExecutionLock(sr.cfg.AppDataPath)
		if err != nil {
			return operationResultPayload{}, err
		}
		defer releaseExecution()
	}

	inProgressState := "Installing"
	if action == actionRemoveItem {
		inProgressState = "Removing"
	}
	sr.appendOperationEvent(resp.OperationID, operationStatusEventPayload{
		State:    inProgressState,
		Message:  fmt.Sprintf("%s item via managed run", inProgressState),
		ItemName: itemName,
		Action:   appCatalogAction(action),
	})

	var details []optionalItemDetails
	var detailsErr error
	trigger := catalogSnapshotTargetedInstall

	if sr.managedItemRun != nil {
		// The targeted runner checks eligibility against its own prepared policy.
		// Reconciling from a separate fetch here could erase a valid selection.
		result, err := sr.managedItemRun(runCfg, itemName, action)
		if err != nil {
			if action == actionInstallItem && errors.Is(err, managedrun.ErrIneligible) {
				return operationResultPayload{}, errors.Join(err, removeServiceManagedInstalls(sr.cfg, []string{itemName}))
			}
			return operationResultPayload{}, err
		}
		execution = result.Execution
		managedCompleted = true
		if action == actionInstallItem {
			// Install executes against persistent service configuration, so its
			// prepared repository state is safe to reuse. Projection still performs
			// fresh post-mutation observation and a registry-cache reset.
			details, detailsErr = getOptionalItemDetailsFromManagedContext(result.ExecutionPrepared)
		} else {
			// Remove may execute against a temporary one-time-removal manifest.
			// Never publish that transient policy as persistent App Catalog truth.
			// One fresh projection from sr.cfg is shared by verification + snapshot.
			trigger = catalogSnapshotTargetedRemove
			details, detailsErr = getOptionalItemDetails(sr.cfg)
		}
	} else {
		if err := reconcileServiceManagedInstalls(runCfg); err != nil {
			return operationResultPayload{}, fmt.Errorf("reconcile service-managed installs before requested run: %w", err)
		}
		if _, err := sr.managedRun(runCfg); err != nil {
			return operationResultPayload{}, err
		}
		managedCompleted = true
		// Fallback full runs may receive operation-scoped RunConfig. Reproject from
		// persistent configuration instead of trusting the returned prepared state.
		if action == actionRemoveItem {
			trigger = catalogSnapshotTargetedRemove
		}
		details, detailsErr = getOptionalItemDetails(sr.cfg)
	}

	verified = verifyManagedItemResultFromDetails(sr.cfg, action, itemName, execution, details, detailsErr)
	if detailsErr != nil {
		gorillalog.Warn("catalog projection failed:", "trigger=", trigger, "error=", detailsErr)
		return verified, nil
	}
	if err := sr.publishCatalogSnapshot(details, sr.cfg, trigger); err != nil {
		gorillalog.Warn("catalog snapshot publication failed after targeted operation:", err)
	}
	return verified, nil
}
