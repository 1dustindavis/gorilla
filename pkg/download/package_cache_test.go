package download

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHash(contents string) string {
	hash := sha256.Sum256([]byte(contents))
	return hex.EncodeToString(hash[:])
}

func restoreDownloadOperations(t *testing.T) {
	mkdirAll := downloadMkdirAll
	createTmp := downloadCreateTmp
	open := downloadOpen
	copyFile := downloadCopy
	syncFile := downloadSync
	closeFile := downloadClose
	remove := downloadRemove
	publish := downloadPublish
	t.Cleanup(func() {
		downloadMkdirAll = mkdirAll
		downloadCreateTmp = createTmp
		downloadOpen = open
		downloadCopy = copyFile
		downloadSync = syncFile
		downloadClose = closeFile
		downloadRemove = remove
		downloadPublish = publish
	})
}

func assertNoDownloadCandidates(t *testing.T, destination string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(destination), ".gorilla-download-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("download candidates remain: %v", matches)
	}
}

func TestIfNeededPublishesAtManifestDestination(t *testing.T) {
	restoreDownloadOperations(t)
	downloadOpen = func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("verified package")), nil
	}

	destination := filepath.Join(t.TempDir(), "nested", "manifest-name.msi")
	if !IfNeeded(destination, "https://repo.example/packages/url-name.exe?token=value", testHash("verified package")) {
		t.Fatal("IfNeeded() returned false")
	}
	contents, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "verified package" {
		t.Fatalf("destination = %q, want verified package", contents)
	}
	entries, err := os.ReadDir(filepath.Dir(destination))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(destination) {
		t.Fatalf("download directory contains %v, want only %q", entries, filepath.Base(destination))
	}
	assertNoDownloadCandidates(t, destination)
}

func TestDownloadToFileHashMismatchPreservesExistingFile(t *testing.T) {
	restoreDownloadOperations(t)
	downloadOpen = func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("untrusted")), nil
	}

	destination := filepath.Join(t.TempDir(), "package.msi")
	if err := os.WriteFile(destination, []byte("previous"), 0644); err != nil {
		t.Fatal(err)
	}
	err := downloadToFile(destination, "https://repo.example/package.msi", testHash("expected"), true)
	if err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("downloadToFile() error = %v, want hash mismatch", err)
	}
	contents, readErr := os.ReadFile(destination)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(contents) != "previous" {
		t.Fatalf("destination = %q, want previous contents", contents)
	}
	assertNoDownloadCandidates(t, destination)
}

func TestDownloadToFileInterruptedHTTPBodyPreservesExistingFile(t *testing.T) {
	restoreDownloadOperations(t)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Length", "1024")
		response.WriteHeader(http.StatusOK)
		_, _ = response.Write([]byte("partial package"))
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "package.msi")
	if err := os.WriteFile(destination, []byte("previous"), 0644); err != nil {
		t.Fatal(err)
	}
	err := downloadToFile(destination, server.URL+"/package.msi", testHash("complete package"), true)
	if err == nil || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("downloadToFile() error = %v, want interrupted response error", err)
	}
	contents, readErr := os.ReadFile(destination)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(contents) != "previous" {
		t.Fatalf("destination = %q, want previous contents", contents)
	}
	assertNoDownloadCandidates(t, destination)
}

func TestStalledDownloadPreservesCachedPackage(t *testing.T) {
	restoreDownloadOperations(t)
	downloadOpen = func(url string) (io.ReadCloser, error) {
		return openDownloadWithTimeout(url, 250*time.Millisecond)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("client did not cancel the stalled download")
		}
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "package.msi")
	if err := os.WriteFile(destination, []byte("previous"), 0644); err != nil {
		t.Fatal(err)
	}
	err := downloadToFile(destination, server.URL, testHash("complete"), true)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("download error = %v, want read timeout", err)
	}
	if !Verify(destination, testHash("previous")) {
		t.Fatal("stalled download changed the cached package")
	}
	assertNoDownloadCandidates(t, destination)
}

func TestIfNeededRejectsEmptyHashWithoutPublishing(t *testing.T) {
	restoreDownloadOperations(t)
	downloadOpen = func(string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("unverified")), nil
	}

	destination := filepath.Join(t.TempDir(), "package.msi")
	if IfNeeded(destination, "https://repo.example/package.msi", "") {
		t.Fatal("IfNeeded() accepted a package without a matching hash")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("unverified package was published: %v", err)
	}
	assertNoDownloadCandidates(t, destination)
}

type errorReadCloser struct {
	read bool
}

func (r *errorReadCloser) Read(buffer []byte) (int, error) {
	if !r.read {
		r.read = true
		partial := []byte("partial")
		n := len(partial)
		if len(buffer) < n {
			n = len(buffer)
		}
		for i := 0; i < n; i++ {
			buffer[i] = partial[i]
		}
		return n, nil
	}
	return 0, errors.New("injected read failure")
}

func (r *errorReadCloser) Close() error {
	return nil
}

type closeErrorReader struct {
	io.Reader
}

func (r closeErrorReader) Close() error {
	return errors.New("injected source close failure")
}

func TestDownloadToFileFailuresPreserveExistingFileAndCleanCandidate(t *testing.T) {
	tests := []struct {
		name      string
		configure func()
		wantError string
	}{
		{
			name: "open",
			configure: func() {
				downloadOpen = func(string) (io.ReadCloser, error) {
					return nil, errors.New("injected open failure")
				}
			},
			wantError: "injected open failure",
		},
		{
			name: "read",
			configure: func() {
				downloadOpen = func(string) (io.ReadCloser, error) {
					return &errorReadCloser{}, nil
				}
			},
			wantError: "injected read failure",
		},
		{
			name: "write",
			configure: func() {
				downloadCopy = func(writer io.Writer, _ io.Reader) (int64, error) {
					_, _ = writer.Write([]byte("partial"))
					return 7, errors.New("injected write failure")
				}
			},
			wantError: "injected write failure",
		},
		{
			name: "source close",
			configure: func() {
				downloadOpen = func(string) (io.ReadCloser, error) {
					return closeErrorReader{Reader: strings.NewReader("replacement")}, nil
				}
			},
			wantError: "injected source close failure",
		},
		{
			name: "flush",
			configure: func() {
				downloadSync = func(*os.File) error {
					return errors.New("injected flush failure")
				}
			},
			wantError: "injected flush failure",
		},
		{
			name: "candidate close",
			configure: func() {
				downloadClose = func(file *os.File) error {
					_ = file.Close()
					return errors.New("injected candidate close failure")
				}
			},
			wantError: "injected candidate close failure",
		},
		{
			name: "publication",
			configure: func() {
				downloadPublish = func(string, string) error {
					return errors.New("injected publication failure")
				}
			},
			wantError: "injected publication failure",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			restoreDownloadOperations(t)
			downloadOpen = func(string) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader("replacement")), nil
			}
			test.configure()

			destination := filepath.Join(t.TempDir(), "package.msi")
			if err := os.WriteFile(destination, []byte("previous"), 0644); err != nil {
				t.Fatal(err)
			}
			err := downloadToFile(destination, "https://repo.example/package.msi", testHash("replacement"), true)
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("downloadToFile() error = %v, want %q", err, test.wantError)
			}
			contents, readErr := os.ReadFile(destination)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(contents) != "previous" {
				t.Fatalf("destination = %q, want previous contents", contents)
			}
			assertNoDownloadCandidates(t, destination)
		})
	}
}

func TestFileReturnsDirectoryCreationError(t *testing.T) {
	restoreDownloadOperations(t)
	downloadMkdirAll = func(string, os.FileMode) error {
		return errors.New("injected mkdir failure")
	}
	err := File(t.TempDir(), "https://repo.example/package.msi")
	if err == nil || !strings.Contains(err.Error(), "injected mkdir failure") {
		t.Fatalf("File() error = %v, want directory creation failure", err)
	}
}
