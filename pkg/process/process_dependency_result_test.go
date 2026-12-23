package process

import (
	"reflect"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/installer"
)

func TestInstallResultsReusesSharedDependencyFailure(t *testing.T) {
	previous := installerInstallResult
	t.Cleanup(func() { installerInstallResult = previous })

	catalogs := map[int]map[string]catalog.Item{1: {
		"ParentA": {
			DisplayName:  "ParentA",
			Dependencies: []string{"Shared"},
			Installer:    catalog.InstallerItem{Type: "msi", Location: "parent-a.msi"},
		},
		"ParentB": {
			DisplayName:  "ParentB",
			Dependencies: []string{"Shared"},
			Installer:    catalog.InstallerItem{Type: "msi", Location: "parent-b.msi"},
		},
		"Shared": {
			DisplayName: "Shared",
			Installer:   catalog.InstallerItem{Type: "msi", Location: "shared.msi"},
		},
	}}

	var executed []string
	installerInstallResult = func(item catalog.Item, action, _, _ string, _ bool) installer.Result {
		executed = append(executed, item.DisplayName)
		if item.DisplayName == "Shared" {
			return installer.Result{
				ItemName:  item.DisplayName,
				Action:    action,
				Outcome:   installer.OutcomeFailed,
				ErrorCode: "installer_failed",
				Message:   "shared dependency failed",
			}
		}
		return installer.Result{ItemName: item.DisplayName, Action: action, Outcome: installer.OutcomeSucceeded}
	}

	results := InstallResults([]string{"ParentA", "ParentB"}, catalogs, "", "", false)

	if want := []string{"Shared"}; !reflect.DeepEqual(executed, want) {
		t.Fatalf("dependents executed after shared dependency failure: got %v, want %v", executed, want)
	}

	if len(results) != 3 {
		t.Fatalf("unexpected results: %+v", results)
	}
	if results[0].ItemName != "Shared" || results[0].Result.ErrorCode != "installer_failed" {
		t.Fatalf("shared dependency failure was not retained: %+v", results)
	}
	if results[1].ItemName != "ParentA" || results[1].Result.ErrorCode != "dependency_failed" {
		t.Fatalf("first parent was not blocked by shared dependency failure: %+v", results)
	}
	if results[2].ItemName != "ParentB" || results[2].Result.ErrorCode != "dependency_failed" {
		t.Fatalf("second parent was not blocked by cached shared dependency failure: %+v", results)
	}
}

func TestCheckOnlyTraversesInstallDependenciesInPlannedOrder(t *testing.T) {
	previous := installerInstallResult
	t.Cleanup(func() { installerInstallResult = previous })

	catalogs := map[int]map[string]catalog.Item{0: {
		"Parent": {
			DisplayName:  "Parent",
			Dependencies: []string{"Child"},
			Installer:    catalog.InstallerItem{Type: "msi", Location: "parent.msi"},
		},
		"Child": {
			DisplayName: "Child",
			Installer:   catalog.InstallerItem{Type: "msi", Location: "child.msi"},
		},
	}}
	var planned []string
	installerInstallResult = func(item catalog.Item, action, _, _ string, checkOnly bool) installer.Result {
		if !checkOnly {
			t.Fatal("a dependency would have installed during check-only planning")
		}
		planned = append(planned, item.DisplayName)
		return installer.Result{ItemName: item.DisplayName, Action: action, Outcome: installer.OutcomeSucceeded}
	}

	results := InstallResults([]string{"Parent", "Child"}, catalogs, "", "", true)
	if want := []string{"Child", "Parent"}; !reflect.DeepEqual(planned, want) {
		t.Fatalf("planned order = %v, want %v", planned, want)
	}
	if len(results) != 2 || results[0].ItemName != "Child" || results[1].ItemName != "Parent" {
		t.Fatalf("unexpected planning results: %+v", results)
	}
}

func TestRestartDuringDependencyInstall(t *testing.T) {
	previous := installerInstallResult
	t.Cleanup(func() { installerInstallResult = previous })
	msi := catalog.InstallerItem{Type: "msi", Location: "example.msi"}
	items := map[int]map[string]catalog.Item{1: {
		"Editor":  {Installer: msi, Dependencies: []string{"Runtime"}},
		"Runtime": {DisplayName: "Runtime", Installer: msi},
		"Other":   {Installer: msi},
	}}
	for _, restart := range []installer.Restart{installer.RestartRequired, installer.RestartInitiated} {
		installerInstallResult = func(item catalog.Item, action, _, _ string, _ bool) installer.Result {
			r := installer.Result{Outcome: installer.OutcomeSucceeded}
			if item.DisplayName == "Runtime" {
				r.Restart = restart
			}
			return r
		}
		got := InstallResults([]string{"Editor", "Other"}, items, "", "", false)
		want := 3
		if restart == installer.RestartInitiated {
			want = 1
		}
		if len(got) != want || got[0].ItemName != "Runtime" || got[0].Result.Restart != restart {
			t.Fatalf("restart=%s results=%+v", restart, got)
		}
	}
}

func TestArchitectureSkipsBeforeDetectionAndBlocksDependents(t *testing.T) {
	previous := installerInstallResult
	t.Cleanup(func() { installerInstallResult = previous })
	installerInstallResult = func(item catalog.Item, action, _, _ string, _ bool) installer.Result {
		t.Fatalf("unexpected %s of %s", action, item.DisplayName)
		return installer.Result{}
	}
	arch, _ := facts.NativeArchitecture()
	other := "arm64"
	if arch == other {
		other = "amd64"
	}
	exe := catalog.InstallerItem{Type: "exe", Location: "setup.exe"}
	catalogs := map[int]map[string]catalog.Item{
		1: {
			"App":    {Installer: exe, Uninstaller: exe, SupportedArchitectures: []string{other}, Dependencies: []string{"Child"}},
			"Child":  {Installer: exe},
			"Parent": {Installer: exe, Dependencies: []string{"App"}},
		},
		2: {"App": {Installer: exe, Uninstaller: exe}},
	}
	for _, checkOnly := range []bool{false, true} {
		for _, run := range []func([]string, map[int]map[string]catalog.Item, string, string, bool) []ItemResult{InstallResults, UpdateResults, UninstallResults} {
			results := run([]string{"App"}, catalogs, "", "", checkOnly)
			if len(results) != 1 || results[0].Result.Outcome != installer.OutcomeSkipped || results[0].Result.ErrorCode != "unsupported_architecture" {
				t.Fatalf("unexpected results: %+v", results)
			}
		}
	}
	results := InstallResults([]string{"App", "Parent"}, catalogs, "", "", false)
	if len(results) != 2 || results[1].Result.ErrorCode != "dependency_failed" {
		t.Fatalf("parent not blocked: %+v", results)
	}
}

func TestResolveArchitectureVariants(t *testing.T) {
	arch, _ := facts.NativeArchitecture()
	other := "arm64"
	if arch == other {
		other = "amd64"
	}
	exe := catalog.InstallerItem{Type: "exe", Location: "app.exe"}
	variant := catalog.Item{Installer: exe, SupportedArchitectures: []string{other}}
	catalogs := map[int]map[string]catalog.Item{1: {"App": {ArchitectureVariants: []catalog.Item{variant}}}, 2: {"App": {Installer: exe}}}
	if item, key, ok := ResolveItem("App", catalogs); !ok || key != 1 || item.Compatible() {
		t.Fatal("fell through to another catalog")
	}
	if arch != "unknown" {
		catalogs[1]["App"] = catalog.Item{ArchitectureVariants: []catalog.Item{variant, {Installer: exe, Version: "2", SupportedArchitectures: []string{arch}}}}
		if item, key, ok := ResolveItem("App", catalogs); !ok || key != 1 || item.Version != "2" || !item.Compatible() {
			t.Fatal("native variant not selected")
		}
	}
}

func TestBlockingAppDefersDependentsAndContinuesOtherInstalls(t *testing.T) {
	previous := installerInstallResult
	t.Cleanup(func() { installerInstallResult = previous })
	installerInstallResult = func(item catalog.Item, action, _, _ string, _ bool) installer.Result {
		switch item.DisplayName {
		case "Shared":
			return installer.Result{Outcome: installer.OutcomeSkipped, ErrorCode: installer.CodeBlockingAppRunning, Message: "Editor.exe is running"}
		case "Other":
			return installer.Result{Outcome: installer.OutcomeSucceeded}
		default:
			t.Fatalf("unexpected install %q", item.DisplayName)
			return installer.Result{}
		}
	}
	msi := catalog.InstallerItem{Type: "msi", Location: "example.msi"}
	items := map[int]map[string]catalog.Item{1: {
		"Parent": {Installer: msi, Dependencies: []string{"Child"}},
		"Child":  {Installer: msi, Dependencies: []string{"Shared"}},
		"Shared": {Installer: msi},
		"Other":  {Installer: msi},
	}}
	results := InstallResults([]string{"Parent", "Other"}, items, "", "", false)
	if len(results) != 4 || results[3].Result.Outcome != installer.OutcomeSucceeded {
		t.Fatalf("expected unrelated work to proceed: %+v", results)
	}
	for _, entry := range results[:3] {
		if entry.Result.Outcome != installer.OutcomeSkipped || entry.Result.ErrorCode != installer.CodeBlockingAppRunning {
			t.Fatalf("expected temporary skip: %+v", entry)
		}
	}
}
