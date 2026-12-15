package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/catalogasset"
	"github.com/1dustindavis/gorilla/pkg/download"
)

// FileRef identifies a required file relative to the package repository.
type FileRef struct {
	Location string `yaml:"location"`
	Hash     string `yaml:"hash"`
}

// HasScript reports whether a script takes precedence over other checks.
func (c InstallCheck) HasScript() bool {
	return c.Script != "" || c.ScriptFile != nil
}

// ValidateFiles checks new declarations in both package-info and hand-written
// catalogs. Leave legacy single-file definitions alone.
func (item Item) ValidateFiles() error {
	for _, script := range []struct {
		key, inline string
		file        *FileRef
	}{
		{"check.script", item.Check.Script, item.Check.ScriptFile},
		{"preinstall_script", item.PreScript, item.PreScriptFile},
		{"postinstall_script", item.PostScript, item.PostScriptFile},
	} {
		if script.file == nil {
			continue
		}
		if script.inline != "" {
			return fmt.Errorf("use only one of %s and %s_file", script.key, script.key)
		}
		if !strings.EqualFold(path.Ext(script.file.Location), ".ps1") {
			return fmt.Errorf("%s_file must reference a .ps1 file", script.key)
		}
		if err := script.file.validate(); err != nil {
			return fmt.Errorf("%s_file: %w", script.key, err)
		}
	}
	if err := item.Installer.validateFiles(item.PreScriptFile, item.PostScriptFile); err != nil {
		return fmt.Errorf("installer: %w", err)
	}
	if err := item.Uninstaller.validateFiles(nil, nil); err != nil {
		return fmt.Errorf("uninstaller: %w", err)
	}
	return nil
}

func (a InstallerItem) validateFiles(pre, post *FileRef) error {
	if len(a.AdditionalFiles) == 0 && pre == nil && post == nil {
		return nil
	}
	switch a.Type {
	case "exe":
		// Windows may append a PATHEXT suffix and run a different file.
		if path.Ext(a.Location) == "" {
			return fmt.Errorf("EXE location %q must include a file extension", a.Location)
		}
	case "msi", "ps1":
	case "msix", "nupkg":
		if len(a.AdditionalFiles) > 0 {
			return fmt.Errorf("additional_files requires type msi, exe or ps1")
		}
	default:
		return fmt.Errorf("unsupported type %q", a.Type)
	}
	primary := FileRef{a.Location, a.Hash}
	if err := primary.validate(); err != nil {
		return err
	}
	seen := map[string]string{strings.ToUpper(a.Location): a.Hash}
	for i, file := range a.AdditionalFiles {
		if err := file.validate(); err != nil {
			return fmt.Errorf("additional_files[%d]: %w", i, err)
		}
		if path.Dir(file.Location) != path.Dir(a.Location) {
			return fmt.Errorf("additional file %q must be in the same directory as %q", file.Location, a.Location)
		}
		key := strings.ToUpper(file.Location)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicate file %q", file.Location)
		}
		seen[key] = file.Hash
	}
	// A hook must never overwrite another verified input during preparation.
	for _, file := range []*FileRef{pre, post} {
		if file == nil {
			continue
		}
		key := strings.ToUpper(file.Location)
		if hash, ok := seen[key]; ok && !strings.EqualFold(hash, file.Hash) {
			return fmt.Errorf("conflicting hashes for %q", file.Location)
		}
		seen[key] = file.Hash
	}
	return nil
}

var reservedDevice = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[1-9¹²³]|LPT[1-9¹²³]) *(\.|$)`)

func (file FileRef) validate() error {
	if len(file.Hash) != sha256.Size*2 {
		return fmt.Errorf("expected SHA-256 hash for %q", file.Location)
	}
	if _, err := hex.DecodeString(file.Hash); err != nil {
		return fmt.Errorf("invalid SHA-256 hash for %q", file.Location)
	}
	if !fs.ValidPath(file.Location) || file.Location == "." || strings.TrimSpace(file.Location) != file.Location || strings.ContainsAny(file.Location, `\:*?"<>|#%~`) {
		return fmt.Errorf("invalid repository path %q", file.Location)
	}
	if strings.EqualFold(file.Location, "tmpPostScript.ps1") || strings.EqualFold(file.Location, "tmpCheckScript.ps1") {
		return fmt.Errorf("reserved script path %q", file.Location)
	}
	// Apply Windows filename rules on admin hosts too.
	for _, part := range strings.Split(file.Location, "/") {
		if strings.TrimRight(part, " .") != part || reservedDevice.MatchString(part) ||
			strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 {
			return fmt.Errorf("invalid Windows filename %q", part)
		}
	}
	return nil
}

// Cache uses the same repository layout and verified downloads as installers.
func (file FileRef) Cache(base, cachePath string) (string, error) {
	if err := file.validate(); err != nil {
		return "", err
	}
	source, err := catalogasset.ResolveAssetURL(base, file.Location)
	if err != nil {
		return "", err
	}
	// A link in the cache could redirect a valid relative path outside it.
	dest := cachePath
	for _, part := range strings.Split(file.Location, "/") {
		dest = filepath.Join(dest, part)
		info, err := os.Lstat(dest)
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if err == nil && !info.IsDir() && !info.Mode().IsRegular() {
			return "", fmt.Errorf("unsafe cache path %s", dest)
		}
	}
	if !download.IfNeeded(dest, source, file.Hash) {
		return "", fmt.Errorf("unable to download valid file: %s", file.Location)
	}
	return dest, nil
}
