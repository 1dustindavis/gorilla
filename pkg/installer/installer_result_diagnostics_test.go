package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/status"
)

func TestInstallResultPreservesScriptFailureDetail(t *testing.T) {
	previousStatus := statusCheckStatus
	previousInstall := installItemFunc
	previousItems := status.RegistryItems
	t.Cleanup(func() {
		statusCheckStatus = previousStatus
		installItemFunc = previousInstall
		status.RegistryItems = previousItems
	})

	statusCheckStatus = func(catalog.Item, string, string, string) (bool, error) { return true, nil }
	installCalls := 0
	installItemFunc = func(catalog.Item, string, string) (string, error) {
		installCalls++
		return "", nil
	}

	cachePath := filepath.Join(t.TempDir(), "cache-file")
	if err := os.WriteFile(cachePath, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}

	baseItem := catalog.Item{
		DisplayName: "Scripted App",
		Installer:   catalog.InstallerItem{Type: "msi", Location: "app.msi"},
	}

	preItem := baseItem
	preItem.PreScript = "Write-Output pre"
	status.RegistryItems = map[string]status.RegistryApplication{"example": {Name: "Example"}}
	preResult := InstallResult(preItem, "install", "", cachePath, false)
	if preResult.Outcome != OutcomeFailed || preResult.ErrorCode != "preinstall_script_failed" || !strings.HasPrefix(preResult.Message, "PreInstall-Script error: ") {
		t.Fatalf("preinstall failure lost diagnostic detail: %+v", preResult)
	}
	if installCalls != 0 || status.RegistryItems != nil {
		t.Fatalf("preinstall failure ran installer %d times or kept registry cache %#v", installCalls, status.RegistryItems)
	}

	postItem := baseItem
	postItem.PostScript = "Write-Output post"
	status.RegistryItems = map[string]status.RegistryApplication{"example": {Name: "Example"}}
	postResult := InstallResult(postItem, "install", "", cachePath, false)
	if postResult.Outcome != OutcomeFailed || postResult.ErrorCode != "postinstall_script_failed" || !strings.HasPrefix(postResult.Message, "PostInstall-Script error: ") {
		t.Fatalf("postinstall failure lost diagnostic detail: %+v", postResult)
	}
	if installCalls != 1 || status.RegistryItems != nil {
		t.Fatalf("postinstall failure ran installer %d times or kept registry cache %#v", installCalls, status.RegistryItems)
	}
}
