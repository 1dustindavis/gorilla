//go:build !windows

package download

import (
	"net/url"
	"strings"
	"testing"
)

func TestFileURLPathRejectsRemoteHost(t *testing.T) {
	value, err := url.Parse("file://server/share/catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = fileURLPath(value)
	if err == nil || !strings.Contains(err.Error(), "only supported on Windows") {
		t.Fatalf("fileURLPath() error = %v, want unsupported host", err)
	}
}
