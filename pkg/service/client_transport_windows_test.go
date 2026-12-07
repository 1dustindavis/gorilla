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
