package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

// Item represents a single object from the manifest
type Item struct {
	serviceSelection bool
	Name             string   `yaml:"name"`
	Includes         []string `yaml:"included_manifests"`
	Installs         []string `yaml:"managed_installs"`
	OptionalInstalls []string `yaml:"optional_installs"`
	Uninstalls       []string `yaml:"managed_uninstalls"`
	Updates          []string `yaml:"managed_updates"`
	Catalogs         []string `yaml:"catalogs"`
}

// This abstraction allows us to override when testing
var downloadGet = download.Get

// Get returns:
// 1) All manifest objects
// 2) Aditional catalogs that need to be added to the config
// 3) Any retrieval or parse error encountered while loading manifests
func Get(cfg config.Configuration) (manifests []Item, newCatalogs []string, err error) {
	return GetWithTrace(cfg, nil)
}

// GetWithTrace preserves completed inputs even if a later document fails.
func GetWithTrace(cfg config.Configuration, trace *Trace) ([]Item, []string, error) {
	return get(cfg, &resolver{trace: trace, collect: func() (facts.Snapshot, error) { return facts.Collect(cfg.AppDataPath) }})
}

func get(cfg config.Configuration, r *resolver) (manifests []Item, newCatalogs []string, err error) {
	if r.trace != nil {
		*r.trace = Trace{Manifests: []string{}}
	}
	// Remote identity comes from the requested logical name. The optional YAML
	// name is descriptive and must not cause a different document to be dropped.
	manifestsList := []string{cfg.Manifest}
	queuedManifests := map[string]struct{}{cfg.Manifest: {}}
	seenCatalogs := make(map[string]struct{}, len(cfg.Catalogs))
	for _, name := range cfg.Catalogs {
		seenCatalogs[name] = struct{}{}
	}
	appendCatalogs := func(candidates []string) {
		for _, name := range candidates {
			if _, exists := seenCatalogs[name]; exists {
				continue
			}
			seenCatalogs[name] = struct{}{}
			newCatalogs = append(newCatalogs, name)
		}
	}

	for manifestsProcessed := 0; manifestsProcessed < len(manifestsList); manifestsProcessed++ {
		currentManifest := manifestsList[manifestsProcessed]

		if r.trace != nil {
			r.trace.FailedManifest = currentManifest
		}
		// Download the manifest
		manifestURL := cfg.URL + "manifests/" + currentManifest + ".yaml"
		gorillalog.Info("Manifest Url:", manifestURL)
		yamlFile, err := downloadGet(manifestURL)
		if err != nil {
			return nil, nil, err
		}

		newManifest, err := r.parse(currentManifest, yamlFile, false)
		if err != nil {
			return nil, nil, err
		}

		if r.trace != nil {
			r.trace.Manifests = append(r.trace.Manifests, currentManifest)
			r.trace.FailedManifest = ""
		}
		for _, includedManifest := range newManifest.Includes {
			if _, exists := queuedManifests[includedManifest]; exists {
				continue
			}
			queuedManifests[includedManifest] = struct{}{}
			manifestsList = append(manifestsList, includedManifest)
		}

		manifests = append(manifests, newManifest)

		appendCatalogs(newManifest.Catalogs)
	}

	// Add the local manifest after processing all other manifests
	seenLocalManifests := make(map[string]struct{}, len(cfg.LocalManifests))
	selectionPath, err := localManifestIdentity(filepath.Join(cfg.AppDataPath, "service-manifest.yaml"))
	if err != nil {
		return nil, nil, err
	}
	if len(cfg.LocalManifests) > 0 {
		for _, manifestPath := range cfg.LocalManifests {
			if r.trace != nil {
				r.trace.FailedManifest = manifestPath
			}
			manifestIdentity, err := localManifestIdentity(manifestPath)
			if err != nil {
				return nil, nil, err
			}
			if _, exists := seenLocalManifests[manifestIdentity]; exists {
				continue
			}
			seenLocalManifests[manifestIdentity] = struct{}{}
			var localManifest Item
			gorillalog.Info("Manifest File:", manifestPath)
			localManifestsYaml, err := os.ReadFile(manifestPath)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, nil, err
			}
			localManifest, err = r.parse(manifestPath, localManifestsYaml, true)
			if err != nil {
				return nil, nil, err
			}
			if r.trace != nil {
				r.trace.LocalManifests = append(r.trace.LocalManifests, manifestPath)
			}
			localManifest.serviceSelection = manifestIdentity == selectionPath
			manifests = append(manifests, localManifest)
			appendCatalogs(localManifest.Catalogs)
		}
	}

	if r.trace != nil {
		r.trace.FailedManifest = ""
	}
	// Standalone execution and CheckOnly also consume the service file.
	// Filter in memory only. The service owns persistence.
	for i := range manifests {
		if manifests[i].serviceSelection {
			manifests[i].Installs = slices.DeleteFunc(manifests[i].Installs, func(name string) bool { return !Eligible(manifests, name, false) })
		}
	}
	return manifests, newCatalogs, nil
}

// IsServiceSelection identifies the service-owned file by path, never YAML name.
func (m Item) IsServiceSelection() bool { return m.serviceSelection }

// Eligible checks fresh administrator policy before an App Catalog action.
func Eligible(items []Item, name string, remove bool) bool {
	optional := false
	for _, m := range items {
		if m.serviceSelection {
			continue
		}
		// A targeted remove includes a transient uninstall of its own.
		if (!remove && slices.Contains(m.Uninstalls, name)) || (remove && slices.Contains(m.Installs, name)) {
			return false
		}
		optional = optional || slices.Contains(m.OptionalInstalls, name)
	}
	return optional
}

func localManifestIdentity(manifestPath string) (string, error) {
	absolutePath, err := filepath.Abs(manifestPath)
	if err != nil {
		return "", err
	}
	identity := filepath.Clean(absolutePath)
	if runtime.GOOS == "windows" {
		identity = strings.ToLower(identity)
	}
	return identity, nil
}
