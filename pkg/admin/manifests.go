package admin

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/manifest"
)

type repositoryManifest struct {
	Path string `yaml:"-"`
	manifest.Item
}

func loadRepositoryManifests(repoPath string) ([]repositoryManifest, error) {
	manifestsPath := filepath.Join(repoPath, "manifests")
	info, err := os.Stat(manifestsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifests directory does not exist: %s", manifestsPath)
		}
		return nil, fmt.Errorf("inspect manifests directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("manifests path is not a directory: %s", manifestsPath)
	}

	var paths []string
	if err := filepath.WalkDir(manifestsPath, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml":
			paths = append(paths, path)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("discover repository manifests: %w", err)
	}
	sort.Strings(paths)

	manifests := make([]repositoryManifest, 0, len(paths))
	for _, path := range paths {
		contents, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read repository manifest %s: %w", displayRepositoryPath(repoPath, path), err)
		}
		item, err := manifest.AllBranches(displayRepositoryPath(repoPath, path), contents)
		if err != nil {
			return nil, fmt.Errorf("parse repository manifest %s: %w", displayRepositoryPath(repoPath, path), err)
		}
		manifests = append(manifests, repositoryManifest{displayRepositoryPath(repoPath, path), item})
	}
	return manifests, nil
}

func repositoryManifestRoots(manifests []repositoryManifest) []string {
	seen := make(map[string]struct{})
	for _, manifest := range manifests {
		lists := [][]string{
			manifest.Installs,
			manifest.OptionalInstalls,
			manifest.Uninstalls,
			manifest.Updates,
		}
		for _, items := range lists {
			for _, itemName := range items {
				itemName = strings.TrimSpace(itemName)
				if itemName != "" {
					seen[itemName] = struct{}{}
				}
			}
		}
	}

	roots := make([]string, 0, len(seen))
	for itemName := range seen {
		roots = append(roots, itemName)
	}
	sort.Strings(roots)
	return roots
}

func displayRepositoryPath(repoPath, path string) string {
	relative, err := filepath.Rel(repoPath, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(filepath.Clean(relative))
}

// Validate checks every manifest, even ones that no current machine includes.
func Validate(repo string) error {
	return ValidateWithWarnings(repo, io.Discard)
}

// ValidateWithWarnings also reports unsupported settings in the package info
// loaded to check manifest assignments.
func ValidateWithWarnings(repo string, warnings io.Writer) error {
	docs, err := loadRepositoryManifests(repo)
	if err != nil {
		return err
	}
	paths := map[string]bool{}
	for _, doc := range docs {
		paths[doc.Path] = true
	}
	for _, doc := range docs {
		for _, name := range doc.Includes {
			if !paths["manifests/"+name+".yaml"] {
				return fmt.Errorf("%s: missing included manifest %q", doc.Path, name)
			}
		}
	}
	roots := repositoryManifestRoots(docs)
	if len(roots) == 0 {
		return nil
	}
	records, err := loadPackageInfo(repo)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, record := range records {
		known[record.ItemName] = true
		if len(record.Item.BlockingApps) > 0 {
			fmt.Fprintf(warnings, "Warning: %s: Gorilla ignores blocking_apps. Installation can proceed while the listed apps are running.\n", displayRepositoryPath(repo, record.Path))
		}
	}
	for _, name := range roots {
		if !known[name] {
			return fmt.Errorf("missing package-info for %q", name)
		}
	}
	return nil
}
