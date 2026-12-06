package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/report"
)

func TestManagedRunReportsUnresolvedItemsWithoutChangingExitStatus(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := config.Configuration{
		Manifest:    "baseline",
		CachePath:   t.TempDir(),
		AppDataPath: t.TempDir(),
	}
	// Release the log file before TempDir cleanup removes it on Windows.
	t.Cleanup(gorillalog.Close)

	manifestGetFunc = func(config.Configuration) ([]manifest.Item, []string, error) {
		return []manifest.Item{
			{Installs: []string{"missing-install"}, Uninstalls: []string{"missing-remove"}},
			{Updates: []string{"missing-update"}},
		}, nil, nil
	}

	if _, err := managedRun(cfg); err != nil {
		t.Fatalf("unresolved items changed the managed run's return status: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(cfg.AppDataPath, "GorillaReport.json"))
	if err != nil {
		t.Fatal(err)
	}
	var logged report.Report
	if err := json.Unmarshal(raw, &logged); err != nil {
		t.Fatal(err)
	}
	want := []report.ItemResult{
		{ItemName: "missing-install", Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "invalid_catalog_item"},
		{ItemName: "missing-remove", Action: "uninstall", Outcome: installer.OutcomeFailed, ErrorCode: "invalid_catalog_item"},
		{ItemName: "missing-update", Action: "update", Outcome: installer.OutcomeFailed, ErrorCode: "invalid_catalog_item"},
	}
	if got := logged.Results; !reflect.DeepEqual(got, want) {
		t.Fatalf("managed results = %+v, want %+v", got, want)
	}
	if len(logged.InstalledItems) != 0 || len(logged.UninstalledItems) != 0 {
		t.Fatalf("unresolved items appeared in the completed item lists: %+v", logged)
	}
}
