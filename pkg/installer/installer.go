package installer

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/status"
	"github.com/1dustindavis/gorilla/pkg/subprocess"
)

var (
	// Base command for each installer type
	commandNupkg = filepath.Join(os.Getenv("ProgramData"), "chocolatey/bin/choco.exe")
	commandMsi   = filepath.Join(os.Getenv("WINDIR"), "system32/", "msiexec.exe")
	commandPs1   = subprocess.PowerShellPath()

	// These abstractions allows us to override when testing
	execCommand       = exec.Command
	statusCheckStatus = status.ObserveManaged
	findBlockingApp   = runningBlockingApp
	runCommand        = runCMD
)

type commandRunner func(command string, arguments []string) (subprocess.Result, error)
type itemAction func(catalog.Item, string, string) (string, error)

// Outcome describes the result of processing a single catalog item. It is
// deliberately separate from the text returned by the legacy Install function:
// callers that need to make a policy decision must not have to parse logs or a
// human-readable message.
type Outcome string

const (
	OutcomeSucceeded      Outcome = "succeeded"
	OutcomeAlreadyCurrent Outcome = "already_current"
	OutcomeSkipped        Outcome = "skipped"
	OutcomeFailed         Outcome = "failed"
)

// CodeBlockingAppRunning identifies an expected, temporary skip.
const CodeBlockingAppRunning = "blocking_app_running"

// Result is the structured result of one install, update, or uninstall
// attempt. ErrorCode is stable enough for service/UI branching; Message keeps
// the actionable diagnostic for logs and users.
type Result struct {
	ItemName  string
	Action    string
	Outcome   Outcome
	Restart   Restart
	ErrorCode string
	Message   string
	Evidence  Evidence `json:"-"`
}

// Evidence describes the original managed check and execution, before any UI verification.
type Evidence struct {
	Observation status.Observation
	Blocker     string
	Started     bool
	Duration    time.Duration
}

type executionError struct {
	blocker string
	code    string
	message string
}

func (e executionError) Error() string { return e.message }

func resultErrorCode(err error, fallback string) string {
	var executionErr executionError
	if errors.As(err, &executionErr) {
		return executionErr.code
	}
	return fallback
}

// runCMD executes a command and logs bounded output as it arrives.
func runCMD(command string, arguments []string) (subprocess.Result, error) {
	return runCMDInDir(command, arguments, "")
}

func runCMDInDir(command string, arguments []string, dir string) (subprocess.Result, error) {
	cmd := execCommand(command, arguments...)
	if command == commandMsi {
		quoteMSIProperties(cmd)
	}
	cmd.Dir = dir
	gorillalog.Debug("command:", command, arguments)
	gorillalog.Debug("Command Output:")
	gorillalog.Debug("--------------------")
	stdout := newLineDebugWriter(func(line string) { gorillalog.Debug(line) })
	stderr := newLineDebugWriter(func(line string) { gorillalog.Debug("stderr:", line) })
	result, err := subprocess.RunWithWriters(cmd, stdout, stderr)
	stdout.Flush()
	stderr.Flush()
	gorillalog.Debug("--------------------")
	logCommandTruncation(result)
	if commandFailed(command, err) {
		gorillalog.Warn("command:", command, arguments)
		gorillalog.Warn("Command error:", err)
	}
	return result, err
}

// Keep the original exit error for InstallResult to record the restart.
func commandFailed(command string, err error) bool {
	return err != nil && (command != commandMsi || msiRestart(err) == "")
}

func logCommandResult(result subprocess.Result) {
	gorillalog.Debug("Command Output:")
	gorillalog.Debug("--------------------")
	gorillalog.Debug(result.Stdout)
	gorillalog.Debug("--------------------")
	if result.Stderr != "" {
		gorillalog.Debug("stderr:", result.Stderr)
	}
	logCommandTruncation(result)
}

func logCommandTruncation(result subprocess.Result) {
	if result.StdoutTruncated {
		gorillalog.Debug("stdout truncated after", subprocess.CaptureLimit, "bytes")
	}
	if result.StderrTruncated {
		gorillalog.Debug("stderr truncated after", subprocess.CaptureLimit, "bytes")
	}
}

type lineDebugWriter struct {
	pending bytes.Buffer
	logLine func(string)
}

func newLineDebugWriter(logLine func(string)) *lineDebugWriter {
	return &lineDebugWriter{logLine: logLine}
}

func (w *lineDebugWriter) Write(p []byte) (int, error) {
	written := len(p)
	_, _ = w.pending.Write(p)
	for {
		line, err := w.pending.ReadString('\n')
		if err != nil {
			_, _ = w.pending.WriteString(line)
			break
		}
		w.logLine(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
	}
	return written, nil
}

func (w *lineDebugWriter) Flush() {
	if w.pending.Len() == 0 {
		return
	}
	w.logLine(strings.TrimSuffix(w.pending.String(), "\r"))
	w.pending.Reset()
}

// Chocolatey 2.x restricts list to installed packages. Search the local
// directory by version without assuming the ID or deriving it from the filename.
func getNupkgIDsWithRunner(nupkgDir, versionArg string, runner commandRunner) ([]string, error) {
	arguments := []string{"search", versionArg, "--id-only", "-r", "-s", nupkgDir}
	result, err := runner(commandNupkg, arguments)
	if err != nil {
		return nil, fmt.Errorf("choco search %s in %q: %w", versionArg, nupkgDir, err)
	}
	if result.StdoutTruncated {
		return nil, fmt.Errorf("choco package id output exceeded %d bytes and was truncated", subprocess.CaptureLimit)
	}
	outputLines := strings.Split(result.Stdout, "\n")
	ids := make([]string, 0, len(outputLines))
	for _, line := range outputLines {
		candidate := strings.TrimSpace(line)
		if candidate == "" {
			continue
		}
		ids = append(ids, candidate)
	}

	return ids, nil
}

func resolveNupkgIDWithRunner(itemName, nupkgDir, versionArg, packageID string, runner commandRunner) (string, error) {
	explicitID := strings.TrimSpace(packageID)
	if explicitID != "" {
		return explicitID, nil
	}

	if versionArg == "" {
		return "", nil
	}

	ids, cmdErr := getNupkgIDsWithRunner(nupkgDir, versionArg, runner)
	if cmdErr != nil {
		return "", cmdErr
	}

	if len(ids) == 0 {
		return "", fmt.Errorf("no package id was found for %s; set installer/uninstaller.package_id", itemName)
	}

	if len(ids) > 1 {
		return "", fmt.Errorf("multiple package ids were found for %s: %s; set installer/uninstaller.package_id", itemName, strings.Join(ids, ", "))
	}

	return ids[0], nil
}

func installItem(item catalog.Item, itemURL, cachePath string) string {
	return installItemWithRunner(item, itemURL, cachePath, runCommand)
}

func installItemWithRunner(item catalog.Item, itemURL, cachePath string, runner commandRunner) string {
	installerOut, _ := installItemResultWithRunner(item, itemURL, cachePath, runner)
	return installerOut
}

func installItemResult(item catalog.Item, itemURL, cachePath string) (string, error) {
	return installItemResultWithRunner(item, itemURL, cachePath, runCommand)
}

func installItemResultWithRunner(item catalog.Item, itemURL, cachePath string, runner commandRunner) (string, error) {
	absFile, err := downloadInstaller(item, itemURL, cachePath)
	if err != nil {
		return err.Error(), err
	}
	return runInstall(item, absFile, runner)
}

func downloadInstaller(item catalog.Item, itemURL, cachePath string) (string, error) {
	// Determine the paths needed for download and install
	relPath, fileName := path.Split(item.Installer.Location)
	absPath := filepath.Join(cachePath, relPath)
	absFile := filepath.Join(absPath, fileName)

	// Download the item if it is needed
	valid := download.IfNeeded(absFile, itemURL, item.Installer.Hash)
	if !valid {
		msg := fmt.Sprint("Unable to download valid file: ", itemURL)
		gorillalog.Warn(msg)
		return "", executionError{code: "download_failed", message: msg}
	}

	return absFile, nil
}

func runInstall(item catalog.Item, absFile string, runner commandRunner) (string, error) {
	// Preparation may have taken long enough for a blocking app to start.
	if err := checkBlockingApps(item.BlockingApps); err != nil {
		return "", err
	}

	// Determine the install type and command to pass
	var installCmd string
	var installArgs []string
	if item.Installer.Type == "nupkg" {
		// choco wants the "id" and parent dir when we install, so we need to determine both
		gorillalog.Info("Determining nupkg id for", item.DisplayName)
		nupkgDir := filepath.Dir(absFile)

		// Since choco recommends the source is a directory,
		// we need to pass a version to filter unexpected nupkgs (if we have a version)
		var versionArg string
		var nupkgID string
		if item.Version != "" {
			versionArg = fmt.Sprintf("--version=%s", item.Version)
		}

		nupkgID, err := resolveNupkgIDWithRunner(item.DisplayName, nupkgDir, versionArg, item.Installer.PackageID, runner)
		if err != nil {
			msg := fmt.Sprintf("Unable to determine nupkg id for %s: %v", item.DisplayName, err)
			gorillalog.Warn(msg)
			return msg, err
		}

		// Looking up the package ID can itself run a Chocolatey command.
		if err := checkBlockingApps(item.BlockingApps); err != nil {
			return "", err
		}
		// Now pass the id along with the parent directory
		gorillalog.Info("Installing nupkg for", item.DisplayName)
		installCmd = commandNupkg
		if nupkgID != "" && versionArg != "" {
			// Only use this form if we have an ID and version number
			installArgs = []string{"install", nupkgID, "-s", nupkgDir, versionArg, "-f", "-y", "-r"}
		} else {
			// If we dont have an id and version, fallback to the method choco doesn't recommend (but works)
			installArgs = []string{"install", absFile, "-f", "-y", "-r"}
		}

	} else if item.Installer.Type == "msi" {
		gorillalog.Info("Installing msi for", item.DisplayName)
		installCmd = commandMsi
		installArgs = []string{"/i", absFile, "/qn", "/norestart"}
		installArgs = append(installArgs, item.Installer.Arguments...)

	} else if item.Installer.Type == "exe" {
		gorillalog.Info("Installing exe for", item.DisplayName)
		installCmd = absFile
		installArgs = item.Installer.Arguments

	} else if item.Installer.Type == "ps1" {
		gorillalog.Info("Installing ps1 for", item.DisplayName)
		installCmd = commandPs1
		installArgs = subprocess.PowerShellFileArguments(absFile)

	} else if item.Installer.Type == "msix" {
		gorillalog.Info("Installing msix for", item.DisplayName)
		installCmd = commandPs1
		psCommand := fmt.Sprintf("Add-AppxProvisionedPackage -Online -PackagePath %s -SkipLicense", subprocess.PowerShellSingleQuote(absFile))
		if len(item.Installer.Arguments) > 0 {
			psCommand += " " + strings.Join(item.Installer.Arguments, " ")
		}
		installArgs = subprocess.PowerShellCommandArguments(psCommand)

	} else {
		msg := fmt.Sprint("Unsupported installer type", item.Installer.Type)
		gorillalog.Warn(msg)
		return msg, executionError{code: "unsupported_installer", message: msg}
	}

	// Run the command
	result, errOut := runner(installCmd, installArgs)

	// Write success/failure event to log
	if commandFailed(installCmd, errOut) {
		gorillalog.Warn(item.DisplayName, item.Version, "Installation FAILED")
	} else {
		gorillalog.Info(item.DisplayName, item.Version, "Installation SUCCESSFUL")
	}

	return result.Stdout, errOut
}

func uninstallItem(item catalog.Item, itemURL, cachePath string) string {
	return uninstallItemWithRunner(item, itemURL, cachePath, runCommand)
}

func uninstallItemWithRunner(item catalog.Item, itemURL, cachePath string, runner commandRunner) string {
	uninstallerOut, _ := uninstallItemResultWithRunner(item, itemURL, cachePath, runner)
	return uninstallerOut
}

func uninstallItemResult(item catalog.Item, itemURL, cachePath string) (string, error) {
	return uninstallItemResultWithRunner(item, itemURL, cachePath, runCommand)
}

func uninstallItemResultWithRunner(item catalog.Item, itemURL, cachePath string, runner commandRunner) (string, error) {

	if err := item.ValidateMSICodes(); err != nil {
		return err.Error(), executionError{code: "invalid_uninstall_definition", message: err.Error()}
	}

	// msix uninstall only needs the package name, no file download required
	if item.Uninstaller.Type == "msix" || (item.Uninstaller.Type == "" && item.Installer.Type == "msix") {
		gorillalog.Info("Uninstalling msix for", item.DisplayName)
		if item.Check.Appx.Name == "" {
			msg := fmt.Sprintf("Check.Appx.Name is required for msix uninstall of %s", item.DisplayName)
			gorillalog.Warn(msg)
			return msg, executionError{code: "invalid_uninstall_definition", message: msg}
		}
		quotedAppxName := subprocess.PowerShellSingleQuote(item.Check.Appx.Name)
		removeCmd := fmt.Sprintf(
			"$pkg = Get-AppxProvisionedPackage -Online | Where-Object { $_.DisplayName -eq %s }; if ($pkg) { Remove-AppxProvisionedPackage -Online -PackageName $pkg.PackageName }; Get-AppxPackage -Name %s -AllUsers | Remove-AppxPackage -AllUsers -ErrorAction SilentlyContinue",
			quotedAppxName, quotedAppxName,
		)
		uninstallCmd := commandPs1
		uninstallArgs := subprocess.PowerShellCommandArguments(removeCmd)
		if err := checkBlockingApps(item.BlockingApps); err != nil {
			return "", err
		}
		result, errOut := runner(uninstallCmd, uninstallArgs)
		if errOut != nil {
			gorillalog.Warn(item.DisplayName, item.Version, "Uninstallation FAILED")
		} else {
			gorillalog.Info(item.DisplayName, item.Version, "Uninstallation SUCCESSFUL")
		}
		return result.Stdout, errOut
	}

	var target string
	if item.Uninstaller.HasMSICode() {
		product, err := resolveMSIProduct(item.Uninstaller, relatedMSIProducts, machineMSIInstalled)
		if err != nil {
			return err.Error(), executionError{code: "msi_lookup_failed", message: err.Error()}
		}
		target = product
	} else {
		target = filepath.Join(cachePath, item.Uninstaller.Location)
		if !download.IfNeeded(target, itemURL, item.Uninstaller.Hash) {
			msg := fmt.Sprint("Unable to download valid file: ", itemURL)
			gorillalog.Warn(msg)
			return msg, executionError{code: "download_failed", message: msg}
		}
	}

	return runUninstall(item, target, runner)
}

func runUninstall(item catalog.Item, target string, runner commandRunner) (string, error) {
	// Preparation may have taken long enough for a blocking app to start.
	if err := checkBlockingApps(item.BlockingApps); err != nil {
		return "", err
	}

	// Determine the uninstall type and build the command
	var uninstallCmd string
	var uninstallArgs []string

	if item.Uninstaller.Type == "nupkg" {
		// choco wants the "id" and parent dir when we uninstall, so we need to determine both
		gorillalog.Info("Determining nupkg id for", item.DisplayName)
		nupkgDir := filepath.Dir(target)

		// Since choco recommends the source is a directory,
		// we need to pass a version to filter unexpected nupkgs (if we have a version)
		var versionArg string
		var nupkgID string
		if item.Version != "" {
			versionArg = fmt.Sprintf("--version=%s", item.Version)
		}

		nupkgID, err := resolveNupkgIDWithRunner(item.DisplayName, nupkgDir, versionArg, item.Uninstaller.PackageID, runner)
		if err != nil {
			msg := fmt.Sprintf("Unable to determine nupkg id for %s: %v", item.DisplayName, err)
			gorillalog.Warn(msg)
			return msg, err
		}

		// Looking up the package ID can itself run a Chocolatey command.
		if err := checkBlockingApps(item.BlockingApps); err != nil {
			return "", err
		}
		// Now pass the id along with the parent directory
		gorillalog.Info("Uninstalling nupkg for", item.DisplayName)
		uninstallCmd = commandNupkg
		if nupkgID != "" && versionArg != "" {
			// Only use this form if we have an ID and version number
			uninstallArgs = []string{"uninstall", nupkgID, "-s", nupkgDir, versionArg, "-f", "-y", "-r"}
		} else {
			// If we dont have an id and version, fallback to the method choco doesn't recommend (but works)
			uninstallArgs = []string{"uninstall", target, "-f", "-y", "-r"}
		}

	} else if item.Uninstaller.Type == "msi" {
		gorillalog.Info("Uninstalling msi for", item.DisplayName)
		uninstallCmd = commandMsi
		uninstallArgs = []string{"/x", target, "/qn", "/norestart"}

	} else if item.Uninstaller.Type == "exe" {
		gorillalog.Info("Uninstalling exe for", item.DisplayName)
		uninstallCmd = target
		uninstallArgs = item.Uninstaller.Arguments

	} else if item.Uninstaller.Type == "ps1" {
		gorillalog.Info("Uninstalling ps1 for", item.DisplayName)
		uninstallCmd = commandPs1
		uninstallArgs = subprocess.PowerShellFileArguments(target)

	} else {
		msg := fmt.Sprint("Unsupported uninstaller type", item.Uninstaller.Type)
		gorillalog.Warn(msg)
		return msg, executionError{code: "unsupported_uninstaller", message: msg}
	}

	// Run the command
	result, errOut := runner(uninstallCmd, uninstallArgs)

	// Write success/failure event to log
	if commandFailed(uninstallCmd, errOut) {
		gorillalog.Warn(item.DisplayName, item.Version, "Uninstallation FAILED")
	} else {
		gorillalog.Info(item.DisplayName, item.Version, "Uninstallation SUCCESSFUL")
	}

	return result.Stdout, errOut
}

// Prepare the whole action before a pre-install script can change the machine.
func prepareFiles(action catalog.InstallerItem, base, cachePath string, hooks ...*catalog.FileRef) (string, error) {
	primary := catalog.FileRef{Location: action.Location, Hash: action.Hash}
	file, err := primary.Cache(base, cachePath)
	if err != nil {
		return "", err
	}
	for _, extra := range action.AdditionalFiles {
		if _, err := extra.Cache(base, cachePath); err != nil {
			return "", err
		}
	}
	for _, hook := range hooks {
		if hook != nil {
			if _, err := hook.Cache(base, cachePath); err != nil {
				return "", err
			}
		}
	}
	return filepath.Abs(file)
}

// A pre-install script can change files that were verified during preparation.
func verifyPreparedFiles(action catalog.InstallerItem, cachePath string) error {
	primary := catalog.FileRef{Location: action.Location, Hash: action.Hash}
	for _, file := range append([]catalog.FileRef{primary}, action.AdditionalFiles...) {
		if !download.Verify(filepath.Join(cachePath, file.Location), file.Hash) {
			return fmt.Errorf("unable to verify %s after pre-install script", file.Location)
		}
	}
	return nil
}

func actionRunner(action catalog.InstallerItem, primary string) commandRunner {
	if len(action.AdditionalFiles) == 0 {
		return runCommand
	}
	return func(command string, args []string) (subprocess.Result, error) {
		return runCMDInDir(command, args, filepath.Dir(primary))
	}
}

func preinstallScript(item catalog.Item, cachePath string) (bool, error) {
	return runInstallScript(item.PreScript, item.PreScriptFile, cachePath)
}

func postinstallScript(item catalog.Item, cachePath string) (bool, error) {
	return runInstallScript(item.PostScript, item.PostScriptFile, cachePath)
}

func runInstallScript(script string, file *catalog.FileRef, cachePath string) (bool, error) {
	var scriptPath string
	if file != nil {
		scriptPath = filepath.Join(cachePath, filepath.FromSlash(file.Location))
		// An installer may have changed a previously downloaded post script.
		if !download.Verify(scriptPath, file.Hash) {
			return false, fmt.Errorf("unable to verify %s", file.Location)
		}
	} else {
		if err := os.MkdirAll(cachePath, 0755); err != nil {
			return false, err
		}
		scriptPath = filepath.Join(cachePath, "tmpPostScript.ps1")
		if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
			return false, err
		}
		defer func() {
			if err := os.Remove(scriptPath); err != nil && !os.IsNotExist(err) {
				gorillalog.Warn("Unable to remove temporary script:", scriptPath, err)
			}
		}()
	}
	cmd := execCommand(commandPs1, subprocess.PowerShellFileArguments(scriptPath)...)
	result, err := subprocess.Run(cmd)
	gorillalog.Debug("Command Error:", err)
	logCommandResult(result)
	return cmd.ProcessState != nil && cmd.ProcessState.Success(), err
}

var (
	// By putting the functions in a variable, we can override later in tests.
	installItemFunc   itemAction = installItemResult
	uninstallItemFunc itemAction = uninstallItemResult
)

func processName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".exe")
}

func blockingApp(apps []string) (string, error) {
	if len(apps) == 0 {
		return "", nil
	}
	names := make(map[string]bool, len(apps))
	for _, app := range apps {
		if name := processName(app); name != "" {
			names[name] = true
		}
	}
	if len(names) == 0 {
		return "", nil
	}
	return findBlockingApp(names)
}

func checkBlockingApps(apps []string) error {
	app, err := blockingApp(apps)
	if err != nil {
		return executionError{code: "blocking_app_check_failed", message: fmt.Sprintf("Unable to check blocking apps: %v", err)}
	}
	if app != "" {
		return executionError{code: CodeBlockingAppRunning, blocker: filepath.Base(app), message: fmt.Sprintf("%q is running", app)}
	}
	return nil
}

// Treat a blocker found at any stage as the same expected deferral.
func (r Result) actionError(err error) Result {
	prefix, fallback := "Installation error:", "installer_failed"
	if r.Action == "uninstall" {
		prefix, fallback = "Uninstallation error:", "uninstaller_failed"
	}
	r.ErrorCode = resultErrorCode(err, fallback)
	if r.ErrorCode == CodeBlockingAppRunning {
		var blocked executionError
		if errors.As(err, &blocked) {
			r.Evidence.Blocker = blocked.blocker
		}
		r.Outcome = OutcomeSkipped
		r.Message = fmt.Sprintf("Skipping %s of %q this run because %v", r.Action, r.ItemName, err)
		gorillalog.Info(r.Message)
		return r
	}
	r.Outcome = OutcomeFailed
	r.Message = fmt.Sprintf("%s %v", prefix, err)
	gorillalog.Warn(r.Message)
	return r
}

// Only the final command returns its exit error directly. Preparation errors
// (including a failed Chocolatey search) and failures to start are not launches.
func actionStarted(err error) bool {
	_, exited := err.(interface{ ExitCode() int })
	return err == nil || exited
}

// Install determines if action needs to be taken on a item and then
// calls the appropriate function to install or uninstall
func Install(item catalog.Item, installerType, urlPackages, cachePath string, checkOnly bool) string {
	return InstallResult(item, installerType, urlPackages, cachePath, checkOnly).Message
}

// InstallResult determines whether action is needed, executes it when needed,
// and reports a structured per-item outcome. Install remains as a compatibility
// wrapper for existing CLI callers.
func InstallResult(item catalog.Item, installerType, urlPackages, cachePath string, checkOnly bool) (out Result) {
	start := time.Now()
	var evidence Evidence
	defer func() {
		evidence.Duration = time.Since(start)
		evidence.Blocker = out.Evidence.Blocker
		out.Evidence = evidence
	}()
	result := Result{ItemName: item.DisplayName, Action: installerType}
	// Reject mixed removal methods before checking status or preparing files.
	if installerType == "uninstall" {
		if err := item.ValidateMSICodes(); err != nil {
			return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "invalid_uninstall_definition", Message: err.Error()}
		}
	}
	// Check the status and determine if any action is needed for this item
	obs, err := statusCheckStatus(item, installerType, cachePath, urlPackages)
	evidence.Observation = obs
	if err != nil {
		msg := fmt.Sprint("Unable to check status: ", err)
		gorillalog.Warn(msg)
		return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "detection_failed", Message: msg}
	}

	// If no action is needed, return
	if !obs.ActionNeeded {
		return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeAlreadyCurrent, Message: "Item not needed"}
	}

	// Check only work that is needed, before preparing files or running hooks.
	if err := checkBlockingApps(item.BlockingApps); err != nil {
		return result.actionError(err)
	}

	// Install or uninstall the item
	if installerType == "install" || installerType == "update" {
		// Check if checkonly mode is enabled
		if checkOnly {
			gorillalog.Info("[CHECK ONLY] Skipping actions for", item.DisplayName)
			// Check only mode doesn't perform any action, return
			return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeSucceeded, Message: "Check only enabled"}
		} else {
			// Installation and scripts may change registry evidence, even when they fail.
			defer status.ResetRegistryCache()
			var primary string
			if len(item.Installer.AdditionalFiles) > 0 || item.PreScriptFile != nil || item.PostScriptFile != nil {
				primary, err = prepareFiles(item.Installer, urlPackages, cachePath, item.PreScriptFile, item.PostScriptFile)
				if err != nil {
					return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "download_failed", Message: err.Error()}
				}
			} else if item.PreScript != "" && len(item.BlockingApps) > 0 {
				// Finish the single-file download before an inline hook can change the machine.
				primary, err = downloadInstaller(item, urlPackages+item.Installer.Location, cachePath)
				if err != nil {
					return result.actionError(err)
				}
			}
			// Run PreInstall_Script if needed
			if item.PreScript != "" || item.PreScriptFile != nil {
				if err := checkBlockingApps(item.BlockingApps); err != nil {
					return result.actionError(err)
				}
				gorillalog.Info("Running Pre-Install script for", item.DisplayName)
				preScriptSuccess, err := preinstallScript(item, cachePath)
				if !preScriptSuccess {
					msg := "PreInstall-Script error"
					if err != nil {
						msg = fmt.Sprintf("%s: %v", msg, err)
					}
					gorillalog.Warn(msg)
					return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "preinstall_script_failed", Message: msg}
				}
				if primary != "" {
					if err := verifyPreparedFiles(item.Installer, cachePath); err != nil {
						return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "download_failed", Message: err.Error()}
					}
				}
			}

			// Run the installer
			if primary != "" {
				_, err = runInstall(item, primary, actionRunner(item.Installer, primary))
			} else {
				_, err = installItemFunc(item, urlPackages+item.Installer.Location, cachePath)
			}
			evidence.Started = actionStarted(err)
			if err = result.handleMSIExit(item.Installer.Type, err); err != nil {
				return result.actionError(err)
			}

			// Run PostInstall_Script if needed
			if result.Restart != RestartInitiated && (item.PostScript != "" || item.PostScriptFile != nil) {
				gorillalog.Info("Running Post-Install script for", item.DisplayName)
				postScriptSuccess, err := postinstallScript(item, cachePath)
				if !postScriptSuccess {
					msg := "PostInstall-Script error"
					if err != nil {
						msg = fmt.Sprintf("%s: %v", msg, err)
					}
					gorillalog.Warn(msg)
					return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "postinstall_script_failed", Message: msg, Restart: result.Restart}
				}
			}
		}
	} else if installerType == "uninstall" {
		if checkOnly {
			gorillalog.Info("[CHECK ONLY] Skipping actions for", item.DisplayName)
			// Check only mode doesn't perform any action, return
			return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeSucceeded, Message: "Check only enabled"}
		} else {
			// Uninstallers may change registry evidence before returning an error.
			defer status.ResetRegistryCache()
			if len(item.Uninstaller.AdditionalFiles) > 0 {
				primary, prepErr := prepareFiles(item.Uninstaller, urlPackages, cachePath)
				if prepErr != nil {
					return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "download_failed", Message: prepErr.Error()}
				}
				_, err = runUninstall(item, primary, actionRunner(item.Uninstaller, primary))
			} else {
				_, err = uninstallItemFunc(item, urlPackages+item.Uninstaller.Location, cachePath)
			}
			evidence.Started = actionStarted(err)
			if err = result.handleMSIExit(item.Uninstaller.Type, err); err != nil {
				return result.actionError(err)
			}
		}
	} else {
		gorillalog.Warn("Unsupported item type", item.DisplayName, installerType)
		return Result{ItemName: item.DisplayName, Action: installerType, Outcome: OutcomeFailed, ErrorCode: "unsupported_action", Message: "Unsupported item type"}

	}

	result.Outcome = OutcomeSucceeded
	return result
}
