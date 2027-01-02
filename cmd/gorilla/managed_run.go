package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/executionlock"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/process"
	"github.com/1dustindavis/gorilla/pkg/report"
	"github.com/1dustindavis/gorilla/pkg/service"
	"github.com/1dustindavis/gorilla/pkg/status"
)

var (
	adminCheckFunc                  = adminCheck
	mkdirAllFunc                    = os.MkdirAll
	managedResultWarnFunc           = gorillalog.Warn
	manifestGetFunc                 = manifest.GetWithTrace
	catalogGetFunc                  = catalog.Get
	processManifestsFunc            = process.Manifests
	processInstallResultsFunc       = process.InstallResults
	processUninstallResultsFunc     = process.UninstallResults
	processUpdateResultsFunc        = process.UpdateResults
	processCleanUpFunc              = process.CleanUp
	statusResetRegistryCacheFunc    = status.ResetRegistryCache
	acquireManagedExecutionLockFunc = executionlock.Acquire
)

func prepareManagedEnvironment(cfg config.Configuration, requireAdmin bool) error {
	if requireAdmin && !cfg.CheckOnly {
		isAdmin, err := adminCheckFunc()
		if err != nil {
			return fmt.Errorf("unable to check if running as admin: %w", err)
		}
		if !isAdmin {
			return errors.New("gorilla requires admnisistrative access. Please run as an administrator")
		}
	}

	if err := mkdirAllFunc(filepath.Clean(cfg.CachePath), 0755); err != nil {
		return fmt.Errorf("unable to create cache directory: %w", err)
	}

	return nil
}

func prepareManagedExecution(cfg config.Configuration, runReport *report.Report) (managedrun.PreparedContext, error) {
	download.SetConfig(cfg)

	gorillalog.Info("Retrieving manifest:", cfg.Manifest)
	manifests, newCatalogs, err := manifestGetFunc(cfg, &runReport.Trace)
	if err != nil {
		return managedrun.PreparedContext{}, fmt.Errorf("unable to retrieve manifest: %w", err)
	}

	if newCatalogs != nil {
		cfg.Catalogs = append(cfg.Catalogs, newCatalogs...)
	}

	gorillalog.Info("Retrieving catalog:", cfg.Catalogs)
	catalogs, err := catalogGetFunc(cfg)
	if err != nil {
		var failure *catalog.LoadError
		if errors.As(err, &failure) {
			runReport.Catalog = failure.Loaded
			runReport.FailedCatalog = failure.Name
		}
		return managedrun.PreparedContext{}, fmt.Errorf("unable to retrieve catalog: %w", err)
	}

	runReport.Catalog = slices.Clone(cfg.Catalogs)

	// Checks share fresh registry evidence until an install or uninstall attempt
	// invalidates it.
	statusResetRegistryCacheFunc()

	return managedrun.PreparedContext{
		Config:    cfg,
		Catalogs:  catalogs,
		Manifests: manifests,
	}, nil
}

func managedRun(cfg config.Configuration) (managedrun.RunResult, error) {
	if err := prepareManagedEnvironment(cfg, true); err != nil {
		return managedrun.RunResult{}, err
	}
	release, err := acquireManagedExecutionLockFunc(cfg.AppDataPath)
	if err != nil {
		return managedrun.RunResult{}, err
	}
	defer release()
	return executeManagedRun(cfg, false)
}

func managedRunUnlocked(cfg config.Configuration) (managedrun.RunResult, error) {
	if err := prepareManagedEnvironment(cfg, true); err != nil {
		return managedrun.RunResult{}, err
	}
	return executeManagedRun(cfg, true)
}

func executeManagedRun(cfg config.Configuration, serviceRun bool) (managedrun.RunResult, error) {
	if err := gorillalog.NewLog(cfg); err != nil {
		return managedrun.RunResult{}, fmt.Errorf("unable to initialize logger: %w", err)
	}
	runReport := report.Start(cfg.Manifest, []string{}, cfg.CheckOnly)
	summaryMode := cfg.RunSummary && !serviceRun && !cfg.CheckOnly
	if cfg.CheckOnly {
		defer printManagedReport(runReport)
	} else if !summaryMode {
		defer saveManagedReport(runReport, cfg.AppDataPath)
	}
	runReport.BeginHistory(cfg, serviceRun, "", "")
	result, runErr := processManagedRun(cfg, serviceRun, runReport)
	runReport.FinishHistory()
	if summaryMode {
		// Use only this invocation's results. The report on disk may be stale.
		summary := struct {
			Results          []report.ItemResult
			RunErrorCode     string
			ReportSaved      bool
			RestartInitiated bool
		}{
			Results:          runReport.Results,
			RunErrorCode:     runReport.RunErrorCode,
			ReportSaved:      saveManagedReport(runReport, cfg.AppDataPath),
			RestartInitiated: result.RestartInitiated,
		}
		if err := json.NewEncoder(os.Stdout).Encode(summary); err != nil {
			return result, errors.Join(runErr, fmt.Errorf("unable to write run summary: %w", err))
		}
		return result, runErr
	}
	return result, runErr
}

func processManagedRun(cfg config.Configuration, serviceRun bool, runReport *report.Report) (managedrun.RunResult, error) {
	ctx, err := prepareManagedExecution(cfg, runReport)
	if err != nil {
		runReport.RunErrorCode = "repository_preparation_failed"
		return managedrun.RunResult{}, err
	}
	if serviceRun {
		if err := service.ReconcileSelections(ctx); err != nil {
			runReport.RunErrorCode = "selection_reconciliation_failed"
			return managedrun.RunResult{}, fmt.Errorf("reconcile App Catalog install selections: %w", err)
		}
	}
	gorillalog.Info("Processing manifest...")
	installs, uninstalls, updates := processManifestsFunc(ctx.Manifests)
	gorillalog.Info("Processing managed installs...")
	installResults := processInstallResultsFunc(installs, ctx.Catalogs, ctx.Config.URLPackages, ctx.Config.CachePath, ctx.Config.CheckOnly)
	for i := range installResults {
		entry := &installResults[i]
		// A directly requested item can also be reached as a dependency.
		// Classify it as a catalog error in the full managed run's results.
		if entry.Result.ErrorCode == "invalid_dependency" && slices.Contains(installs, entry.ItemName) {
			entry.Result.ErrorCode = "invalid_catalog_item"
		}
	}
	runReport.Record(installResults)
	logManagedResultFailures("install", installResults)
	if restartInitiated(installResults) {
		return managedrun.RunResult{Prepared: ctx, RestartInitiated: true}, nil
	}
	gorillalog.Info("Processing managed uninstalls...")
	uninstallResults := processUninstallResultsFunc(uninstalls, ctx.Catalogs, ctx.Config.URLPackages, ctx.Config.CachePath, ctx.Config.CheckOnly)
	runReport.Record(uninstallResults)
	logManagedResultFailures("uninstall", uninstallResults)
	if restartInitiated(uninstallResults) {
		return managedrun.RunResult{Prepared: ctx, RestartInitiated: true}, nil
	}
	gorillalog.Info("Processing managed updates...")
	updateResults := processUpdateResultsFunc(updates, ctx.Catalogs, ctx.Config.URLPackages, ctx.Config.CachePath, ctx.Config.CheckOnly)
	runReport.Record(updateResults)
	logManagedResultFailures("update", updateResults)
	if restartInitiated(updateResults) {
		return managedrun.RunResult{Prepared: ctx, RestartInitiated: true}, nil
	}
	gorillalog.Info("Cleaning up the cache...")
	processCleanUpFunc(ctx.Config.CachePath)
	gorillalog.Info("Done!")
	return managedrun.RunResult{Prepared: ctx}, nil
}

// managedItemRun executes one accepted App Catalog mutation. Its work set is
// limited to the requested item and work causally required by that item, such as
// install dependencies. It must never perform unrelated managed convergence.
func managedItemRun(cfg config.Configuration, requestedItem, requestedAction string) (managedrun.ItemRunResult, error) {
	if requestedAction != "InstallItem" && requestedAction != "RemoveItem" {
		return managedrun.ItemRunResult{}, fmt.Errorf("unsupported targeted managed item action %q", requestedAction)
	}
	if err := prepareManagedEnvironment(cfg, true); err != nil {
		return managedrun.ItemRunResult{}, err
	}
	release, err := acquireManagedExecutionLockFunc(cfg.AppDataPath)
	if err != nil {
		return managedrun.ItemRunResult{}, err
	}
	defer release()
	return executeManagedItemRun(cfg, requestedItem, requestedAction)
}

func managedItemRunUnlocked(cfg config.Configuration, requestedItem, requestedAction string) (managedrun.ItemRunResult, error) {
	if requestedAction != "InstallItem" && requestedAction != "RemoveItem" {
		return managedrun.ItemRunResult{}, fmt.Errorf("unsupported targeted managed item action %q", requestedAction)
	}
	if err := prepareManagedEnvironment(cfg, true); err != nil {
		return managedrun.ItemRunResult{}, err
	}
	cfg.ServiceMode = true
	return executeManagedItemRun(cfg, requestedItem, requestedAction)
}

func executeManagedItemRun(cfg config.Configuration, requestedItem, requestedAction string) (managedrun.ItemRunResult, error) {
	if err := gorillalog.NewLog(cfg); err != nil {
		return managedrun.ItemRunResult{}, fmt.Errorf("unable to initialize logger: %w", err)
	}
	runReport := report.Start(cfg.Manifest, []string{}, cfg.CheckOnly)
	if !cfg.CheckOnly {
		defer saveManagedReport(runReport, cfg.AppDataPath)
	}
	runReport.BeginHistory(cfg, cfg.ServiceMode, requestedItem, requestedAction)
	result, err := processManagedItemRun(cfg, requestedItem, requestedAction, runReport)
	runReport.FinishHistory()
	return result, err
}

func processManagedItemRun(cfg config.Configuration, requestedItem, requestedAction string, runReport *report.Report) (managedrun.ItemRunResult, error) {
	ctx, err := prepareManagedExecution(cfg, runReport)
	if err != nil {
		runReport.RunErrorCode = "repository_preparation_failed"
		return managedrun.ItemRunResult{}, err
	}
	var results []process.ItemResult
	defer func() {
		// Save the report promptly if Windows Installer started shutdown.
		if restartInitiated(results) {
			return
		}
		gorillalog.Info("Cleaning up the cache...")
		processCleanUpFunc(ctx.Config.CachePath)
		gorillalog.Info("Done!")
	}()

	if item, _, found := process.ResolveItem(requestedItem, ctx.Catalogs); found && !item.Compatible() {
		runReport.RunErrorCode = "unsupported_architecture"
		return managedrun.ItemRunResult{}, managedrun.ErrIneligible
	}
	switch requestedAction {
	case "InstallItem":
		if !manifest.Eligible(ctx.Manifests, requestedItem, false) {
			runReport.RunErrorCode = "not_optional"
			return managedrun.ItemRunResult{}, managedrun.ErrIneligible
		}
		gorillalog.Info("Processing targeted managed install:", requestedItem)
		results = processInstallResultsFunc([]string{requestedItem}, ctx.Catalogs, ctx.Config.URLPackages, ctx.Config.CachePath, ctx.Config.CheckOnly)
		runReport.Record(results)
		logManagedResultFailures("install", results)
		if result, ok := findManagedItemResult(results, requestedItem); ok {
			return managedrun.ItemRunResult{ExecutionPrepared: ctx, Execution: result}, nil
		}
		if restartInitiated(results) {
			return managedrun.ItemRunResult{}, managedrun.ErrDependencyRestart
		}
		runReport.RunErrorCode = "targeted_result_missing"
		return managedrun.ItemRunResult{}, fmt.Errorf("targeted InstallItem returned no result for %q", requestedItem)
	case "RemoveItem":
		if !manifest.Eligible(ctx.Manifests, requestedItem, true) || service.RequiredDependency(ctx, requestedItem) {
			runReport.RunErrorCode = "not_optional"
			return managedrun.ItemRunResult{}, managedrun.ErrIneligible
		}
		gorillalog.Info("Processing targeted managed uninstall:", requestedItem)
		results = processUninstallResultsFunc([]string{requestedItem}, ctx.Catalogs, ctx.Config.URLPackages, ctx.Config.CachePath, ctx.Config.CheckOnly)
		runReport.Record(results)
		logManagedResultFailures("uninstall", results)
		if result, ok := findManagedItemResult(results, requestedItem); ok {
			return managedrun.ItemRunResult{ExecutionPrepared: ctx, Execution: result}, nil
		}
		runReport.RunErrorCode = "targeted_result_missing"
		return managedrun.ItemRunResult{}, fmt.Errorf("targeted RemoveItem returned no result for %q", requestedItem)
	}
	return managedrun.ItemRunResult{}, fmt.Errorf("unsupported targeted managed item action %q", requestedAction)
}

func printManagedReport(runReport *report.Report) {
	if err := runReport.Print(os.Stdout); err != nil {
		gorillalog.Warn("Unable to print Gorilla report:", err)
	}
}

func saveManagedReport(runReport *report.Report, appDataPath string) bool {
	gorillalog.Info("Saving GorillaReport.json...")
	if err := runReport.Save(appDataPath); err != nil {
		gorillalog.Warn("Unable to save Gorilla report:", err)
		return false
	}
	return true
}

// logManagedResultFailures makes result-aware failures observable in ordinary
// CLI and scheduled convergence, not only to App Catalog callers retaining one
// requested result. This is especially important for synthetic process failures
// such as dependency_failed, dependency_cycle, and invalid_catalog_item that do
// not necessarily reach the installer/report path.
func logManagedResultFailures(phase string, results []process.ItemResult) {
	for _, itemResult := range results {
		result := itemResult.Result
		if result.Outcome != installer.OutcomeFailed {
			continue
		}
		fields := []interface{}{"Managed", phase, "failed:", itemResult.ItemName}
		if result.ErrorCode != "" {
			fields = append(fields, "code=", result.ErrorCode)
		}
		if result.Message != "" {
			fields = append(fields, "message=", result.Message)
		}
		managedResultWarnFunc(fields...)
	}
}

// Processing stops at the item that initiated shutdown.
func restartInitiated(results []process.ItemResult) bool {
	return len(results) > 0 && results[len(results)-1].Result.Restart == installer.RestartInitiated
}

func findManagedItemResult(results []process.ItemResult, itemName string) (installer.Result, bool) {
	for i := len(results) - 1; i >= 0; i-- {
		if results[i].ItemName == itemName {
			return results[i].Result, true
		}
	}
	return installer.Result{}, false
}
