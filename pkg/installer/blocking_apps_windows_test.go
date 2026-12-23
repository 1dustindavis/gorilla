//go:build windows

package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlockingAppMatchesCurrentProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Base(exe)
	name := processName(image)
	for _, configured := range []string{name, strings.ToUpper(name + ".exe")} {
		if match, err := blockingApp([]string{configured}); err != nil || !strings.EqualFold(match, image) {
			t.Fatalf("blockingApp(%q) = %q, %v, want %q", configured, match, err, image)
		}
	}
	if match, err := blockingApp([]string{name + "-nonexistent"}); err != nil || match != "" {
		t.Fatalf("unexpected partial match: %q, %v", match, err)
	}
}
