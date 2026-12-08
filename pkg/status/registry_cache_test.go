package status

import (
	"errors"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
)

func registryTestItem() catalog.Item {
	return catalog.Item{
		DisplayName: "Example",
		Check: catalog.InstallCheck{
			Registry: catalog.RegCheck{Name: "Example", Version: "2.0"},
		},
	}
}

func TestRegistrySnapshotDoesNotCachePartialFailure(t *testing.T) {
	previousItems, previousLoader := RegistryItems, getRegistryItems
	t.Cleanup(func() {
		RegistryItems = previousItems
		getRegistryItems = previousLoader
	})
	ResetRegistryCache()

	calls := 0
	getRegistryItems = func() (map[string]RegistryApplication, error) {
		calls++
		if calls == 1 {
			return map[string]RegistryApplication{
				"partial": {Name: "Example", Version: "2.0"},
			}, errors.New("registry read interrupted")
		}
		return map[string]RegistryApplication{
			"complete": {Name: "Example", Version: "2.0"},
		}, nil
	}

	got, err := Observe(registryTestItem(), "install", "")
	if err == nil || got.State != DetectionFailed {
		t.Fatalf("partial registry read returned %+v, %v", got, err)
	}
	if RegistryItems != nil {
		t.Fatalf("partial registry data was cached: %#v", RegistryItems)
	}

	got, err = Observe(registryTestItem(), "install", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Installed || got.ActionNeeded {
		t.Fatalf("fresh registry retry returned %+v", got)
	}
	if calls != 2 {
		t.Fatalf("registry loader called %d times, want 2", calls)
	}
}

func TestRegistrySnapshotCachesSuccessfulEmptyRead(t *testing.T) {
	previousItems, previousLoader := RegistryItems, getRegistryItems
	t.Cleanup(func() {
		RegistryItems = previousItems
		getRegistryItems = previousLoader
	})
	ResetRegistryCache()

	calls := 0
	getRegistryItems = func() (map[string]RegistryApplication, error) {
		calls++
		return nil, nil
	}

	for i := 0; i < 2; i++ {
		got, err := Observe(registryTestItem(), "install", "")
		if err != nil {
			t.Fatal(err)
		}
		if got.State != Absent || !got.ActionNeeded {
			t.Fatalf("empty registry read returned %+v", got)
		}
	}
	if calls != 1 {
		t.Fatalf("successful empty registry read loaded %d times, want 1", calls)
	}
}

func TestResetRegistryCacheStartsFreshSnapshot(t *testing.T) {
	previousItems, previousLoader := RegistryItems, getRegistryItems
	t.Cleanup(func() {
		RegistryItems = previousItems
		getRegistryItems = previousLoader
	})
	ResetRegistryCache()

	calls := 0
	getRegistryItems = func() (map[string]RegistryApplication, error) {
		calls++
		version := "1"
		if calls > 1 {
			version = "2"
		}
		return map[string]RegistryApplication{
			"example": {Name: "Example", Version: version},
		}, nil
	}
	first, err := registrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	ResetRegistryCache()
	second, err := registrySnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("registry loader called %d times, want 2", calls)
	}
	if first["example"].Version != "1" || second["example"].Version != "2" {
		t.Fatalf("registry reset returned stale snapshots: first=%#v second=%#v", first, second)
	}
}
