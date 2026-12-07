//go:build windows

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	managed "github.com/1dustindavis/gorilla/pkg/managedrun"
)

func TestDecodeBoundedPipeRequestAcceptsFragmentedInput(t *testing.T) {
	request := serviceEnvelope[any]{
		Version:      pipeProtocolVersion,
		MessageType:  messageTypeRequest,
		Operation:    actionListOperations,
		RequestID:    "fragmented-request",
		TimestampUTC: nowRFC3339UTC(),
		Payload:      struct{}{},
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}

	reader := &fragmentReader{chunks: [][]byte{
		encoded[:len(encoded)/3],
		encoded[len(encoded)/3 : 2*len(encoded)/3],
		append(encoded[2*len(encoded)/3:], '\n'),
	}}
	var decoded serviceEnvelope[json.RawMessage]
	if err := decodeBoundedPipeRequest(reader, &decoded); err != nil {
		t.Fatalf("decode fragmented request: %v", err)
	}
	if decoded.RequestID != request.RequestID || decoded.Operation != request.Operation {
		t.Fatalf("unexpected request: %+v", decoded)
	}
}

func TestDecodeBoundedPipeRequestEnforcesExactBoundary(t *testing.T) {
	for _, size := range []int{maxPipeRequestBytes, maxPipeRequestBytes + 1} {
		t.Run(fmt.Sprintf("%d_bytes", size), func(t *testing.T) {
			request := requestWithEncodedSize(t, size)
			var decoded serviceEnvelope[json.RawMessage]
			err := decodeBoundedPipeRequest(strings.NewReader(request), &decoded)
			if size == maxPipeRequestBytes && err != nil {
				t.Fatalf("decode exact-limit request: %v", err)
			}
			if size > maxPipeRequestBytes && !errors.Is(err, errPipeRequestTooLarge) {
				t.Fatalf("decode error = %v, want request-too-large", err)
			}
		})
	}
}

func TestPipeDeadlineReaderRejectsAvailableDataAfterDeadline(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	if _, err := writer.Write([]byte("available")); err != nil {
		t.Fatal(err)
	}

	buffer := make([]byte, 16)
	_, err = (pipeDeadlineReader{file: reader, deadline: time.Now().Add(-time.Second)}).Read(buffer)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read error = %v, want deadline exceeded", err)
	}
}

func TestStalledPipeRequestsReleaseHandlerCapacity(t *testing.T) {
	originalTimeout := pipeRequestReadTimeout
	originalPoll := pipeRequestPollInterval
	pipeRequestReadTimeout = 150 * time.Millisecond
	pipeRequestPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		pipeRequestReadTimeout = originalTimeout
		pipeRequestPollInterval = originalPoll
	})

	cfg, stop := startPipeResilienceService(t)
	defer stop()

	stalled := make([]*os.File, 0, maxConcurrentPipeHandlers)
	defer func() {
		for _, conn := range stalled {
			_ = conn.Close()
		}
	}()
	for i := 0; i < maxConcurrentPipeHandlers; i++ {
		conn, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
		if err != nil {
			t.Fatalf("open stalled connection %d: %v", i, err)
		}
		stalled = append(stalled, conn)
	}

	time.Sleep(2 * pipeRequestReadTimeout)
	assertListOperationsResponds(t, cfg, 5*time.Second)
}

func TestOverloadResponsePoolPreservesListenerAndServerBusyEnvelope(t *testing.T) {
	cfg, stop := startPipeResilienceService(t)
	defer stop()

	held := make([]*os.File, 0, maxConcurrentPipeHandlers)
	defer func() {
		for _, conn := range held {
			_ = conn.Close()
		}
	}()
	request := listOperationsRequest("held")
	for i := 0; i < maxConcurrentPipeHandlers; i++ {
		conn, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
		if err != nil {
			t.Fatalf("open held connection %d: %v", i, err)
		}
		if err := json.NewEncoder(conn).Encode(request); err != nil {
			t.Fatalf("send held request %d: %v", i, err)
		}
		held = append(held, conn)
	}

	for i := 0; i < 2; i++ {
		conn, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
		if err != nil {
			t.Fatalf("listener stopped accepting after overload client %d: %v", i, err)
		}
		var response serviceEnvelope[errorResponsePayload]
		if err := json.NewDecoder(conn).Decode(&response); err != nil {
			t.Fatalf("decode overload response %d: %v", i, err)
		}
		if response.MessageType != messageTypeError || response.Payload.ErrorCode != "server_busy" {
			t.Fatalf("unexpected overload response %d: %+v", i, response)
		}
		_ = conn.Close()
	}
}

func startPipeResilienceService(t *testing.T) (config.Configuration, func()) {
	t.Helper()
	cfg := config.Configuration{
		AppDataPath:     t.TempDir(),
		ServicePipeName: fmt.Sprintf("gorilla-pipe-resilience-%d", time.Now().UnixNano()),
		ServiceInterval: "1h",
		ServiceMode:     true,
		ServiceName:     "gorilla-pipe-resilience",
	}
	sr := newServiceRunner(cfg, func(config.Configuration) (managed.RunResult, error) {
		return managed.RunResult{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := sr.start(ctx); err != nil {
		cancel()
		t.Fatalf("start service: %v", err)
	}
	return cfg, func() {
		cancel()
		bestEffortUnblockPipeListener(cfg)
		sr.stop(context.Background())
	}
}

func assertListOperationsResponds(t *testing.T, cfg config.Configuration, timeout time.Duration) {
	t.Helper()
	conn, err := openPipe(servicePipePath(cfg.ServicePipeName), timeout)
	if err != nil {
		t.Fatalf("open valid connection: %v", err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(listOperationsRequest("valid")); err != nil {
		t.Fatalf("send valid request: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		var response serviceEnvelope[json.RawMessage]
		done <- json.NewDecoder(conn).Decode(&response)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("decode valid response: %v", err)
		}
	case <-time.After(timeout):
		t.Fatal("valid request did not receive a response")
	}
}

func listOperationsRequest(requestID string) serviceEnvelope[any] {
	return serviceEnvelope[any]{
		Version:      pipeProtocolVersion,
		MessageType:  messageTypeRequest,
		Operation:    actionListOperations,
		RequestID:    requestID,
		TimestampUTC: nowRFC3339UTC(),
		Payload:      struct{}{},
	}
}

func requestWithEncodedSize(t *testing.T, size int) string {
	t.Helper()
	const marker = "PADDING"
	template := fmt.Sprintf(
		`{"version":"v1","messageType":"Request","operation":"ListOperations","requestId":"large","operationId":"","timestampUtc":"%s","payload":{"padding":"%s"}}`,
		nowRFC3339UTC(), marker,
	)
	padding := size - (len(template) - len(marker))
	if padding < 0 {
		t.Fatalf("requested encoded size %d is too small", size)
	}
	request := strings.Replace(template, marker, strings.Repeat("x", padding), 1)
	if len(request) != size {
		t.Fatalf("request size = %d, want %d", len(request), size)
	}
	return request
}

type fragmentReader struct {
	chunks [][]byte
}

func (r *fragmentReader) Read(p []byte) (int, error) {
	if len(r.chunks) == 0 {
		return 0, io.EOF
	}
	chunk := r.chunks[0]
	time.Sleep(time.Millisecond)
	n := copy(p, chunk)
	if n == len(chunk) {
		r.chunks = r.chunks[1:]
	} else {
		r.chunks[0] = chunk[n:]
	}
	return n, nil
}

var _ io.Reader = (*fragmentReader)(nil)
