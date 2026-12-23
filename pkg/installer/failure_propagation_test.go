package installer

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/subprocess"
)

func failingCommandRunner(runnerErr error) commandRunner {
	return func(command string, arguments []string) (subprocess.Result, error) {
		if command == commandNupkg && len(arguments) > 0 && arguments[0] == "search" {
			return subprocess.Result{Stdout: "chef-client"}, nil
		}
		return subprocess.Result{Stdout: "runner output"}, runnerErr
	}
}

func TestInstallerCommandErrorsPropagateForAllTypes(t *testing.T) {
	download.SetConfig(downloadCfg)
	runnerErr := errors.New("deliberate installer failure")

	tests := []struct {
		name string
		item catalog.Item
		url  string
	}{
		{"nupkg", nupkgItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64.nupkg"},
		{"msi", msiItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64.msi"},
		{"exe", exeItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64.exe"},
		{"ps1", ps1Item, "https://example.com/chef-client/chef-client-14.3.37-1-x64.ps1"},
		{"msix", msixItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64.msix"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := installItemResultWithRunner(tt.item, tt.url, "testdata/", failingCommandRunner(runnerErr))
			if !errors.Is(err, runnerErr) {
				t.Fatalf("expected runner error, got %v", err)
			}
			if output != "runner output" {
				t.Fatalf("expected runner output, got %q", output)
			}
		})
	}
}

func TestUninstallerCommandErrorsPropagateForAllTypes(t *testing.T) {
	download.SetConfig(downloadCfg)
	runnerErr := errors.New("deliberate uninstaller failure")

	tests := []struct {
		name string
		item catalog.Item
		url  string
	}{
		{"nupkg", nupkgItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64uninst.nupkg"},
		{"msi", msiItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64uninst.msi"},
		{"exe", exeItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64uninst.exe"},
		{"ps1", ps1Item, "https://example.com/chef-client/chef-client-14.3.37-1-x64uninst.ps1"},
		{"msix", msixItem, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := uninstallItemResultWithRunner(tt.item, tt.url, "testdata/", failingCommandRunner(runnerErr))
			if !errors.Is(err, runnerErr) {
				t.Fatalf("expected runner error, got %v", err)
			}
			if output != "runner output" {
				t.Fatalf("expected runner output, got %q", output)
			}
		})
	}
}

func TestNupkgNoMatchStopsBeforeAction(t *testing.T) {
	download.SetConfig(downloadCfg)
	for _, action := range []struct {
		name string
		run  func(catalog.Item, string, string, commandRunner) (string, error)
	}{
		{"install", installItemResultWithRunner},
		{"uninstall", uninstallItemResultWithRunner},
	} {
		t.Run(action.name, func(t *testing.T) {
			runner := func(command string, arguments []string) (subprocess.Result, error) {
				if command != commandNupkg || len(arguments) == 0 || arguments[0] != "search" {
					t.Fatalf("unexpected action: %s %v", command, arguments)
				}
				return subprocess.Result{Stdout: "\r\n"}, nil
			}
			_, err := action.run(nupkgItem, "", "testdata/", runner)
			if err == nil || !strings.Contains(err.Error(), "no package id") || !strings.Contains(err.Error(), "package_id") {
				t.Fatalf("expected missing ID and override guidance, got %v", err)
			}
		})
	}
}

func TestNupkgLookupErrorsPropagateBeforeActionAttempt(t *testing.T) {
	download.SetConfig(downloadCfg)
	lookupErr := errors.New("deliberate nupkg lookup failure")
	runner := func(string, []string) (subprocess.Result, error) { return subprocess.Result{}, lookupErr }

	installOutput, err := installItemResultWithRunner(nupkgItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64.nupkg", "testdata/", runner)
	if !errors.Is(err, lookupErr) {
		t.Fatalf("expected install lookup error, got %v", err)
	}
	if !strings.Contains(installOutput, "Unable to determine nupkg id") {
		t.Fatalf("expected nupkg lookup failure output, got %q", installOutput)
	}

	uninstallOutput, err := uninstallItemResultWithRunner(nupkgItem, "https://example.com/chef-client/chef-client-14.3.37-1-x64uninst.nupkg", "testdata/", runner)
	if !errors.Is(err, lookupErr) {
		t.Fatalf("expected uninstall lookup error, got %v", err)
	}
	if !strings.Contains(uninstallOutput, "Unable to determine nupkg id") {
		t.Fatalf("expected nupkg lookup failure output, got %q", uninstallOutput)
	}
}

func TestInstallReturnsInstallerCommandError(t *testing.T) {
	origStatus := statusCheckStatus
	origRunner := runCommand
	origInstall := installItemFunc
	origExecCommand := execCommand
	defer func() {
		statusCheckStatus = origStatus
		runCommand = origRunner
		installItemFunc = origInstall
		execCommand = origExecCommand
	}()

	download.SetConfig(downloadCfg)
	statusCheckStatus = func(catalog.Item, string, string, string) (bool, error) { return true, nil }
	runnerErr := errors.New("deliberate installer failure")
	runCommand = func(string, []string) (subprocess.Result, error) {
		return subprocess.Result{Stdout: "runner output"}, runnerErr
	}
	installItemFunc = installItemResult

	postInstallRan := false
	execCommand = func(command string, args ...string) *exec.Cmd {
		postInstallRan = true
		return fakeExecCommand(command, args...)
	}

	item := msiItem
	item.DisplayName = "Installer Failure"
	item.PostScript = "Write-Output post"

	got := Install(item, "install", "https://example.com/", "testdata/", false)
	want := "Installation error: deliberate installer failure"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
	if postInstallRan {
		t.Fatal("post-install script ran after installer command failure")
	}
}

func TestInstallReturnsUninstallerCommandError(t *testing.T) {
	origStatus := statusCheckStatus
	origRunner := runCommand
	origUninstall := uninstallItemFunc
	defer func() {
		statusCheckStatus = origStatus
		runCommand = origRunner
		uninstallItemFunc = origUninstall
	}()

	download.SetConfig(downloadCfg)
	statusCheckStatus = func(catalog.Item, string, string, string) (bool, error) { return true, nil }
	runnerErr := errors.New("deliberate uninstaller failure")
	runCommand = func(string, []string) (subprocess.Result, error) {
		return subprocess.Result{Stdout: "runner output"}, runnerErr
	}
	uninstallItemFunc = uninstallItemResult

	item := msiItem
	item.DisplayName = "Uninstaller Failure"

	got := Install(item, "uninstall", "https://example.com/", "testdata/", false)
	want := "Uninstallation error: deliberate uninstaller failure"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestCheckOnlyDoesNotRunInstallers(t *testing.T) {
	originalStatus := statusCheckStatus
	originalInstall := installItemFunc
	originalUninstall := uninstallItemFunc
	t.Cleanup(func() {
		statusCheckStatus = originalStatus
		installItemFunc = originalInstall
		uninstallItemFunc = originalUninstall
	})

	statusCheckStatus = func(catalog.Item, string, string, string) (bool, error) { return true, nil }
	failIfRun := func(catalog.Item, string, string) (string, error) {
		t.Fatal("check-only mode executed an installer or uninstaller")
		return "", nil
	}
	installItemFunc = failIfRun
	uninstallItemFunc = failIfRun

	for _, action := range []string{"install", "uninstall", "update"} {
		result := InstallResult(msiItem, action, "", "", true)
		if result.Action != action || result.Outcome != OutcomeSucceeded || result.Message != "Check only enabled" || result.ErrorCode != "" {
			t.Errorf("check-only %s returned %+v", action, result)
		}
	}
}
