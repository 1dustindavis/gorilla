package admin

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

var (
	cleanupBuildCatalogs = buildCatalogs
	cleanupLstat         = os.Lstat
	cleanupMkdirAll      = os.MkdirAll
	cleanupMkdirTemp     = os.MkdirTemp
	cleanupReadDir       = os.ReadDir
	cleanupRemove        = os.Remove
	cleanupRemoveAll     = os.RemoveAll
	cleanupRename        = os.Rename
)

// CleanupResult summarizes one applied repository cleanup.
type CleanupResult struct {
	PackageInfoRemoved int
	AssetsRemoved      int
	DirectoriesRemoved int
	CatalogsGenerated  int
}

type cleanupCandidateKind int

const (
	cleanupPackageInfo cleanupCandidateKind = iota
	cleanupAsset
)

type cleanupCandidate struct {
	Relative string
	FullPath string
	Kind     cleanupCandidateKind
}

type stagedCleanupCandidate struct {
	cleanupCandidate
	StagedPath string
}

// ApplyCleanup validates and applies a plan after confirming that current
// repository contents still yield the reviewed plan.
func ApplyCleanup(plan CleanupPlan) (result CleanupResult, err error) {
	if plan.RepoPath == "" {
		return CleanupResult{}, fmt.Errorf("cleanup plan repository path is required")
	}
	repoPath, err := filepath.Abs(plan.RepoPath)
	if err != nil {
		return CleanupResult{}, fmt.Errorf("resolve repository path: %w", err)
	}
	plan.RepoPath = repoPath
	if err := validateCleanupRoot(repoPath); err != nil {
		return CleanupResult{}, err
	}
	unlock, err := lockRepository(repoPath)
	if err != nil {
		return CleanupResult{}, err
	}
	defer func() {
		if unlockErr := unlock(); unlockErr != nil {
			if err == nil && result.PackageInfoRemoved+result.AssetsRemoved > 0 {
				unlockErr = fmt.Errorf("cleanup was applied: %w", unlockErr)
			}
			err = errors.Join(err, unlockErr)
		}
	}()
	if err := checkRepositoryAdminState(repoPath, true); err != nil {
		return CleanupResult{}, err
	}

	candidates, err := validateCleanupPlan(plan)
	if err != nil {
		return CleanupResult{}, err
	}
	currentPlan, err := planCleanup(repoPath, CleanupOptions{Keep: plan.Keep})
	if err != nil {
		return CleanupResult{}, fmt.Errorf("revalidate cleanup plan: %w", err)
	}
	if !reflect.DeepEqual(plan, currentPlan) {
		return CleanupResult{}, fmt.Errorf("cleanup plan no longer matches repository %s; review a fresh cleanup preview", repoPath)
	}
	if len(candidates) == 0 {
		return CleanupResult{}, nil
	}

	stagingPath, err := cleanupMkdirTemp(repoPath, cleanupStagePrefix+"*")
	if err != nil {
		return CleanupResult{}, fmt.Errorf("create cleanup staging directory: %w", err)
	}

	moved := make([]stagedCleanupCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		stagedPath := filepath.Join(stagingPath, filepath.FromSlash(candidate.Relative))
		if err := cleanupMkdirAll(filepath.Dir(stagedPath), 0755); err != nil {
			return CleanupResult{}, rollbackCleanup(
				moved,
				stagingPath,
				fmt.Errorf("create staging parent for %s: %w", candidate.Relative, err),
			)
		}
		if err := cleanupRename(candidate.FullPath, stagedPath); err != nil {
			return CleanupResult{}, rollbackCleanup(
				moved,
				stagingPath,
				fmt.Errorf("stage cleanup candidate %s: %w", candidate.Relative, err),
			)
		}
		moved = append(moved, stagedCleanupCandidate{cleanupCandidate: candidate, StagedPath: stagedPath})
	}

	buildResult, buildErr := cleanupBuildCatalogs(plan.RepoPath)
	if buildErr != nil && !catalogBuildWasCommitted(buildErr) {
		return CleanupResult{}, rollbackCleanup(moved, stagingPath, fmt.Errorf("rebuild catalogs: %w", buildErr))
	}

	result = cleanupResultForCandidates(candidates)
	result.CatalogsGenerated = buildResult.Catalogs

	if err := cleanupRemoveAll(stagingPath); err != nil {
		if buildErr != nil {
			return result, fmt.Errorf(
				"cleanup and catalog replacement were applied, but catalog finalization failed (%v) and staged content could not be removed at %s: %w",
				buildErr,
				stagingPath,
				err,
			)
		}
		return result, fmt.Errorf("cleanup was applied, but staged content could not be removed at %s: %w", stagingPath, err)
	}

	directoriesRemoved, dirErr := removeEmptyManagedDirectories(plan.RepoPath, candidates)
	result.DirectoriesRemoved = directoriesRemoved
	if buildErr != nil {
		if dirErr != nil {
			return result, fmt.Errorf("cleanup was applied, but catalog finalization failed: %v; remove empty managed directories: %w", buildErr, dirErr)
		}
		return result, fmt.Errorf("cleanup was applied, but catalog finalization failed: %w", buildErr)
	}
	if dirErr != nil {
		return result, fmt.Errorf("cleanup was applied, but remove empty managed directories failed: %w", dirErr)
	}

	return result, nil
}

func cleanupResultForCandidates(candidates []cleanupCandidate) CleanupResult {
	var result CleanupResult
	for _, candidate := range candidates {
		switch candidate.Kind {
		case cleanupPackageInfo:
			result.PackageInfoRemoved++
		case cleanupAsset:
			result.AssetsRemoved++
		}
	}
	return result
}

func validateCleanupRoot(repoPath string) error {
	repoInfo, err := cleanupLstat(repoPath)
	if err != nil {
		return fmt.Errorf("inspect repository root %s: %w", repoPath, err)
	}
	if repoInfo.Mode()&os.ModeSymlink != 0 || !repoInfo.IsDir() {
		return fmt.Errorf("repository root %s must be a real directory", repoPath)
	}
	return nil
}

func validateCleanupPlan(plan CleanupPlan) ([]cleanupCandidate, error) {
	repoPath := plan.RepoPath

	var raw []struct {
		path string
		kind cleanupCandidateKind
	}
	for _, item := range plan.Items {
		for _, version := range item.Versions {
			switch version.Disposition {
			case VersionSuperseded, VersionAbandoned:
				raw = append(raw, struct {
					path string
					kind cleanupCandidateKind
				}{path: version.PackageInfo, kind: cleanupPackageInfo})
			}
		}
	}
	for _, assetPath := range plan.AbandonedFiles {
		raw = append(raw, struct {
			path string
			kind cleanupCandidateKind
		}{path: assetPath, kind: cleanupAsset})
	}

	seen := make(map[string]cleanupCandidateKind, len(raw))
	candidates := make([]cleanupCandidate, 0, len(raw))
	for _, candidate := range raw {
		normalized, err := normalizeCleanupCandidate(candidate.path, candidate.kind)
		if err != nil {
			return nil, err
		}
		if previousKind, ok := seen[normalized]; ok {
			if previousKind == candidate.kind {
				return nil, fmt.Errorf("duplicate cleanup candidate %s", normalized)
			}
			return nil, fmt.Errorf("conflicting cleanup candidate %s", normalized)
		}
		seen[normalized] = candidate.kind

		fullPath := filepath.Join(repoPath, filepath.FromSlash(normalized))
		relative, err := filepath.Rel(repoPath, fullPath)
		if err != nil {
			return nil, fmt.Errorf("resolve cleanup candidate %s: %w", normalized, err)
		}
		if filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return nil, fmt.Errorf("cleanup candidate %s resolves outside repository root", normalized)
		}
		if err := validateCleanupCandidateFilesystem(repoPath, normalized, fullPath); err != nil {
			return nil, err
		}

		candidates = append(candidates, cleanupCandidate{Relative: normalized, FullPath: fullPath, Kind: candidate.kind})
	}

	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Relative < candidates[j].Relative })
	return candidates, nil
}

func normalizeCleanupCandidate(value string, kind cleanupCandidateKind) (string, error) {
	if value == "" || strings.ContainsRune(value, '\x00') {
		return "", fmt.Errorf("unsafe cleanup candidate %q", value)
	}
	if strings.Contains(value, "\\") {
		return "", fmt.Errorf("unsafe cleanup candidate %q: backslashes are not accepted in plan paths", value)
	}
	if strings.HasPrefix(value, "/") || strings.Contains(value, ":") || filepath.IsAbs(value) || filepath.VolumeName(value) != "" {
		return "", fmt.Errorf("unsafe cleanup candidate %q: must be repository-relative", value)
	}
	for _, component := range strings.Split(value, "/") {
		if component == ".." {
			return "", fmt.Errorf("unsafe cleanup candidate %q: path traversal is not allowed", value)
		}
	}
	if cleaned := path.Clean(value); cleaned != value || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", fmt.Errorf("unsafe cleanup candidate %q: path must already be normalized", value)
	}

	root := strings.SplitN(value, "/", 2)[0]
	switch kind {
	case cleanupPackageInfo:
		if root != "packages-info" || value == "packages-info" {
			return "", fmt.Errorf("unsafe package-info cleanup candidate %q: must be beneath packages-info/", value)
		}
	case cleanupAsset:
		if (root != "packages" && root != "icons") || value == root {
			return "", fmt.Errorf("unsafe asset cleanup candidate %q: must be beneath packages/ or icons/", value)
		}
	default:
		return "", fmt.Errorf("unknown cleanup candidate kind for %q", value)
	}
	return value, nil
}

func validateCleanupCandidateFilesystem(repoPath, relative, fullPath string) error {
	parts := strings.Split(relative, "/")
	current := repoPath
	for i, part := range parts {
		current = filepath.Join(current, filepath.FromSlash(part))
		info, err := cleanupLstat(current)
		if err != nil {
			return fmt.Errorf("inspect cleanup candidate %s: %w", relative, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cleanup candidate %s contains a symlink at %s", relative, displayRepositoryPath(repoPath, current))
		}
		if i < len(parts)-1 && !info.IsDir() {
			return fmt.Errorf("cleanup candidate %s has non-directory parent %s", relative, displayRepositoryPath(repoPath, current))
		}
	}
	info, err := cleanupLstat(fullPath)
	if err != nil {
		return fmt.Errorf("inspect cleanup candidate %s: %w", relative, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("cleanup candidate %s is not a regular file", relative)
	}
	return nil
}

func rollbackCleanup(moved []stagedCleanupCandidate, stagingPath string, originalErr error) error {
	var rollbackErrs []error
	for i := len(moved) - 1; i >= 0; i-- {
		candidate := moved[i]
		if _, err := cleanupLstat(candidate.FullPath); err == nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("restore %s: destination already exists", candidate.Relative))
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("inspect restore destination %s: %w", candidate.Relative, err))
			continue
		}
		if err := cleanupMkdirAll(filepath.Dir(candidate.FullPath), 0755); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("recreate parent for %s: %w", candidate.Relative, err))
			continue
		}
		if err := cleanupRename(candidate.StagedPath, candidate.FullPath); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("restore %s: %w", candidate.Relative, err))
		}
	}
	if len(rollbackErrs) == 0 {
		if err := cleanupRemoveAll(stagingPath); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("remove staging directory %s: %w", stagingPath, err))
		}
	}
	if len(rollbackErrs) == 0 {
		return originalErr
	}
	return fmt.Errorf("%w; rollback failed for staging directory %s: %v", originalErr, stagingPath, errors.Join(rollbackErrs...))
}

func removeEmptyManagedDirectories(repoPath string, candidates []cleanupCandidate) (int, error) {
	directorySet := make(map[string]struct{})
	for _, candidate := range candidates {
		parts := strings.Split(candidate.Relative, "/")
		if len(parts) < 2 {
			continue
		}
		rootName := parts[0]
		for relativeDir := path.Dir(candidate.Relative); relativeDir != "." && relativeDir != rootName; relativeDir = path.Dir(relativeDir) {
			directorySet[filepath.Join(repoPath, filepath.FromSlash(relativeDir))] = struct{}{}
		}
	}

	directories := make([]string, 0, len(directorySet))
	for dirPath := range directorySet {
		directories = append(directories, dirPath)
	}
	sort.Slice(directories, func(i, j int) bool {
		leftDepth := strings.Count(filepath.Clean(directories[i]), string(os.PathSeparator))
		rightDepth := strings.Count(filepath.Clean(directories[j]), string(os.PathSeparator))
		if leftDepth != rightDepth {
			return leftDepth > rightDepth
		}
		return directories[i] > directories[j]
	})

	removed := 0
	for _, dirPath := range directories {
		info, err := cleanupLstat(dirPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, fmt.Errorf("inspect managed directory %s: %w", displayRepositoryPath(repoPath, dirPath), err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return removed, fmt.Errorf("managed directory %s is not a real directory", displayRepositoryPath(repoPath, dirPath))
		}
		entries, err := cleanupReadDir(dirPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, fmt.Errorf("inspect managed directory %s: %w", displayRepositoryPath(repoPath, dirPath), err)
		}
		if len(entries) != 0 {
			continue
		}
		if err := cleanupRemove(dirPath); err != nil {
			return removed, fmt.Errorf("remove empty managed directory %s: %w", displayRepositoryPath(repoPath, dirPath), err)
		}
		removed++
	}
	return removed, nil
}
