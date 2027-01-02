package installer

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/status"
	"github.com/1dustindavis/gorilla/pkg/subprocess"
)

// A lot of ideas taken from https://npf.io/2015/06/testing-exec-command/

var (
	// store original data to restore after each test
	origExec            = execCommand
	origCheckStatus     = statusCheckStatus
	origInstallItemFunc = installItemFunc
	origRunCommand      = runCommand

	// These tore the URL that `Install` generates during testing
	installItemURL   string
	uninstallItemURL string

	// Define a testing config for `download`
	downloadCfg = config.Configuration{
		CachePath: "testdata/",
	}
	// CheckOnly flag disabled for testing
	checkOnlyMode bool = false

	// These catalog items provide test data for each installer type
	nupkgItem = catalog.Item{
		Installer: catalog.InstallerItem{
			Arguments: []string{`/L=1033`, `/S`},
			Hash:      `f441893d760c411c25420a0cb4ba3a2c708fa69d7ed455818bef1a5fd4ae7577`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64.nupkg`,
			Type:      `nupkg`,
		},
		Uninstaller: catalog.InstallerItem{
			Arguments: []string{`/U=1033`, `/S`},
			Hash:      `a3fb64e1cadce0fd5bd08a7b01ce991c8c8bfb5618fa7e0975b6a7387dc26cba`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64uninst.nupkg`,
			Type:      `nupkg`,
		},
		Version: "1.2.3",
	}
	msiItem = catalog.Item{
		Installer: catalog.InstallerItem{
			Arguments: []string{`/L=1033`, `/S`},
			Hash:      `a1d4982abbb2bd2ccc238372ae688c790659c2c120efcee329fcca49c7c8fa9a`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64.msi`,
			Type:      `msi`,
		},
		Uninstaller: catalog.InstallerItem{
			Arguments: []string{`/U=1033`, `/S`},
			Hash:      `069068fea26346a7c006f39f8d84ced2ebb6b874a35143f52ed979d29f11ef3d`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64uninst.msi`,
			Type:      `msi`,
		},
		Version: "1.2.3",
	}
	exeItem = catalog.Item{
		Installer: catalog.InstallerItem{
			Arguments: []string{`/L=1033`, `/S`},
			Hash:      `7235428c924193a353db253c59cfbf1501299df6fefcb23fa577ea96612473da`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64.exe`,
			Type:      `exe`,
		},
		Uninstaller: catalog.InstallerItem{
			Arguments: []string{`/U=1033`, `/S`},
			Hash:      `9dc6a2c1c1ae2c3f399d7ac3c01eb5ac2976e55e8bedb842755eebe3b9add9e7`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64uninst.exe`,
			Type:      `exe`,
		},
	}
	ps1Item = catalog.Item{
		Installer: catalog.InstallerItem{
			Arguments: []string{`/L=1033`, `/S`},
			Hash:      `195f5d4d521ca39f96b7d8fd5edd96d1f129493ddb56ae1c5c6db6cefe2167ee`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64.ps1`,
			Type:      `ps1`,
		},
		Uninstaller: catalog.InstallerItem{
			Arguments: []string{`/U=1033`, `/S`},
			Hash:      `0c6f40ae30bcf5e3658bef5122037c927b72bc5a6e0bbf48d7294a0e453d620e`,
			Location:  `packages/chef-client/chef-client-14.3.37-1-x64uninst.ps1`,
			Type:      `ps1`,
		},
	}
	msixItem = catalog.Item{
		Installer: catalog.InstallerItem{
			Hash:     `fcc18ed417b62314901e2712933f89e55d5900f2c3cf883100e7fcef1ef1de74`,
			Location: `packages/chef-client/chef-client-14.3.37-1-x64.msix`,
			Type:     `msix`,
		},
		Uninstaller: catalog.InstallerItem{
			Type: `msix`,
		},
		Check: catalog.InstallCheck{
			Appx: catalog.AppxCheck{
				Name: `Gorilla.Test.App`,
			},
		},
		Version: "1.0.0",
	}

	// Define different options to bypass status checks during tests
	statusActionNoError   = `_gorilla_dev_action_noerror_`
	statusNoActionNoError = `_gorilla_dev_noaction_noerror_`
	statusActionError     = `_gorilla_dev_action_error_`
	statusNoActionError   = `_gorilla_dev_noaction_error_`
)

// fakeExecCommand provides a method for validating what is passed to exec.Command
// this function was copied verbatim from https://npf.io/2015/06/testing-exec-command/
func fakeExecCommand(command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestHelperProcess", "--", command}
	cs = append(cs, args...)
	cmd := exec.Command(os.Args[0], cs...)
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1")
	return cmd
}

// fakeRunCommand just returns a string and error interface
func fakeRunCommand(command string, arguments []string) (subprocess.Result, error) {
	cmdOutput := "This is a fake test command return"
	var err error
	if msiItem.DisplayName == statusActionNoError {
		err = nil
	} else if msiItem.DisplayName == statusActionError {
		err = fmt.Errorf("Deliberate test error has occurred!!")
	}

	return subprocess.Result{Stdout: cmdOutput}, err
}

func fakeInstallerRunner(nupkgID string) commandRunner {
	return func(command string, arguments []string) (subprocess.Result, error) {
		if command == commandNupkg && len(arguments) > 0 && arguments[0] == "search" {
			return subprocess.Result{Stdout: nupkgID}, nil
		}
		return subprocess.Result{Stdout: fmt.Sprint(append([]string{command}, arguments...))}, nil
	}
}

// TestHelperProcess processes the commands passed to fakeExecCommand
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	// print the command we received
	fmt.Print(os.Args[3:])
	os.Exit(0)
}

func fixedDecision(needed bool) func(catalog.Item, string, string, string) (status.Observation, error) {
	return func(catalog.Item, string, string, string) (status.Observation, error) {
		return status.Observation{ActionNeeded: needed}, nil
	}
}

func fakeCheckStatus(catalogItem catalog.Item, installType string, cachePath string, _ string) (status.Observation, error) {
	// Catch special names used in tests
	if catalogItem.DisplayName == statusActionNoError {
		gorillalog.Warn("Running Development Tests!")
		gorillalog.Warn(catalogItem.DisplayName)
		return status.Observation{ActionNeeded: true}, nil
	} else if catalogItem.DisplayName == statusNoActionNoError {
		gorillalog.Warn("Running Development Tests!")
		gorillalog.Warn(catalogItem.DisplayName)
		return status.Observation{}, nil
	} else if catalogItem.DisplayName == statusActionError {
		gorillalog.Warn("Running Development Tests!")
		gorillalog.Warn(catalogItem.DisplayName)
		return status.Observation{ActionNeeded: true}, fmt.Errorf("testing %v", catalogItem.DisplayName)
	} else if catalogItem.DisplayName == statusNoActionError {
		gorillalog.Warn("Running Development Tests!")
		gorillalog.Warn(catalogItem.DisplayName)
		return status.Observation{}, fmt.Errorf("testing %v", catalogItem.DisplayName)
	}

	fmt.Println(catalogItem.DisplayName)
	fmt.Println(installType)
	return status.Observation{}, nil
}

// TestRunCommand verifies that the command and it's arguments are processed correctly
func TestRunCommand(t *testing.T) {
	// Override execCommand with our fake version
	execCommand = fakeExecCommand
	defer func() { execCommand = origExec }()

	// Define our test command and arguments
	testCommand := "echo"
	testArgs := []string{"pizza", "sushi"}
	testCmd := append([]string{testCommand}, testArgs...)
	expectedCmd := fmt.Sprint(testCmd)

	actualResult, _ := runCommand(testCommand, testArgs)

	// Compare the result with our expectations
	structsMatch := reflect.DeepEqual(expectedCmd, actualResult.Stdout)

	if !structsMatch {
		t.Errorf("\nExpected: %#v\nReceived: %#v", expectedCmd, actualResult.Stdout)
	}
}

// TestInstallItem validates the command selected for each installer type.
func TestInstallItem(t *testing.T) {
	download.SetConfig(downloadCfg)
	runner := fakeInstallerRunner("chef-client")

	// Set shared testing variables
	cachePath := "testdata/"
	pkgCache := "testdata/packages/"
	urlPackages := "https://example.com/"

	//
	// Nupkg
	//
	nupkgItem.DisplayName = statusActionNoError
	nupkgPath := "chef-client/chef-client-14.3.37-1-x64.nupkg"
	nupkgURL := urlPackages + nupkgPath

	// Run Install
	actualNupkg := installItemWithRunner(nupkgItem, nupkgURL, cachePath, runner)

	// Check the result
	nupkgCmd := filepath.Join(os.Getenv("ProgramData"), "chocolatey/bin/choco.exe")
	nupkgFile := filepath.Join(pkgCache, nupkgPath)
	nupkgDir := filepath.Dir(nupkgFile)
	expectedNupkg := fmt.Sprintf("[%s install chef-client -s %s --version=1.2.3 -f -y -r]", nupkgCmd, nupkgDir)
	if have, want := actualNupkg, expectedNupkg; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Msi
	//
	msiItem.DisplayName = statusActionNoError
	msiPath := "chef-client/chef-client-14.3.37-1-x64.msi"
	msiURL := urlPackages + msiPath

	// Run Install
	actualMsi := installItemWithRunner(msiItem, msiURL, cachePath, runner)

	// Check the result
	msiCmd := filepath.Join(os.Getenv("WINDIR"), "system32/msiexec.exe")
	msiFile := filepath.Join(pkgCache, msiPath)
	expectedMsi := "[" + msiCmd + " /i " + msiFile + " /qn /norestart /L=1033 /S]"
	if have, want := actualMsi, expectedMsi; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Exe
	//
	exeItem.DisplayName = statusActionNoError
	exePath := "chef-client/chef-client-14.3.37-1-x64.exe"
	exeURL := urlPackages + exePath

	// Run Install
	actualExe := installItemWithRunner(exeItem, exeURL, cachePath, runner)

	// Check the result
	exeFile := filepath.Join(pkgCache, exePath)
	expectedExe := "[" + exeFile + " /L=1033 /S]"
	if have, want := actualExe, expectedExe; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Ps1
	//
	ps1Item.DisplayName = statusActionNoError
	ps1Path := "chef-client/chef-client-14.3.37-1-x64.ps1"
	ps1URL := urlPackages + ps1Path

	// Run Install
	actualPs1 := installItemWithRunner(ps1Item, ps1URL, cachePath, runner)

	// Check the result
	ps1Cmd := filepath.Join(os.Getenv("WINDIR"), "system32/WindowsPowershell/v1.0/powershell.exe")
	ps1File := filepath.Join(pkgCache, ps1Path)
	expectedPs1 := "[" + ps1Cmd + " -NoProfile -NoLogo -NonInteractive -ExecutionPolicy Bypass -File " + ps1File + "]"
	if have, want := actualPs1, expectedPs1; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Msix
	//
	msixItem.DisplayName = statusActionNoError
	msixPath := "chef-client/chef-client-14.3.37-1-x64.msix"
	msixURL := urlPackages + msixPath

	// Run Install
	actualMsix := installItemWithRunner(msixItem, msixURL, cachePath, runner)

	// Check the result
	msixCmd := filepath.Join(os.Getenv("WINDIR"), "system32/WindowsPowershell/v1.0/powershell.exe")
	msixFile := filepath.Join(pkgCache, msixPath)
	expectedMsix := "[" + msixCmd + " -NoProfile -NoLogo -NonInteractive -ExecutionPolicy Bypass -Command Add-AppxProvisionedPackage -Online -PackagePath '" + msixFile + "' -SkipLicense]"
	if have, want := actualMsix, expectedMsix; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

// TestInstallStatusError verifies that Install returns if status check fails
func TestInstallStatusError(t *testing.T) {
	// Override checkStatus with our fake version
	statusCheckStatus = fakeCheckStatus
	defer func() {
		statusCheckStatus = origCheckStatus
	}()

	// Run the msi installer with this status bypass to trigger an error
	msiItem.DisplayName = statusActionError
	// Run Install
	actualOutput := Install(msiItem, "install", "https://example.com", "testdata/", checkOnlyMode)
	// Check the result
	expectedOutput := "Unable to check status: testing _gorilla_dev_action_error_"
	if have, want := actualOutput, expectedOutput; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

// TestInstallStatusFalse verifies that Install returns if status check is false
func TestInstallStatusFalse(t *testing.T) {
	// Override checkStatus with our fake version
	statusCheckStatus = fakeCheckStatus
	defer func() {
		statusCheckStatus = origCheckStatus
	}()

	// Run the msi installer with this status bypass to make status return false
	msiItem.DisplayName = statusNoActionNoError
	// Run Install
	actualOutput := Install(msiItem, "install", "https://example.com/", "testdata/", checkOnlyMode)
	// Check the result
	expectedOutput := "Item not needed"
	if have, want := actualOutput, expectedOutput; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

// TestUninstallItem validates the command selected for each installer type.
func TestUninstallItem(t *testing.T) {
	download.SetConfig(downloadCfg)
	runner := fakeInstallerRunner("chef-client")

	// Set shared testing variables
	cachePath := "testdata/"
	pkgCache := "testdata/packages/"
	urlPackages := "https://example.com/"

	//
	// Nupkg
	//
	nupkgItem.DisplayName = statusNoActionNoError
	nupkgPath := "chef-client/chef-client-14.3.37-1-x64uninst.nupkg"
	nupkgURL := urlPackages + nupkgPath
	// Run Uninstall
	actualNupkg := uninstallItemWithRunner(nupkgItem, nupkgURL, cachePath, runner)
	// Check the result
	nupkgCmd := filepath.Join(os.Getenv("ProgramData"), "chocolatey/bin/choco.exe")
	nupkgFile := filepath.Join(pkgCache, nupkgPath)
	nupkgDir := filepath.Dir(nupkgFile)
	expectedNupkg := fmt.Sprintf("[%s uninstall chef-client -s %s --version=1.2.3 -f -y -r]", nupkgCmd, nupkgDir)
	if have, want := actualNupkg, expectedNupkg; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Msi
	//
	msiItem.DisplayName = statusNoActionNoError
	// Run Uninstall
	actualMsi := uninstallItemWithRunner(msiItem, urlPackages, cachePath, runner)
	// Check the result
	msiCmd := filepath.Join(os.Getenv("WINDIR"), "system32/msiexec.exe")
	msiPath := filepath.Clean("testdata/packages/chef-client/chef-client-14.3.37-1-x64uninst.msi")
	expectedMsi := "[" + msiCmd + " /x " + msiPath + " /qn /norestart]"
	if have, want := actualMsi, expectedMsi; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Exe
	//
	exeItem.DisplayName = statusNoActionNoError
	// Run Uninstall
	actualExe := uninstallItemWithRunner(exeItem, urlPackages, cachePath, runner)
	// Check the result
	exePath := filepath.Clean("testdata/packages/chef-client/chef-client-14.3.37-1-x64uninst.exe")
	expectedExe := "[" + exePath + " /U=1033 /S]"
	if have, want := actualExe, expectedExe; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Ps1
	//
	ps1Item.DisplayName = statusNoActionNoError
	// Run Uninstall
	actualPs1 := uninstallItemWithRunner(ps1Item, urlPackages, cachePath, runner)
	// Check the result
	ps1Cmd := filepath.Join(os.Getenv("WINDIR"), "system32/WindowsPowershell/v1.0/powershell.exe")
	ps1Path := filepath.Clean("testdata/packages/chef-client/chef-client-14.3.37-1-x64uninst.ps1")
	expectedPs1 := "[" + ps1Cmd + " -NoProfile -NoLogo -NonInteractive -ExecutionPolicy Bypass -File " + ps1Path + "]"
	if have, want := actualPs1, expectedPs1; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

	//
	// Msix
	//
	msixItem.DisplayName = statusNoActionNoError
	// Run Uninstall (msix uses Check.Appx.Name, no file download needed)
	actualMsix := uninstallItemWithRunner(msixItem, "", cachePath, runner)
	// Check the result
	msixCmd := filepath.Join(os.Getenv("WINDIR"), "system32/WindowsPowershell/v1.0/powershell.exe")
	expectedMsix := "[" + msixCmd + " -NoProfile -NoLogo -NonInteractive -ExecutionPolicy Bypass -Command $pkg = Get-AppxProvisionedPackage -Online | Where-Object { $_.DisplayName -eq 'Gorilla.Test.App' }; if ($pkg) { Remove-AppxProvisionedPackage -Online -PackageName $pkg.PackageName }; Get-AppxPackage -Name 'Gorilla.Test.App' -AllUsers | Remove-AppxPackage -AllUsers -ErrorAction SilentlyContinue]"
	if have, want := actualMsix, expectedMsix; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

func TestInstallItemNupkgWithExplicitPackageID(t *testing.T) {
	execCommand = fakeExecCommand
	runCommand = origRunCommand
	defer func() {
		execCommand = origExec
		runCommand = origRunCommand
	}()

	cachePath := "testdata/"
	pkgCache := "testdata/packages/"
	urlPackages := "https://example.com/"

	nupkgPath := "chef-client/chef-client-14.3.37-1-x64.nupkg"
	nupkgURL := urlPackages + nupkgPath
	nupkgFile := filepath.Join(pkgCache, nupkgPath)
	nupkgDir := filepath.Dir(nupkgFile)

	item := nupkgItem
	item.DisplayName = statusActionNoError
	item.Installer.PackageID = "chef-client"

	actual := installItem(item, nupkgURL, cachePath)
	expected := fmt.Sprintf("[%s install chef-client -s %s --version=1.2.3 -f -y -r]", commandNupkg, nupkgDir)

	if have, want := actual, expected; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}
}

func TestInstallItemNupkgAmbiguousPackageID(t *testing.T) {
	runCommand = func(command string, arguments []string) (subprocess.Result, error) {
		if len(arguments) > 0 && arguments[0] == "search" {
			return subprocess.Result{Stdout: "chef-client\nchef-client-alt"}, nil
		}
		t.Fatalf("unexpected install command was executed: %s %s", command, strings.Join(arguments, " "))
		return subprocess.Result{}, nil
	}
	defer func() { runCommand = origRunCommand }()

	cachePath := "testdata/"
	urlPackages := "https://example.com/"
	nupkgPath := "chef-client/chef-client-14.3.37-1-x64.nupkg"
	nupkgURL := urlPackages + nupkgPath

	item := nupkgItem
	item.DisplayName = "Ambiguous Package"
	item.Installer.PackageID = ""

	actual := installItem(item, nupkgURL, cachePath)
	if !strings.Contains(actual, "Unable to determine nupkg id") || !strings.Contains(actual, "multiple package ids were found") {
		t.Fatalf("expected ambiguity error message, got: %s", actual)
	}
}

func TestUninstallItemNupkgWithExplicitPackageID(t *testing.T) {
	execCommand = fakeExecCommand
	runCommand = origRunCommand
	defer func() {
		execCommand = origExec
		runCommand = origRunCommand
	}()

	cachePath := "testdata/"
	pkgCache := "testdata/packages/"
	urlPackages := "https://example.com/"

	nupkgPath := "chef-client/chef-client-14.3.37-1-x64uninst.nupkg"
	nupkgURL := urlPackages + nupkgPath
	nupkgFile := filepath.Join(pkgCache, nupkgPath)
	nupkgDir := filepath.Dir(nupkgFile)

	item := nupkgItem
	item.DisplayName = statusNoActionNoError
	item.Uninstaller.PackageID = "chef-client"

	actual := uninstallItem(item, nupkgURL, cachePath)
	expected := fmt.Sprintf("[%s uninstall chef-client -s %s --version=1.2.3 -f -y -r]", commandNupkg, nupkgDir)

	if have, want := actual, expected; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}
}

func TestUninstallItemNupkgAmbiguousPackageID(t *testing.T) {
	runCommand = func(command string, arguments []string) (subprocess.Result, error) {
		if len(arguments) > 0 && arguments[0] == "search" {
			return subprocess.Result{Stdout: "chef-client\nchef-client-alt"}, nil
		}
		t.Fatalf("unexpected uninstall command was executed: %s %s", command, strings.Join(arguments, " "))
		return subprocess.Result{}, nil
	}
	defer func() { runCommand = origRunCommand }()

	cachePath := "testdata/"
	urlPackages := "https://example.com/"
	nupkgPath := "chef-client/chef-client-14.3.37-1-x64uninst.nupkg"
	nupkgURL := urlPackages + nupkgPath

	item := nupkgItem
	item.DisplayName = "Ambiguous Uninstall Package"
	item.Uninstaller.PackageID = ""

	actual := uninstallItem(item, nupkgURL, cachePath)
	if !strings.Contains(actual, "Unable to determine nupkg id") || !strings.Contains(actual, "multiple package ids were found") {
		t.Fatalf("expected ambiguity error message, got: %s", actual)
	}
}

// TestUninstallItemMsixMissingName verifies that uninstall returns an error when Check.Appx.Name is empty
func TestUninstallItemMsixMissingName(t *testing.T) {
	execCommand = fakeExecCommand
	defer func() { execCommand = origExec }()

	item := msixItem
	item.DisplayName = "Missing Name App"
	item.Check.Appx.Name = ""

	actual := uninstallItem(item, "", "testdata/")
	expected := "Check.Appx.Name is required for msix uninstall of Missing Name App"
	if have, want := actual, expected; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}
}

// TestUninstallItemMsixQuotesAppxName verifies a display name containing a
// single quote stays inside the PowerShell string literal instead of ending it
// early and changing the rest of the command.
func TestUninstallItemMsixQuotesAppxName(t *testing.T) {
	execCommand = fakeExecCommand
	defer func() { execCommand = origExec }()

	runner := fakeInstallerRunner("chef-client")
	cachePath := "testdata/"

	item := msixItem
	item.DisplayName = statusNoActionNoError
	item.Check.Appx.Name = "Bob's Editor"

	actual := uninstallItemWithRunner(item, "", cachePath, runner)

	if strings.Contains(actual, "-eq 'Bob's Editor'") {
		t.Fatalf("appx name was not escaped: %s", actual)
	}
	if !strings.Contains(actual, "-eq 'Bob''s Editor'") {
		t.Fatalf("expected doubled quote in provisioned package filter: %s", actual)
	}
	if !strings.Contains(actual, "Get-AppxPackage -Name 'Bob''s Editor' -AllUsers") {
		t.Fatalf("expected doubled quote in Get-AppxPackage filter: %s", actual)
	}
}

// TestUninstallStatusError verifies that Uninstall returns if status check fails
func TestUninstallStatusError(t *testing.T) {
	// Override checkStatus with our fake version
	statusCheckStatus = fakeCheckStatus
	defer func() {
		statusCheckStatus = origCheckStatus
	}()

	// Run the msi uninstaller with this status bypass to trigger an error
	msiItem.DisplayName = statusNoActionError
	// Run Uninstall
	actualOutput := Install(msiItem, "uninstall", "https://example.com", "testdata/", checkOnlyMode)
	// Check the result
	expectedOutput := "Unable to check status: testing _gorilla_dev_noaction_error_"
	if have, want := actualOutput, expectedOutput; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

// TestUninstallStatusTrue verifies that Uninstall returns if status check is true
func TestUninstallStatusTrue(t *testing.T) {
	// Override checkStatus with our fake version
	statusCheckStatus = fakeCheckStatus
	defer func() {
		statusCheckStatus = origCheckStatus
	}()

	// Run the msi uninstaller with this status bypass to make status return true
	msiItem.DisplayName = statusNoActionNoError
	// Run Uninstall
	actualOutput := Install(msiItem, "uninstall", "https://example.com", "testdata/", checkOnlyMode)
	// Check the result
	expectedOutput := "Item not needed"
	if have, want := actualOutput, expectedOutput; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

// TestUpdateStatusError verifies that Update returns if status check fails
func TestUpdateStatusError(t *testing.T) {
	// Override checkStatus with our fake version
	statusCheckStatus = fakeCheckStatus
	defer func() {
		statusCheckStatus = origCheckStatus
	}()

	// Run the msi installer with this status bypass to trigger an error
	msiItem.DisplayName = statusActionError
	// Run Update
	actualOutput := Install(msiItem, "update", "https://example.com", "testdata/", checkOnlyMode)
	// Check the result
	expectedOutput := "Unable to check status: testing _gorilla_dev_action_error_"
	if have, want := actualOutput, expectedOutput; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

// TestUpdateStatusFalse verifies that Update returns if status check is false
func TestUpdateStatusFalse(t *testing.T) {
	// Override checkStatus with our fake version
	statusCheckStatus = fakeCheckStatus
	defer func() {
		statusCheckStatus = origCheckStatus
	}()

	// Run the msi installer with this status bypass to make status return dalse
	msiItem.DisplayName = statusNoActionNoError
	// Run Update
	actualOutput := Install(msiItem, "update", "https://example.com", "testdata/", checkOnlyMode)
	// Check the result
	expectedOutput := "Item not needed"
	if have, want := actualOutput, expectedOutput; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}

}

func fakeInstallItem(item catalog.Item, itemURL, cachePath string) (string, error) {
	installItemURL = itemURL
	return "", nil
}

// TestInstallURL validates that the url for an installer is properly generated
func TestInstallURL(t *testing.T) {
	// Override checkStatus and installItemFunc with our fake versions
	statusCheckStatus = fakeCheckStatus
	installItemFunc = fakeInstallItem
	defer func() {
		statusCheckStatus = origCheckStatus
		installItemFunc = origInstallItemFunc
	}()

	// Make sure the `installItemURL` variable is blank before we start
	installItemURL = ""

	// Run the msi installer with this status bypass checks
	msiItem.DisplayName = statusActionNoError

	// Run Install
	Install(msiItem, "install", "https://example.com/", "testdata/", checkOnlyMode)

	// Check the result
	expectedURL := "https://example.com/packages/chef-client/chef-client-14.3.37-1-x64.msi"

	if have, want := installItemURL, expectedURL; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}
}

func TestInstallResultReportsStructuredOutcomes(t *testing.T) {
	previousStatus := statusCheckStatus
	previousInstall := installItemFunc
	t.Cleanup(func() {
		statusCheckStatus = previousStatus
		installItemFunc = previousInstall
	})

	item := msiItem
	item.DisplayName = "Example"

	statusCheckStatus = fixedDecision(false)
	result := InstallResult(item, "install", "https://example.com/", "testdata/", false)
	if result.Outcome != OutcomeAlreadyCurrent || result.ErrorCode != "" || result.Message != "Item not needed" {
		t.Fatalf("unexpected no-action result: %+v", result)
	}

	statusCheckStatus = fixedDecision(true)
	installItemFunc = func(catalog.Item, string, string) (string, error) { return "", errors.New("exit code 1") }
	result = InstallResult(item, "install", "https://example.com/", "testdata/", false)
	if result.Outcome != OutcomeFailed || result.ErrorCode != "installer_failed" || !strings.Contains(result.Message, "exit code 1") {
		t.Fatalf("unexpected installer failure result: %+v", result)
	}
}

func TestResultErrorCodePreservesExecutionBoundary(t *testing.T) {
	if got := resultErrorCode(executionError{code: "download_failed", message: "bad hash"}, "installer_failed"); got != "download_failed" {
		t.Fatalf("execution error code was lost: %q", got)
	}
	if got := resultErrorCode(errors.New("exit code 1"), "installer_failed"); got != "installer_failed" {
		t.Fatalf("unexpected fallback code: %q", got)
	}
}

func fakeUninstallItem(item catalog.Item, itemURL, cachePath string) (string, error) {
	uninstallItemURL = itemURL
	return "", nil
}

// TestUninstallURL validates that the url for an installer is properly generated
func TestUninstallURL(t *testing.T) {
	// Override checkStatus and installItemFunc with our fake versions
	statusCheckStatus = fakeCheckStatus
	uninstallItemFunc = fakeUninstallItem
	defer func() {
		statusCheckStatus = origCheckStatus
		installItemFunc = origInstallItemFunc
	}()

	// Make sure the `installItemURL` variable is blank before we start
	uninstallItemURL = ""

	// Run the msi installer with this status bypass checks
	msiItem.DisplayName = statusActionNoError

	// Run Install
	Install(msiItem, "uninstall", "https://example.com/", "testdata/", checkOnlyMode)

	// Check the result
	expectedURL := "https://example.com/packages/chef-client/chef-client-14.3.37-1-x64.msi"

	if have, want := installItemURL, expectedURL; have != want {
		t.Errorf("\n-----\nhave\n%s\nwant\n%s\n-----", have, want)
	}
}

// Example_runCommand tests the output when running a command in debug
func Example_runCommand() {
	// Temp directory for logging
	logTmp, _ := os.MkdirTemp("", "gorilla-installer_test")

	// Setup a testing Configuration struct with debug mode
	cfgVerbose := config.Configuration{
		Debug:       true,
		Verbose:     true,
		AppDataPath: logTmp,
	}

	// Start gorillalog in debug mode
	_ = gorillalog.NewLog(cfgVerbose)

	// Override execCommand with our fake version
	execCommand = fakeExecCommand
	defer func() { execCommand = origExec }()

	// Set up what we expect
	testCmd := "Command Test!"
	testArgs := []string{"arg1", "arg2"}

	// Run the function
	runCommand(testCmd, testArgs)

	// Output:
	// command: Command Test! [arg1 arg2]
	// Command Output:
	// --------------------
	// [Command Test! arg1 arg2]
	// --------------------
}

func Example_installItemSuccess() {
	// Override execCommand and checkStatus with our fake versions
	execCommand = fakeExecCommand
	statusCheckStatus = fakeCheckStatus
	runCommand = fakeRunCommand
	download.SetConfig(downloadCfg)
	defer func() {
		execCommand = origExec
		statusCheckStatus = origCheckStatus
		runCommand = origRunCommand
	}()

	// Set shared testing variables
	cachePath := "testdata/"
	urlPackages := "https://example.com/"

	//
	// Msi
	//
	msiItem.DisplayName = statusActionNoError

	//

	// Run Install
	installItem(msiItem, urlPackages, cachePath)

	// Output:
	// Installing msi for _gorilla_dev_action_noerror_
	// _gorilla_dev_action_noerror_ 1.2.3 Installation SUCCESSFUL

}

func Example_installItemFailure() {
	// Override execCommand and checkStatus with our fake versions
	execCommand = fakeExecCommand
	statusCheckStatus = fakeCheckStatus
	runCommand = fakeRunCommand
	download.SetConfig(downloadCfg)
	defer func() {
		execCommand = origExec
		statusCheckStatus = origCheckStatus
		runCommand = origRunCommand
	}()

	// Set shared testing variables
	cachePath := "testdata/"
	urlPackages := "https://example.com/"

	//
	// Msi
	//
	msiItem.DisplayName = statusActionError

	//

	// Run Install
	installItem(msiItem, urlPackages, cachePath)

	// Output:
	// Installing msi for _gorilla_dev_action_error_
	// _gorilla_dev_action_error_ 1.2.3 Installation FAILED

}

func Example_uninstallItemSuccess() {
	// Override execCommand and checkStatus with our fake versions
	execCommand = fakeExecCommand
	statusCheckStatus = fakeCheckStatus
	runCommand = fakeRunCommand
	download.SetConfig(downloadCfg)
	defer func() {
		execCommand = origExec
		statusCheckStatus = origCheckStatus
		runCommand = origRunCommand
	}()

	// Set shared testing variables
	cachePath := "testdata/"
	urlPackages := "https://example.com/"

	//
	// Msi
	//
	msiItem.DisplayName = statusActionNoError

	// Run Install
	uninstallItem(msiItem, urlPackages, cachePath)

	// Output:
	// Uninstalling msi for _gorilla_dev_action_noerror_
	// _gorilla_dev_action_noerror_ 1.2.3 Uninstallation SUCCESSFUL

}

func Example_uninstallItemFailure() {
	// Override execCommand and checkStatus with our fake versions
	execCommand = fakeExecCommand
	statusCheckStatus = fakeCheckStatus
	runCommand = fakeRunCommand
	download.SetConfig(downloadCfg)
	defer func() {
		execCommand = origExec
		statusCheckStatus = origCheckStatus
		runCommand = origRunCommand
	}()

	// Set shared testing variables
	cachePath := "testdata/"
	urlPackages := "https://example.com/"

	//
	// Msi
	//
	msiItem.DisplayName = statusActionError

	// Run Install
	uninstallItem(msiItem, urlPackages, cachePath)

	// Output:
	// Uninstalling msi for _gorilla_dev_action_error_
	// _gorilla_dev_action_error_ 1.2.3 Uninstallation FAILED

}

func TestMultipleRegistryMatchesBeforeWork(t *testing.T) {
	previous, originalRemove := status.RegistryItems, uninstallItemFunc
	t.Cleanup(func() { status.RegistryItems, uninstallItemFunc = previous, originalRemove })
	const product = "{4BB76213-C480-4B66-BB00-5D66FC791F09}"
	item := catalog.Item{
		DisplayName: "Example",
		Check:       catalog.InstallCheck{Registry: catalog.RegCheck{Name: "Example", Version: "2.0"}},
		Uninstaller: catalog.InstallerItem{Type: "msi", ProductCode: product},
	}
	calls := 0
	uninstallItemFunc = func(got catalog.Item, _, _ string) (string, error) {
		calls++
		if got.Uninstaller.ProductCode != product {
			t.Fatalf("unexpected removal target: %+v", got.Uninstaller)
		}
		return "", nil
	}
	for _, version := range []string{"2.0", "invalid"} {
		for _, action := range []string{"install", "update", "uninstall"} {
			for _, preview := range []bool{true, false} {
				status.RegistryItems = map[string]status.RegistryApplication{
					"a": {Name: "Example", Version: "1.0"},
					"b": {Name: "Example", Version: version},
				}
				calls = 0
				result := InstallResult(item, action, "", t.TempDir(), preview)
				if action == "uninstall" && version == "2.0" {
					if result.Outcome != OutcomeSucceeded || (preview && calls != 0) || (!preview && calls != 1) {
						t.Fatalf("removal preview=%v calls=%d: %+v", preview, calls, result)
					}
				} else if calls != 0 || result.Outcome != OutcomeFailed || result.ErrorCode != "detection_failed" || !strings.Contains(result.Message, "multiple matches") {
					t.Fatalf("%s version=%s preview=%v calls=%d: %+v", action, version, preview, calls, result)
				}
			}
		}
	}
}
