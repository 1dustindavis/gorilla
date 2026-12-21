package catalog

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"go.yaml.in/yaml/v4"
)

// Item contains an individual entry from the catalog
type Item struct {
	ArchitectureVariants   []Item   `yaml:"architecture_variants,omitempty" json:"-"`
	SupportedArchitectures []string `yaml:"supported_architectures,omitempty" json:"supported_architectures,omitempty"`

	Dependencies   []string      `yaml:"dependencies"`
	DisplayName    string        `yaml:"display_name"`
	Description    string        `yaml:"description,omitempty" json:"description,omitempty"`
	Icon           string        `yaml:"icon,omitempty" json:"icon,omitempty"`
	Check          InstallCheck  `yaml:"check"`
	Installer      InstallerItem `yaml:"installer"`
	Uninstaller    InstallerItem `yaml:"uninstaller"`
	Version        string        `yaml:"version"`
	BlockingApps   []string      `yaml:"blocking_apps"`
	PreScript      string        `yaml:"preinstall_script"`
	PostScript     string        `yaml:"postinstall_script"`
	PreScriptFile  *FileRef      `yaml:"preinstall_script_file,omitempty" json:",omitempty"`
	PostScriptFile *FileRef      `yaml:"postinstall_script_file,omitempty" json:",omitempty"`
}

// MarshalYAML leaves no top-level actions for older clients to execute.
func (item Item) MarshalYAML() (any, error) {
	if item.ArchitectureVariants != nil {
		return map[string][]Item{"architecture_variants": item.ArchitectureVariants}, nil
	}
	type plain Item
	return plain(item), nil
}

// UnmarshalYAML distinguishes omission from YAML nulls, which the decoder
// otherwise silently drops from slices. Package-info inlines this same item.
func (item *Item) UnmarshalYAML(node *yaml.Node) error {
	return item.decode(node, true)
}

func (item *Item) decode(node *yaml.Node, allowVariants bool) error {
	var field struct {
		Variants      yaml.Node `yaml:"architecture_variants"`
		Architectures yaml.Node `yaml:"supported_architectures"`
	}
	if err := node.Decode(&field); err != nil {
		return err
	}
	arches := field.Architectures
	if arches.Kind != 0 {
		if arches.Kind != yaml.SequenceNode {
			return errors.New("supported_architectures must be a list")
		}
		for _, entry := range arches.Content {
			if entry.ShortTag() != "!!str" {
				return errors.New("supported_architectures must contain strings")
			}
		}
	}
	if field.Variants.Kind != 0 {
		if !allowVariants || len(node.Content) != 2 || field.Variants.Kind != yaml.SequenceNode || len(field.Variants.Content) == 0 {
			return errors.New("architecture_variants must be a nonempty list and the only item field")
		}
		*item = Item{}
		var seen []string
		for _, child := range field.Variants.Content {
			var variant Item
			if child.Kind != yaml.MappingNode {
				return errors.New("expected a mapping for each architecture variant")
			}
			if err := variant.decode(child, false); err != nil {
				return err
			}
			if variant.SupportedArchitectures == nil {
				return errors.New("each architecture variant requires supported_architectures")
			}
			if err := variant.ValidateArchitectures(); err != nil {
				return err
			}
			for _, arch := range variant.SupportedArchitectures {
				if slices.Contains(seen, arch) {
					return fmt.Errorf("overlapping architecture_variants for %s", arch)
				}
				seen = append(seen, arch)
			}
			item.ArchitectureVariants = append(item.ArchitectureVariants, variant)
		}
		return nil
	}
	type plain Item
	return node.Decode((*plain)(item))
}

var knownArchitectures = []string{"amd64", "arm64", "x86"}

// Architectures expands an unrestricted package for build and cleanup.
func (item Item) Architectures() []string {
	if item.SupportedArchitectures == nil {
		return slices.Clone(knownArchitectures)
	}
	return item.SupportedArchitectures
}

// ForArchitecture selects an entire definition, including checks and removal.
// A miss keeps the restriction but no executable action.
func (item Item) ForArchitecture(arch string) Item {
	if item.ArchitectureVariants == nil {
		return item
	}
	var allowed []string
	for _, variant := range item.ArchitectureVariants {
		if slices.Contains(variant.SupportedArchitectures, arch) {
			return variant
		}
		allowed = append(allowed, variant.SupportedArchitectures...)
	}
	return Item{SupportedArchitectures: allowed}
}

// ValidateArchitectures uses the same native machine names as manifest facts.
func (item Item) ValidateArchitectures() error {
	arches := item.SupportedArchitectures
	if arches != nil && len(arches) == 0 {
		return errors.New("supported_architectures must be nonempty or omitted")
	}
	for i, arch := range arches {
		if !slices.Contains(knownArchitectures, arch) {
			return fmt.Errorf("invalid supported_architectures entry %q", arch)
		}
		if slices.Contains(arches[:i], arch) {
			return fmt.Errorf("duplicate supported_architectures entry %q", arch)
		}
	}
	return nil
}

// Compatible checks the selected definition without looking at lower-priority catalogs.
func (item Item) Compatible() bool {
	if item.ArchitectureVariants != nil {
		return false
	}
	if item.SupportedArchitectures == nil {
		return true
	}
	arch, err := facts.NativeArchitecture()
	return err == nil && item.ValidateArchitectures() == nil && slices.Contains(item.SupportedArchitectures, arch)
}

// InstallerItem holds information about how to install a catalog item
type InstallerItem struct {
	Type            string    `yaml:"type"`
	Location        string    `yaml:"location"`
	Hash            string    `yaml:"hash"`
	ProductCode     string    `yaml:"product_code,omitempty"`
	UpgradeCode     string    `yaml:"upgrade_code,omitempty"`
	PackageID       string    `yaml:"package_id"`
	Arguments       []string  `yaml:"arguments"`
	AdditionalFiles []FileRef `yaml:"additional_files,omitempty" json:",omitempty"`
}

var msiCode = regexp.MustCompile(`(?i)^\{[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\}$`)

// HasMSICode reports whether removal uses a Windows Installer identifier.
func (u InstallerItem) HasMSICode() bool {
	return u.ProductCode != "" || u.UpgradeCode != ""
}

// ValidateMSICodes keeps code-based removal separate from file-based removal.
func (item Item) ValidateMSICodes() error {
	if item.Installer.HasMSICode() {
		return errors.New("product_code and upgrade_code are only supported under uninstaller")
	}
	u := item.Uninstaller
	if !u.HasMSICode() {
		return nil
	}
	if u.Type != "msi" || (u.ProductCode != "" && u.UpgradeCode != "") {
		return errors.New("specify only one of product_code or upgrade_code with uninstaller.type msi")
	}
	if u.Location != "" || u.Hash != "" || u.PackageID != "" || len(u.Arguments) > 0 || len(u.AdditionalFiles) > 0 {
		return errors.New("MSI code removal cannot specify location, hash, package_id, arguments or additional_files")
	}
	if !msiCode.MatchString(cmp.Or(u.ProductCode, u.UpgradeCode)) {
		return errors.New("MSI product_code or upgrade_code must be a GUID enclosed in braces")
	}
	return nil
}

// CanUninstall reports whether this item defines a usable removal method.
func (item Item) CanUninstall() bool {
	u := item.Uninstaller
	if u.HasMSICode() || item.Installer.HasMSICode() {
		return item.ValidateMSICodes() == nil
	}
	return (u.Type != "" && u.Location != "") || u.Type == "msix" || item.Installer.Type == "msix"
}

// InstallCheck holds information about how to check the status of a catalog item
type InstallCheck struct {
	File       []FileCheck `yaml:"file,omitempty"`
	Script     string      `yaml:"script"`
	ScriptFile *FileRef    `yaml:"script_file,omitempty" json:",omitempty"`
	Registry   RegCheck    `yaml:"registry"`
	Appx       AppxCheck   `yaml:"appx"`
}

// FileCheck holds information about checking via a file
type FileCheck struct {
	Path        string `yaml:"path"`
	Version     string `yaml:"version"`
	ProductName string `yaml:"product_name"`
	Hash        string `yaml:"hash"`
}

// RegCheck holds information about checking via registry
type RegCheck struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

// AppxCheck holds information about checking an installed AppX/MSIX package
type AppxCheck struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

// This abstraction allows us to override the function while testing
var downloadGet = download.Get

// LoadError identifies where ordered catalog loading stopped without
// requiring callers to parse or publish the underlying repository URL.
type LoadError struct {
	Name   string
	Loaded []string
	Err    error
}

func (e *LoadError) Error() string { return e.Err.Error() }
func (e *LoadError) Unwrap() error { return e.Err }

// Get returns a map of `Item` from the catalog and any fatal catalog-loading error.
func Get(cfg config.Configuration) (map[int]map[string]Item, error) {

	// catalogMap is an map of parsed catalogs
	var catalogMap = make(map[int]map[string]Item)

	// Error if dont have at least one catalog
	if len(cfg.Catalogs) < 1 {
		return nil, errors.New("unable to continue, no catalogs assigned")
	}

	// Loop through the catalogs and get each one in order
	for index, catalog := range cfg.Catalogs {

		// Download the catalog
		catalogURL := cfg.URL + "catalogs/" + catalog + ".yaml"
		gorillalog.Info("Catalog Url:", catalogURL)
		yamlFile, err := downloadGet(catalogURL)
		if err != nil {
			return nil, &LoadError{Name: catalog, Loaded: slices.Clone(cfg.Catalogs[:index]), Err: fmt.Errorf("unable to retrieve catalog %s: %w", catalogURL, err)}
		}

		// Parse the catalog
		var catalogItems map[string]Item
		err = yaml.Unmarshal(yamlFile, &catalogItems)
		if err != nil {
			return nil, &LoadError{Name: catalog, Loaded: slices.Clone(cfg.Catalogs[:index]), Err: fmt.Errorf("unable to parse yaml catalog %s: %w", catalogURL, err)}
		}

		// Catalog priority keys are one-based.
		catalogMap[index+1] = catalogItems
	}

	return catalogMap, nil
}
