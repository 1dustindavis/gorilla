package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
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

	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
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

func TestManagedReportRepositoryInputs(t *testing.T) {
	withManagedExecutionHooks(t)
	manifestGetFunc = manifest.GetWithTrace
	catalogGetFunc = catalog.Get
	t.Cleanup(func() { download.SetConfig(config.Configuration{}) })
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		"manifests/root.yaml":   "name: alias\nincluded_manifests: [a, b, a]\ncatalogs: [base, extra]",
		"manifests/a.yaml":      "name: alias\nincluded_manifests: [nested]\ncatalogs: [extra, tools]",
		"manifests/b.yaml":      "included_manifests: [root, nested]",
		"manifests/nested.yaml": "catalogs: [tools]",
		"catalogs/base.yaml":    "{}",
		"catalogs/extra.yaml":   "{}",
		"catalogs/tools.yaml":   "{}",
		"catalogs/local.yaml":   "{}",
	} {
		write(path, content)
	}
	repo := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer repo.Close()
	dir := t.TempDir()
	t.Cleanup(gorillalog.Close)
	local := filepath.Join(dir, "local.yaml")
	if err := os.WriteFile(local, []byte("catalogs: [local, base]"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Configuration{Manifest: "root", URL: repo.URL + "/", AppDataPath: dir, CachePath: filepath.Join(dir, "cache"), Catalogs: []string{"base"}, LocalManifests: []string{local, local, filepath.Join(dir, "absent.yaml")}}
	path := filepath.Join(dir, "GorillaReport.json")
	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	decode := func(data []byte) report.Report {
		t.Helper()
		var got report.Report
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		if strings.Contains(string(data), repo.URL) || strings.Contains(string(data), "sensitive") {
			t.Fatal("report contains repository URL or private expression")
		}
		return got
	}
	check := func(got report.Report) {
		t.Helper()
		if got.Manifest != "root" || !reflect.DeepEqual(got.Manifests, []string{"root", "a", "b", "nested"}) ||
			!reflect.DeepEqual(got.LocalManifests, []string{local}) || !reflect.DeepEqual(got.Catalog, []string{"base", "extra", "tools", "local"}) ||
			got.FailedManifest != "" || got.FailedCatalog != "" {
			t.Fatalf("unexpected inputs: %+v", got)
		}
	}
	if _, err := managedRun(cfg); err != nil {
		t.Fatal(err)
	}
	check(decode(read()))
	// An ineligible targeted action still prepares and reports its own inputs.
	for _, action := range []string{"InstallItem", "RemoveItem"} {
		if _, err := managedItemRun(cfg, "ineligible", action); err == nil {
			t.Fatal("expected rejection")
		}
		got := decode(read())
		check(got)
		if got.RunErrorCode != "not_optional" {
			t.Fatal(got.RunErrorCode)
		}
	}
	before := string(read())
	cfg.CheckOnly = true
	preview := captureStdout(t, func() {
		if _, err := managedRun(cfg); err != nil {
			t.Fatal(err)
		}
	})
	check(decode([]byte(preview)))
	if string(read()) != before {
		t.Fatal("preview replaced saved report")
	}
	cfg.CheckOnly = false
	write("catalogs/tools.yaml", "[")
	if _, err := managedRun(cfg); err == nil {
		t.Fatal("expected catalog failure")
	}
	got := decode(read())
	if got.FailedCatalog != "tools" || !reflect.DeepEqual(got.Catalog, []string{"base", "extra"}) || len(got.Manifests) != 4 || got.RunErrorCode != "repository_preparation_failed" {
		t.Fatalf("catalog failure: %+v", got)
	}
	write("manifests/b.yaml", "conditional_items:\n- condition: 'os.sensitive == 42'")
	if _, err := managedRun(cfg); err == nil {
		t.Fatal("expected manifest failure")
	}
	before = string(read())
	got = decode([]byte(before))
	if got.FailedManifest != "b" || !reflect.DeepEqual(got.Manifests, []string{"root", "a"}) || len(got.LocalManifests) != 0 || len(got.Catalog) != 0 || len(got.Conditions) != 1 || got.Conditions[0].Outcome != "compile_failed" {
		t.Fatalf("manifest failure: %+v", got)
	}
	cfg.CheckOnly = true
	preview = captureStdout(t, func() {
		if _, err := managedRun(cfg); err == nil {
			t.Fatal("expected check failure")
		}
	})
	if got := decode([]byte(preview)); got.FailedManifest != "b" || !got.CheckOnly || string(read()) != before {
		t.Fatalf("failed preview: %+v", got)
	}
}
