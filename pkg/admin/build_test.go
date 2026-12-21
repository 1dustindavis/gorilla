package admin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"go.yaml.in/yaml/v4"
)

func readCatalog(t *testing.T, repo, name string) map[string]catalog.Item {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(repo, "catalogs", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var items map[string]catalog.Item
	if err := yaml.Unmarshal(contents, &items); err != nil {
		t.Fatal(err)
	}
	return items
}

func TestBuildCatalogsSelectsNewestVersionDeterministically(t *testing.T) {
	repo := t.TempDir()
	writePackageInfo(t, repo, "z-old.yaml", "item_name: Chrome\ncatalog: base\ndisplay_name: Old Chrome\nversion: 1.0\n")
	writePackageInfo(t, repo, "a-new.yaml", "item_name: Chrome\ncatalog: base\ndisplay_name: New Chrome\nversion: 3.0\n")
	writePackageInfo(t, repo, "m-middle.yaml", "item_name: Chrome\ncatalog: base\ndisplay_name: Middle Chrome\nversion: 2.0\n")
	writePackageInfo(t, repo, "agent.yaml", "item_name: Agent\ncatalog: base\ndisplay_name: Agent\nversion: 7.0\n")
	writePackageInfo(t, repo, "tool.yaml", "item_name: Tool\ncatalog: extras\ndisplay_name: Tool\nversion: 4.0\n")

	result, err := BuildCatalogs(repo)
	if err != nil {
		t.Fatalf("BuildCatalogs() error = %v", err)
	}
	if result.Records != 5 || result.Catalogs != 2 {
		t.Fatalf("BuildCatalogs() result = %#v, want 5 records and 2 catalogs", result)
	}

	base := readCatalog(t, repo, "base")
	if got := base["Chrome"].Version; got != "3.0" {
		t.Fatalf("Chrome version = %q, want 3.0", got)
	}
	if got := base["Chrome"].DisplayName; got != "New Chrome" {
		t.Fatalf("Chrome display_name = %q, want selected newest record", got)
	}
	if got := base["Agent"].Version; got != "7.0" {
		t.Fatalf("Agent version = %q, want 7.0", got)
	}
	if got := readCatalog(t, repo, "extras")["Tool"].Version; got != "4.0" {
		t.Fatalf("Tool version = %q, want 4.0", got)
	}
}

func TestBuildCatalogsRejectsEquivalentVersions(t *testing.T) {
	repo := t.TempDir()
	writePackageInfo(t, repo, "one.yaml", "item_name: App\ncatalog: base\nversion: 1\n")
	writePackageInfo(t, repo, "one-zero.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")

	_, err := BuildCatalogs(repo)
	if err == nil {
		t.Fatalf("BuildCatalogs() expected equivalent-version error")
	}
	if !strings.Contains(err.Error(), "equivalent package-info versions") {
		t.Fatalf("error = %q, want equivalent package-info versions", err)
	}
}

func TestBuildCatalogsPreservesCatalogItemFields(t *testing.T) {
	repo := t.TempDir()
	writePackageInfo(t, repo, "app.yaml", `
item_name: App
catalog: base
display_name: Example App
description: Example description
icon: icons/app.png
dependencies:
  - Dependency
check:
  script: checks/app.ps1
installer:
  type: exe
  location: packages/app/setup.exe
  hash: abc123
  arguments:
    - /quiet
uninstaller:
  type: exe
  location: packages/app/uninstall.exe
  arguments:
    - /quiet
blocking_apps:
  - app.exe
preinstall_script: scripts/pre.ps1
postinstall_script: scripts/post.ps1
version: 10.2.0
`)

	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatalf("BuildCatalogs() error = %v", err)
	}
	item := readCatalog(t, repo, "base")["App"]
	if item.Icon != "icons/app.png" || item.Installer.Location != "packages/app/setup.exe" {
		t.Fatalf("representative fields were not preserved: %#v", item)
	}
	if len(item.Dependencies) != 1 || item.Dependencies[0] != "Dependency" {
		t.Fatalf("dependencies = %#v, want Dependency", item.Dependencies)
	}
	if item.Check.Script != "checks/app.ps1" || item.PreScript != "scripts/pre.ps1" || item.PostScript != "scripts/post.ps1" {
		t.Fatalf("script fields were not preserved: %#v", item)
	}
}

func TestBuildCatalogsValidationFailurePreservesExistingCatalogs(t *testing.T) {
	repo := t.TempDir()
	catalogs := filepath.Join(repo, "catalogs")
	if err := os.MkdirAll(catalogs, 0755); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(catalogs, "existing.yaml")
	existing := []byte("Existing:\n  version: 1.0\n")
	if err := os.WriteFile(existingPath, existing, 0644); err != nil {
		t.Fatal(err)
	}
	writePackageInfo(t, repo, "invalid.yaml", "item_name: Broken\ncatalog: base\nversion: latest\n")

	if _, err := BuildCatalogs(repo); err == nil {
		t.Fatalf("BuildCatalogs() expected validation error")
	}
	got, err := os.ReadFile(existingPath)
	if err != nil {
		t.Fatalf("existing catalog was removed after validation failure: %v", err)
	}
	if string(got) != string(existing) {
		t.Fatalf("existing catalog changed after validation failure: %q", got)
	}
}

func TestBuildCatalogsReplacementFailureRestoresExistingCatalogs(t *testing.T) {
	repo := t.TempDir()
	catalogsPath := filepath.Join(repo, "catalogs")
	if err := os.MkdirAll(catalogsPath, 0755); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(catalogsPath, "existing.yaml")
	existing := []byte("Existing:\n  version: 1.0\n")
	if err := os.WriteFile(existingPath, existing, 0644); err != nil {
		t.Fatal(err)
	}
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 2.0\n")

	originalRename := adminRename
	t.Cleanup(func() { adminRename = originalRename })
	adminRename = func(oldPath, newPath string) error {
		base := filepath.Base(oldPath)
		if strings.HasPrefix(base, ".catalogs-build-") && !strings.HasSuffix(base, "-previous") && newPath == catalogsPath {
			return errors.New("simulated activation failure")
		}
		return originalRename(oldPath, newPath)
	}

	if _, err := BuildCatalogs(repo); err == nil {
		t.Fatalf("BuildCatalogs() expected replacement error")
	}
	got, err := os.ReadFile(existingPath)
	if err != nil {
		t.Fatalf("existing catalog was not restored: %v", err)
	}
	if string(got) != string(existing) {
		t.Fatalf("existing catalog changed after replacement failure: %q", got)
	}
	if _, err := os.Stat(filepath.Join(catalogsPath, "base.yaml")); !os.IsNotExist(err) {
		t.Fatalf("partially generated catalog exists after replacement failure: %v", err)
	}
}

func TestBuildCatalogsOutputLoadsThroughCatalogGet(t *testing.T) {
	repo := t.TempDir()
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\ndisplay_name: Example App\nversion: 2.3.4\n")
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatalf("BuildCatalogs() error = %v", err)
	}

	server := httptest.NewServer(http.FileServer(http.Dir(repo)))
	defer server.Close()

	loaded, err := catalog.Get(config.Configuration{
		URL:      server.URL + "/",
		Catalogs: []string{"base"},
	})
	if err != nil {
		t.Fatalf("catalog.Get() error = %v", err)
	}
	item, ok := loaded[1]["App"]
	if !ok {
		t.Fatalf("catalog.Get() did not load generated App item: %#v", loaded)
	}
	if item.Version != "2.3.4" || item.DisplayName != "Example App" {
		t.Fatalf("catalog.Get() loaded unexpected item: %#v", item)
	}
}

func TestBuildCatalogsMSIUninstaller(t *testing.T) {
	repo := t.TempDir()
	const info = `item_name: App
catalog: base
version: 1.0.0
uninstaller:
  type: msi
  upgrade_code: "{4BB76213-C480-4B66-BB00-5D66FC791F09}"
`
	writePackageInfo(t, repo, "app.yaml", info)
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	if got := readCatalog(t, repo, "base")["App"].Uninstaller.UpgradeCode; got != "{4BB76213-C480-4B66-BB00-5D66FC791F09}" {
		t.Fatalf("upgrade_code = %q", got)
	}
	writePackageInfo(t, repo, "app.yaml", info+"  location: app.msi\n")
	if _, err := BuildCatalogs(repo); err == nil {
		t.Fatal("accepted mixed MSI removal methods")
	}
}

func TestBuildCatalogsPreservesCheckSelection(t *testing.T) {
	repo := t.TempDir()
	writePackageInfo(t, repo, "registry.yaml", `
item_name: Registry
catalog: base
version: "2"
check:
  registry: {name: Example, version: "2"}
`)
	writePackageInfo(t, repo, "appx.yaml", `
item_name: Appx
catalog: base
version: "2"
check:
  file: []
  appx: {name: Example.Package, version: "2"}
`)
	writePackageInfo(t, repo, "files.yaml", `
item_name: Files
catalog: base
version: "2"
check:
  file:
    - path: first.exe
    - path: second.exe
`)
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	items := readCatalog(t, repo, "base")
	// Older clients select file detection for any non-nil slice.
	if c := items["Registry"].Check; c.File != nil || c.Registry != (catalog.RegCheck{Name: "Example", Version: "2"}) {
		t.Errorf("registry check after build = %#v", c)
	}
	if c := items["Appx"].Check; c.File != nil || c.Appx != (catalog.AppxCheck{Name: "Example.Package", Version: "2"}) {
		t.Errorf("AppX check after build = %#v", c)
	}
	if files := items["Files"].Check.File; len(files) != 2 || files[0].Path != "first.exe" || files[1].Path != "second.exe" {
		t.Errorf("ordered file checks after build = %#v", files)
	}
}

func TestBuildCatalogsSupportedArchitectures(t *testing.T) {
	repo := t.TempDir()
	record := "item_name: Editor\ncatalog: base\nversion: 1.0\nsupported_architectures: "
	writePackageInfo(t, repo, "editor.yaml", record+"[amd64, arm64]\n")
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	if got := readCatalog(t, repo, "base")["Editor"].SupportedArchitectures; strings.Join(got, ",") != "amd64,arm64" {
		t.Fatalf("unexpected architectures %v", got)
	}
	for _, value := range []string{"", "null", "~", "[amd64, null]", "[]", "[amd64, amd64]", "[x64]"} {
		writePackageInfo(t, repo, "editor.yaml", record+value+"\n")
		if _, err := BuildCatalogs(repo); err == nil || !strings.Contains(err.Error(), "supported_architectures") {
			t.Errorf("build with %s: %v", value, err)
		}
	}
}

func TestArchitectureVariants(t *testing.T) {
	repo := t.TempDir()
	const common = "item_name: Chrome\ncatalog: base\nversion: 1\n"
	for _, arch := range []string{"amd64", "arm64"} {
		writePackageInfo(t, repo, arch+".yaml", common+"supported_architectures: ["+arch+"]\ninstaller: {type: msi, location: "+arch+".msi}\nuninstaller: {type: exe, location: remove-"+arch+".exe}\ncheck: {registry: {name: "+arch+"}}\n")
	}
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.FileServer(http.Dir(repo)))
	defer server.Close()
	loaded, err := catalog.Get(config.Configuration{URL: server.URL + "/", Catalogs: []string{"base"}})
	if err != nil {
		t.Fatal(err)
	}
	entry := loaded[1]["Chrome"]
	for _, arch := range []string{"amd64", "arm64"} {
		got := entry.ForArchitecture(arch)
		if got.Version != "1" || got.Installer.Location != arch+".msi" || got.Uninstaller.Location != "remove-"+arch+".exe" || got.Check.Registry.Name != arch {
			t.Fatalf("%s: %#v", arch, got)
		}
	}
	if entry.ForArchitecture("x86").Installer.Location != "" {
		t.Fatal("unexpected x86 fallback")
	}
	path := filepath.Join(repo, "catalogs", "base.yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// An older reader ignores the new key and sees no installer or remover.
	var legacy map[string]struct{ Installer, Uninstaller catalog.InstallerItem }
	if err := yaml.Unmarshal(before, &legacy); err != nil || legacy["Chrome"].Installer.Type != "" || legacy["Chrome"].Uninstaller.Type != "" {
		t.Fatalf("unsafe legacy entry: %v %v", legacy, err)
	}
	for _, conflict := range []string{common, common + "supported_architectures: [arm64, x86]\n", strings.Replace(common, "1", "1.0", 1) + "supported_architectures: [amd64]\n"} {
		writePackageInfo(t, repo, "conflict.yaml", conflict)
		if _, err := BuildCatalogs(repo); err == nil {
			t.Fatal("accepted overlapping records")
		}
		if _, err := PlanCleanup(repo, CleanupOptions{Keep: 1}); err == nil {
			t.Fatal("planned ambiguous cleanup")
		}
		if after, err := os.ReadFile(path); err != nil || string(before) != string(after) {
			t.Fatal("catalog replaced on conflict")
		}
	}
}

func TestSharedBuildKeepsOnlyWinningArchitectures(t *testing.T) {
	repo := t.TempDir()
	const common = "item_name: App\ncatalog: base\n"
	writePackageInfo(t, repo, "all.yaml", common+"version: 1\n")
	writePackageInfo(t, repo, "both.yaml", common+"version: 2\nsupported_architectures: [arm64, amd64]\n")
	writePackageInfo(t, repo, "amd.yaml", common+"version: 3\nsupported_architectures: [amd64]\n")
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	entry := readCatalog(t, repo, "base")["App"]
	for arch, want := range map[string]string{"amd64": "3", "arm64": "2", "x86": "1"} {
		if got := entry.ForArchitecture(arch); got.Version != want || strings.Join(got.SupportedArchitectures, ",") != arch {
			t.Errorf("%s: %#v", arch, got)
		}
	}
	writePackageInfo(t, repo, "universal.yaml", common+"version: 4\n")
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	if got := readCatalog(t, repo, "base")["App"]; got.ArchitectureVariants != nil || got.SupportedArchitectures != nil || got.Version != "4" {
		t.Fatalf("lost flat format: %#v", got)
	}
}
