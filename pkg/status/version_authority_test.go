package status

import (
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
)

// The future App Catalog observation adapter must preserve this authority.
// Exercise the shared check directly, without a second version comparator.
func TestCheckStatusRegistryVersionAuthority(t *testing.T) {
	previous := RegistryItems
	t.Cleanup(func() { RegistryItems = previous })
	RegistryItems = map[string]RegistryApplication{
		"example": {Name: "Example", Version: "1.7"},
	}

	for _, tc := range []struct {
		name           string
		catalogVersion string
		checkVersion   string
		wantAction     bool
	}{
		{"catalog newer but check satisfied", "2.0", "1.5", false},
		{"catalog older but check unsatisfied", "1.5", "2.0", true},
		{"check exactly satisfied", "2.0", "1.7", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := catalog.Item{
				DisplayName: "Example",
				Version:     tc.catalogVersion,
				Check: catalog.InstallCheck{
					Registry: catalog.RegCheck{Name: "Example", Version: tc.checkVersion},
				},
			}
			for _, action := range []string{"install", "update"} {
				got, err := CheckStatus(item, action, "")
				if err != nil {
					t.Fatal(err)
				}
				if got != tc.wantAction {
					t.Fatalf("%s: actionNeeded=%v, want %v (catalog=%s check=%s installed=1.7)",
						action, got, tc.wantAction, tc.catalogVersion, tc.checkVersion)
				}
			}
		})
	}
}

func TestObserveRegistryVersionAuthority(t *testing.T) {
	previous := RegistryItems
	t.Cleanup(func() { RegistryItems = previous })
	RegistryItems = map[string]RegistryApplication{
		"example": {Name: "Example", Version: "1.7"},
	}

	for _, tc := range []struct {
		catalogVersion string
		checkVersion   string
		wantState      ObservedState
	}{
		{"2.0", "1.5", Installed},
		{"1.5", "2.0", UpdateAvailable},
	} {
		item := catalog.Item{
			DisplayName: "Example", Version: tc.catalogVersion,
			Check: catalog.InstallCheck{Registry: catalog.RegCheck{Name: "Example", Version: tc.checkVersion}},
		}
		got, err := Observe(item, "install", "")
		if err != nil {
			t.Fatal(err)
		}
		if got.State != tc.wantState || got.InstalledVersion == nil || *got.InstalledVersion != "1.7" {
			t.Fatalf("catalog=%s check=%s: got %+v, want %s at 1.7", tc.catalogVersion, tc.checkVersion, got, tc.wantState)
		}
	}
}

func TestObserveRegistryAmbiguityDoesNotExposeArbitraryVersion(t *testing.T) {
	previous := RegistryItems
	t.Cleanup(func() { RegistryItems = previous })
	RegistryItems = map[string]RegistryApplication{
		"example-old": {Name: "Example", Version: "1.5"},
		"example-new": {Name: "Example Helper", Version: "2.5"},
	}
	item := catalog.Item{
		DisplayName: "Example",
		Check: catalog.InstallCheck{
			Registry: catalog.RegCheck{Name: "Example", Version: "2.0"},
		},
	}

	for i := 0; i < 20; i++ {
		got, err := Observe(item, "install", "")
		if err != nil {
			t.Fatal(err)
		}
		if got.State != Unknown || got.InstalledVersion != nil || got.ActionNeeded || got.DetailCode != "ambiguous_registry_match" {
			t.Fatalf("ambiguous registry observation was not conservative: %+v", got)
		}
	}
}

func TestMultipleRegistryMatches(t *testing.T) {
	previous := RegistryItems
	t.Cleanup(func() { RegistryItems = previous })
	item := registryTestItem()
	for _, tc := range []struct {
		name, first, second, otherName string
		needed, conflict, invalid      bool
	}{
		{"duplicate outdated", "1.0", "1.0", "Example", true, false, false},
		{"duplicate current", "2.0", "2.0", "Example", false, false, false},
		{"both current", "3.0", "2.0", "Example Helper", false, false, false},
		{"conflict", "1.0", "2.0", "Example", false, true, false},
		{"overlap", "1.0", "2.0", "Example Helper", false, true, false},
		{"malformed", "invalid", "2.0", "Example", false, false, true},
		{"empty version", "", "1.0", "Example Helper", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := RegistryApplication{Name: "Example", Version: tc.first}
			b := RegistryApplication{Name: tc.otherName, Version: tc.second}
			for range 2 {
				RegistryItems = map[string]RegistryApplication{"a": a, "b": b, "ignored": {Name: "Unrelated", Version: "bad"}}
				for _, action := range []string{"install", "update", "uninstall"} {
					got, err := CheckStatus(item, action, "")
					wantErr := tc.invalid || (tc.conflict && action != "uninstall")
					wantAction := !wantErr && (tc.needed || action == "uninstall")
					if (err != nil) != wantErr || got != wantAction {
						t.Fatalf("%s got action=%v err=%v", action, got, err)
					}
					obs, err := Observe(item, action, "")
					if err != nil || obs.State != Unknown || obs.DetailCode != "ambiguous_registry_match" || obs.ActionNeeded || obs.InstalledVersion != nil {
						t.Fatalf("%s observed %+v, %v", action, obs, err)
					}
				}
				a, b = b, a
			}
		})
	}
}

func TestCheckStatusPreservesLegacyAmbiguousRegistryDecision(t *testing.T) {
	previous := RegistryItems
	t.Cleanup(func() { RegistryItems = previous })
	RegistryItems = map[string]RegistryApplication{
		"example-one": {Name: "Example", Version: "1.0"},
		"example-two": {Name: "Example Helper", Version: "1.5"},
	}
	item := catalog.Item{
		DisplayName: "Example",
		Check: catalog.InstallCheck{
			Registry: catalog.RegCheck{Name: "Example", Version: "2.0"},
		},
	}

	actionNeeded, err := CheckStatus(item, "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if !actionNeeded {
		t.Fatal("legacy CheckStatus no longer requested installation for matching outdated entries")
	}
	observed, err := Observe(item, "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if observed.State != Unknown || observed.DetailCode != "ambiguous_registry_match" {
		t.Fatalf("rich observation did not remain conservative: %+v", observed)
	}
}

func TestObserveDoesNotInventScriptPresence(t *testing.T) {
	previous := execCommand
	t.Cleanup(func() { execCommand = previous })
	execCommand = fakeExecCommand
	item := catalog.Item{
		DisplayName: "Script",
		Check: catalog.InstallCheck{
			Script: "exit 0",
			// A lower-priority file check must not replace or supplement
			// the selected script check.
			File: []catalog.FileCheck{{Path: "testdata/does-not-exist"}},
		},
	}
	got, err := Observe(item, "install", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Unknown || !got.ActionNeeded || got.DetailCode != "script_requirement_not_satisfied" {
		t.Fatalf("script observation or precedence changed: %+v", got)
	}
}

func TestObserveFilePresenceDoesNotCallHashRepairAnUpdate(t *testing.T) {
	current, err := Observe(pathInstalled, "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if current.State != Installed || current.ActionNeeded {
		t.Fatalf("matching file was not installed: %+v", current)
	}
	repair, err := Observe(pathNotInstalled, "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if repair.State != Installed || !repair.ActionNeeded || repair.DetailCode != "non_version_requirement_unsatisfied" {
		t.Fatalf("hash repair was mislabeled: %+v", repair)
	}
	absent, err := Observe(pathMissing, "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if absent.State != Absent || !absent.ActionNeeded {
		t.Fatalf("missing file was not absent: %+v", absent)
	}
}

func TestObserveAppxPresenceAndVersion(t *testing.T) {
	previous := execCommand
	t.Cleanup(func() { execCommand = previous })
	execCommand = fakeExecCommandAppx
	for _, tc := range []struct {
		item    catalog.Item
		state   ObservedState
		version string
	}{
		{appxCheckInstalled, Installed, "1.2.0"},
		{appxCheckOutdated, UpdateAvailable, "1.2.0"},
		{appxCheckNotInstalled, Absent, ""},
	} {
		got, err := Observe(tc.item, "install", "")
		if err != nil {
			t.Fatal(err)
		}
		if got.State != tc.state {
			t.Fatalf("%s: got %+v", tc.item.DisplayName, got)
		}
		if tc.version != "" && (got.InstalledVersion == nil || *got.InstalledVersion != tc.version) {
			t.Fatalf("%s: lost installed version: %+v", tc.item.DisplayName, got)
		}
	}
}

func TestObservePreservesOrderedMultiFileActionDecision(t *testing.T) {
	missingFirst := catalog.Item{Check: catalog.InstallCheck{File: []catalog.FileCheck{
		{Path: "testdata/missing-first"},
		{Path: "testdata/test_checkPath.msi", Hash: "invalid"},
	}}}
	for _, action := range []string{"update", "uninstall"} {
		got, err := Observe(missingFirst, action, "")
		if err != nil {
			t.Fatal(err)
		}
		if got.State != Unknown || got.ActionNeeded {
			t.Fatalf("%s changed legacy first-missing decision: %+v", action, got)
		}
	}
	presentFirst := catalog.Item{Check: catalog.InstallCheck{File: []catalog.FileCheck{
		{Path: "testdata/test_checkPath.msi"},
		{Path: "testdata/missing-second"},
	}}}
	got, err := Observe(presentFirst, "uninstall", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Unknown || !got.ActionNeeded {
		t.Fatalf("uninstall lost legacy first-present decision: %+v", got)
	}
}

func TestEmptyFileCheck(t *testing.T) {
	previousRegistry, previousExec := RegistryItems, execCommand
	t.Cleanup(func() { RegistryItems, execCommand = previousRegistry, previousExec })
	RegistryItems, execCommand = fakeRegistryItems, fakeExecCommandAppx

	for _, tc := range []struct {
		name       string
		item       catalog.Item
		action     string
		wantAction bool
		wantState  ObservedState
	}{
		{"missing install", registryCheckItemNotInstalled, "install", true, Absent},
		{"missing update only", registryCheckItemNotInstalled, "update", false, Absent},
		{"outdated update", registryCheckItemOutdated, "update", true, UpdateAvailable},
		{"current install", registryCheckItem, "install", false, Installed},
		{"installed removal", registryCheckItem, "uninstall", true, Installed},
		{"missing removal", registryCheckItemNotInstalled, "uninstall", false, Absent},
		{"AppX missing install", appxCheckNotInstalled, "install", true, Absent},
		{"AppX missing update only", appxCheckNotInstalled, "update", false, Absent},
		{"AppX outdated update", appxCheckOutdated, "update", true, UpdateAvailable},
		{"AppX current install", appxCheckInstalled, "install", false, Installed},
		{"AppX installed removal", appxCheckInstalled, "uninstall", true, Installed},
		{"empty alone install", catalog.Item{}, "install", false, Unknown},
		{"empty alone update", catalog.Item{}, "update", false, Unknown},
		{"empty alone removal", catalog.Item{}, "uninstall", false, Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := tc.item
			item.Check.File = []catalog.FileCheck{}
			if got, err := CheckStatus(item, tc.action, ""); err != nil || got != tc.wantAction {
				t.Errorf("CheckStatus = %v, %v, want %v, nil", got, err, tc.wantAction)
			}
			got, err := Observe(item, tc.action, "")
			if err != nil || got.State != tc.wantState || got.ActionNeeded != tc.wantAction {
				t.Errorf("Observe = %+v, %v, want %v, action %v", got, err, tc.wantState, tc.wantAction)
			}
		})
	}
}

func TestNonemptyFileCheckPrecedesRegistry(t *testing.T) {
	previous := RegistryItems
	t.Cleanup(func() { RegistryItems = previous })
	RegistryItems = fakeRegistryItems
	item := registryCheckItem
	item.Check.File = pathMissing.Check.File
	got, err := Observe(item, "install", "")
	if err != nil || got.State != Absent || !got.ActionNeeded {
		t.Fatalf("expected missing file to take precedence over installed registry item, got %+v, %v", got, err)
	}
}
