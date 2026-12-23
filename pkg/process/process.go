package process

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/manifest"
)

// ResolveItem searches catalogs in configured order and returns the first item
// with enough installer or uninstaller metadata to be actionable. The returned
// map key identifies the catalog that supplied the item. Managed processing and
// App Catalog both use this resolver so duplicate names and invalid definitions
// follow the same precedence rules.
func ResolveItem(itemName string, catalogsMap map[int]map[string]catalog.Item) (catalog.Item, int, bool) {
	// Map iteration is unordered, so sort catalog keys before resolving.
	keys := make([]int, 0)
	for k := range catalogsMap {
		keys = append(keys, k)
	}
	sort.Ints(keys)

	var invalidReasons []string

	// The first valid definition wins. Keep invalid-definition details so a
	// missing item can be distinguished from an unusable one in diagnostics.
	for _, k := range keys {
		if item, exists := catalogsMap[k][itemName]; exists {
			if item.ArchitectureVariants != nil {
				arch, err := facts.NativeArchitecture()
				if err != nil {
					arch = "unknown"
				}
				item = item.ForArchitecture(arch)
				// A mismatch must not expose a lower-priority catalog.
				if !item.Compatible() {
					return item, k, true
				}
			}
			validInstallItem := (item.Installer.Type != "" && item.Installer.Location != "")
			if validInstallItem || item.CanUninstall() {
				return item, k, true
			}

			missing := []string{}
			if item.Installer.Type == "" {
				missing = append(missing, "installer.type")
			}
			if item.Installer.Location == "" {
				missing = append(missing, "installer.location")
			}
			if item.Uninstaller.Type == "" {
				missing = append(missing, "uninstaller.type")
			}
			if item.Uninstaller.Location == "" {
				missing = append(missing, "uninstaller.location")
			}
			invalidReasons = append(invalidReasons, fmt.Sprintf("catalog index %d missing required fields: %s", k, strings.Join(missing, ", ")))
		}
	}

	if len(invalidReasons) > 0 {
		gorillalog.Warn(fmt.Sprintf(
			"skipping catalog item %q because it is missing required installer/uninstaller type/location fields (%s)",
			itemName,
			strings.Join(invalidReasons, "; "),
		))
		return catalog.Item{}, 0, false
	}
	gorillalog.Warn(fmt.Sprintf("skipping item %q because it was not found in any catalog", itemName))
	return catalog.Item{}, 0, false

}

func firstItem(itemName string, catalogsMap map[int]map[string]catalog.Item) (catalog.Item, bool) {
	item, _, ok := ResolveItem(itemName, catalogsMap)
	return item, ok
}

// Manifests collects work from the full effective manifest set. Resolution is
// left to execution so missing and unusable items have an explicit result.
func Manifests(manifests []manifest.Item) (installs, uninstalls, updates []string) {
	seenInstalls := make(map[string]struct{})
	seenUninstalls := make(map[string]struct{})
	seenUpdates := make(map[string]struct{})
	for _, item := range manifests {
		installs = appendUniqueItems(installs, item.Installs, seenInstalls)
		uninstalls = appendUniqueItems(uninstalls, item.Uninstalls, seenUninstalls)
		updates = appendUniqueItems(updates, item.Updates, seenUpdates)
	}
	return
}

func appendUniqueItems(destination, candidates []string, seen map[string]struct{}) []string {
	for _, candidate := range candidates {
		if _, exists := seen[candidate]; exists {
			continue
		}
		seen[candidate] = struct{}{}
		destination = append(destination, candidate)
	}
	return destination
}

// ItemResult preserves the catalog key that was requested as well as the
// installer outcome. Display names are presentation metadata and are not a
// stable identifier for service operations.
type ItemResult struct {
	ItemName string
	Result   installer.Result
	Item     *catalog.Item
}

var installerInstallResult = installer.InstallResult

func runItem(name string, item catalog.Item, action, urlPackages, cachePath string, checkOnly bool) installer.Result {
	// Keep diagnostics identifiable even for items without a display name.
	if strings.TrimSpace(item.DisplayName) == "" {
		item.DisplayName = name
	}
	result := installerInstallResult(item, action, urlPackages, cachePath, checkOnly)
	if result.ItemName == "" {
		result.ItemName = item.DisplayName
	}
	if result.Action == "" {
		result.Action = action
	}
	return result
}

func skipArchitecture(name, action string, item catalog.Item) ItemResult {
	message := fmt.Sprintf("Skipping %s of %q: requires native architecture %v", action, name, item.SupportedArchitectures)
	gorillalog.Info(message)
	return ItemResult{ItemName: name, Item: &item, Result: installer.Result{
		ItemName: name, Action: action, Outcome: installer.OutcomeSkipped,
		ErrorCode: "unsupported_architecture", Message: message,
	}}
}

// InstallResults executes each requested item and its transitive dependencies
// once, in dependency-first order. A parent is not executed when a dependency
// cannot be resolved or fails.
func InstallResults(installs []string, catalogsMap map[int]map[string]catalog.Item, urlPackages, cachePath string, checkOnly bool) []ItemResult {
	results := make([]ItemResult, 0, len(installs))
	state := make(map[string]visitState)
	completed := make(map[string]installer.Result)

	var execute func(string) installer.Result
	execute = func(itemName string) installer.Result {
		switch state[itemName] {
		case visitDone:
			return completed[itemName]
		case visitActive:
			return installer.Result{ItemName: itemName, Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "dependency_cycle", Message: "Dependency cycle detected"}
		}

		item, ok := firstItem(itemName, catalogsMap)
		if ok && !item.Compatible() {
			skip := skipArchitecture(itemName, "install", item)
			results = append(results, skip)
			completed[itemName] = skip.Result
			state[itemName] = visitDone
			return skip.Result
		}
		if !ok || item.Installer.Type == "" || item.Installer.Location == "" {
			result := installer.Result{ItemName: itemName, Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "invalid_dependency", Message: "Catalog item has no valid installer"}
			results = append(results, ItemResult{ItemName: itemName, Result: result})
			completed[itemName] = result
			state[itemName] = visitDone
			return result
		}

		state[itemName] = visitActive
		for _, dependency := range item.Dependencies {
			dependencyResult := execute(dependency)
			if dependencyResult.Restart == installer.RestartInitiated {
				return dependencyResult
			}
			if dependencyResult.Outcome == installer.OutcomeFailed || dependencyResult.Outcome == installer.OutcomeSkipped {
				result := installer.Result{ItemName: itemName, Action: "install", Outcome: installer.OutcomeFailed, ErrorCode: "dependency_failed", Message: fmt.Sprintf("Dependency %s did not complete: %s", dependency, dependencyResult.Message)}
				if dependencyResult.ErrorCode == "dependency_cycle" {
					result.ErrorCode = "dependency_cycle"
				}
				if dependencyResult.Outcome == installer.OutcomeSkipped && dependencyResult.ErrorCode == installer.CodeBlockingAppRunning {
					result.Outcome = installer.OutcomeSkipped
					result.ErrorCode = installer.CodeBlockingAppRunning
					gorillalog.Info(fmt.Sprintf("Skipping install of %q this run because dependency %q was skipped", itemName, dependency))
				}
				results = append(results, ItemResult{ItemName: itemName, Result: result})
				completed[itemName] = result
				state[itemName] = visitDone
				return result
			}
		}

		result := runItem(itemName, item, "install", urlPackages, cachePath, checkOnly)
		results = append(results, ItemResult{ItemName: itemName, Result: result, Item: &item})
		completed[itemName] = result
		state[itemName] = visitDone
		return result
	}

	for _, itemName := range installs {
		if state[itemName] == visitDone {
			continue
		}
		if execute(itemName).Restart == installer.RestartInitiated {
			break
		}
	}
	return results
}

type visitState uint8

const (
	visitNone visitState = iota
	visitActive
	visitDone
)

// UninstallResults reports every selected uninstall attempt. It deliberately
// does not infer success from the managed run as a whole.
func UninstallResults(uninstalls []string, catalogsMap map[int]map[string]catalog.Item, urlPackages, cachePath string, checkOnly bool) []ItemResult {
	return actionResults(uninstalls, "uninstall", catalogsMap, urlPackages, cachePath, checkOnly)
}

// UpdateResults reports every selected update attempt. Dependency installation
// remains the responsibility of install selections; an update does not silently
// install an otherwise unselected dependency tree.
func UpdateResults(updates []string, catalogsMap map[int]map[string]catalog.Item, urlPackages, cachePath string, checkOnly bool) []ItemResult {
	return actionResults(updates, "update", catalogsMap, urlPackages, cachePath, checkOnly)
}

func actionResults(items []string, action string, catalogsMap map[int]map[string]catalog.Item, urlPackages, cachePath string, checkOnly bool) []ItemResult {
	results := make([]ItemResult, 0, len(items))
	for _, itemName := range items {
		item, ok := firstItem(itemName, catalogsMap)
		if ok && !item.Compatible() {
			results = append(results, skipArchitecture(itemName, action, item))
			continue
		}
		if !ok || !actionableFor(item, action) {
			results = append(results, ItemResult{
				ItemName: itemName,
				Result: installer.Result{
					ItemName:  itemName,
					Action:    action,
					Outcome:   installer.OutcomeFailed,
					ErrorCode: "invalid_catalog_item",
					Message:   "Catalog item is not actionable",
				},
			})
			continue
		}
		result := runItem(itemName, item, action, urlPackages, cachePath, checkOnly)
		results = append(results, ItemResult{ItemName: itemName, Result: result, Item: &item})
		if result.Restart == installer.RestartInitiated {
			break
		}
	}
	return results
}

func actionableFor(item catalog.Item, action string) bool {
	switch action {
	case "install", "update":
		return item.Installer.Type != "" && item.Installer.Location != ""
	case "uninstall":
		return item.CanUninstall()
	default:
		return false
	}
}

// dirEmpty returns true if the directory is empty
func dirEmpty(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	// Try to get the first item in the directory
	_, err = f.Readdir(1)

	// If the we recevie an EOF error, the dir is empty
	return err == io.EOF
}

// fileOld returns true if the file is older than
// the limit defined in the variable `days`
func fileOld(info os.FileInfo) bool {
	// Age of the file
	fileAge := time.Since(info.ModTime())

	// Our limit
	days := 5

	// Convert from days
	hours := days * 24
	ageLimit := time.Duration(hours) * time.Hour

	// If the file is older than our limit, return true
	return fileAge > ageLimit
}

// This abstraction allows us to override when testing
var osRemove = os.Remove

// CleanUp checks the age of items in the cache and removes if older than 10 days
func CleanUp(cachePath string) {

	// Clean up old files
	err := filepath.Walk(cachePath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			gorillalog.Warn("Failed to access path:", path, err)
			return err
		}
		// If not a directory and older that our limit, delete
		if !info.IsDir() && fileOld(info) {
			gorillalog.Info("Cleaning old cached file:", info.Name())
			osRemove(path)
			return nil
		}
		return nil
	})
	if err != nil {
		gorillalog.Warn("error walking path:", cachePath, err)
		return
	}

	// Clean up empty directories
	err = filepath.Walk(cachePath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			gorillalog.Warn("Failed to access path:", path, err)
			return err
		}

		// If a dir and empty, delete
		if info.IsDir() && dirEmpty(path) {
			gorillalog.Info("Cleaning empty directory:", info.Name())
			osRemove(path)
			return nil

		}
		return nil
	})
	if err != nil {
		gorillalog.Warn("error walking path:", cachePath, err)
		return
	}
}
