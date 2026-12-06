//go:build windows

package download

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestReplaceDownloadedFileReplacesExistingDestination(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "candidate")
	destination := filepath.Join(directory, "package.msi")
	if err := os.WriteFile(source, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := replaceDownloadedFile(source, destination); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "new" {
		t.Fatalf("destination = %q, want new contents", contents)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("source still exists after replacement: %v", err)
	}
}

func TestDownloadToFileLockedDestinationPreservesExistingFile(t *testing.T) {
	restoreDownloadOperations(t)
	downloadOpen = func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("replacement")), nil
	}

	destination := filepath.Join(t.TempDir(), "package.msi")
	if err := os.WriteFile(destination, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	destinationPtr, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(
		destinationPtr,
		windows.GENERIC_READ,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = windows.CloseHandle(handle)
		}
	}()

	err = downloadToFile(destination, "https://repo.example/package.msi", testHash("replacement"), true)
	if err == nil || !strings.Contains(err.Error(), "publish download") {
		t.Fatalf("downloadToFile() error = %v, want publication failure", err)
	}
	if err := windows.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	closed = true

	contents, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "previous" {
		t.Fatalf("destination = %q, want previous contents", contents)
	}
	assertNoDownloadCandidates(t, destination)
}
