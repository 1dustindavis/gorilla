package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	managed "github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/process"
	"github.com/1dustindavis/gorilla/pkg/report"
	"github.com/1dustindavis/gorilla/pkg/service"
)

func withManagedExecutionHooks(t *testing.T) {
	t.Helper()

	oldManifestGet := manifestGetFunc
	oldCatalogGet := catalogGetFunc
	oldProcessManifests := processManifestsFunc
	oldInstall := processInstallResultsFunc
	oldUninstall := processUninstallResultsFunc
	oldUpdate := processUpdateResultsFunc
	oldCleanup := processCleanUpFunc
	oldResetStatus := statusResetRegistryCacheFunc
	oldAdminCheck := adminCheckFunc

	t.Cleanup(func() {
		manifestGetFunc = oldManifestGet
		catalogGetFunc = oldCatalogGet
		processManifestsFunc = oldProcessManifests
		processInstallResultsFunc = oldInstall
		processUninstallResultsFunc = oldUninstall
		processUpdateResultsFunc = oldUpdate
		processCleanUpFunc = oldCleanup
		statusResetRegistryCacheFunc = oldResetStatus
		adminCheckFunc = oldAdminCheck
	})

	adminCheckFunc = func() (bool, error) { return true, nil }
	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
		return []manifest.Item{{OptionalInstalls: []string{"AppB"}}}, []string{"manifest-catalog"}, nil
	}
	catalogGetFunc = func(cfg config.Configuration) (map[int]map[string]catalog.Item, error) {
		return map[int]map[string]catalog.Item{0: {}}, nil
	}
	processCleanUpFunc = func(string) {}
	statusResetRegistryCacheFunc = func() {}
}

func targetedTestConfig(t *testing.T) config.Configuration {
	t.Helper()
	return config.Configuration{
		CheckOnly:   true,
		CachePath:   t.TempDir(),
		AppDataPath: t.TempDir(),
	}
}

func TestManagedItemRunInstallUsesRequestedRootOnly(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)

	var gotInstalls []string
	processInstallResultsFunc = func(installs []string, _ map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		gotInstalls = append([]string(nil), installs...)
		return []process.ItemResult{{
			ItemName: "AppB",
			Result: installer.Result{
				ItemName: "AppB",
				Action:   "install",
				Outcome:  installer.OutcomeSucceeded,
			},
		}}
	}
	processUninstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		t.Fatal("targeted install must not execute uninstalls")
		return nil
	}
	processUpdateResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		t.Fatal("targeted install must not execute updates")
		return nil
	}
	processManifestsFunc = func([]manifest.Item) ([]string, []string, []string) {
		t.Fatal("targeted execution must not derive its work set from process.Manifests")
		return nil, nil, nil
	}

	result, err := managedItemRun(cfg, "AppB", "InstallItem")
	if err != nil {
		t.Fatalf("managedItemRun returned error: %v", err)
	}
	if want := []string{"AppB"}; !reflect.DeepEqual(gotInstalls, want) {
		t.Fatalf("install work set = %v, want %v", gotInstalls, want)
	}
	if result.Execution.Outcome != installer.OutcomeSucceeded {
		t.Fatalf("unexpected result: %#v", result.Execution)
	}
	if want := []string{"manifest-catalog"}; !reflect.DeepEqual(result.ExecutionPrepared.Config.Catalogs, want) {
		t.Fatalf("execution prepared catalogs = %v, want %v", result.ExecutionPrepared.Config.Catalogs, want)
	}
}

func TestManagedItemRunInstallReturnsRootDependencyFailure(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)

	processInstallResultsFunc = func(installs []string, _ map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		if want := []string{"AppB"}; !reflect.DeepEqual(installs, want) {
			t.Fatalf("install work set = %v, want %v", installs, want)
		}
		return []process.ItemResult{
			{
				ItemName: "RuntimeX",
				Result: installer.Result{
					ItemName:  "RuntimeX",
					Action:    "install",
					Outcome:   installer.OutcomeFailed,
					ErrorCode: "invalid_dependency",
				},
			},
			{
				ItemName: "AppB",
				Result: installer.Result{
					ItemName:  "AppB",
					Action:    "install",
					Outcome:   installer.OutcomeFailed,
					ErrorCode: "dependency_failed",
				},
			},
		}
	}

	result, err := managedItemRun(cfg, "AppB", "InstallItem")
	if err != nil {
		t.Fatalf("managedItemRun returned error: %v", err)
	}
	if result.Execution.ErrorCode != "dependency_failed" || result.Execution.Outcome != installer.OutcomeFailed {
		t.Fatalf("unexpected root dependency result: %#v", result.Execution)
	}
}

func TestRemovalBlockedWhenDependencyBecomesRequired(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)
	required := false
	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
		m := manifest.Item{OptionalInstalls: []string{"AppB"}}
		if required {
			m.Installs = []string{"AppA"}
		}
		return []manifest.Item{m}, nil, nil
	}
	catalogGetFunc = func(config.Configuration) (map[int]map[string]catalog.Item, error) {
		installer := catalog.InstallerItem{Type: "msi", Location: "test.msi"}
		return map[int]map[string]catalog.Item{1: {"AppA": {Installer: installer, Dependencies: []string{"Runtime"}}, "Runtime": {Installer: installer, Dependencies: []string{"AppB"}}, "AppB": {Installer: installer}}}, nil
	}
	before, err := prepareManagedExecution(cfg, &report.Report{})
	if err != nil || !manifest.Eligible(before.Manifests, "AppB", true) || service.RequiredDependency(before, "AppB") {
		t.Fatalf("expected removable item at admission: %v", err)
	}
	required = true
	processUninstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		t.Fatal("removed required dependency")
		return nil
	}
	if _, err := managedItemRun(cfg, "AppB", "RemoveItem"); !errors.Is(err, managed.ErrIneligible) {
		t.Fatalf("got %v", err)
	}
}

func TestManagedItemRunRemoveUsesRequestedItemOnly(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)

	processInstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		t.Fatal("targeted remove must not execute installs")
		return nil
	}
	processUpdateResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		t.Fatal("targeted remove must not execute updates")
		return nil
	}
	var gotUninstalls []string
	processUninstallResultsFunc = func(uninstalls []string, _ map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		gotUninstalls = append([]string(nil), uninstalls...)
		return []process.ItemResult{{
			ItemName: "AppB",
			Result: installer.Result{
				ItemName: "AppB",
				Action:   "uninstall",
				Outcome:  installer.OutcomeSucceeded,
			},
		}}
	}

	result, err := managedItemRun(cfg, "AppB", "RemoveItem")
	if err != nil {
		t.Fatalf("managedItemRun returned error: %v", err)
	}
	if want := []string{"AppB"}; !reflect.DeepEqual(gotUninstalls, want) {
		t.Fatalf("uninstall work set = %v, want %v", gotUninstalls, want)
	}
	if result.Execution.Action != "uninstall" {
		t.Fatalf("unexpected result: %#v", result.Execution)
	}
}

func TestManagedItemRunRejectsUnsupportedActionBeforeExecution(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)

	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
		t.Fatal("unsupported action must be rejected before managed context loading")
		return nil, nil, nil
	}

	result, err := managedItemRun(cfg, "AppB", "UpdateItem")
	if err == nil || !strings.Contains(err.Error(), "unsupported targeted managed item action") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(result, managed.ItemRunResult{}) {
		t.Fatalf("failure result = %#v, want zero value", result)
	}
}

func TestServiceRunReconcilesPreparedSelectionsBeforeProcessing(t *testing.T) {
	withManagedExecutionHooks(t)
	var reads atomic.Int32
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "repo-user" || password != "repo-password" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/manifests/main.yaml" {
			t.Errorf("unexpected manifest request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if reads.Add(1) != 1 {
			t.Error("unexpected second manifest fetch")
		}
		_, _ = fmt.Fprint(w, "name: main\noptional_installs: [Keep, Gone]\nmanaged_uninstalls: [Gone]\n")
	}))
	defer repo.Close()

	// Simulate the first repository read in a freshly started process.
	download.SetConfig(config.Configuration{})
	t.Cleanup(func() { download.SetConfig(config.Configuration{}) })
	cfg := config.Configuration{
		AppDataPath: t.TempDir(),
		Manifest:    "main",
		URL:         repo.URL + "/",
		AuthUser:    "repo-user",
		AuthPass:    "repo-password",
	}

	cfg.CachePath = t.TempDir()
	manifestGetFunc = manifest.GetWithTrace
	cfg.CheckOnly = false
	t.Cleanup(gorillalog.Close)
	path := filepath.Join(cfg.AppDataPath, "service-manifest.yaml")
	cfg.LocalManifests = []string{path}
	if err := os.WriteFile(path, []byte("managed_installs: [Keep, Gone]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var executed []manifest.Item
	processManifestsFunc = func(items []manifest.Item) ([]string, []string, []string) {
		executed = items
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "Keep") || strings.Contains(string(data), "Gone") {
			t.Fatalf("selection at execution: %s, %v", data, err)
		}
		return nil, nil, nil
	}
	result, err := managedRunUnlocked(cfg)
	if err != nil || reads.Load() != 1 || len(executed) == 0 || !reflect.DeepEqual(result.Prepared.Manifests, executed) {
		t.Fatalf("reads=%d, executed=%v, returned=%v, err=%v", reads.Load(), executed, result.Prepared.Manifests, err)
	}
}

func TestManagedRunRemainsFullConvergence(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)

	processManifestsFunc = func([]manifest.Item) ([]string, []string, []string) {
		return []string{"AppA", "AppB"}, []string{"AppC"}, []string{"AppD"}
	}

	var installs, uninstalls, updates []string
	processInstallResultsFunc = func(items []string, _ map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		installs = append([]string(nil), items...)
		return nil
	}
	processUninstallResultsFunc = func(items []string, _ map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		uninstalls = append([]string(nil), items...)
		return nil
	}
	processUpdateResultsFunc = func(items []string, _ map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		updates = append([]string(nil), items...)
		return nil
	}

	if _, err := managedRun(cfg); err != nil {
		t.Fatalf("managedRun returned error: %v", err)
	}
	if !reflect.DeepEqual(installs, []string{"AppA", "AppB"}) {
		t.Fatalf("full-run installs = %v", installs)
	}
	if !reflect.DeepEqual(uninstalls, []string{"AppC"}) {
		t.Fatalf("full-run uninstalls = %v", uninstalls)
	}
	if !reflect.DeepEqual(updates, []string{"AppD"}) {
		t.Fatalf("full-run updates = %v", updates)
	}
}

func TestManagedRunReturnsExactPreparedExecutionState(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)
	cfg.Catalogs = []string{"configured"}

	manifests := []manifest.Item{{Name: "manifest-a"}}
	catalogs := map[int]map[string]catalog.Item{0: {"AppB": {DisplayName: "App B"}}}
	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
		return manifests, []string{"manifest-catalog"}, nil
	}
	catalogGetFunc = func(got config.Configuration) (map[int]map[string]catalog.Item, error) {
		if want := []string{"configured", "manifest-catalog"}; !reflect.DeepEqual(got.Catalogs, want) {
			t.Fatalf("catalog retrieval config = %v, want %v", got.Catalogs, want)
		}
		return catalogs, nil
	}

	var executionManifests []manifest.Item
	var installCatalogs map[int]map[string]catalog.Item
	processManifestsFunc = func(gotManifests []manifest.Item) ([]string, []string, []string) {
		executionManifests = gotManifests
		return []string{"AppB"}, nil, nil
	}
	processInstallResultsFunc = func(_ []string, gotCatalogs map[int]map[string]catalog.Item, _, _ string, _ bool) []process.ItemResult {
		installCatalogs = gotCatalogs
		return nil
	}
	processUninstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		return nil
	}
	processUpdateResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		return nil
	}

	result, err := managedRun(cfg)
	if err != nil {
		t.Fatalf("managedRun returned error: %v", err)
	}
	if want := []string{"configured", "manifest-catalog"}; !reflect.DeepEqual(result.Prepared.Config.Catalogs, want) {
		t.Fatalf("prepared catalogs = %v, want %v", result.Prepared.Config.Catalogs, want)
	}
	if !reflect.DeepEqual(result.Prepared.Manifests, manifests) || !reflect.DeepEqual(executionManifests, result.Prepared.Manifests) {
		t.Fatalf("returned manifests differ from execution input")
	}
	if !reflect.DeepEqual(result.Prepared.Catalogs, catalogs) {
		t.Fatalf("returned catalogs differ from manifest processing input")
	}
	if !reflect.DeepEqual(installCatalogs, result.Prepared.Catalogs) {
		t.Fatalf("returned catalogs differ from install processing input")
	}
}

func TestPrepareManagedExecutionIncludesManifestCatalogs(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)
	cfg.Catalogs = []string{"configured"}

	var gotCatalogs []string
	catalogGetFunc = func(cfg config.Configuration) (map[int]map[string]catalog.Item, error) {
		gotCatalogs = append([]string(nil), cfg.Catalogs...)
		return map[int]map[string]catalog.Item{0: {}}, nil
	}

	processInstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		return []process.ItemResult{{ItemName: "AppB", Result: installer.Result{Outcome: installer.OutcomeSucceeded}}}
	}

	result, err := managedItemRun(cfg, "AppB", "InstallItem")
	if err != nil {
		t.Fatalf("managedItemRun returned error: %v", err)
	}
	if want := []string{"configured", "manifest-catalog"}; !reflect.DeepEqual(gotCatalogs, want) {
		t.Fatalf("effective catalogs = %v, want %v", gotCatalogs, want)
	}
	if !reflect.DeepEqual(result.ExecutionPrepared.Config.Catalogs, gotCatalogs) {
		t.Fatalf("returned execution prepared config catalogs = %v, retrieval used %v", result.ExecutionPrepared.Config.Catalogs, gotCatalogs)
	}
}

func TestTargetRejectsWithdrawnOptional(t *testing.T) {
	withManagedExecutionHooks(t)
	for _, action := range []string{"InstallItem", "RemoveItem"} {
		_, err := managedItemRun(targetedTestConfig(t), "Gone", action)
		if !errors.Is(err, managed.ErrIneligible) {
			t.Fatalf("%s: %v", action, err)
		}
	}
}

func TestManagedItemRunPropagatesPreparationFailure(t *testing.T) {
	withManagedExecutionHooks(t)
	cfg := targetedTestConfig(t)

	manifestGetFunc = func(config.Configuration, *manifest.Trace) ([]manifest.Item, []string, error) {
		return nil, nil, errors.New("manifest boom")
	}

	result, err := managedItemRun(cfg, "AppB", "InstallItem")
	if err == nil || !strings.Contains(err.Error(), "unable to retrieve manifest: manifest boom") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(result, managed.ItemRunResult{}) {
		t.Fatalf("failure result = %#v, want zero value", result)
	}
}

func TestManagedRunStopsAfterDependencyInitiatesRestart(t *testing.T) {
	withManagedExecutionHooks(t)
	processCleanUpFunc = func(string) { t.Fatal("started cache cleanup during restart") }
	cfg := targetedTestConfig(t)
	cfg.CheckOnly = false
	t.Cleanup(gorillalog.Close)
	processInstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		return []process.ItemResult{{ItemName: "Runtime", Result: installer.Result{Action: "install", Outcome: installer.OutcomeSucceeded, Restart: installer.RestartInitiated}}}
	}
	processUninstallResultsFunc = func([]string, map[int]map[string]catalog.Item, string, string, bool) []process.ItemResult {
		t.Fatal("started another phase during restart")
		return nil
	}
	processUpdateResultsFunc = processUninstallResultsFunc
	result, err := executeManagedRun(cfg, true)
	if err != nil || !result.RestartInitiated {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	_, err = executeManagedItemRun(cfg, "AppB", "InstallItem")
	if !errors.Is(err, managed.ErrDependencyRestart) {
		t.Fatalf("targeted install error=%v", err)
	}
}

func TestTargetedRunRechecksArchitecture(t *testing.T) {
	arch, _ := facts.NativeArchitecture()
	other := "arm64"
	if arch == other {
		other = "amd64"
	}
	withManagedExecutionHooks(t)
	catalogGetFunc = func(config.Configuration) (map[int]map[string]catalog.Item, error) {
		exe := catalog.InstallerItem{Type: "exe", Location: "setup.exe"}
		return map[int]map[string]catalog.Item{1: {"AppB": {Installer: exe, Uninstaller: exe, SupportedArchitectures: []string{other}}}}, nil
	}
	for _, action := range []string{"InstallItem", "RemoveItem"} {
		cfg := targetedTestConfig(t)
		cfg.CheckOnly = false
		t.Cleanup(gorillalog.Close)
		if _, err := managedItemRun(cfg, "AppB", action); !errors.Is(err, managed.ErrIneligible) {
			t.Errorf("%s: %v", action, err)
		}
		data, err := os.ReadFile(filepath.Join(cfg.AppDataPath, "GorillaReport.json"))
		if err != nil {
			t.Fatal(err)
		}
		var saved report.Report
		if err := json.Unmarshal(data, &saved); err != nil || saved.RunErrorCode != "unsupported_architecture" {
			t.Errorf("%s: report code %q, err %v", action, saved.RunErrorCode, err)
		}
	}
}
