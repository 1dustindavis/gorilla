package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateFiles(t *testing.T) {
	hash := strings.Repeat("a", 64)
	ref := FileRef{Location: "packages/site/check.ps1", Hash: hash}
	msi := InstallerItem{Type: "msi", Location: "packages/site/setup.msi", Hash: hash}
	for _, location := range []string{
		"packages/site/SETUP.MSI", "packages/other/site.mst", "packages/site/../site/site.mst",
		"packages/site/SETUP~1.MSI", "packages/site/CON.txt", "packages/site/COM1", "packages/site/bad. ", "packages/site/bad:stream",
		"packages/site/..\\setup", "packages/site/a%2fb", "packages/site/settings.xml?x",
		"/setup", "//share/file", "C:/setup", "https://example.com/file", "packages/site/abc\x00",
	} {
		bad := msi
		bad.AdditionalFiles = []FileRef{{Location: location, Hash: hash}}
		if err := (Item{Installer: bad}).ValidateFiles(); err == nil {
			t.Errorf("accepted %q", location)
		}
	}
	for name, item := range map[string]Item{
		"check conflict":     {Check: InstallCheck{Script: "exit 0", ScriptFile: &ref}},
		"pre conflict":       {Installer: msi, PreScript: "exit 0", PreScriptFile: &ref},
		"post conflict":      {Installer: msi, PostScript: "exit 0", PostScriptFile: &ref},
		"wrong extension":    {Check: InstallCheck{ScriptFile: &FileRef{"packages/check.txt", hash}}},
		"missing hash":       {Check: InstallCheck{ScriptFile: &FileRef{Location: "check.ps1"}}},
		"bad hex":            {Installer: msi, PreScriptFile: &FileRef{"pre.ps1", strings.Repeat("x", 64)}},
		"overwritten script": {Installer: msi, PreScriptFile: &ref, PostScriptFile: &FileRef{"packages/site/CHECK.ps1", strings.Repeat("b", 64)}},
		"duplicate":          {Uninstaller: InstallerItem{Type: "exe", Location: "packages/site/setup.exe", Hash: hash, AdditionalFiles: []FileRef{ref, ref}}},
		"fileless removal":   {Uninstaller: InstallerItem{Type: "msix", AdditionalFiles: []FileRef{ref}}},
		"unsafe primary":     {Installer: InstallerItem{Type: "ps1", Location: "../bad.ps1", Hash: hash}, PreScriptFile: &ref},
	} {
		if err := item.ValidateFiles(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestFileRefRejectsCacheLink(t *testing.T) {
	cache := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(cache, "packages")); err != nil {
		t.Skip(err)
	}
	file := FileRef{"packages/check.ps1", strings.Repeat("a", 64)}
	if _, err := file.Cache("https://example.invalid/", cache); err == nil || !strings.Contains(err.Error(), "unsafe cache path") {
		t.Fatalf("unexpected result: %v", err)
	}
}
