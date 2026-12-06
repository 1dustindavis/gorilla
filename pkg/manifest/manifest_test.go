package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	yaml "go.yaml.in/yaml/v4"
)

var (
	// store the current downloadGet function in order to restore later
	origDownloadGet = downloadGet

	// Define a Configuration struct to pass to `Get`
	cfg = config.Configuration{
		URL:            "https://example.com/",
		Manifest:       "example_manifest",
		LocalManifests: []string{"testdata/example_local_manifest.yaml"},
		Catalogs:       []string{"alpha", "beta"},
	}

	// testManifest is used to confirm the data is processed properly
	exampleManifest = Item{
		Name:             "example_manifest",
		Includes:         []string{"included_manifest"},
		Installs:         []string{"Chocolatey", "GoogleChrome"},
		OptionalInstalls: []string{},
		Uninstalls:       []string{"AdobeFlash"},
		Updates:          []string{"ChefClient", "CanonDrivers"},
		Catalogs:         []string{"production1", "production2"},
	}
	includedManifest = Item{
		Name:             "included_manifest",
		Includes:         []string{},
		Installs:         []string{"TestInstall1", "TestInstall2"},
		OptionalInstalls: []string{},
		Uninstalls:       []string{"TestUninstall1", "TestUninstall2"},
		Updates:          []string{"TestUpdate1", "TestUpdate2"},
		Catalogs:         []string{},
	}
	localManifest = Item{
		Name:       "example_local_manifest",
		Installs:   []string{"Opera"},
		Uninstalls: []string{"SomeUninstall"},
	}
)

// TestGet verifies that multiple manifests are processed correctly
func TestGet(t *testing.T) {

	// Override the download function, but restore it when we're done
	downloadGet = fakeDownload
	defer func() {
		downloadGet = origDownloadGet
	}()

	// Store the actual slice of manifest items that `Get` returns
	actualManifests, _, err := Get(cfg)
	if err != nil {
		t.Fatalf("Get() failed: %v", err)
	}

	// Define the slice of manifest items we expect it to return
	expectedManifests := []Item{exampleManifest, includedManifest, localManifest}
	// 	{
	// 		Name:       "example_manifest",
	// 		Includes:   []string{"included_manifest"},
	// 		Installs:   []string{"Chocolatey", "GoogleChrome"},
	// 		Uninstalls: []string{"AdobeFlash"},
	// 		Updates:    []string{"ChefClient", "CanonDrivers"},
	// 	},
	// 	{
	// 		Name:       "included_manifest",
	// 		Includes:   []string(nil),
	// 		Installs:   []string{"TestInstall1", "TestInstall2"},
	// 		Uninstalls: []string{"TestUninstall1", "TestUninstall2"},
	// 		Updates:    []string{"TestUpdate1", "TestUpdate2"},
	// 	},
	// }

	// Compare the actual result with our expectations
	structsMatch := reflect.DeepEqual(expectedManifests, actualManifests)

	if !structsMatch {
		t.Errorf("\nExpected: %#v\nActual: %#v", expectedManifests, actualManifests)
	}
}

// TestGetCatalogs verifies that catalogs included in a manifest get added to the config
func TestGetCatalogs(t *testing.T) {

	// Override the download function, but restore it when we're done
	downloadGet = fakeDownload
	defer func() {
		downloadGet = origDownloadGet
	}()

	// Run Get() to process the manifests and (hopefully) append the catalogs
	_, newCatalogs, err := Get(cfg)
	if err != nil {
		t.Fatalf("Get() failed: %v", err)
	}

	// Define our expected catalogs
	expectedCatalogs := []string{"production1", "production2"}

	// Compare our expectations to the actual catalogs
	slicesMatch := reflect.DeepEqual(expectedCatalogs, newCatalogs)

	if !slicesMatch {
		t.Errorf("\nExpected: %#v\nActual: %#v", expectedCatalogs, newCatalogs)
	}
}

func TestGetUsesRequestedRemoteIdentityAndDeduplicatesCatalogs(t *testing.T) {
	previousDownloadGet := downloadGet
	t.Cleanup(func() { downloadGet = previousDownloadGet })

	documents := map[string]string{
		"https://example.com/manifests/root.yaml": `name: root
included_manifests:
  - child-a
  - child-b
  - child-a
managed_installs:
  - Root
catalogs:
  - configured
  - extra
  - extra
`,
		"https://example.com/manifests/child-a.yaml": `name: duplicate-name
managed_installs:
  - ChildA
catalogs:
  - extra
  - child
`,
		"https://example.com/manifests/child-b.yaml": `name: duplicate-name
included_manifests:
  - root
managed_installs:
  - ChildB
catalogs:
  - child
  - last
`,
	}
	requests := make(map[string]int)
	downloadGet = func(url string) ([]byte, error) {
		requests[url]++
		document, ok := documents[url]
		if !ok {
			return nil, fmt.Errorf("unexpected manifest URL %s", url)
		}
		return []byte(document), nil
	}

	manifests, catalogs, err := Get(config.Configuration{
		URL:      "https://example.com/",
		Manifest: "root",
		Catalogs: []string{"configured"},
	})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(manifests) != 3 {
		t.Fatalf("len(manifests) = %d, want 3 distinct requested documents", len(manifests))
	}
	if got := []string{manifests[0].Installs[0], manifests[1].Installs[0], manifests[2].Installs[0]}; !reflect.DeepEqual(got, []string{"Root", "ChildA", "ChildB"}) {
		t.Fatalf("manifest contributions = %v, want all requested documents in discovery order", got)
	}
	if got, want := catalogs, []string{"extra", "child", "last"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("new catalogs = %v, want %v", got, want)
	}
	if requests["https://example.com/manifests/child-a.yaml"] != 1 {
		t.Fatalf("repeated include was fetched %d times, want 1", requests["https://example.com/manifests/child-a.yaml"])
	}
	if requests["https://example.com/manifests/root.yaml"] != 1 {
		t.Fatalf("include cycle fetched root %d times, want 1", requests["https://example.com/manifests/root.yaml"])
	}
}

func TestGetUsesAbsoluteNormalizedLocalPathIdentity(t *testing.T) {
	previousDownloadGet := downloadGet
	t.Cleanup(func() { downloadGet = previousDownloadGet })
	downloadGet = func(url string) ([]byte, error) {
		if url != "https://example.com/manifests/root.yaml" {
			return nil, fmt.Errorf("unexpected manifest URL %s", url)
		}
		return []byte("name: root\n"), nil
	}

	directory, err := os.MkdirTemp(".", "manifest-identity-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	firstRelative := filepath.Join(directory, "first.yaml")
	first, err := filepath.Abs(firstRelative)
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(directory, "second.yaml")
	if err := os.WriteFile(first, []byte("name: shared\nmanaged_installs:\n  - First\ncatalogs:\n  - local\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("name: shared\nmanaged_installs:\n  - Second\ncatalogs:\n  - local\n  - second\n"), 0644); err != nil {
		t.Fatal(err)
	}
	firstAlias := filepath.Join(filepath.Dir(firstRelative), "nested", "..", filepath.Base(firstRelative))

	manifests, catalogs, err := Get(config.Configuration{
		URL:            "https://example.com/",
		Manifest:       "root",
		LocalManifests: []string{firstRelative, first, firstAlias, second},
	})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(manifests) != 3 {
		t.Fatalf("len(manifests) = %d, want root and two distinct local files", len(manifests))
	}
	if got := []string{manifests[1].Installs[0], manifests[2].Installs[0]}; !reflect.DeepEqual(got, []string{"First", "Second"}) {
		t.Fatalf("local manifest contributions = %v, want both distinct paths once", got)
	}
	if want := []string{"local", "second"}; !reflect.DeepEqual(catalogs, want) {
		t.Fatalf("local manifest catalogs = %v, want %v", catalogs, want)
	}
}

func TestGetUsesCaseInsensitiveLocalPathIdentityOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths are case-insensitive")
	}

	previousDownloadGet := downloadGet
	t.Cleanup(func() { downloadGet = previousDownloadGet })
	downloadGet = func(url string) ([]byte, error) {
		return []byte("name: root\n"), nil
	}

	directory := t.TempDir()
	manifestPath := filepath.Join(directory, "local-manifest.yaml")
	if err := os.WriteFile(manifestPath, []byte("name: local\nmanaged_installs:\n  - Local\n"), 0644); err != nil {
		t.Fatal(err)
	}
	caseVariant := filepath.Join(directory, strings.ToUpper(filepath.Base(manifestPath)))

	manifests, _, err := Get(config.Configuration{
		URL:            "https://example.com/",
		Manifest:       "root",
		LocalManifests: []string{manifestPath, caseVariant},
	})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if len(manifests) != 2 {
		t.Fatalf("len(manifests) = %d, want root and one local file", len(manifests))
	}
}

func TestParseServiceManifestFixture(t *testing.T) {
	serviceManifestPath := filepath.Join("testdata", "service-manifest.yaml")
	content, err := os.ReadFile(serviceManifestPath)
	if err != nil {
		t.Fatalf("failed reading fixture %s: %v", serviceManifestPath, err)
	}

	parsed, err := parseManifest(serviceManifestPath, content)
	if err != nil {
		t.Fatalf("parseManifest failed: %v", err)
	}
	if parsed.Name != "service-manifest" {
		t.Fatalf("unexpected name: %s", parsed.Name)
	}

	expectedInstalls := []string{"GoogleChrome", "7zip"}
	if !reflect.DeepEqual(expectedInstalls, parsed.Installs) {
		t.Fatalf("unexpected managed_installs, expected %#v, got %#v", expectedInstalls, parsed.Installs)
	}

	if len(parsed.Uninstalls) != 0 {
		t.Fatalf("expected no managed_uninstalls, got %#v", parsed.Uninstalls)
	}
}

func TestParseOptionalManifestFixture(t *testing.T) {
	optionalManifestPath := filepath.Join("testdata", "optional-manifest.yaml")
	content, err := os.ReadFile(optionalManifestPath)
	if err != nil {
		t.Fatalf("failed reading fixture %s: %v", optionalManifestPath, err)
	}

	parsed, err := parseManifest(optionalManifestPath, content)
	if err != nil {
		t.Fatalf("parseManifest failed: %v", err)
	}
	if parsed.Name != "optional-manifest" {
		t.Fatalf("unexpected name: %s", parsed.Name)
	}

	expectedOptionalInstalls := []string{"GoogleChrome", "VSCode"}
	if !reflect.DeepEqual(expectedOptionalInstalls, parsed.OptionalInstalls) {
		t.Fatalf("unexpected optional_installs, expected %#v, got %#v", expectedOptionalInstalls, parsed.OptionalInstalls)
	}
}

func TestGetSkipsMissingLocalManifest(t *testing.T) {
	downloadGet = fakeDownload
	defer func() {
		downloadGet = origDownloadGet
	}()

	cfgMissingLocal := cfg
	cfgMissingLocal.LocalManifests = append([]string{}, cfg.LocalManifests...)
	cfgMissingLocal.LocalManifests = append(cfgMissingLocal.LocalManifests, filepath.Join(t.TempDir(), "service-manifest.yaml"))

	manifests, _, err := Get(cfgMissingLocal)
	if err != nil {
		t.Fatalf("Get() failed unexpectedly for missing local manifest: %v", err)
	}

	if len(manifests) != 3 {
		t.Fatalf("expected 3 manifests when missing local manifest is skipped, got %d", len(manifests))
	}
}

// fakeDownload returns a manifest encoded as yaml based on the url passed
func fakeDownload(manifestURL string) ([]byte, error) {

	// Define a testManifest based on the url passed
	var testManifest Item
	switch manifestURL {
	case "https://example.com/manifests/example_manifest.yaml":
		fmt.Println("example!")
		testManifest = exampleManifest
	case "https://example.com/manifests/included_manifest.yaml":
		fmt.Println("included!")
		testManifest = includedManifest
	default:
		return nil, fmt.Errorf("Unexpected test url: %s", manifestURL)
	}

	// Generate yaml from the expected map
	yamlBytes, err := yaml.Marshal(testManifest)
	if err != nil {
		return nil, err
	}

	return yamlBytes, nil
}
