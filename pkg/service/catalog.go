package service

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/1dustindavis/gorilla/pkg/appcatalog"
	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/catalogasset"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/process"
	"github.com/1dustindavis/gorilla/pkg/status"
)

const maxConcurrentIconResolutions = 4

var (
	catalogGet    = catalog.Get
	statusObserve = status.ObserveWithPackages
	iconResolve   = catalogasset.ResolveIcon
)

type optionalItemDetails struct {
	Contract           appcatalog.Item
	InstallerType      string
	InstallerPackageID string
	InstallerLocation  string
	iconSource         string
}

type optionalCatalogProjectionInput struct {
	Prepared          managedrun.PreparedContext
	CatalogDetailCode string
}

type resolvedCatalogItem struct {
	item    catalog.Item
	catalog string
	found   bool
}

func resolveCatalogItem(name string, catalogs map[int]map[string]catalog.Item, catalogNames []string) resolvedCatalogItem {
	item, key, found := process.ResolveItem(name, catalogs)
	if !found {
		return resolvedCatalogItem{}
	}
	catalogName := ""
	if key > 0 && key <= len(catalogNames) {
		catalogName = catalogNames[key-1]
	}
	return resolvedCatalogItem{item: item, catalog: catalogName, found: true}
}

func getOptionalItemDetails(cfg config.Configuration) ([]optionalItemDetails, error) {
	input, err := prepareOptionalCatalogProjection(cfg)
	if err != nil {
		return nil, err
	}
	return getOptionalItemDetailsFromPrepared(input)
}

func prepareOptionalCatalogProjection(cfg config.Configuration) (optionalCatalogProjectionInput, error) {
	// Repository access is service-owned; configure the shared downloader with
	// this service request configuration so auth, TLS and file:// behavior match
	// all other Gorilla repository retrieval.
	download.SetConfig(cfg)

	manifests, extraCatalogs, err := manifestGet(cfg)
	if err != nil {
		return optionalCatalogProjectionInput{}, fmt.Errorf("retrieve manifests: %w", err)
	}
	for _, name := range extraCatalogs {
		if !slices.Contains(cfg.Catalogs, name) {
			cfg.Catalogs = append(cfg.Catalogs, name)
		}
	}
	catalogs, err := catalogGet(cfg)
	catalogDetailCode := "catalog_item_missing_or_invalid"
	if err != nil {
		// Optional assignments are still useful when catalog retrieval fails.
		// Return honest unavailable entries instead of failing the whole list or
		// inventing absence. Mutations will be denied by their actions.
		catalogs = map[int]map[string]catalog.Item{}
		catalogDetailCode = "catalog_load_failed"
	}
	return optionalCatalogProjectionInput{
		Prepared: managedrun.PreparedContext{
			Config:    cfg,
			Manifests: manifests,
			Catalogs:  catalogs,
		},
		CatalogDetailCode: catalogDetailCode,
	}, nil
}

func getOptionalItemDetailsFromManagedContext(prepared managedrun.PreparedContext) ([]optionalItemDetails, error) {
	return getOptionalItemDetailsFromPrepared(optionalCatalogProjectionInput{
		Prepared:          prepared,
		CatalogDetailCode: "catalog_item_missing_or_invalid",
	})
}

func getOptionalItemDetailsFromPrepared(input optionalCatalogProjectionInput) ([]optionalItemDetails, error) {
	cfg := input.Prepared.Config
	manifests := input.Prepared.Manifests
	catalogs := input.Prepared.Catalogs
	catalogDetailCode := input.CatalogDetailCode
	if catalogDetailCode == "" {
		catalogDetailCode = "catalog_item_missing_or_invalid"
	}

	selection, err := loadServiceLocalManifest(cfg)
	if err != nil {
		return nil, err
	}
	// Managed execution resets this cache before mutation. Projection must reset
	// it again because installers/uninstallers may have changed registry state.
	status.ResetRegistryCache()

	optional := map[string]bool{}
	for _, entry := range manifests {
		for _, name := range entry.OptionalInstalls {
			if strings.TrimSpace(name) != "" {
				optional[name] = true
			}
		}
	}
	requiredInstalls, requiredUninstalls := administratorRequirements(cfg, manifests, selection)
	selection, err = reconcileServiceSelection(cfg, selection, requiredUninstalls, manifests)
	if err != nil {
		return nil, err
	}

	dependencies := requiredDependencies(requiredInstalls, selection, catalogs, cfg.Catalogs)

	names := make([]string, 0, len(optional))
	for name := range optional {
		names = append(names, name)
	}
	slices.Sort(names)
	details := make([]optionalItemDetails, 0, len(names))
	for _, name := range names {
		policy := appcatalog.Policy{
			Optional:           true,
			RequiredInstall:    requiredInstalls[name] > 0,
			RequiredUninstall:  requiredUninstalls[name] > 0,
			RequiredDependency: dependencies[name],
			Selection:          appcatalog.NoSelection,
		}
		if slices.Contains(selection.Installs, name) {
			policy.Selection = appcatalog.KeepInstalled
		}
		resolved := resolveCatalogItem(name, catalogs, cfg.Catalogs)
		if !resolved.found {
			observation := appcatalog.Observation{
				State:              appcatalog.Unknown,
				DetailCode:         catalogDetailCode,
				InstallRequirement: appcatalog.RequirementUnknown,
			}
			contract := appcatalog.Item{ItemName: name, DisplayName: name, Observation: observation, Policy: policy}
			contract.Actions = appcatalog.DecideActions(observation.State, policy, appcatalog.Capabilities{}, false)
			details = append(details, optionalItemDetails{Contract: contract})
			continue
		}

		observed, observeErr := statusObserve(resolved.item, "install", cfg.CachePath, cfg.URLPackages)
		state := appcatalog.ObservedState(observed.State)
		detailCode := observed.DetailCode
		if observeErr != nil {
			state, detailCode = appcatalog.DetectionFailed, "check_failed"
		}
		checked := observed.CheckedAtUTC
		observation := appcatalog.Observation{
			State:              state,
			InstalledVersion:   observed.InstalledVersion,
			CheckedAtUTC:       &checked,
			DetailCode:         detailCode,
			InstallRequirement: installRequirement(resolved.item, observed, observeErr),
		}
		canInstall := resolved.item.Installer.Type != "" && resolved.item.Installer.Location != "" &&
			dependenciesFeasible(name, catalogs, requiredUninstalls)
		canRemove := (resolved.item.Uninstaller.Type != "" && resolved.item.Uninstaller.Location != "") ||
			resolved.item.Uninstaller.Type == "msix" || resolved.item.Installer.Type == "msix"
		targetVersion := resolved.item.Version
		var target *string
		if targetVersion != "" {
			target = &targetVersion
		}
		displayName := resolved.item.DisplayName
		if displayName == "" {
			displayName = name
		}
		contract := appcatalog.Item{
			ItemName: name, DisplayName: displayName, Description: resolved.item.Description, Catalog: resolved.catalog,
			TargetVersion: target, Observation: observation, Policy: policy,
		}
		contract.Actions = appcatalog.DecideActionsWithRequirement(
			state,
			observation.InstallRequirement,
			policy,
			appcatalog.Capabilities{CanInstall: canInstall, CanRemove: canRemove},
			false,
		)
		details = append(details, optionalItemDetails{
			Contract: contract, InstallerType: resolved.item.Installer.Type,
			InstallerPackageID: resolved.item.Installer.PackageID,
			InstallerLocation:  resolved.item.Installer.Location,
			iconSource:         resolved.item.Icon,
		})
	}
	resolveOptionalIcons(cfg, details)
	return details, nil
}

func resolveOptionalIcons(cfg config.Configuration, details []optionalItemDetails) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	workers := maxConcurrentIconResolutions
	if len(details) < workers {
		workers = len(details)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				details[index].Contract.IconPath = resolveOptionalIcon(cfg, strings.TrimSpace(details[index].iconSource))
			}
		}()
	}
	for index := range details {
		if strings.TrimSpace(details[index].iconSource) != "" {
			jobs <- index
		}
	}
	close(jobs)
	wg.Wait()
}

// Recover per asset so one failed resolver cannot terminate a worker or leave
// the producer blocked sending remaining jobs.
func resolveOptionalIcon(cfg config.Configuration, source string) (iconPath string) {
	defer func() {
		if recover() != nil {
			logServicePanic("App Catalog icon resolution")
		}
	}()
	resolved, err := iconResolve(cfg.URL, cfg.CachePath, source)
	if err != nil {
		// Resolver errors may include an authenticated repository URL.
		gorillalog.Debug("Unable to resolve App Catalog icon:", source)
		return ""
	}
	return resolved
}

func administratorRequirements(cfg config.Configuration, manifests []manifest.Item, selection manifest.Item) (map[string]int, map[string]int) {
	requiredInstalls := map[string]int{}
	requiredUninstalls := map[string]int{}
	identifiedSelection := false
	for _, entry := range manifests {
		if entry.IsServiceSelection() {
			identifiedSelection = true
			continue
		}
		for _, name := range entry.Installs {
			requiredInstalls[name]++
		}
		for _, name := range entry.Uninstalls {
			requiredUninstalls[name]++
		}
	}
	// manifest.Get includes the service-owned manifest. Remove exactly its own
	// contribution so an administrator entry for the same item still wins.
	serviceManifestIncluded := false
	servicePath := filepath.Clean(serviceLocalManifestPath(cfg))
	for _, localPath := range cfg.LocalManifests {
		if filepath.Clean(localPath) == servicePath {
			serviceManifestIncluded = true
			break
		}
	}
	if serviceManifestIncluded && !identifiedSelection {
		for _, name := range selection.Installs {
			requiredInstalls[name]--
		}
		for _, name := range selection.Uninstalls {
			requiredUninstalls[name]--
		}
	}
	return requiredInstalls, requiredUninstalls
}

// RequiredDependency uses the same graph as App Catalog admission. Prepared
// manifests already include eligible service selections as install roots.
func RequiredDependency(ctx managedrun.PreparedContext, name string) bool {
	roots := map[string]int{}
	for _, m := range ctx.Manifests {
		for _, root := range m.Installs {
			roots[root]++
		}
	}
	return requiredDependencies(roots, manifest.Item{}, ctx.Catalogs, ctx.Config.Catalogs)[name]
}

func requiredDependencies(requiredInstalls map[string]int, selection manifest.Item, catalogs map[int]map[string]catalog.Item, catalogNames []string) map[string]bool {
	dependencyRoots := map[string]bool{}
	for name, count := range requiredInstalls {
		dependencyRoots[name] = count > 0
	}
	for _, name := range selection.Installs {
		dependencyRoots[name] = true
	}
	dependencies := map[string]bool{}
	var visit func(string, string, map[string]bool)
	visit = func(name, root string, visiting map[string]bool) {
		if visiting[name] {
			return
		}
		visiting[name] = true
		resolved := resolveCatalogItem(name, catalogs, catalogNames)
		if resolved.found {
			for _, dependency := range resolved.item.Dependencies {
				if dependency != root {
					dependencies[dependency] = true
				}
				visit(dependency, root, visiting)
			}
		}
		delete(visiting, name)
	}
	for name, active := range dependencyRoots {
		if active {
			visit(name, name, map[string]bool{})
		}
	}
	return dependencies
}

func dependenciesFeasible(root string, catalogs map[int]map[string]catalog.Item, requiredUninstalls map[string]int) bool {
	const (
		visiting = iota + 1
		visited
	)
	states := map[string]int{}
	var visit func(string, bool) bool
	visit = func(name string, dependency bool) bool {
		if states[name] == visiting {
			return false
		}
		if states[name] == visited {
			return true
		}
		if dependency && requiredUninstalls[name] > 0 {
			return false
		}
		item, _, found := process.ResolveItem(name, catalogs)
		if !found || (dependency && (item.Installer.Type == "" || item.Installer.Location == "")) {
			return false
		}
		states[name] = visiting
		for _, child := range item.Dependencies {
			if !visit(child, true) {
				return false
			}
		}
		states[name] = visited
		return true
	}
	return visit(root, false)
}

func installRequirement(item catalog.Item, observed status.Observation, observeErr error) appcatalog.RequirementState {
	if observeErr != nil || observed.State == status.DetectionFailed {
		return appcatalog.RequirementUnknown
	}
	// Check selection remains script, file, registry, then AppX. A script result
	// can establish requirement satisfaction even though it cannot prove presence.
	if item.Check.HasScript() {
		if observed.ActionNeeded {
			return appcatalog.RequirementNotSatisfied
		}
		return appcatalog.RequirementSatisfied
	}
	if observed.State == status.Unknown {
		return appcatalog.RequirementUnknown
	}
	if observed.ActionNeeded {
		return appcatalog.RequirementNotSatisfied
	}
	return appcatalog.RequirementSatisfied
}

func findOptionalItem(details []optionalItemDetails, name string) (optionalItemDetails, bool) {
	for _, item := range details {
		if item.Contract.ItemName == name {
			return item, true
		}
	}
	return optionalItemDetails{}, false
}
