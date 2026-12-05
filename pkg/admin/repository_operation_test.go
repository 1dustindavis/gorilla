package admin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInterruptedCatalogPublicationPreservesPreviousCatalog(t *testing.T) {
	const repoVariable = "GORILLA_TEST_INTERRUPTED_CATALOG_REPO"
	if repo := os.Getenv(repoVariable); repo != "" {
		adminRename = func(source, destination string) error {
			if err := os.Rename(source, destination); err != nil {
				return err
			}
			if source == filepath.Join(repo, "catalogs") {
				os.Exit(42)
			}
			return nil
		}
		if _, err := BuildCatalogs(repo); err != nil {
			t.Fatal(err)
		}
		t.Fatal("catalog publication did not reach interruption point")
	}

	repo := t.TempDir()
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 2.0\n")
	child := exec.Command(os.Args[0], "-test.run=^TestInterruptedCatalogPublicationPreservesPreviousCatalog$")
	child.Env = append(os.Environ(), repoVariable+"="+repo)
	output, err := child.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("child process did not stop at the interruption point: %v, output: %s", err, output)
	}
	assertPathMissing(t, filepath.Join(repo, "catalogs"))
	assertPathExists(t, filepath.Join(repo, repositoryAdminLock))
	if _, err := BuildCatalogs(repo); err == nil || !strings.Contains(err.Error(), repositoryAdminLock) {
		t.Fatalf("BuildCatalogs() after interruption error = %v, want lock rejection", err)
	}

	backups, err := filepath.Glob(filepath.Join(repo, catalogBuildPrefix+"*-previous"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("catalog backup paths = %v, err = %v", backups, err)
	}
	if err := os.Rename(backups[0], filepath.Join(repo, "catalogs")); err != nil {
		t.Fatal(err)
	}
	if got := readCatalog(t, repo, "base")["App"].Version; got != "1.0" {
		t.Fatalf("restored catalog contains version %q, want prior published version", got)
	}
}

func TestBuildAndCleanupPreserveInterruptedRepositoryState(t *testing.T) {
	for _, leftover := range []string{
		repositoryAdminLock,
		catalogBuildPrefix + "abandoned",
		catalogBuildPrefix + "abandoned-previous",
		cleanupStagePrefix + "abandoned",
	} {
		t.Run(leftover, func(t *testing.T) {
			repo := t.TempDir()
			writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
			writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
			candidate := writeRepositoryAsset(t, repo, "packages/orphan.bin", "orphan")
			plan, err := PlanCleanup(repo, CleanupOptions{})
			if err != nil {
				t.Fatal(err)
			}

			leftoverPath := filepath.Join(repo, leftover)
			if err := os.Mkdir(leftoverPath, 0755); err != nil {
				t.Fatal(err)
			}
			if _, err := BuildCatalogs(repo); err == nil || !strings.Contains(err.Error(), leftover) {
				t.Fatalf("BuildCatalogs() error = %v, want diagnostic naming %s", err, leftover)
			}
			if _, err := PlanCleanup(repo, CleanupOptions{}); err == nil || !strings.Contains(err.Error(), leftover) {
				t.Fatalf("PlanCleanup() error = %v, want diagnostic naming %s", err, leftover)
			}
			if _, err := ApplyCleanup(plan); err == nil || !strings.Contains(err.Error(), leftover) {
				t.Fatalf("ApplyCleanup() error = %v, want diagnostic naming %s", err, leftover)
			}
			assertPathExists(t, leftoverPath)
			assertPathExists(t, candidate)
			assertPathMissing(t, filepath.Join(repo, "catalogs"))
			if leftover != repositoryAdminLock {
				assertPathMissing(t, filepath.Join(repo, repositoryAdminLock))
			}
		})
	}
}

func TestAdminReportsCommittedResultWhenLockCannotBeRemoved(t *testing.T) {
	for _, action := range []string{"build", "cleanup"} {
		t.Run(action, func(t *testing.T) {
			repo := t.TempDir()
			writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
			writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
			orphan := writeRepositoryAsset(t, repo, "packages/orphan.bin", "orphan")
			unexpected := filepath.Join(repo, repositoryAdminLock, "unexpected")
			writeFile := adminWriteFile
			t.Cleanup(func() { adminWriteFile = writeFile })
			adminWriteFile = func(path string, data []byte, mode os.FileMode) error {
				if err := writeFile(unexpected, []byte("preserve"), 0600); err != nil {
					return err
				}
				return writeFile(path, data, mode)
			}
			if action == "build" {
				result, err := BuildCatalogs(repo)
				if !catalogBuildWasCommitted(err) || !strings.Contains(err.Error(), "catalogs were published") || result.Catalogs != 1 {
					t.Fatalf("BuildCatalogs() result = %#v, err = %v, want committed build", result, err)
				}
			} else {
				plan, err := PlanCleanup(repo, CleanupOptions{})
				if err != nil {
					t.Fatal(err)
				}
				result, err := ApplyCleanup(plan)
				if err == nil || !strings.Contains(err.Error(), "cleanup was applied") || result.AssetsRemoved != 1 {
					t.Fatalf("ApplyCleanup() result = %#v, err = %v, want committed cleanup", result, err)
				}
				assertPathMissing(t, orphan)
			}
			assertPathExists(t, unexpected)
			if got := readCatalog(t, repo, "base")["App"].Version; got != "1.0" {
				t.Fatalf("published catalog App version = %q, want 1.0", got)
			}
		})
	}
}

func TestBuildReportsUnpublishedCatalogStagingCleanupFailure(t *testing.T) {
	repo := t.TempDir()
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 2.0\n")
	writeFile, removeAll := adminWriteFile, adminRemoveAll
	t.Cleanup(func() { adminWriteFile, adminRemoveAll = writeFile, removeAll })
	writeFailure := errors.New("simulated failed catalog write")
	cleanupFailure := errors.New("simulated failed staging cleanup")
	adminWriteFile = func(string, []byte, os.FileMode) error { return writeFailure }
	var stagingPath string
	adminRemoveAll = func(path string) error {
		stagingPath = path
		return cleanupFailure
	}
	_, err := BuildCatalogs(repo)
	if !errors.Is(err, writeFailure) || !errors.Is(err, cleanupFailure) || stagingPath == "" || !strings.Contains(err.Error(), stagingPath) {
		t.Fatalf("BuildCatalogs() error = %v, want both failures and staging path %q", err, stagingPath)
	}
	assertPathExists(t, stagingPath)
	if got := readCatalog(t, repo, "base")["App"].Version; got != "1.0" {
		t.Fatalf("published catalog App version = %q, want 1.0", got)
	}
}

func TestApplyCleanupRejectsPlanWhenManifestMakesCandidateLive(t *testing.T) {
	repo := t.TempDir()
	writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	newlyUsed := writePackageInfo(t, repo, "optional.yaml", "item_name: Optional\ncatalog: base\nversion: 1.0\n")
	plan, err := PlanCleanup(repo, CleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writeRepositoryManifest(t, repo, "optional.yaml", "optional_installs: [Optional]\n")
	if _, err := ApplyCleanup(plan); err == nil || !strings.Contains(err.Error(), "review a fresh cleanup preview") {
		t.Fatalf("ApplyCleanup() error = %v, want stale plan rejection", err)
	}
	assertPathExists(t, newlyUsed)
	assertPathMissing(t, filepath.Join(repo, repositoryAdminLock))
}

func TestCleanupWithRelativeRepositoryPath(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	orphan := writeRepositoryAsset(t, repo, "packages/orphan.bin", "orphan")
	plan, err := PlanCleanup(".", CleanupOptions{})
	if err != nil || plan.RepoPath != "." {
		t.Fatalf("PlanCleanup() repository = %q, err = %v, want relative repository path", plan.RepoPath, err)
	}
	if result, err := ApplyCleanup(plan); err != nil || result.AssetsRemoved != 1 {
		t.Fatalf("ApplyCleanup() result = %#v, err = %v, want committed cleanup", result, err)
	}
	assertPathMissing(t, orphan)
}

func TestApplyCleanupRejectsPlanWhenAssetGainsReference(t *testing.T) {
	repo := t.TempDir()
	writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	icon := writeRepositoryAsset(t, repo, "icons/app.png", "icon")
	plan, err := PlanCleanup(repo, CleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\nicon: icons/app.png\n")
	if _, err := ApplyCleanup(plan); err == nil || !strings.Contains(err.Error(), "review a fresh cleanup preview") {
		t.Fatalf("ApplyCleanup() error = %v, want stale plan rejection", err)
	}
	assertPathExists(t, icon)
}

func TestApplyCleanupRefusesToOverlapCatalogBuild(t *testing.T) {
	repo := t.TempDir()
	writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	candidate := writeRepositoryAsset(t, repo, "packages/orphan.bin", "orphan")
	plan, err := PlanCleanup(repo, CleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}

	observedBuild := false
	writeFile := adminWriteFile
	t.Cleanup(func() { adminWriteFile = writeFile })
	adminWriteFile = func(path string, data []byte, mode os.FileMode) error {
		observedBuild = true
		if _, err := ApplyCleanup(plan); err == nil || !strings.Contains(err.Error(), repositoryAdminLock) {
			t.Errorf("ApplyCleanup() during build error = %v, want existing lock rejection", err)
		}
		return writeFile(path, data, mode)
	}
	if _, err := BuildCatalogs(repo); err != nil {
		t.Fatal(err)
	}
	if !observedBuild {
		t.Fatal("catalog build did not reach publication staging")
	}
	assertPathExists(t, candidate)
	assertPathMissing(t, filepath.Join(repo, repositoryAdminLock))
}

func TestCleanupRollbackPreservesRecreatedFileAndStagedOriginal(t *testing.T) {
	restoreCleanupApplySeams(t)
	repo := t.TempDir()
	writeRepositoryManifest(t, repo, "main.yaml", "managed_installs: [App]\n")
	writePackageInfo(t, repo, "app.yaml", "item_name: App\ncatalog: base\nversion: 1.0\n")
	asset := writeRepositoryAsset(t, repo, "packages/orphan.bin", "original")
	plan, err := PlanCleanup(repo, CleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cleanupBuildCatalogs = func(string) (BuildResult, error) {
		if err := os.WriteFile(asset, []byte("new"), 0644); err != nil {
			t.Fatal(err)
		}
		return BuildResult{}, errors.New("simulated catalog build failure")
	}
	if _, err := ApplyCleanup(plan); err == nil || !strings.Contains(err.Error(), "destination already exists") {
		t.Fatalf("ApplyCleanup() error = %v, want rollback conflict", err)
	}
	contents, err := os.ReadFile(asset)
	if err != nil || string(contents) != "new" {
		t.Fatalf("recreated file contents = %q, err = %v", contents, err)
	}
	staged, err := filepath.Glob(filepath.Join(repo, cleanupStagePrefix+"*", "packages", "orphan.bin"))
	if err != nil || len(staged) != 1 {
		t.Fatalf("staged original paths = %v, err = %v", staged, err)
	}
	contents, err = os.ReadFile(staged[0])
	if err != nil || string(contents) != "original" {
		t.Fatalf("staged original contents = %q, err = %v", contents, err)
	}
}
