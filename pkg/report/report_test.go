package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/process"
)

func TestSaveIsolatesRunsAndRetainsReportLocation(t *testing.T) {
	programData := t.TempDir()
	t.Setenv("ProgramData", programData)
	defaultPath := filepath.Join(programData, "gorilla")
	if err := os.MkdirAll(defaultPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := Start("default", nil, false).Save(""); err != nil {
		t.Fatal(err)
	}
	customPath := t.TempDir()
	first := Start("first", []string{"stable"}, false)
	first.Record([]process.ItemResult{
		{
			ItemName: "succeeded",
			Item:     &catalog.Item{DisplayName: "Completed installation"},
			Result:   installer.Result{Action: "install", Outcome: installer.OutcomeSucceeded, Restart: installer.RestartRequired},
		},
		{
			ItemName: "failed",
			Item:     &catalog.Item{DisplayName: "Failed installation"},
			Result:   installer.Result{Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "installer_failed"},
		},
		{
			ItemName: "unresolved",
			Result:   installer.Result{Action: "uninstall", Outcome: installer.OutcomeFailed, ErrorCode: "invalid_catalog_item"},
		},
	})
	if err := first.Save(customPath); err != nil {
		t.Fatal(err)
	}
	saved := readReport(t, customPath)
	if saved.Manifest != "first" || !reflect.DeepEqual(saved.Catalog, []string{"stable"}) {
		t.Fatalf("incorrect source metadata: %+v", saved)
	}
	for _, value := range []string{saved.StartTime, saved.EndTime} {
		if _, err := time.Parse(timestampLayout, value); err != nil {
			t.Fatal(err)
		}
	}
	if len(saved.InstalledItems) != 1 || saved.InstalledItems[0].DisplayName != "Completed installation" || len(saved.UninstalledItems) != 0 {
		t.Fatalf("incorrect completed items: %+v", saved)
	}
	want := []ItemResult{
		{ItemName: "succeeded", Action: "install", Outcome: installer.OutcomeSucceeded, Restart: installer.RestartRequired},
		{ItemName: "failed", Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "installer_failed"},
		{ItemName: "unresolved", Action: "uninstall", Outcome: installer.OutcomeFailed, ErrorCode: "invalid_catalog_item"},
	}
	if !reflect.DeepEqual(saved.Results, want) {
		t.Fatalf("results = %+v, want %+v", saved.Results, want)
	}
	if err := Start("second", nil, false).Save(customPath); err != nil {
		t.Fatal(err)
	}
	saved = readReport(t, customPath)
	if saved.Manifest != "second" || len(saved.Results) != 0 || len(saved.InstalledItems) != 0 || len(saved.UninstalledItems) != 0 {
		t.Fatalf("second run retained first run's data: %+v", saved)
	}
	if saved := readReport(t, defaultPath); saved.Manifest != "default" {
		t.Fatalf("writing to a custom path overwrote the default report: %+v", saved)
	}
}

func TestCheckOnlyReportIdentifiesPlannedActions(t *testing.T) {
	report := Start("test", nil, true)
	report.Record([]process.ItemResult{
		{
			ItemName: "remove",
			Item:     &catalog.Item{DisplayName: "Planned uninstall"},
			Result:   installer.Result{Action: "uninstall", Outcome: installer.OutcomeSucceeded},
		},
		{
			ItemName: "current",
			Item:     &catalog.Item{DisplayName: "Current install"},
			Result:   installer.Result{Action: "install", Outcome: installer.OutcomeAlreadyCurrent},
		},
	})
	var out bytes.Buffer
	if err := report.Print(&out); err != nil {
		t.Fatal(err)
	}
	var printed Report
	if err := json.Unmarshal(out.Bytes(), &printed); err != nil {
		t.Fatal(err)
	}
	if !printed.CheckOnly || printed.Results[0].Outcome != outcomePlanned || printed.Results[1].Outcome != installer.OutcomeAlreadyCurrent {
		t.Fatalf("incorrect check-only results: %+v", printed)
	}
	if len(printed.InstalledItems) != 0 || len(printed.UninstalledItems) != 1 || printed.UninstalledItems[0].DisplayName != "Planned uninstall" {
		t.Fatalf("incorrect check-only item lists: %+v", printed)
	}
}

func TestSaveReturnsWriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing")
	if err := Start("test", nil, false).Save(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Save(%q) = %v, want a missing-path error", path, err)
	}
}

func readReport(t *testing.T, path string) Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path, "GorillaReport.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved Report
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}
