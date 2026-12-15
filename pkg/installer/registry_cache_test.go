package installer

import (
	"errors"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/status"
)

func TestInstallResultInvalidatesRegistryCacheAfterMutationAttempt(t *testing.T) {
	previousStatus := statusCheckStatus
	previousInstall := installItemFunc
	previousUninstall := uninstallItemFunc
	previousItems := status.RegistryItems
	t.Cleanup(func() {
		statusCheckStatus = previousStatus
		installItemFunc = previousInstall
		uninstallItemFunc = previousUninstall
		status.RegistryItems = previousItems
	})

	statusCheckStatus = func(catalog.Item, string, string, string) (bool, error) { return true, nil }
	item := catalog.Item{
		DisplayName: "Example",
		Installer:   catalog.InstallerItem{Location: "example.msi"},
		Uninstaller: catalog.InstallerItem{Location: "example.msi"},
	}

	for _, tc := range []struct {
		name    string
		action  string
		err     error
		outcome Outcome
	}{
		{name: "install succeeds", action: "install", outcome: OutcomeSucceeded},
		{name: "install partially fails", action: "install", err: errors.New("exit code 1"), outcome: OutcomeFailed},
		{name: "update succeeds", action: "update", outcome: OutcomeSucceeded},
		{name: "update partially fails", action: "update", err: errors.New("exit code 1"), outcome: OutcomeFailed},
		{name: "uninstall succeeds", action: "uninstall", outcome: OutcomeSucceeded},
		{name: "uninstall partially fails", action: "uninstall", err: errors.New("exit code 1"), outcome: OutcomeFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status.RegistryItems = map[string]status.RegistryApplication{
				"example": {Name: "Example", Version: "1.0"},
			}
			installCalls, uninstallCalls := 0, 0
			installItemFunc = func(catalog.Item, string, string) (string, error) {
				installCalls++
				return "", tc.err
			}
			uninstallItemFunc = func(catalog.Item, string, string) (string, error) {
				uninstallCalls++
				return "", tc.err
			}

			result := InstallResult(item, tc.action, "", "", false)
			if result.Outcome != tc.outcome {
				t.Fatalf("%s outcome=%q, want %q", tc.action, result.Outcome, tc.outcome)
			}
			if tc.action == "uninstall" {
				if installCalls != 0 || uninstallCalls != 1 {
					t.Fatalf("install calls=%d, uninstall calls=%d", installCalls, uninstallCalls)
				}
			} else if installCalls != 1 || uninstallCalls != 0 {
				t.Fatalf("install calls=%d, uninstall calls=%d", installCalls, uninstallCalls)
			}
			if status.RegistryItems != nil {
				t.Fatalf("registry cache survived %s attempt: %#v", tc.action, status.RegistryItems)
			}
		})
	}
}

func TestInstallResultKeepsRegistryCacheInCheckOnlyMode(t *testing.T) {
	previousStatus := statusCheckStatus
	previousItems := status.RegistryItems
	t.Cleanup(func() {
		statusCheckStatus = previousStatus
		status.RegistryItems = previousItems
	})
	statusCheckStatus = func(catalog.Item, string, string, string) (bool, error) { return true, nil }
	status.RegistryItems = map[string]status.RegistryApplication{
		"example": {Name: "Example", Version: "1.0"},
	}

	InstallResult(catalog.Item{DisplayName: "Example"}, "install", "", "", true)
	if status.RegistryItems == nil {
		t.Fatal("check-only processing invalidated registry cache without a mutation")
	}
}
