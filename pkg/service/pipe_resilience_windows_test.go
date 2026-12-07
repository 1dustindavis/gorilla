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
	"sync"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	managed "github.com/1dustindavis/gorilla/pkg/managedrun"
	"golang.org/x/sys/windows"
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

func TestWindowsMessagePipeReadReturnsPartialBytesWithMoreData(t *testing.T) {
	pipePath := servicePipePath(fmt.Sprintf("gorilla-partial-read-%d", time.Now().UnixNano()))
	handle, err := createNamedPipe(pipePath)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(handle), pipePath)
	t.Cleanup(func() {
		_ = windows.DisconnectNamedPipe(handle)
		_ = file.Close()
	})

	clientDone := make(chan error, 1)
	releaseClient := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseClient) }) }
	t.Cleanup(release)
	go func() {
		conn, err := openPipe(pipePath, 5*time.Second)
		if err == nil {
			_, err = conn.Write(bytesOf('x', 4096))
			<-releaseClient
			_ = conn.Close()
		}
		clientDone <- err
	}()
	if err := windows.ConnectNamedPipe(handle, nil); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		t.Fatalf("connect server pipe: %v", err)
	}

	buffer := make([]byte, 257)
	n, err := file.Read(buffer)
	if n != len(buffer) || !errors.Is(err, windows.ERROR_MORE_DATA) {
		t.Fatalf("message read = %d, %v; want %d bytes with ERROR_MORE_DATA", n, err, len(buffer))
	}
	release()
	if err := <-clientDone; err != nil {
		t.Fatalf("client write: %v", err)
	}
}

func TestRealNamedPipeRequestBoundariesAndFragmentation(t *testing.T) {
	_, cfg, stop := startPipeResilienceService(t)
	defer stop()

	t.Run("fragmented", func(t *testing.T) {
		encoded, err := json.Marshal(listOperationsRequest("fragmented-real-pipe"))
		if err != nil {
			t.Fatal(err)
		}
		conn := openTestPipe(t, cfg)
		defer conn.Close()
		for _, fragment := range [][]byte{
			encoded[:len(encoded)/3],
			encoded[len(encoded)/3 : 2*len(encoded)/3],
			encoded[2*len(encoded)/3:],
		} {
			writePipeBytes(t, conn, fragment)
			time.Sleep(15 * time.Millisecond)
		}
		assertResponseEnvelope(t, conn, 5*time.Second)
	})

	t.Run("larger_than_decoder_buffer", func(t *testing.T) {
		conn := openTestPipe(t, cfg)
		defer conn.Close()
		writePipeBytes(t, conn, []byte(requestWithEncodedSize(t, 4096)))
		assertResponseEnvelope(t, conn, 5*time.Second)
	})

	t.Run("exact_limit", func(t *testing.T) {
		conn := openTestPipe(t, cfg)
		defer conn.Close()
		writePipeBytes(t, conn, []byte(requestWithEncodedSize(t, maxPipeRequestBytes)))
		assertResponseEnvelope(t, conn, 5*time.Second)
	})

	t.Run("one_byte_over", func(t *testing.T) {
		conn := openTestPipe(t, cfg)
		defer conn.Close()
		writeErr := writePipeBytesResult(conn, []byte(requestWithEncodedSize(t, maxPipeRequestBytes+1)))
		if writeErr == nil {
			assertInvalidRequestOrTransportClose(t, conn, 5*time.Second)
		}
		assertListOperationsResponds(t, cfg, 5*time.Second)
	})
}

func TestPipeRequestDeadlineIsAbsoluteAcrossPeriodicFragments(t *testing.T) {
	originalTimeout := pipeRequestReadTimeout
	originalPoll := pipeRequestPollInterval
	pipeRequestReadTimeout = 180 * time.Millisecond
	pipeRequestPollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		pipeRequestReadTimeout = originalTimeout
		pipeRequestPollInterval = originalPoll
	})

	_, cfg, stop := startPipeResilienceService(t)
	defer stop()
	conn := openTestPipe(t, cfg)
	defer conn.Close()
	writePipeBytes(t, conn, []byte(`{"version":"v1","payload":{"padding":"`))

	readDone := make(chan error, 1)
	go func() {
		var response serviceEnvelope[json.RawMessage]
		readDone <- json.NewDecoder(conn).Decode(&response)
	}()
	started := time.Now()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-ticker.C:
			_ = writePipeBytesResult(conn, []byte("x"))
		case <-readDone:
			elapsed := time.Since(started)
			if elapsed < pipeRequestReadTimeout-30*time.Millisecond {
				t.Fatalf("request ended before absolute deadline: %v", elapsed)
			}
			if elapsed > time.Second {
				t.Fatalf("periodic fragments extended request deadline: %v", elapsed)
			}
			return
		case <-deadline.C:
			t.Fatal("periodic incomplete request did not time out")
		}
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

	_, cfg, stop := startPipeResilienceService(t)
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

func TestPipeCapacityRemainsBoundedAndRecovers(t *testing.T) {
	sr, cfg, stop := startPipeResilienceService(t)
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
	waitForPipeSlots(t, sr.handlerSem, maxConcurrentPipeHandlers)

	rejections := make([]*os.File, 0, maxConcurrentPipeRejections)
	defer func() {
		for _, conn := range rejections {
			_ = conn.Close()
		}
	}()
	for i := 0; i < maxConcurrentPipeRejections; i++ {
		conn, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
		if err != nil {
			t.Fatalf("open held rejection %d: %v", i, err)
		}
		rejections = append(rejections, conn)
		waitForPipeSlots(t, sr.rejectionSem, i+1)
	}

	for i := 0; i < 2; i++ {
		conn, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
		if err != nil {
			t.Fatalf("listener stopped accepting with both pools full at %d: %v", i, err)
		}
		assertPipeTransportCloses(t, conn, 5*time.Second)
		_ = conn.Close()
	}

	assertServerBusy(t, rejections[0], 5*time.Second)
	_ = rejections[0].Close()
	rejections = rejections[1:]
	waitForPipeSlots(t, sr.rejectionSem, maxConcurrentPipeRejections-1)

	later, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
	if err != nil {
		t.Fatalf("open later overload client: %v", err)
	}
	assertServerBusy(t, later, 5*time.Second)
	_ = later.Close()

	for _, conn := range held {
		_ = conn.Close()
	}
	held = nil
	for _, conn := range rejections {
		_ = conn.Close()
	}
	rejections = nil
	waitForPipeSlots(t, sr.handlerSem, 0)
	waitForPipeSlots(t, sr.rejectionSem, 0)
	assertListOperationsResponds(t, cfg, 5*time.Second)
}

func assertServerBusy(t *testing.T, conn *os.File, timeout time.Duration) {
	t.Helper()
	result := make(chan struct {
		envelope serviceEnvelope[errorResponsePayload]
		err      error
	}, 1)
	go func() {
		var envelope serviceEnvelope[errorResponsePayload]
		err := json.NewDecoder(conn).Decode(&envelope)
		result <- struct {
			envelope serviceEnvelope[errorResponsePayload]
			err      error
		}{envelope: envelope, err: err}
	}()
	select {
	case got := <-result:
		if got.err != nil {
			t.Fatalf("decode overload response: %v", got.err)
		}
		if got.envelope.MessageType != messageTypeError || got.envelope.Payload.ErrorCode != "server_busy" {
			t.Fatalf("unexpected overload response: %+v", got.envelope)
		}
	case <-time.After(timeout):
		t.Fatal("overload response timed out")
	}
}

func assertPipeTransportCloses(t *testing.T, conn *os.File, timeout time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		var response serviceEnvelope[json.RawMessage]
		done <- json.NewDecoder(conn).Decode(&response)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected direct overload connection to close without a response")
		}
	case <-time.After(timeout):
		t.Fatal("direct overload connection stayed open")
	}
}

func waitForPipeSlots(t *testing.T, slots chan struct{}, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(slots) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pipe slots = %d, want %d", len(slots), want)
}

func startPipeResilienceService(t *testing.T) (*serviceRunner, config.Configuration, func()) {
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
	return sr, cfg, func() {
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

func openTestPipe(t *testing.T, cfg config.Configuration) *os.File {
	t.Helper()
	conn, err := openPipe(servicePipePath(cfg.ServicePipeName), 5*time.Second)
	if err != nil {
		t.Fatalf("open service pipe: %v", err)
	}
	return conn
}

func writePipeBytes(t *testing.T, conn *os.File, data []byte) {
	t.Helper()
	if err := writePipeBytesResult(conn, data); err != nil {
		t.Fatalf("write pipe request: %v", err)
	}
}

func writePipeBytesResult(conn *os.File, data []byte) error {
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func assertResponseEnvelope(t *testing.T, conn *os.File, timeout time.Duration) {
	t.Helper()
	result := make(chan struct {
		envelope serviceEnvelope[json.RawMessage]
		err      error
	}, 1)
	go func() {
		var envelope serviceEnvelope[json.RawMessage]
		err := json.NewDecoder(conn).Decode(&envelope)
		result <- struct {
			envelope serviceEnvelope[json.RawMessage]
			err      error
		}{envelope: envelope, err: err}
	}()
	select {
	case got := <-result:
		if got.err != nil {
			t.Fatalf("decode response: %v", got.err)
		}
		if got.envelope.MessageType != messageTypeResponse {
			t.Fatalf("messageType = %q, want %q", got.envelope.MessageType, messageTypeResponse)
		}
	case <-time.After(timeout):
		t.Fatal("response timed out")
	}
}

func assertInvalidRequestOrTransportClose(t *testing.T, conn *os.File, timeout time.Duration) {
	t.Helper()
	result := make(chan struct {
		envelope serviceEnvelope[errorResponsePayload]
		err      error
	}, 1)
	go func() {
		var envelope serviceEnvelope[errorResponsePayload]
		err := json.NewDecoder(conn).Decode(&envelope)
		result <- struct {
			envelope serviceEnvelope[errorResponsePayload]
			err      error
		}{envelope: envelope, err: err}
	}()
	select {
	case got := <-result:
		if got.err == nil && (got.envelope.MessageType != messageTypeError || got.envelope.Payload.ErrorCode != "invalid_request") {
			t.Fatalf("unexpected oversized response: %+v", got.envelope)
		}
	case <-time.After(timeout):
		t.Fatal("oversized request connection stayed open")
	}
}

func bytesOf(value byte, count int) []byte {
	return []byte(strings.Repeat(string(value), count))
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
