//go:build windows

package status

import (
	"fmt"
	"testing"
	"time"

	registry "golang.org/x/sys/windows/registry"
)

func TestGetUninstallKeysUsesFullPathsForDuplicateDisplayNames(t *testing.T) {
	base := fmt.Sprintf(`Software\GorillaTests\Registry-%d`, time.Now().UnixNano())
	uninstallPath := base + `\Uninstall`
	t.Cleanup(func() {
		registry.DeleteKey(registry.CURRENT_USER, uninstallPath+`\Item0`)
		registry.DeleteKey(registry.CURRENT_USER, uninstallPath+`\Item1`)
		registry.DeleteKey(registry.CURRENT_USER, uninstallPath)
		registry.DeleteKey(registry.CURRENT_USER, base)
	})
	for i, version := range []string{"1.0", "2.0"} {
		path := fmt.Sprintf(`%s\Item%d`, uninstallPath, i)
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		if err := key.SetStringValue("DisplayName", "Example"); err != nil {
			key.Close()
			t.Fatal(err)
		}
		if err := key.SetStringValue("DisplayVersion", version); err != nil {
			key.Close()
			t.Fatal(err)
		}
		if err := key.SetStringValue("UninstallString", "remove.exe"); err != nil {
			key.Close()
			t.Fatal(err)
		}
		key.Close()
	}
	items, err := getUninstallKeysFrom(registry.CURRENT_USER, []string{uninstallPath})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("duplicate display names collapsed into %d item(s): %#v", len(items), items)
	}
	for i := range 2 {
		path := fmt.Sprintf(`%s\Item%d`, uninstallPath, i)
		if _, ok := items[path]; !ok {
			t.Fatalf("registry item missing full-path key %q: %#v", path, items)
		}
	}

	RegistryItems = items
	t.Cleanup(ResetRegistryCache)
	got, err := Observe(registryTestItem(), "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Unknown || got.DetailCode != "ambiguous_registry_match" || got.InstalledVersion != nil {
		t.Fatalf("duplicate display names produced %+v", got)
	}
}

func TestUninstallKeyMissingAndEmptyValues(t *testing.T) {
	base := fmt.Sprintf(`Software\GorillaTests\Registry-%d`, time.Now().UnixNano())
	previous := RegistryItems
	t.Cleanup(func() {
		RegistryItems = previous
		registry.DeleteKey(registry.CURRENT_USER, base)
	})
	write := func(name, omit, version string) {
		t.Helper()
		path := base + `\` + name
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		t.Cleanup(func() { registry.DeleteKey(registry.CURRENT_USER, path) })
		for field, value := range map[string]string{
			"DisplayName":     "Example",
			"DisplayVersion":  version,
			"UninstallString": "remove.exe",
		} {
			if field != omit {
				if err := key.SetStringValue(field, value); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	load := func(count int) {
		t.Helper()
		items, err := getUninstallKeysFrom(registry.CURRENT_USER, []string{base})
		if err != nil || len(items) != count {
			t.Fatalf("expected %d eligible keys, got %+v, %v", count, items, err)
		}
		RegistryItems = items
	}

	write("Valid", "", "2.0")
	write("NoName", "DisplayName", "1.0")
	write("NoVersion", "DisplayVersion", "")
	write("NoUninstaller", "UninstallString", "1.0")
	load(1)
	if needed, err := CheckStatus(registryTestItem(), "install", ""); err != nil || needed {
		t.Fatalf("incomplete keys changed detection: needed=%v err=%v", needed, err)
	}

	write("EmptyVersion", "", "")
	load(2)
	for _, action := range []string{"install", "update", "uninstall"} {
		if needed, err := CheckStatus(registryTestItem(), action, ""); err == nil || needed {
			t.Fatalf("%s with empty version: needed=%v err=%v", action, needed, err)
		}
	}
}
