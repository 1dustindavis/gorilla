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
	"slices"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/process"
	"github.com/1dustindavis/gorilla/pkg/report"
)

func TestCLIRunSummaryInvalidInput(t *testing.T) {
	if os.Getenv("GORILLA_TEST_SUMMARY_INPUT") == "1" {
		os.Args = append([]string{"gorilla"}, flag.Args()...)
		main()
		return
	}

	const valid = "url: https://example.invalid/\nmanifest: base\n"
	path := filepath.Join(t.TempDir(), "check.yaml")
	for _, tc := range []struct {
		name, contents string
		args           []string
		want           string
	}{
		{"facts", valid, []string{"facts"}, "-run-summary cannot be used with facts"},
		{"facts JSON", valid, []string{"facts", "--json"}, "-run-summary cannot be used with facts"},
		{"missing manifest", "url: https://example.invalid/\n", nil, fmt.Sprintf("invalid configuration %q: manifest is required", path)},
		{"missing URL", "manifest: base\n", nil, fmt.Sprintf("invalid configuration %q: url is required", path)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-test.run=^TestCLIRunSummaryInvalidInput$", "--", "-c", path, "-run-summary"}
			cmd := exec.Command(os.Args[0], append(args, tc.args...)...)
			cmd.Env = append(os.Environ(), "GORILLA_TEST_SUMMARY_INPUT=1")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 || stdout.Len() != 0 || stderr.String() != tc.want+"\n" {
				t.Fatalf("expected exit 1, empty stdout and stderr %q, got %v, stdout %q, stderr %q", tc.want, err, stdout.String(), stderr.String())
			}
		})
	}
}

func TestRunSummaryClosedPipe(t *testing.T) {
	for _, tc := range []struct {
		name   string
		runErr error
	}{
		{"successful run", nil},
		{"failed run", errors.New("test repository unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withManagedExecutionHooks(t)
			cfg := config.Configuration{AppDataPath: t.TempDir(), CachePath: t.TempDir(), RunSummary: true}
			t.Cleanup(gorillalog.Close)
			if tc.runErr != nil {
				manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
					return nil, nil, tc.runErr
				}
			}
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if err := reader.Close(); err != nil {
				t.Fatal(err)
			}
			old := os.Stdout
			os.Stdout = writer
			defer func() { os.Stdout = old }()
			_, err = managedRun(cfg)
			var writeErr *os.PathError
			if !errors.As(err, &writeErr) || writeErr.Op != "write" || !strings.Contains(err.Error(), "unable to write run summary") {
				t.Fatalf("expected summary write error, got %v", err)
			}
			if tc.runErr != nil && !errors.Is(err, tc.runErr) {
				t.Fatalf("missing original run error in %v", err)
			}
			if _, err := os.Stat(filepath.Join(cfg.AppDataPath, "GorillaReport.json")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStandaloneRunSummary(t *testing.T) {
	success := report.ItemResult{ItemName: "Editor", Action: "install", Outcome: installer.OutcomeSucceeded}
	failed := report.ItemResult{ItemName: "Reader", Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "download_failed"}
	skipped := report.ItemResult{ItemName: "Tools", Action: "install", Outcome: installer.OutcomeSkipped, ErrorCode: "unsupported_architecture"}
	reboot := success
	reboot.Restart = installer.RestartInitiated

	for _, tc := range []struct {
		name          string
		items         []report.ItemResult
		reportBlocked bool
		runError      string
	}{
		{"empty", nil, false, ""},
		{"success", []report.ItemResult{success}, false, ""},
		{"mixed", []report.ItemResult{success, failed, skipped}, false, ""},
		{"deferred", []report.ItemResult{skipped}, false, ""},
		{"failed", []report.ItemResult{failed}, false, ""},
		{"report only", nil, true, ""},
		{"item and report", []report.ItemResult{failed}, true, ""},
		{"repository", nil, false, "repository_preparation_failed"},
		{"restart", []report.ItemResult{reboot}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withManagedExecutionHooks(t)
			dir := t.TempDir()
			t.Cleanup(gorillalog.Close)
			if tc.reportBlocked {
				if err := os.Mkdir(filepath.Join(dir, "GorillaReport.json"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.runError != "" {
				manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
					return nil, nil, errors.New("test repository unavailable")
				}
			}
			processInstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
				var items []process.ItemResult
				for _, r := range tc.items {
					items = append(items, process.ItemResult{
						ItemName: r.ItemName,
						Result: installer.Result{
							Action: r.Action, Outcome: r.Outcome, ErrorCode: r.ErrorCode,
							Restart: r.Restart, Message: "private diagnostic",
						},
					})
				}
				return items
			}
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte("url: https://example.invalid/\nmanifest: base\napp_data_path: "+filepath.ToSlash(dir)+"\nverbose: true\ndebug: true\n"), 0600); err != nil {
				t.Fatal(err)
			}
			oldPath := config.ConfigPath()
			t.Cleanup(func() {
				flag.Set("config", oldPath)
				flag.Set("run-summary", "false")
				flag.CommandLine.Parse(nil)
			})
			var runErr error
			stdout := captureStdout(t, func() { runErr = run([]string{"gorilla", "-c", path, "-run-summary"}) })
			if (runErr != nil) != (tc.runError != "") {
				t.Fatalf("run error: %v", runErr)
			}
			var got struct {
				Results          []report.ItemResult
				ReportSaved      *bool
				RunErrorCode     string
				RestartInitiated bool
			}
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout, err)
			}
			if got.Results == nil || !slices.Equal(got.Results, tc.items) ||
				got.ReportSaved == nil || *got.ReportSaved == tc.reportBlocked ||
				got.RunErrorCode != tc.runError || got.RestartInitiated != (tc.name == "restart") ||
				strings.Contains(stdout, "private diagnostic") {
				t.Fatalf("unexpected summary: %s", stdout)
			}
		})
	}
}
