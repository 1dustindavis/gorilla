package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/process"
)

func TestReportingDoesNotControlExecution(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)
	cfg.ReportingJSONL = true
	t.Cleanup(gorillalog.Close)
	calls := 0
	processInstallResultsFunc = func(_ []string, _ map[int]map[string]catalog.Item, _, _ string, preview bool) []process.ItemResult {
		if !preview {
			calls++
		}
		return []process.ItemResult{{ItemName: "AppB", Result: installer.Result{Action: "install", Outcome: installer.OutcomeSucceeded}}}
	}
	dir := filepath.Join(cfg.AppDataPath, "reporting")
	captureStdout(t, func() {
		if _, err := managedRun(cfg); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("preview wrote history")
	}
	cfg.CheckOnly = false
	cfg.OperationID = "op1"
	if _, err := managedItemRunUnlocked(cfg, "AppB", "InstallItem"); err != nil {
		t.Fatal(err)
	}
	events, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil || !strings.Contains(string(events), `"operation_id":"op1"`) || !strings.Contains(string(events), `"source":"service"`) {
		t.Fatalf("targeted export %s: %v", events, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.RunSummary = true
	out := captureStdout(t, func() {
		if _, err := managedRun(cfg); err != nil {
			t.Fatal(err)
		}
	})
	var summary struct{ ReportSaved bool }
	if json.Unmarshal([]byte(out), &summary) != nil || !summary.ReportSaved || calls != 2 {
		t.Fatalf("calls=%d summary=%s", calls, out)
	}
}
