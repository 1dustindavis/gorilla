package admin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	repositoryAdminLock = ".gorilla-admin.lock"
	catalogBuildPrefix  = ".catalogs-build-"
	cleanupStagePrefix  = ".gorilla-cleanup-"
)

// The directory is created atomically and survives a process interruption.
// An administrator must inspect the repository before clearing a stale lock.
func lockRepository(repoPath string) (func() error, error) {
	lockPath := filepath.Join(repoPath, repositoryAdminLock)
	if err := os.Mkdir(lockPath, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, repositoryBusyError(lockPath)
		}
		return nil, fmt.Errorf("create repository administration lock %s: %w", lockPath, err)
	}
	return func() error {
		if err := os.Remove(lockPath); err != nil {
			return fmt.Errorf("release repository administration lock %s: %w", lockPath, err)
		}
		return nil
	}, nil
}

func repositoryBusyError(path string) error {
	return fmt.Errorf("repository administration is active or was interrupted (lock %s); see repository administration recovery instructions", path)
}

func checkRepositoryAdminState(repoPath string, ownsLock bool) error {
	entries, err := os.ReadDir(repoPath)
	if err != nil {
		return fmt.Errorf("inspect repository administration state in %s: %w", repoPath, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == repositoryAdminLock && !ownsLock {
			return repositoryBusyError(filepath.Join(repoPath, name))
		}
		if strings.HasPrefix(name, catalogBuildPrefix) || strings.HasPrefix(name, cleanupStagePrefix) {
			return fmt.Errorf("unfinished repository administration staging at %s; see repository administration recovery instructions", filepath.Join(repoPath, name))
		}
	}
	return nil
}
