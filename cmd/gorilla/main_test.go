package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/executionlock"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	managed "github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/report"
	"github.com/1dustindavis/gorilla/pkg/service"
)

func TestCLIInvalidConfiguration(t *testing.T) {
	// Exercise the real CLI in a subprocess because configuration errors call os.Exit.
	if os.Getenv("GORILLA_TEST_INVALID_CONFIG") == "1" {
		os.Args = append([]string{"gorilla"}, flag.Args()...)
		main()
		return
	}

	for _, tc := range []struct{ missing, contents string }{
		{"manifest", "url: https://example.invalid/\n"},
		{"url", "manifest: base\n"},
	} {
		t.Run(tc.missing, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config Ω.yaml")
			if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
				t.Fatal(err)
			}
			for _, option := range []string{"-c", "-config"} {
				cmd := exec.Command(os.Args[0], "-test.run=^TestCLIInvalidConfiguration$", "--", option, path)
				cmd.Env = append(os.Environ(), "GORILLA_TEST_INVALID_CONFIG=1")
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				var exit *exec.ExitError
				if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
					t.Fatalf("%s: got %v, want exit 1", option, err)
				}
				if stdout.Len() != 0 {
					t.Errorf("%s: unexpected stdout %q", option, stdout.String())
				}
				want := fmt.Sprintf("invalid configuration %q: %s is required\n", path, tc.missing)
				if got := stderr.String(); got != want {
					t.Errorf("%s: stderr = %q, want %q", option, got, want)
				}
			}
		})
	}
}

func TestFactsDispatchNeverRunsSoftware(t *testing.T) {
	oldCollect, oldGet, oldPath := collectFactsFunc, configGetFunc, config.ConfigPath()
	t.Cleanup(func() {
		collectFactsFunc, configGetFunc = oldCollect, oldGet
		_ = flag.Set("config", oldPath)
		_ = flag.CommandLine.Parse(nil)
	})
	configGetFunc = func() config.Configuration { t.Fatal("entered managed config path"); return config.Configuration{} }
	dir := t.TempDir()
	path := filepath.Join(dir, "custom.yaml")
	if err := os.WriteFile(path, []byte("app_data_path: '"+filepath.ToSlash(dir)+"'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("inspection reached")
	collectFactsFunc = func(got string) (facts.Snapshot, error) {
		if got != dir {
			t.Errorf("facts directory %q, want %q", got, dir)
		}
		return facts.Snapshot{}, stop
	}
	for _, args := range [][]string{{"gorilla", "facts", "-c", path}, {"gorilla", "facts", "--json", "--config", path}, {"gorilla", "-c", path, "facts", "--json"}} {
		if err := run(args); !errors.Is(err, stop) {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"gorilla", "-c", path, "fact"}, {"gorilla", "facts", "extra"}, {"gorilla", "--", "unexpected"}} {
		if err := run(args); err == nil || errors.Is(err, stop) {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func resetMainHooks() {
	configGetFunc = config.FromFlags
	adminCheckFunc = adminCheck
	mkdirAllFunc = os.MkdirAll
	managedRunFunc = managedRun
	serviceManagedRunFunc = managedRunUnlocked
	serviceManagedItemRunFunc = managedItemRunUnlocked
	acquireManagedExecutionLockFunc = executionlock.Acquire
	runServiceFunc = func(cfg config.Configuration) error {
		return service.Run(cfg, serviceManagedRunFunc, serviceManagedItemRunFunc)
	}
	sendServiceCommandFunc = service.SendCommand
	runServiceActionFunc = service.RunAction
	serviceStatusFunc = service.ServiceStatus
}

func TestRunAdminCheckError(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	cfg := config.Configuration{CheckOnly: false}
	adminCheckFunc = func() (bool, error) { return false, errors.New("boom") }
	mkdirAllFunc = func(path string, mode os.FileMode) error {
		t.Fatalf("mkdirAllFunc should not be called when admin check errors")
		return nil
	}

	_, err := managedRun(cfg)
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), "unable to check if running as admin: boom") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunRequiresAdmin(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	cfg := config.Configuration{CheckOnly: false}
	adminCheckFunc = func() (bool, error) { return false, nil }
	mkdirAllFunc = func(path string, mode os.FileMode) error {
		t.Fatalf("mkdirAllFunc should not be called when admin check fails")
		return nil
	}

	_, err := managedRun(cfg)
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), "requires admnisistrative access") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunCheckOnlySkipsAdminCheck(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	cfg := config.Configuration{CheckOnly: true, CachePath: "some/cache/path"}
	adminCalled := false
	adminCheckFunc = func() (bool, error) {
		adminCalled = true
		return false, nil
	}
	mkdirAllFunc = func(path string, mode os.FileMode) error { return errors.New("mkdir failed") }

	_, err := managedRun(cfg)
	if err == nil {
		t.Fatalf("expected error")
	}
	if adminCalled {
		t.Fatalf("adminCheckFunc should not be called in check-only mode")
	}
	if !strings.Contains(err.Error(), "unable to create cache directory: mkdir failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunCreatesLockParentBeforeAcquire(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	appDataPath := filepath.Join(t.TempDir(), "app-data")
	cfg := config.Configuration{
		AppDataPath: appDataPath,
		CachePath:   filepath.Join(appDataPath, "cache"),
		CheckOnly:   true,
	}
	wantErr := errors.New("stop after lock ordering check")
	acquireManagedExecutionLockFunc = func(path string) (func(), error) {
		if path != appDataPath {
			t.Fatalf("lock path = %q, want %q", path, appDataPath)
		}
		if _, err := os.Stat(cfg.CachePath); err != nil {
			t.Fatalf("cache path did not exist before lock acquisition: %v", err)
		}
		return nil, wantErr
	}

	if _, err := managedRun(cfg); !errors.Is(err, wantErr) {
		t.Fatalf("managed run error = %v, want ordering sentinel", err)
	}
}

func TestRunCreateCacheError(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	cfg := config.Configuration{CheckOnly: false, CachePath: "some/cache/path"}
	adminCheckFunc = func() (bool, error) { return true, nil }
	mkdirAllFunc = func(path string, mode os.FileMode) error { return errors.New("mkdir failed") }

	_, err := managedRun(cfg)
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), "unable to create cache directory: mkdir failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestManagedRunFinalizesReportOnManifestError(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	cfg := config.Configuration{
		CheckOnly:   false,
		CachePath:   t.TempDir(),
		AppDataPath: t.TempDir(),
		URL:         "http://127.0.0.1:1/",
		Manifest:    "missing-manifest",
	}

	t.Cleanup(gorillalog.Close)

	adminCheckFunc = func() (bool, error) { return true, nil }
	mkdirAllFunc = func(path string, mode os.FileMode) error { return nil }

	_, err := managedRun(cfg)
	if err == nil {
		t.Fatalf("expected error from manifest retrieval")
	}

	data, readErr := os.ReadFile(filepath.Join(cfg.AppDataPath, "GorillaReport.json"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	var runReport report.Report
	if err := json.Unmarshal(data, &runReport); err != nil {
		t.Fatal(err)
	}
	if runReport.EndTime == "" || runReport.Manifest != cfg.Manifest || runReport.RunErrorCode != "repository_preparation_failed" {
		t.Fatalf("unexpected failure report: %+v", runReport)
	}
}

func TestExecuteServiceModesSkipRun(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	serviceAction := ""
	serviceCommand := ""
	serviceMode := false
	serviceStatusCalled := false
	runCalled := false

	managedRunFunc = func(cfg config.Configuration) (managed.RunResult, error) {
		runCalled = true
		return managed.RunResult{}, nil
	}
	runServiceActionFunc = func(cfg config.Configuration, action string) error {
		serviceAction = action
		return nil
	}
	sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
		serviceCommand = spec
		return service.CommandResponse{Status: "ok"}, nil
	}
	runServiceFunc = func(cfg config.Configuration) error {
		serviceMode = true
		return nil
	}
	serviceStatusFunc = func(cfg config.Configuration) (string, error) {
		serviceStatusCalled = true
		return "running", nil
	}

	tests := []struct {
		name          string
		cfg           config.Configuration
		wantAction    string
		wantCommand   string
		wantSvcMode   bool
		wantSvcStatus bool
		expectRunCall bool
	}{
		{name: "service install", cfg: config.Configuration{ServiceInstall: true}, wantAction: "install", expectRunCall: false},
		{name: "service remove", cfg: config.Configuration{ServiceRemove: true}, wantAction: "remove", expectRunCall: false},
		{name: "service start", cfg: config.Configuration{ServiceStart: true}, wantAction: "start", expectRunCall: false},
		{name: "service stop", cfg: config.Configuration{ServiceStop: true}, wantAction: "stop", expectRunCall: false},
		{name: "service status", cfg: config.Configuration{ServiceStatus: true}, wantSvcStatus: true, expectRunCall: false},
		{name: "service command", cfg: config.Configuration{ServiceCommand: "ListOptionalInstalls"}, wantCommand: "ListOptionalInstalls", expectRunCall: false},
		{name: "service mode", cfg: config.Configuration{ServiceMode: true}, wantSvcMode: true, expectRunCall: false},
		{name: "normal mode", cfg: config.Configuration{}, expectRunCall: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serviceAction = ""
			serviceCommand = ""
			serviceMode = false
			serviceStatusCalled = false
			runCalled = false

			err := route(tt.cfg)
			if err != nil {
				t.Fatalf("execute returned unexpected error: %v", err)
			}

			if runCalled != tt.expectRunCall {
				t.Fatalf("managedRun called = %v, expected %v", runCalled, tt.expectRunCall)
			}
			if serviceAction != tt.wantAction {
				t.Fatalf("service action = %q, expected %q", serviceAction, tt.wantAction)
			}
			if serviceCommand != tt.wantCommand {
				t.Fatalf("service command = %q, expected %q", serviceCommand, tt.wantCommand)
			}
			if serviceMode != tt.wantSvcMode {
				t.Fatalf("service mode call = %v, expected %v", serviceMode, tt.wantSvcMode)
			}
			if serviceStatusCalled != tt.wantSvcStatus {
				t.Fatalf("service status call = %v, expected %v", serviceStatusCalled, tt.wantSvcStatus)
			}
		})
	}
}

func TestRoutePrecedenceServiceInstallWins(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	serviceAction := ""
	serviceCommandCalled := false
	serviceModeCalled := false
	serviceStatusCalled := false
	runCalled := false

	runServiceActionFunc = func(cfg config.Configuration, action string) error {
		serviceAction = action
		return nil
	}
	sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
		serviceCommandCalled = true
		return service.CommandResponse{Status: "ok"}, nil
	}
	runServiceFunc = func(cfg config.Configuration) error {
		serviceModeCalled = true
		return nil
	}
	serviceStatusFunc = func(cfg config.Configuration) (string, error) {
		serviceStatusCalled = true
		return "running", nil
	}
	managedRunFunc = func(cfg config.Configuration) (managed.RunResult, error) {
		runCalled = true
		return managed.RunResult{}, nil
	}

	cfg := config.Configuration{
		ServiceInstall: true,
		ServiceRemove:  true,
		ServiceStart:   true,
		ServiceStop:    true,
		ServiceStatus:  true,
		ServiceCommand: "ListOptionalInstalls",
		ServiceMode:    true,
	}
	if err := route(cfg); err != nil {
		t.Fatalf("unexpected route error: %v", err)
	}

	if serviceAction != "install" {
		t.Fatalf("expected install action, got %q", serviceAction)
	}
	if serviceCommandCalled {
		t.Fatalf("service command branch should not run when service install is set")
	}
	if serviceModeCalled {
		t.Fatalf("service mode branch should not run when service install is set")
	}
	if serviceStatusCalled {
		t.Fatalf("service status branch should not run when service install is set")
	}
	if runCalled {
		t.Fatalf("managedRun should not run when service install is set")
	}
}

func TestRouteServiceCommandPrintsItems(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
		return service.CommandResponse{Status: "ok", Items: []string{"GoogleChrome", "VSCode"}}, nil
	}

	stdout := captureStdout(t, func() {
		err := route(config.Configuration{ServiceCommand: "ListOptionalInstalls"})
		if err != nil {
			t.Fatalf("unexpected route error: %v", err)
		}
	})

	if !strings.Contains(stdout, "GoogleChrome") || !strings.Contains(stdout, "VSCode") {
		t.Fatalf("expected stdout to include response items, got %q", stdout)
	}
}

func TestRouteServiceStatusPrintsValue(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	serviceStatusFunc = func(cfg config.Configuration) (string, error) {
		return "state: running\nstart_type: automatic", nil
	}

	stdout := captureStdout(t, func() {
		err := route(config.Configuration{ServiceStatus: true})
		if err != nil {
			t.Fatalf("unexpected route error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Service status:") {
		t.Fatalf("expected stdout to include service status header, got %q", stdout)
	}
	if !strings.Contains(stdout, "state: running") {
		t.Fatalf("expected stdout to include service status, got %q", stdout)
	}
}

func TestRouteServiceActionPrintsSuccess(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	runServiceActionFunc = func(cfg config.Configuration, action string) error { return nil }

	tests := []struct {
		name       string
		cfg        config.Configuration
		wantOutput string
	}{
		{name: "service install", cfg: config.Configuration{ServiceInstall: true}, wantOutput: "Service installed successfully"},
		{name: "service remove", cfg: config.Configuration{ServiceRemove: true}, wantOutput: "Service removed successfully"},
		{name: "service start", cfg: config.Configuration{ServiceStart: true}, wantOutput: "Service started successfully"},
		{name: "service stop", cfg: config.Configuration{ServiceStop: true}, wantOutput: "Service stopped successfully"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout := captureStdout(t, func() {
				err := route(tt.cfg)
				if err != nil {
					t.Fatalf("unexpected route error: %v", err)
				}
			})

			if !strings.Contains(stdout, tt.wantOutput) {
				t.Fatalf("expected stdout to include %q, got %q", tt.wantOutput, stdout)
			}
		})
	}
}

func TestRouteServiceCommandPrintsTruthfulAcknowledgement(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	tests := []struct {
		command string
		message string
	}{
		{command: "InstallItem:GoogleChrome", message: "InstallItem accepted by service"},
		{command: "RemoveItem:GoogleChrome", message: "RemoveItem accepted by service"},
		{command: "StreamOperationStatus:operation-1", message: "StreamOperationStatus acknowledged by service"},
	}
	for _, tc := range tests {
		t.Run(tc.command, func(t *testing.T) {
			sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
				return service.CommandResponse{Status: "ok", OperationID: "operation-1", Message: tc.message}, nil
			}
			stdout := captureStdout(t, func() {
				err := route(config.Configuration{ServiceCommand: tc.command})
				if err != nil {
					t.Fatalf("unexpected route error: %v", err)
				}
			})
			want := "operationId: operation-1\n" + tc.message
			if strings.TrimSpace(stdout) != want {
				t.Fatalf("stdout=%q, want %q", strings.TrimSpace(stdout), want)
			}
		})
	}
}

func TestRouteServiceCommandPrintsNoneForEmptyListOptionalInstalls(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
		return service.CommandResponse{Status: "ok"}, nil
	}

	stdout := captureStdout(t, func() {
		err := route(config.Configuration{ServiceCommand: "ListOptionalInstalls"})
		if err != nil {
			t.Fatalf("unexpected route error: %v", err)
		}
	})

	if strings.TrimSpace(stdout) != "none" {
		t.Fatalf("expected stdout to be none, got %q", stdout)
	}
}

func TestRouteServiceCommandReportsUnavailableSnapshot(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
		return service.CommandResponse{Status: "ok", Message: "App Catalog snapshot unavailable"}, nil
	}

	stdout := captureStdout(t, func() {
		if err := route(config.Configuration{ServiceCommand: "ListOptionalInstalls"}); err != nil {
			t.Fatalf("unexpected route error: %v", err)
		}
	})
	if strings.TrimSpace(stdout) != "App Catalog snapshot unavailable" {
		t.Fatalf("unexpected stdout: %q", stdout)
	}
}

func TestRouteServiceCommandValidationErrorPrintsNoSuccess(t *testing.T) {
	resetMainHooks()
	defer resetMainHooks()

	sendServiceCommandFunc = func(cfg config.Configuration, spec string) (service.CommandResponse, error) {
		return service.CommandResponse{}, errors.New("unexpected service response requestId")
	}

	stdout := captureStdout(t, func() {
		err := route(config.Configuration{ServiceCommand: "InstallItem:GoogleChrome"})
		if err == nil {
			t.Fatalf("expected route error")
		}
		if !strings.Contains(err.Error(), "unexpected service response requestId") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	if strings.TrimSpace(stdout) != "" {
		t.Fatalf("expected no stdout output on command error, got %q", stdout)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe creation failed: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = origStdout }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatalf("stdout pipe close failed: %v", err)
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r); err != nil {
		t.Fatalf("stdout pipe read failed: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("stdout pipe close failed: %v", err)
	}

	return fmt.Sprint(buf.String())
}
