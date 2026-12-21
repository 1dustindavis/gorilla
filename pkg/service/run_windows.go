//go:build windows

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/executionlock"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	managed "github.com/1dustindavis/gorilla/pkg/managedrun"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

type queuedCommand struct {
	cmd             Command
	ctx             context.Context
	result          chan queuedResult
	scheduleTrigger string
}

type queuedResult struct {
	resp CommandResponse
	err  error
}

type serviceRunner struct {
	cfg                  config.Configuration
	managedRun           managed.RunFunc
	managedItemRun       managed.ItemRunFunc
	acquireExecutionLock func(string) (func(), error)
	beforeItemExecLock   func() // Test synchronization seam.
	queue                chan queuedCommand
	handlerSem           chan struct{}
	rejectionSem         chan struct{}
	wg                   sync.WaitGroup
	execMutex            sync.Mutex
	admissionMu          sync.Mutex
	catalogMu            sync.RWMutex
	catalogSnapshot      *optionalCatalogSnapshot
	catalogRefreshMu     sync.Mutex
	catalogRefresh       catalogRefreshState
	catalogSignal        chan struct{}
	pipeListenerMu       sync.Mutex
	pipeListenerHandle   windows.Handle
	pipeFailure          chan error
	activeConnMu         sync.Mutex
	activeConns          map[windows.Handle]struct{}
	operationsMu         sync.Mutex
	operations           map[string]*trackedOperation
	mutationOperations   map[string]string
}

var (
	flushNamedPipeBuffers   = windows.FlushFileBuffers
	disconnectNamedPipe     = windows.DisconnectNamedPipe
	streamPollSleep         = 20 * time.Millisecond
	pipeRequestReadTimeout  = 30 * time.Second
	pipeRequestPollInterval = 20 * time.Millisecond
)

const (
	maxConcurrentPipeHandlers    = 32
	maxConcurrentPipeRejections  = 4
	maxPipeRequestBytes          = 64 * 1024
	trackedOperationsMaxCount    = 512
	trackedCompletedOperationTTL = 24 * time.Hour
)

type trackedOperationEvent struct {
	operationStatusEventPayload
	timestamp time.Time
}

type trackedOperation struct {
	events      []trackedOperationEvent
	done        bool
	lastUpdated time.Time
	completedAt time.Time
}

func newServiceRunner(cfg config.Configuration, managedRun managed.RunFunc, managedItemRuns ...managed.ItemRunFunc) *serviceRunner {
	runner := &serviceRunner{
		cfg:                  cfg,
		managedRun:           managedRun,
		acquireExecutionLock: executionlock.Acquire,
		queue:                make(chan queuedCommand),
		handlerSem:           make(chan struct{}, maxConcurrentPipeHandlers),
		rejectionSem:         make(chan struct{}, maxConcurrentPipeRejections),
		catalogSignal:        make(chan struct{}, 1),
		pipeFailure:          make(chan error, 1),
		catalogRefresh:       catalogRefreshState{Status: catalogRefreshIdle},
		activeConns:          make(map[windows.Handle]struct{}),
		operations:           make(map[string]*trackedOperation),
		mutationOperations:   make(map[string]string),
	}
	if len(managedItemRuns) > 0 {
		runner.managedItemRun = managedItemRuns[0]
	}
	return runner
}

func (sr *serviceRunner) start(ctx context.Context) (startErr error) {
	if err := os.MkdirAll(filepath.Clean(sr.cfg.AppDataPath), 0755); err != nil {
		return fmt.Errorf("create service application data directory: %w", err)
	}
	releaseExecution, err := sr.acquireExecutionLock(sr.cfg.AppDataPath)
	if err != nil {
		return fmt.Errorf("acquire service startup execution ownership: %w", err)
	}
	startupOwned := true
	defer func() {
		if startupOwned {
			releaseExecution()
		}
	}()

	if err := gorillalog.NewLog(sr.cfg); err != nil {
		startErr = fmt.Errorf("initialize logger: %w", err)
		gorillalog.Warn("failed to start service runner:", startErr)
		return startErr
	}
	defer func() {
		if startErr != nil {
			gorillalog.Warn("failed to start service runner:", startErr)
			gorillalog.Close()
		}
	}()

	migrationErr := clearLegacyServiceUninstalls(sr.cfg)
	if migrationErr != nil {
		return fmt.Errorf(
			"could not remove persistent uninstall requests created by an older App Catalog version from %q; the service will not start because retaining them could repeatedly uninstall software: %w",
			serviceLocalManifestPath(sr.cfg),
			migrationErr,
		)
	}
	releaseExecution()
	startupOwned = false
	sr.loadPersistedCatalogSnapshot()

	interval, err := time.ParseDuration(sr.cfg.ServiceInterval)
	if err != nil {
		return fmt.Errorf("invalid service interval %q: %w", sr.cfg.ServiceInterval, err)
	}
	if interval <= 0 {
		return fmt.Errorf("invalid service interval %q: duration must be positive", sr.cfg.ServiceInterval)
	}

	// Create the first listener before telling the Service Control Manager that
	// IPC is ready. Later listener failures are handed back to the service loop.
	pipePath := servicePipePath(sr.cfg.ServicePipeName)
	firstListener, err := createNamedPipe(pipePath)
	if err != nil {
		return fmt.Errorf("create service named pipe: %w", err)
	}

	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		sr.catalogRefreshWorker(ctx)
	}()

	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case queued := <-sr.queue:
				queued.result <- sr.executeQueuedCommand(queued)
			}
		}
	}()

	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		sr.submitScheduledRun(ctx, "startup")
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sr.submitScheduledRun(ctx, "periodic")
			}
		}
	}()

	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		sr.runPipeEndpoint(ctx, pipePath, firstListener)
	}()

	return nil
}

func (sr *serviceRunner) submitScheduledRun(ctx context.Context, trigger string) {
	// The execution owner logs errors while the run's logger configuration is
	// still active. A canceled submission has no convergence failure to log.
	_, _ = sr.submitQueued(ctx, queuedCommand{cmd: Command{Action: actionRun}, scheduleTrigger: trigger})
}

func (sr *serviceRunner) executeQueuedCommand(queued queuedCommand) queuedResult {
	sr.execMutex.Lock()
	releaseExecution, err := sr.acquireExecutionLock(sr.cfg.AppDataPath)
	if err != nil {
		sr.execMutex.Unlock()
		logScheduledRunFailure(queued, err)
		return queuedResult{err: err}
	}
	releaseOwnership := func() {
		releaseExecution()
		sr.execMutex.Unlock()
	}
	ownershipTransferred := false
	defer func() {
		if !ownershipTransferred {
			releaseOwnership()
		}
	}()

	resp, err := sr.executeCommandSafe(queued.cmd)
	if err == nil && !resp.ReusedOperation {
		itemName := ""
		if len(queued.cmd.Items) > 0 {
			itemName = queued.cmd.Items[0]
		}
		if queued.cmd.Action == actionInstallItem || queued.cmd.Action == actionRemoveItem {
			ownershipTransferred = true
			sr.scheduleRunAfterMutationOwned(queued.ctx, queued.cmd.Action, resp, itemName, releaseOwnership)
		} else {
			sr.scheduleRunAfterMutation(queued.ctx, queued.cmd.Action, resp, itemName)
		}
	}
	logScheduledRunFailure(queued, err)
	return queuedResult{resp: resp, err: err}
}

func logScheduledRunFailure(queued queuedCommand, err error) {
	if err == nil || queued.scheduleTrigger == "" {
		return
	}
	stage := "command"
	var runErr *serviceManagedRunError
	if errors.As(err, &runErr) {
		stage = runErr.stage
	}
	gorillalog.Warn("service managed run failed:", "trigger=", queued.scheduleTrigger, "stage=", stage, scheduledRunFailureReason(err))
}

// Underlying errors may include authenticated repository URLs. Select only
// known diagnostic fields for the scheduled run log.
func scheduledRunFailureReason(err error) string {
	var responseErr *download.StatusError
	var requestErr *url.Error
	switch {
	case errors.As(err, &responseErr):
		return fmt.Sprintf("repository HTTP status %d", responseErr.StatusCode)
	case errors.As(err, &requestErr):
		return fmt.Sprintf("repository request failed (%T)", requestErr.Err)
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, os.ErrNotExist):
		return "required file not found"
	case errors.Is(err, executionlock.ErrActive):
		return executionlock.ErrActive.Error()
	default:
		return "managed convergence returned an error"
	}
}

func (sr *serviceRunner) executeCommandSafe(cmd Command) (resp CommandResponse, err error) {
	defer func() {
		if recover() != nil {
			resp = CommandResponse{}
			err = logServicePanic(fmt.Sprintf("command execution (%s)", cmd.Action))
		}
	}()

	return sr.executeCommandWithAdmission(cmd)
}

func (sr *serviceRunner) stop(ctx context.Context) {
	// Connect a short-lived client before closing the listener. ConnectNamedPipe is
	// synchronous, so closing the server handle from another goroutine does not
	// reliably wake an idle listener. A client connection releases the blocked
	// accept so the serve loop can observe ctx cancellation and exit.
	sr.unblockListenerPipe()
	sr.closeListenerPipe()
	sr.closeActiveConnections()

	done := make(chan struct{})
	go func() {
		sr.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		gorillalog.Close()
	case <-ctx.Done():
		gorillalog.Warn("service runner shutdown timed out:", ctx.Err())
	}
}

func (sr *serviceRunner) submit(ctx context.Context, cmd Command) (CommandResponse, error) {
	if err := ctx.Err(); err != nil {
		return CommandResponse{}, err
	}
	if resp, handled, err := sr.preflightMutationAdmission(cmd); handled {
		return resp, err
	}
	return sr.submitQueued(ctx, queuedCommand{cmd: cmd})
}

func (sr *serviceRunner) submitQueued(ctx context.Context, queued queuedCommand) (CommandResponse, error) {
	queued.ctx = ctx
	queued.result = make(chan queuedResult, 1)
	select {
	case <-ctx.Done():
		return CommandResponse{}, ctx.Err()
	case sr.queue <- queued:
	}

	select {
	case <-ctx.Done():
		return CommandResponse{}, ctx.Err()
	case out := <-queued.result:
		return out.resp, out.err
	}
}

func writeErrorEnvelope(file *os.File, requestID, operation, operationID, code, message string) {
	if err := json.NewEncoder(file).Encode(serviceEnvelope[errorResponsePayload]{
		Version:      pipeProtocolVersion,
		MessageType:  messageTypeError,
		Operation:    operation,
		RequestID:    requestID,
		OperationID:  operationID,
		TimestampUTC: nowRFC3339UTC(),
		Payload: errorResponsePayload{
			ErrorCode:    code,
			ErrorMessage: message,
		},
	}); err != nil {
		gorillalog.Warn("failed to write error envelope:", err)
	}
}

// runPipeEndpoint reports terminal failures to the service loop. The channel
// holds one error so shutdown can join the listener even if SCM has stopped.
func (sr *serviceRunner) runPipeEndpoint(ctx context.Context, pipePath string, firstListener windows.Handle) {
	if err := sr.serveNamedPipe(ctx, pipePath, firstListener); err != nil && ctx.Err() == nil {
		sr.pipeFailure <- err
	}
}

func (sr *serviceRunner) serveNamedPipe(ctx context.Context, pipePath string, firstListener windows.Handle) error {
	for {
		if err := ctx.Err(); err != nil {
			if firstListener != 0 {
				_ = windows.CloseHandle(firstListener)
			}
			return err
		}

		handle := firstListener
		firstListener = 0
		if handle == 0 {
			var err error
			handle, err = createNamedPipe(pipePath)
			if err != nil {
				return fmt.Errorf("create pipe: %w", err)
			}
		}

		sr.pipeListenerMu.Lock()
		if err := ctx.Err(); err != nil {
			sr.pipeListenerMu.Unlock()
			_ = windows.CloseHandle(handle)
			return err
		}
		sr.pipeListenerHandle = handle
		sr.pipeListenerMu.Unlock()

		err := windows.ConnectNamedPipe(handle, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			if sr.takeListenerPipe(handle) {
				_ = windows.CloseHandle(handle)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, windows.ERROR_NO_DATA) || errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
				continue
			}
			return fmt.Errorf("connect pipe: %w", err)
		}

		// A successfully connected pipe stops being the listener and is handed to
		// either the request handler or the shutdown path. If shutdown already took
		// the registered listener handle, it also owns closing that raw handle.
		if !sr.takeListenerPipe(handle) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("named pipe listener handle ownership was lost unexpectedly")
		}
		select {
		case sr.handlerSem <- struct{}{}:
			if err := sr.trackActiveConnection(ctx, handle); err != nil {
				<-sr.handlerSem
				_ = windows.CloseHandle(handle)
				return err
			}
			sr.wg.Add(1)
			go func(connectedHandle windows.Handle) {
				defer sr.wg.Done()
				defer func() {
					sr.untrackActiveConnection(connectedHandle)
					<-sr.handlerSem
				}()
				file := os.NewFile(uintptr(connectedHandle), pipePath)
				if sr.handleConnectedPipeCommand(ctx, file, connectedHandle) {
					sr.flushAndDisconnectNamedPipe(connectedHandle)
				} else {
					sr.disconnectNamedPipe(connectedHandle)
				}
				_ = file.Close()
			}(handle)
		default:
			if err := ctx.Err(); err != nil {
				_ = windows.CloseHandle(handle)
				return err
			}
			sr.rejectOverloadedConnection(ctx, pipePath, handle)
		}
	}
}

func (sr *serviceRunner) rejectOverloadedConnection(ctx context.Context, pipePath string, handle windows.Handle) {
	select {
	case sr.rejectionSem <- struct{}{}:
		if err := sr.trackActiveConnection(ctx, handle); err != nil {
			<-sr.rejectionSem
			_ = windows.CloseHandle(handle)
			return
		}
		sr.wg.Add(1)
		go func() {
			defer sr.wg.Done()
			defer func() {
				sr.untrackActiveConnection(handle)
				<-sr.rejectionSem
			}()
			file := os.NewFile(uintptr(handle), pipePath)
			writeErrorEnvelope(file, "", actionStreamOperationStatus, "", "server_busy", "service is busy; retry shortly")
			sr.flushAndDisconnectNamedPipe(handle)
			_ = file.Close()
		}()
	default:
		// Keep accepting when clients also stall on overload responses.
		sr.disconnectNamedPipe(handle)
		_ = windows.CloseHandle(handle)
	}
}

func (sr *serviceRunner) flushAndDisconnectNamedPipe(handle windows.Handle) {
	if err := flushNamedPipeBuffers(handle); err != nil &&
		!errors.Is(err, windows.ERROR_BROKEN_PIPE) &&
		!errors.Is(err, windows.ERROR_NO_DATA) {
		gorillalog.Warn("failed to flush named pipe buffers:", err)
	}

	sr.disconnectNamedPipe(handle)
}

func (sr *serviceRunner) disconnectNamedPipe(handle windows.Handle) {
	if err := disconnectNamedPipe(handle); err != nil &&
		!errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) &&
		!errors.Is(err, windows.ERROR_BROKEN_PIPE) &&
		!errors.Is(err, windows.ERROR_NO_DATA) {
		gorillalog.Warn("failed to disconnect named pipe:", err)
	}
}

var errPipeRequestTooLarge = errors.New("named pipe request exceeds size limit")

type pipeDeadlineReader struct {
	file     *os.File
	deadline time.Time
}

func (r pipeDeadlineReader) Read(p []byte) (int, error) {
	for {
		if !time.Now().Before(r.deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		n, err := r.file.Read(p)
		if n > 0 && errors.Is(err, windows.ERROR_MORE_DATA) {
			return n, nil
		}
		if !errors.Is(err, windows.ERROR_NO_DATA) {
			return n, err
		}
		time.Sleep(pipeRequestPollInterval)
	}
}

func decodeBoundedPipeRequest(reader io.Reader, req *serviceEnvelope[json.RawMessage]) error {
	limited := &io.LimitedReader{R: reader, N: maxPipeRequestBytes + 1}
	decoder := json.NewDecoder(limited)
	err := decoder.Decode(req)
	if decoder.InputOffset() > maxPipeRequestBytes || (err != nil && limited.N == 0) {
		return errPipeRequestTooLarge
	}
	return err
}

func (sr *serviceRunner) handleConnectedPipeCommand(ctx context.Context, file *os.File, handle windows.Handle) bool {
	readMode := uint32(windows.PIPE_READMODE_BYTE | windows.PIPE_NOWAIT)
	if err := windows.SetNamedPipeHandleState(handle, &readMode, nil, nil); err != nil {
		gorillalog.Warn("failed to set named pipe request read mode:", err)
		writeErrorEnvelope(file, "", "", "", "internal_error", "internal service error")
		return false
	}

	flush := true
	readRequest := func(req *serviceEnvelope[json.RawMessage]) error {
		err := decodeBoundedPipeRequest(pipeDeadlineReader{
			file:     file,
			deadline: time.Now().Add(pipeRequestReadTimeout),
		}, req)
		waitMode := uint32(windows.PIPE_READMODE_MESSAGE | windows.PIPE_WAIT)
		if restoreErr := windows.SetNamedPipeHandleState(handle, &waitMode, nil, nil); restoreErr != nil {
			flush = false
			return fmt.Errorf("restore named pipe read mode: %w", restoreErr)
		}
		if err != nil {
			flush = false
		}
		return err
	}
	sr.handlePipeCommandWithReader(ctx, file, readRequest)
	return flush
}

func (sr *serviceRunner) handlePipeCommand(ctx context.Context, file *os.File) {
	sr.handlePipeCommandWithReader(ctx, file, func(req *serviceEnvelope[json.RawMessage]) error {
		return json.NewDecoder(file).Decode(req)
	})
}

func (sr *serviceRunner) handlePipeCommandWithReader(
	ctx context.Context,
	file *os.File,
	readRequest func(*serviceEnvelope[json.RawMessage]) error,
) {
	startedAt := time.Now()
	result := "error"
	var req serviceEnvelope[json.RawMessage]
	defer func() {
		if recovered := recover(); recovered != nil {
			result = "error"
			gorillalog.Warn("panic while handling named pipe request:", recovered)
			gorillalog.Warn(string(debug.Stack()))
			writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "internal_error", "internal service error")
		}
		gorillalog.Debug(
			"named pipe lifecycle:",
			"operation=", req.Operation,
			"requestId=", req.RequestID,
			"operationId=", req.OperationID,
			"state=completed",
			"result=", result,
			"durationMs=", time.Since(startedAt).Milliseconds(),
		)
	}()

	if err := readRequest(&req); err != nil {
		result = "error"
		gorillalog.Warn("failed to decode named pipe request:", err)
		message := "invalid JSON request body"
		if errors.Is(err, errPipeRequestTooLarge) {
			message = fmt.Sprintf("request body exceeds %d bytes", maxPipeRequestBytes)
		} else if errors.Is(err, os.ErrDeadlineExceeded) {
			message = "request body was not received before the deadline"
		}
		writeErrorEnvelope(file, "", "", "", "invalid_request", message)
		return
	}

	// Keep correlation keys explicit so request/operation flow can be joined with UI diagnostics.
	gorillalog.Debug("named pipe request:", req.Operation, "requestId=", req.RequestID, "operationId=", req.OperationID)

	if req.Version != pipeProtocolVersion {
		result = "error"
		writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "unsupported_version", "unsupported protocol version")
		return
	}

	if req.Operation == actionListOptionalInstalls {
		payload, err := decodeEnvelopePayload[listOptionalInstallsRequest](req.Payload)
		if err != nil {
			result = "error"
			gorillalog.Warn("failed to decode ListOptionalInstalls payload:", err)
			writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "invalid_request", "invalid ListOptionalInstalls payload")
			return
		}
		if payload.Refresh != nil {
			if err := sr.writeCatalogSnapshotResponse(file, req, payload); err != nil {
				result = "error"
				gorillalog.Warn("failed to write catalog snapshot response:", err)
			} else {
				result = "ok"
				gorillalog.Debug("named pipe response sent:", req.Operation, "requestId=", req.RequestID)
			}
			return
		}
	}

	// Operation lookup is read directly from the in-memory registry so UI
	// recovery remains available while installer execution holds execMutex.
	if req.Operation == actionListOperations {
		if err := sr.writeListOperationsResponse(file, req); err != nil {
			result = "error"
			gorillalog.Warn("failed to write operation lookup response:", err)
		} else {
			result = "ok"
		}
		return
	}
	cmd, err := commandFromRequestEnvelope(req)
	if err != nil {
		result = "error"
		gorillalog.Warn("failed to map request envelope to command:", err)
		writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "invalid_request", err.Error())
		return
	}

	if err := validateCommand(cmd); err != nil {
		result = "error"
		gorillalog.Warn("command validation failed:", err)
		writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "invalid_request", err.Error())
		return
	}

	// A queued check would wait behind the very work it needs to detect.
	if cmd.Action == actionGetExecutionStatus {
		busy, err := sr.executionBusy()
		if err != nil {
			result = "error"
			gorillalog.Warn("failed to check execution status:", err)
			writeErrorEnvelope(file, req.RequestID, req.Operation, "", "status_unavailable", "could not check execution status")
			return
		}
		if err := json.NewEncoder(file).Encode(serviceEnvelope[executionStatusResponse]{
			Version: pipeProtocolVersion, MessageType: messageTypeResponse,
			Operation: cmd.Action, RequestID: req.RequestID, TimestampUTC: nowRFC3339UTC(),
			Payload: executionStatusResponse{Busy: &busy},
		}); err != nil {
			result = "error"
			gorillalog.Warn("failed to write execution status:", err)
		} else {
			result = "ok"
		}
		return
	}

	if cmd.Action == actionStreamOperationStatus {
		if err := sr.writeStreamOperationStatusSequence(file, req, cmd.Items[0]); err != nil {
			result = "error"
			gorillalog.Warn("failed to write stream response envelope:", err)
			return
		}
		result = "ok"
		return
	}

	resp, err := sr.submit(ctx, cmd)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			result = "canceled"
		} else {
			result = "error"
		}
		gorillalog.Warn("command execution failed:", err)
		code := "command_failed"
		var denied actionDeniedError
		if errors.As(err, &denied) {
			code = denied.reason
		}
		writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, code, err.Error())
		return
	}

	if err := sr.writeSuccessEnvelope(file, req, cmd, resp); err != nil {
		result = "error"
		gorillalog.Warn("failed to write success envelope:", err)
	} else {
		result = "ok"
		gorillalog.Debug("named pipe response sent:", req.Operation, "requestId=", req.RequestID)
	}
}

func (sr *serviceRunner) scheduleRunAfterMutation(ctx context.Context, action string, resp CommandResponse, itemNames ...string) {
	itemName := ""
	if len(itemNames) > 0 {
		itemName = itemNames[0]
	}
	sr.scheduleRunAfterMutationOwned(ctx, action, resp, itemName, nil)
}

func (sr *serviceRunner) scheduleRunAfterMutationOwned(ctx context.Context, action string, resp CommandResponse, itemName string, releaseOwnership func()) {
	if action != actionInstallItem && action != actionRemoveItem {
		return
	}
	operationID := resp.OperationID

	sr.wg.Add(1)
	go func() {
		defer sr.wg.Done()
		defer func() {
			if resp.CleanupPath != "" {
				_ = os.Remove(resp.CleanupPath)
			}
			if releaseOwnership != nil {
				releaseOwnership()
			}
		}()

		verified, err := sr.executeManagedItemOperationWithOwnership(ctx, action, itemName, resp, releaseOwnership != nil)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				sr.appendOperationEvent(operationID, operationTerminalEvent(itemName, action, interruptedOperationResult()))
				return
			}
			gorillalog.Warn("failed to run managed action after service mutation:", err)
			sr.appendOperationEvent(operationID, operationTerminalEvent(itemName, action, managedRunFailureResult(err)))
			return
		}

		sr.appendOperationEvent(operationID, operationTerminalEvent(itemName, action, verified))
	}()
}

type executionStatusResponse struct {
	Busy *bool `json:"busy"`
}

// Probe both service work and standalone runs sharing this app data path.
// Release ownership before writing to the pipe so a slow reader can't block work.
func (sr *serviceRunner) executionBusy() (bool, error) {
	if !sr.execMutex.TryLock() {
		return true, nil
	}
	defer sr.execMutex.Unlock()
	release, err := sr.acquireExecutionLock(sr.cfg.AppDataPath)
	if errors.Is(err, executionlock.ErrActive) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	release()
	return false, nil
}

func commandFromRequestEnvelope(req serviceEnvelope[json.RawMessage]) (Command, error) {
	canonicalAction, ok := canonicalizeAction(req.Operation)
	if !ok {
		return Command{}, fmt.Errorf("unsupported service action %q", req.Operation)
	}

	cmd := Command{Action: canonicalAction}
	switch canonicalAction {
	case actionListOptionalInstalls, actionGetExecutionStatus:
		return cmd, nil
	case actionInstallItem:
		payload, err := decodeEnvelopePayload[installItemRequest](req.Payload)
		if err != nil {
			return Command{}, fmt.Errorf("invalid InstallItem payload: %w", err)
		}
		itemName := strings.TrimSpace(payload.ItemName)
		if itemName == "" {
			return Command{}, errors.New("InstallItem requires itemName")
		}
		mutationID := strings.TrimSpace(payload.MutationID)
		if mutationID == "" {
			return Command{}, errors.New("InstallItem requires mutationId")
		}
		cmd.Items = []string{itemName}
		cmd.MutationID = mutationID
		return cmd, nil
	case actionRemoveItem:
		payload, err := decodeEnvelopePayload[removeItemRequest](req.Payload)
		if err != nil {
			return Command{}, fmt.Errorf("invalid RemoveItem payload: %w", err)
		}
		itemName := strings.TrimSpace(payload.ItemName)
		if itemName == "" {
			return Command{}, errors.New("RemoveItem requires itemName")
		}
		mutationID := strings.TrimSpace(payload.MutationID)
		if mutationID == "" {
			return Command{}, errors.New("RemoveItem requires mutationId")
		}
		cmd.Items = []string{itemName}
		cmd.MutationID = mutationID
		return cmd, nil
	case actionStreamOperationStatus:
		operationID := strings.TrimSpace(req.OperationID)
		if operationID == "" {
			return Command{}, errors.New("StreamOperationStatus requires operationId")
		}
		cmd.Items = []string{operationID}
		return cmd, nil
	default:
		return Command{}, fmt.Errorf("unsupported service action %q", req.Operation)
	}
}

func (sr *serviceRunner) writeSuccessEnvelope(file *os.File, req serviceEnvelope[json.RawMessage], cmd Command, resp CommandResponse) error {
	switch cmd.Action {
	case actionListOptionalInstalls:
		generatedAt := time.Now().UTC()
		items := optionalInstallResponseItems(resp.OptionalItems, generatedAt)
		if err := json.NewEncoder(file).Encode(serviceEnvelope[listOptionalInstallsResponse]{
			Version:      pipeProtocolVersion,
			MessageType:  messageTypeResponse,
			Operation:    actionListOptionalInstalls,
			RequestID:    req.RequestID,
			OperationID:  "",
			TimestampUTC: nowRFC3339UTC(),
			Payload:      listOptionalInstallsResponse{Items: items},
		}); err != nil {
			return err
		}
		return nil
	case actionInstallItem, actionRemoveItem:
		if err := json.NewEncoder(file).Encode(serviceEnvelope[operationAcceptedResponse]{
			Version:      pipeProtocolVersion,
			MessageType:  messageTypeResponse,
			Operation:    cmd.Action,
			RequestID:    req.RequestID,
			OperationID:  resp.OperationID,
			TimestampUTC: nowRFC3339UTC(),
			Payload: operationAcceptedResponse{
				Accepted:    true,
				QueuedAtUTC: nowRFC3339UTC(),
			},
		}); err != nil {
			return err
		}
		return nil
	default:
		writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "unsupported_action", "unsupported service action")
		return nil
	}
}

func (sr *serviceRunner) writeStreamOperationStatusSequence(file *os.File, req serviceEnvelope[json.RawMessage], operationID string) error {
	if !sr.hasTrackedOperation(operationID) {
		writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "invalid_request", "unknown operationId")
		return nil
	}

	if err := json.NewEncoder(file).Encode(serviceEnvelope[streamOperationStatusAckResponse]{
		Version:      pipeProtocolVersion,
		MessageType:  messageTypeResponse,
		Operation:    actionStreamOperationStatus,
		RequestID:    req.RequestID,
		OperationID:  operationID,
		TimestampUTC: nowRFC3339UTC(),
		Payload: streamOperationStatusAckResponse{
			StreamAccepted: true,
		},
	}); err != nil {
		return err
	}
	gorillalog.Debug("stream ack sent for operationId=", operationID)

	sent := 0
	for {
		events, done, ok := sr.snapshotTrackedOperation(operationID)
		if !ok {
			writeErrorEnvelope(file, req.RequestID, req.Operation, req.OperationID, "invalid_request", "unknown operationId")
			return nil
		}
		for sent < len(events) {
			if err := json.NewEncoder(file).Encode(serviceEnvelope[operationStatusEventPayload]{
				Version:      pipeProtocolVersion,
				MessageType:  messageTypeEvent,
				Operation:    actionStreamOperationStatus,
				RequestID:    "",
				OperationID:  operationID,
				TimestampUTC: events[sent].timestamp.UTC().Format(time.RFC3339Nano),
				Payload:      events[sent].operationStatusEventPayload,
			}); err != nil {
				return err
			}
			sent++
		}
		if done {
			return nil
		}
		time.Sleep(streamPollSleep)
	}
}

func (sr *serviceRunner) registerTrackedOperation(operationID string, identity ...string) {
	if strings.TrimSpace(operationID) == "" {
		return
	}
	itemName := ""
	action := ""
	if len(identity) > 0 {
		itemName = identity[0]
	}
	if len(identity) > 1 {
		action = identity[1]
	}
	sr.operationsMu.Lock()
	defer sr.operationsMu.Unlock()
	now := time.Now()
	sr.pruneTrackedOperationsLocked(now)
	sr.operations[operationID] = &trackedOperation{
		events: []trackedOperationEvent{
			{
				operationStatusEventPayload: operationStatusEventPayload{
					State:    "Queued",
					Message:  "Operation queued",
					ItemName: itemName,
					Action:   appCatalogAction(action),
				},
				timestamp: now,
			},
		},
		lastUpdated: now,
	}
}

func (sr *serviceRunner) appendOperationEvent(operationID string, event operationStatusEventPayload) {
	if strings.TrimSpace(operationID) == "" {
		return
	}
	sr.operationsMu.Lock()
	defer sr.operationsMu.Unlock()
	op, ok := sr.operations[operationID]
	if !ok {
		return
	}
	now := time.Now()
	op.events = append(op.events, trackedOperationEvent{operationStatusEventPayload: event, timestamp: now})
	op.lastUpdated = now
	if event.State == "Completed" {
		op.done = true
		op.completedAt = now
	}
	sr.pruneTrackedOperationsLocked(now)
}

func (sr *serviceRunner) hasTrackedOperation(operationID string) bool {
	sr.operationsMu.Lock()
	defer sr.operationsMu.Unlock()
	_, ok := sr.operations[operationID]
	return ok
}

func (sr *serviceRunner) snapshotTrackedOperation(operationID string) ([]trackedOperationEvent, bool, bool) {
	sr.operationsMu.Lock()
	defer sr.operationsMu.Unlock()
	op, ok := sr.operations[operationID]
	if !ok {
		return nil, false, false
	}
	out := make([]trackedOperationEvent, len(op.events))
	copy(out, op.events)
	return out, op.done, true
}

func (sr *serviceRunner) pruneTrackedOperationsLocked(now time.Time) {
	for id, op := range sr.operations {
		if op.done && !op.completedAt.IsZero() && now.Sub(op.completedAt) > trackedCompletedOperationTTL {
			sr.deleteTrackedOperationLocked(id)
		}
	}

	if len(sr.operations) <= trackedOperationsMaxCount {
		return
	}

	type doneOp struct {
		id          string
		completedAt time.Time
	}
	done := make([]doneOp, 0, len(sr.operations))
	for id, op := range sr.operations {
		if !op.done {
			continue
		}
		done = append(done, doneOp{id: id, completedAt: op.completedAt})
	}
	sort.Slice(done, func(i, j int) bool {
		return done[i].completedAt.Before(done[j].completedAt)
	})
	for _, candidate := range done {
		if len(sr.operations) <= trackedOperationsMaxCount {
			return
		}
		sr.deleteTrackedOperationLocked(candidate.id)
	}
}

func (sr *serviceRunner) deleteTrackedOperationLocked(operationID string) {
	delete(sr.operations, operationID)
	for mutationID, mappedOperationID := range sr.mutationOperations {
		if mappedOperationID == operationID {
			delete(sr.mutationOperations, mutationID)
		}
	}
}

func createNamedPipe(pipePath string) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;AU)")
	if err != nil {
		return windows.InvalidHandle, fmt.Errorf("security descriptor: %w", err)
	}

	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}

	name, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return windows.InvalidHandle, err
	}

	return windows.CreateNamedPipe(
		name,
		windows.PIPE_ACCESS_DUPLEX,
		windows.PIPE_TYPE_MESSAGE|windows.PIPE_READMODE_MESSAGE|windows.PIPE_WAIT,
		windows.PIPE_UNLIMITED_INSTANCES,
		64*1024,
		64*1024,
		0,
		&sa,
	)
}

func (sr *serviceRunner) unblockListenerPipe() {
	conn, err := openPipe(servicePipePath(sr.cfg.ServicePipeName), 250*time.Millisecond)
	if err != nil {
		return
	}
	_ = conn.Close()
}

func (sr *serviceRunner) takeListenerPipe(handle windows.Handle) bool {
	sr.pipeListenerMu.Lock()
	defer sr.pipeListenerMu.Unlock()
	if sr.pipeListenerHandle != handle {
		return false
	}
	sr.pipeListenerHandle = 0
	return true
}

func (sr *serviceRunner) closeListenerPipe() {
	sr.pipeListenerMu.Lock()
	handle := sr.pipeListenerHandle
	sr.pipeListenerHandle = 0
	sr.pipeListenerMu.Unlock()

	if handle != 0 && handle != windows.InvalidHandle {
		_ = windows.CloseHandle(handle)
	}
}

func (sr *serviceRunner) trackActiveConnection(ctx context.Context, handle windows.Handle) error {
	sr.activeConnMu.Lock()
	defer sr.activeConnMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	sr.activeConns[handle] = struct{}{}
	return nil
}

func (sr *serviceRunner) untrackActiveConnection(handle windows.Handle) {
	sr.activeConnMu.Lock()
	defer sr.activeConnMu.Unlock()
	delete(sr.activeConns, handle)
}

func (sr *serviceRunner) closeActiveConnections() {
	sr.activeConnMu.Lock()
	defer sr.activeConnMu.Unlock()
	for handle := range sr.activeConns {
		_ = windows.CloseHandle(handle)
	}
}

type gorillaWindowsService struct {
	cfg            config.Configuration
	managedRun     managed.RunFunc
	managedItemRun managed.ItemRunFunc
}

func (g *gorillaWindowsService) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	return newServiceRunner(g.cfg, g.managedRun, g.managedItemRun).runService(requests, changes)
}

func (sr *serviceRunner) runService(requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := sr.start(ctx); err != nil {
		return false, 1
	}

	changes <- svc.Status{State: svc.Running, Accepts: accepted}

	var exitCode uint32
serviceLoop:
	for {
		select {
		case err := <-sr.pipeFailure:
			gorillalog.Warn("service named pipe endpoint failed:", err)
			exitCode = 1
			break serviceLoop
		case req, ok := <-requests:
			if !ok {
				break serviceLoop
			}
			switch req.Cmd {
			case svc.Interrogate:
				changes <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				break serviceLoop
			}
		}
	}

	changes <- svc.Status{State: svc.StopPending}
	cancel()
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopCancel()
	sr.stop(stopCtx)
	return false, exitCode
}

func Run(cfg config.Configuration, managedRun managed.RunFunc, managedItemRuns ...managed.ItemRunFunc) error {
	var managedItemRun managed.ItemRunFunc
	if len(managedItemRuns) > 0 {
		managedItemRun = managedItemRuns[0]
	}
	return svc.Run(cfg.ServiceName, &gorillaWindowsService{cfg: cfg, managedRun: managedRun, managedItemRun: managedItemRun})
}
