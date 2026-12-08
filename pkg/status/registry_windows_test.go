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
