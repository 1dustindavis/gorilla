package admin

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"go.yaml.in/yaml/v4"
)

type packageInfoRecord struct {
	Path     string
	ItemName string
	Catalog  string
	Item     catalog.Item
	// A shared installer stays live while any architecture needs it.
	Rank       int
	CurrentFor []string
}

type packageInfoYAML struct {
	ItemName string       `yaml:"item_name"`
	Catalog  string       `yaml:"catalog"`
	Item     catalog.Item `yaml:",inline"`
}

type packageInfoIdentity struct {
	Architecture string
	Catalog      string
	ItemName     string
	Version      string
}

type packageInfoKey struct {
	Catalog  string
	ItemName string
}

func loadPackageInfo(repoPath string) ([]packageInfoRecord, error) {
	packagesInfoPath := filepath.Join(repoPath, "packages-info")
	if _, err := os.Stat(packagesInfoPath); err != nil {
		return nil, fmt.Errorf("packages-info path unavailable: %w", err)
	}

	var paths []string
	if err := filepath.WalkDir(packagesInfoPath, func(path string, d os.DirEntry, walkErr error) error {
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
		return nil, fmt.Errorf("discover package-info files: %w", err)
	}
	sort.Strings(paths)

	records := make([]packageInfoRecord, 0, len(paths))
	seen := make(map[packageInfoIdentity]string, len(paths))
	for _, path := range paths {
		contents, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read package-info %s: %w", displayPackageInfoPath(repoPath, path), err)
		}

		var parsed packageInfoYAML
		if err := yaml.Unmarshal(contents, &parsed); err != nil {
			return nil, fmt.Errorf("parse package-info %s: %w", displayPackageInfoPath(repoPath, path), err)
		}

		parsed.ItemName = strings.TrimSpace(parsed.ItemName)
		parsed.Catalog = strings.TrimSpace(parsed.Catalog)
		parsed.Item.Version = strings.TrimSpace(parsed.Item.Version)
		displayPath := displayPackageInfoPath(repoPath, path)
		if parsed.ItemName == "" {
			return nil, fmt.Errorf("%s: item_name is required", displayPath)
		}
		if parsed.Catalog == "" {
			return nil, fmt.Errorf("%s: catalog is required", displayPath)
		}
		if err := validateCatalogName(parsed.Catalog); err != nil {
			return nil, fmt.Errorf("%s: %w", displayPath, err)
		}
		if err := parsed.Item.ValidateArchitectures(); err != nil {
			return nil, fmt.Errorf("%s: %w", displayPath, err)
		}
		if err := parsed.Item.ValidateMSICodes(); err != nil {
			return nil, fmt.Errorf("%s: %w", displayPath, err)
		}
		if parsed.Item.Version == "" {
			return nil, fmt.Errorf("%s: version is required", displayPath)
		}
		if _, err := parseNumericVersion(parsed.Item.Version); err != nil {
			return nil, fmt.Errorf("%s: unsupported version %q", displayPath, parsed.Item.Version)
		}

		if err := parsed.Item.ValidateFiles(); err != nil {
			return nil, fmt.Errorf("%s: %w", displayPath, err)
		}

		for _, arch := range parsed.Item.Architectures() {
			identity := packageInfoIdentity{Catalog: parsed.Catalog, ItemName: parsed.ItemName, Version: parsed.Item.Version, Architecture: arch}
			if previousPath, ok := seen[identity]; ok {
				return nil, fmt.Errorf("duplicate package-info (%s, %s, %s, %s): %s conflicts with %s",
					parsed.Catalog, parsed.ItemName, parsed.Item.Version, arch, previousPath, displayPath)
			}
			seen[identity] = displayPath
		}

		records = append(records, packageInfoRecord{
			Path:     path,
			ItemName: parsed.ItemName,
			Catalog:  parsed.Catalog,
			Item:     parsed.Item,
		})
	}
	return records, nil
}

func groupPackageInfo(repoPath string, records []packageInfoRecord) (map[packageInfoKey][]packageInfoRecord, error) {
	groups := make(map[packageInfoKey][]packageInfoRecord)
	for _, record := range records {
		key := packageInfoKey{Catalog: record.Catalog, ItemName: record.ItemName}
		groups[key] = append(groups[key], record)
	}

	for _, key := range sortedPackageInfoKeys(groups) {
		group := groups[key]
		var compareErr error
		sort.SliceStable(group, func(i, j int) bool {
			cmp, err := compareVersions(group[i].Item.Version, group[j].Item.Version)
			if err != nil {
				compareErr = err
				return false
			}
			return cmp > 0
		})
		if compareErr != nil {
			return nil, fmt.Errorf("compare versions for %s/%s: %w", key.Catalog, key.ItemName, compareErr)
		}
		// Rank independently so a newer x64 build cannot evict an ARM build.
		counts := make(map[string]int)
		previous := make(map[string]*packageInfoRecord)
		for i := range group {
			record := &group[i]
			record.Rank = i
			for _, arch := range record.Item.Architectures() {
				if last, ok := previous[arch]; ok {
					cmp, err := compareVersions(last.Item.Version, record.Item.Version)
					if err != nil {
						return nil, err
					}
					if cmp == 0 {
						return nil, fmt.Errorf("equivalent package-info versions for %s/%s (%s): %s (%s) conflicts with %s (%s)",
							key.Catalog, key.ItemName, arch, last.Item.Version, displayPackageInfoPath(repoPath, last.Path),
							record.Item.Version, displayPackageInfoPath(repoPath, record.Path))
					}
				}
				if counts[arch] == 0 {
					record.CurrentFor = append(record.CurrentFor, arch)
				}
				record.Rank = min(record.Rank, counts[arch])
				counts[arch]++
				previous[arch] = record
			}
		}
		groups[key] = group
	}
	return groups, nil
}

func sortedPackageInfoKeys(groups map[packageInfoKey][]packageInfoRecord) []packageInfoKey {
	keys := make([]packageInfoKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Catalog != keys[j].Catalog {
			return keys[i].Catalog < keys[j].Catalog
		}
		return keys[i].ItemName < keys[j].ItemName
	})
	return keys
}

func validateCatalogName(name string) error {
	if name == "." || name == ".." || strings.ContainsAny(name, `/\\:`) || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return fmt.Errorf("invalid catalog %q: catalog must be a logical identifier, not a filesystem path", name)
	}
	return nil
}

func displayPackageInfoPath(repoPath, path string) string {
	relative, err := filepath.Rel(repoPath, path)
	if err != nil {
		return path
	}
	return filepath.Clean(relative)
}
