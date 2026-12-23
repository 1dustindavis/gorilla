//go:build windows

package service

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	"golang.org/x/sys/windows"
)

// Keep the longer startup window for requests that can change machine state.
// This timeout only covers opening the pipe, never waiting for a reply.
func pipeConnectTimeout(action string) time.Duration {
	switch action {
	case actionGetExecutionStatus, actionListOptionalInstalls:
		return 5 * time.Second
	default:
		return 30 * time.Second
	}
}

func sendCommand(cfg config.Configuration, cmd Command) (CommandResponse, error) {
	requestEnvelope, err := makeRequestEnvelope(cmd)
	if err != nil {
		return CommandResponse{}, err
	}

	pipePath := servicePipePath(cfg.ServicePipeName)
	conn, err := openPipe(pipePath, pipeConnectTimeout(cmd.Action))
	if err != nil {
		return CommandResponse{}, fmt.Errorf("failed to connect to service pipe %s: %w", pipePath, err)
	}
	defer func() {
		_ = conn.Close()
	}()

	if err := json.NewEncoder(conn).Encode(requestEnvelope); err != nil {
		return CommandResponse{}, fmt.Errorf("failed to send service command: %w", err)
	}

	var rawResp serviceEnvelope[json.RawMessage]
	if err := json.NewDecoder(conn).Decode(&rawResp); err != nil {
		return CommandResponse{}, fmt.Errorf("failed to decode service response: %w", err)
	}
	if err := validateResponseEnvelope(rawResp, requestEnvelope); err != nil {
		return CommandResponse{}, err
	}

	switch rawResp.MessageType {
	case messageTypeError:
		errPayload, decodeErr := decodeEnvelopePayload[errorResponsePayload](rawResp.Payload)
		if decodeErr != nil {
			return CommandResponse{}, fmt.Errorf("failed to decode service error payload: %w", decodeErr)
		}
		if strings.TrimSpace(errPayload.ErrorMessage) == "" {
			errPayload.ErrorMessage = "service command failed"
		}
		return CommandResponse{}, errors.New(errPayload.ErrorMessage)
	case messageTypeResponse:
		resp, mapErr := mapEnvelopeToCommandResponse(rawResp)
		if mapErr != nil {
			return CommandResponse{}, mapErr
		}
		return resp, nil
	default:
		return CommandResponse{}, fmt.Errorf("unsupported service messageType %q", rawResp.MessageType)
	}
}

func validateResponseEnvelope[T any](raw serviceEnvelope[json.RawMessage], request serviceEnvelope[T]) error {
	if raw.Version != pipeProtocolVersion {
		return fmt.Errorf("unsupported service protocol version %q", raw.Version)
	}
	if _, err := time.Parse(time.RFC3339, raw.TimestampUTC); err != nil {
		return fmt.Errorf("invalid service response timestamp %q: %w", raw.TimestampUTC, err)
	}

	// Errors emitted before the service reads a request have only best-effort
	// correlation. Preserve their useful payload after validating the v1 header.
	if raw.MessageType == messageTypeError {
		return nil
	}

	if raw.Operation != request.Operation {
		return fmt.Errorf("unexpected service response operation %q, want %q", raw.Operation, request.Operation)
	}
	if raw.RequestID != request.RequestID {
		return fmt.Errorf("unexpected service response requestId %q, want %q", raw.RequestID, request.RequestID)
	}
	if request.OperationID != "" && raw.OperationID != request.OperationID {
		return fmt.Errorf("unexpected service response operationId %q, want %q", raw.OperationID, request.OperationID)
	}
	return nil
}

func servicePipePath(pipeName string) string {
	if strings.HasPrefix(pipeName, `\\.\pipe\`) {
		return pipeName
	}
	return `\\.\pipe\` + strings.TrimSpace(pipeName)
}

func openPipe(pipePath string, timeout time.Duration) (*os.File, error) {
	deadline := time.Now().Add(timeout)
	for {
		pathPtr, err := windows.UTF16PtrFromString(pipePath)
		if err != nil {
			return nil, err
		}

		handle, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err == nil {
			return os.NewFile(uintptr(handle), pipePath), nil
		}

		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func makeRequestEnvelope(cmd Command) (serviceEnvelope[any], error) {
	envelope := serviceEnvelope[any]{
		Version:      pipeProtocolVersion,
		MessageType:  messageTypeRequest,
		Operation:    cmd.Action,
		RequestID:    newRequestID(),
		OperationID:  "",
		TimestampUTC: nowRFC3339UTC(),
		Payload:      listOptionalInstallsRequest{},
	}

	switch cmd.Action {
	case actionGetExecutionStatus:
		envelope.Payload = struct{}{}
	case actionListOptionalInstalls:
		envelope.Payload = listOptionalInstallsRequest{}
	case actionInstallItem, actionRemoveItem:
		// Independent CLI processes can read the same Windows clock tick.
		// An acknowledgement retry must keep the caller's original ID.
		mutationID := strings.TrimSpace(cmd.MutationID)
		if mutationID == "" {
			mutationID = rand.Text()
		}
		if cmd.Action == actionInstallItem {
			envelope.Payload = installItemRequest{ItemName: cmd.Items[0], MutationID: mutationID}
		} else {
			envelope.Payload = removeItemRequest{ItemName: cmd.Items[0], MutationID: mutationID}
		}
	case actionStreamOperationStatus:
		envelope.OperationID = cmd.Items[0]
		envelope.Payload = streamOperationStatusRequest{}
	default:
		return serviceEnvelope[any]{}, fmt.Errorf("unsupported service action %q", cmd.Action)
	}

	return envelope, nil
}

func mapEnvelopeToCommandResponse(raw serviceEnvelope[json.RawMessage]) (CommandResponse, error) {
	resp := CommandResponse{Status: "ok", OperationID: raw.OperationID}

	switch raw.Operation {
	case actionGetExecutionStatus:
		payload, err := decodeEnvelopePayload[executionStatusResponse](raw.Payload)
		if err != nil || payload.Busy == nil {
			return CommandResponse{}, errors.New("invalid GetExecutionStatus response")
		}
		resp.Message = "idle"
		if *payload.Busy {
			resp.Message = "busy"
		}
		return resp, nil
	case actionListOptionalInstalls:
		payload, err := decodeEnvelopePayload[listOptionalInstallsResponse](raw.Payload)
		if err != nil {
			return CommandResponse{}, fmt.Errorf("failed to decode ListOptionalInstalls payload: %w", err)
		}
		if payload.Items == nil {
			return CommandResponse{}, errors.New("service response is missing the optional install items array")
		}
		items := make([]string, 0, len(payload.Items))
		for _, item := range payload.Items {
			if strings.TrimSpace(item.ItemName) == "" {
				return CommandResponse{}, errors.New("service response contains an optional install without an itemName")
			}
			items = append(items, item.ItemName)
		}
		slices.Sort(items)
		resp.Items = items
		if payload.SnapshotAvailable != nil && !*payload.SnapshotAvailable {
			if len(items) != 0 {
				return CommandResponse{}, errors.New("service returned optional install items without an available snapshot")
			}
			resp.Message = "App Catalog snapshot unavailable"
		}
		return resp, nil
	case actionInstallItem, actionRemoveItem:
		payload, err := decodeEnvelopePayload[operationAcceptedResponse](raw.Payload)
		if err != nil {
			return CommandResponse{}, fmt.Errorf("failed to decode operation accepted payload: %w", err)
		}
		if !payload.Accepted {
			return CommandResponse{}, errors.New("service did not accept operation")
		}
		if strings.TrimSpace(raw.OperationID) == "" {
			return CommandResponse{}, errors.New("service accepted operation without an operationId")
		}
		if _, err := time.Parse(time.RFC3339, payload.QueuedAtUTC); err != nil {
			return CommandResponse{}, fmt.Errorf("invalid operation queuedAtUtc %q: %w", payload.QueuedAtUTC, err)
		}
		resp.Message = fmt.Sprintf("%s accepted by service", raw.Operation)
		return resp, nil
	case actionStreamOperationStatus:
		payload, err := decodeEnvelopePayload[streamOperationStatusAckResponse](raw.Payload)
		if err != nil {
			return CommandResponse{}, fmt.Errorf("failed to decode stream ack payload: %w", err)
		}
		if !payload.StreamAccepted {
			return CommandResponse{}, errors.New("service rejected stream request")
		}
		if strings.TrimSpace(raw.OperationID) == "" {
			return CommandResponse{}, errors.New("service acknowledged stream without an operationId")
		}
		resp.Message = "StreamOperationStatus acknowledged by service"
		return resp, nil
	default:
		return CommandResponse{}, fmt.Errorf("unsupported response operation %q", raw.Operation)
	}
}
