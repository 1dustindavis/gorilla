//go:build windows

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	"golang.org/x/sys/windows"
)

func TestPipeConnectTimeout(t *testing.T) {
	for action, want := range map[string]time.Duration{
		actionGetExecutionStatus:    5 * time.Second,
		actionListOptionalInstalls:  5 * time.Second,
		actionInstallItem:           30 * time.Second,
		actionRemoveItem:            30 * time.Second,
		actionStreamOperationStatus: 30 * time.Second,
		actionRun:                   30 * time.Second,
	} {
		if got := pipeConnectTimeout(action); got != want {
			t.Errorf("pipeConnectTimeout(%q) = %v, want %v", action, got, want)
		}
	}
}

func TestSendCommandReturnsErrorWhenServiceClosesWithoutEnvelope(t *testing.T) {
	pipeName := fmt.Sprintf("gorilla-client-close-%d", time.Now().UnixNano())
	pipePath := servicePipePath(pipeName)
	handle, err := createNamedPipe(pipePath)
	if err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan error, 1)
	go func() {
		if err := windows.ConnectNamedPipe(handle, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			_ = windows.CloseHandle(handle)
			serverDone <- err
			return
		}
		file := os.NewFile(uintptr(handle), pipePath)
		var request serviceEnvelope[json.RawMessage]
		decodeErr := json.NewDecoder(file).Decode(&request)
		_ = windows.DisconnectNamedPipe(handle)
		_ = file.Close()
		serverDone <- decodeErr
	}()

	_, err = sendCommand(config.Configuration{ServicePipeName: pipeName}, Command{Action: actionListOptionalInstalls})
	if err == nil {
		t.Fatal("expected transport close to return an error")
	}
	if !strings.Contains(err.Error(), "failed to decode service response") {
		t.Fatalf("unexpected client error: %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("server failed: %v", err)
	}
}

func TestSendCommandRejectsInvalidSuccessEnvelopes(t *testing.T) {
	tests := []struct {
		name    string
		cmd     Command
		mutate  func(*serviceEnvelope[any])
		wantErr string
	}{
		{
			name: "wrong version",
			cmd:  Command{Action: actionListOptionalInstalls},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.Version = "v2"
			},
			wantErr: "unsupported service protocol version",
		},
		{
			name: "wrong request id",
			cmd:  Command{Action: actionListOptionalInstalls},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.RequestID = "another-request"
			},
			wantErr: "unexpected service response requestId",
		},
		{
			name: "wrong operation",
			cmd:  Command{Action: actionListOptionalInstalls},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.Operation = actionInstallItem
			},
			wantErr: "unexpected service response operation",
		},
		{
			name: "invalid timestamp",
			cmd:  Command{Action: actionListOptionalInstalls},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.TimestampUTC = "not-a-timestamp"
			},
			wantErr: "invalid service response timestamp",
		},
		{
			name: "blank item name",
			cmd:  Command{Action: actionListOptionalInstalls},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.Payload = listOptionalInstallsResponse{Items: []optionalInstallResponseItem{{}}}
			},
			wantErr: "without an itemName",
		},
		{
			name: "missing accepted operation id",
			cmd:  Command{Action: actionInstallItem, Items: []string{"Example"}},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.OperationID = ""
			},
			wantErr: "without an operationId",
		},
		{
			name: "invalid queued timestamp",
			cmd:  Command{Action: actionRemoveItem, Items: []string{"Example"}},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.Payload = operationAcceptedResponse{Accepted: true, QueuedAtUTC: "bad"}
			},
			wantErr: "invalid operation queuedAtUtc",
		},
		{
			name: "wrong stream operation id",
			cmd:  Command{Action: actionStreamOperationStatus, Items: []string{"operation-1"}},
			mutate: func(resp *serviceEnvelope[any]) {
				resp.OperationID = "operation-2"
			},
			wantErr: "unexpected service response operationId",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := sendCraftedClientResponse(t, tc.cmd, func(req serviceEnvelope[json.RawMessage]) serviceEnvelope[any] {
				resp := validClientResponse(req)
				tc.mutate(&resp)
				return resp
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("sendCommand error=%v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestSendCommandReturnsTruthfulAcknowledgements(t *testing.T) {
	tests := []struct {
		name            string
		cmd             Command
		wantOperationID string
		wantMessage     string
	}{
		{
			name:            "install accepted",
			cmd:             Command{Action: actionInstallItem, Items: []string{"Example"}},
			wantOperationID: "operation-1",
			wantMessage:     "InstallItem accepted by service",
		},
		{
			name:            "remove accepted",
			cmd:             Command{Action: actionRemoveItem, Items: []string{"Example"}},
			wantOperationID: "operation-1",
			wantMessage:     "RemoveItem accepted by service",
		},
		{
			name:            "stream acknowledged",
			cmd:             Command{Action: actionStreamOperationStatus, Items: []string{"operation-stream"}},
			wantOperationID: "operation-stream",
			wantMessage:     "StreamOperationStatus acknowledged by service",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pipeName, serverDone := startCraftedClientServer(t, func(req serviceEnvelope[json.RawMessage]) serviceEnvelope[any] {
				return validClientResponse(req)
			})
			resp, err := sendCommand(config.Configuration{ServicePipeName: pipeName}, tc.cmd)
			if err != nil {
				t.Fatal(err)
			}
			if resp.OperationID != tc.wantOperationID || resp.Message != tc.wantMessage {
				t.Fatalf("unexpected acknowledgement response: %+v", resp)
			}
			if err := <-serverDone; err != nil {
				t.Fatalf("server failed: %v", err)
			}
		})
	}
}

func TestMapListOptionalInstallsRequiresItemsArray(t *testing.T) {
	tests := []struct {
		name    string
		payload json.RawMessage
	}{
		{name: "missing payload"},
		{name: "null payload", payload: json.RawMessage(`null`)},
		{name: "empty object", payload: json.RawMessage(`{}`)},
		{name: "null items", payload: json.RawMessage(`{"items":null}`)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mapEnvelopeToCommandResponse(serviceEnvelope[json.RawMessage]{
				Operation: actionListOptionalInstalls,
				Payload:   tc.payload,
			})
			if err == nil || !strings.Contains(err.Error(), "missing the optional install items array") {
				t.Fatalf("map error=%v", err)
			}
		})
	}

	resp, err := mapEnvelopeToCommandResponse(serviceEnvelope[json.RawMessage]{
		Operation: actionListOptionalInstalls,
		Payload:   json.RawMessage(`{"items":[]}`),
	})
	if err != nil || resp.Items == nil || len(resp.Items) != 0 {
		t.Fatalf("explicit empty items response=%+v, error=%v", resp, err)
	}
}

func TestMapListOptionalInstallsReportsUnavailableSnapshot(t *testing.T) {
	resp, err := mapEnvelopeToCommandResponse(serviceEnvelope[json.RawMessage]{
		Operation: actionListOptionalInstalls,
		Payload:   json.RawMessage(`{"items":[],"snapshotAvailable":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message != "App Catalog snapshot unavailable" {
		t.Fatalf("unavailable snapshot response: %+v", resp)
	}
}

func TestSendCommandPreservesBestEffortServerBusyError(t *testing.T) {
	cmd := Command{Action: actionListOptionalInstalls}
	err := sendCraftedClientResponse(t, cmd, func(serviceEnvelope[json.RawMessage]) serviceEnvelope[any] {
		return serviceEnvelope[any]{
			Version:      pipeProtocolVersion,
			MessageType:  messageTypeError,
			Operation:    actionStreamOperationStatus,
			TimestampUTC: nowRFC3339UTC(),
			Payload: errorResponsePayload{
				ErrorCode:    "server_busy",
				ErrorMessage: "service is busy; retry shortly",
			},
		}
	})
	if err == nil || err.Error() != "service is busy; retry shortly" {
		t.Fatalf("unexpected server-busy error: %v", err)
	}
}

func sendCraftedClientResponse(
	t *testing.T,
	cmd Command,
	response func(serviceEnvelope[json.RawMessage]) serviceEnvelope[any],
) error {
	t.Helper()
	pipeName, serverDone := startCraftedClientServer(t, response)
	_, err := sendCommand(config.Configuration{ServicePipeName: pipeName}, cmd)
	if serverErr := <-serverDone; serverErr != nil {
		t.Fatalf("server failed: %v", serverErr)
	}
	return err
}

func startCraftedClientServer(
	t *testing.T,
	response func(serviceEnvelope[json.RawMessage]) serviceEnvelope[any],
) (string, <-chan error) {
	t.Helper()
	pipeName := fmt.Sprintf("gorilla-client-response-%d", time.Now().UnixNano())
	pipePath := servicePipePath(pipeName)
	handle, err := createNamedPipe(pipePath)
	if err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan error, 1)
	go func() {
		if err := windows.ConnectNamedPipe(handle, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			_ = windows.CloseHandle(handle)
			serverDone <- err
			return
		}
		file := os.NewFile(uintptr(handle), pipePath)
		defer file.Close()

		var request serviceEnvelope[json.RawMessage]
		if err := json.NewDecoder(file).Decode(&request); err != nil {
			serverDone <- err
			return
		}
		if err := json.NewEncoder(file).Encode(response(request)); err != nil {
			serverDone <- err
			return
		}
		serverDone <- nil
	}()
	return pipeName, serverDone
}

func validClientResponse(req serviceEnvelope[json.RawMessage]) serviceEnvelope[any] {
	resp := serviceEnvelope[any]{
		Version:      pipeProtocolVersion,
		MessageType:  messageTypeResponse,
		Operation:    req.Operation,
		RequestID:    req.RequestID,
		OperationID:  req.OperationID,
		TimestampUTC: nowRFC3339UTC(),
	}
	switch req.Operation {
	case actionListOptionalInstalls:
		resp.Payload = listOptionalInstallsResponse{Items: []optionalInstallResponseItem{}}
	case actionInstallItem, actionRemoveItem:
		resp.OperationID = "operation-1"
		resp.Payload = operationAcceptedResponse{Accepted: true, QueuedAtUTC: nowRFC3339UTC()}
	case actionStreamOperationStatus:
		resp.Payload = streamOperationStatusAckResponse{StreamAccepted: true}
	}
	return resp
}
