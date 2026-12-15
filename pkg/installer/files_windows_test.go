//go:build windows

package installer

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
)

func TestPowerShellFiles(t *testing.T) {
	repo, cache := t.TempDir(), filepath.Join(t.TempDir(), "cache with spaces")
	base := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(repo) + "/"}).String()
	t.Setenv("GORILLA_TEST_MARKER", filepath.Join(t.TempDir(), "installed"))
	write := func(name, body string) *catalog.FileRef {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		file := fixtureFile(name, body)
		return &file
	}
	install := write("packages/install.ps1", `
if ((Get-Content $env:GORILLA_TEST_MARKER) -ne 'pre') { exit 2 }
Set-Content $env:GORILLA_TEST_MARKER 'installed'`)
	remove := write("packages/remove.ps1", `
if ((Get-Content -LiteralPath '.\remove config.txt') -ne 'remove') { exit 2 }
Remove-Item $env:GORILLA_TEST_MARKER -ErrorAction Stop`)
	item := catalog.Item{
		Check:         catalog.InstallCheck{ScriptFile: write("shared/check.ps1", `if (Test-Path $env:GORILLA_TEST_MARKER) { exit 1 }; exit 0`)},
		PreScriptFile: write("shared/pre.ps1", `Set-Content $env:GORILLA_TEST_MARKER 'pre'`),
		PostScriptFile: write("shared/post.ps1", `
if ((Get-Content $env:GORILLA_TEST_MARKER) -ne 'installed') { exit 2 }
Set-Content $env:GORILLA_TEST_MARKER 'done'`),
		Installer: catalog.InstallerItem{Type: "ps1", Location: install.Location, Hash: install.Hash},
		Uninstaller: catalog.InstallerItem{Type: "ps1", Location: remove.Location, Hash: remove.Hash,
			AdditionalFiles: []catalog.FileRef{*write("packages/remove config.txt", "remove")}},
	}
	t.Run("unsupported installer", func(t *testing.T) {
		t.Setenv("GORILLA_TEST_MARKER", filepath.Join(t.TempDir(), "marker"))
		bad := item
		bad.Installer.Type = "unknown"
		r := InstallResult(bad, "install", base, t.TempDir(), false)
		if r.Outcome != OutcomeFailed || !strings.Contains(r.Message, "unknown") {
			t.Fatalf("unexpected result: %+v", r)
		}
		if _, err := os.Stat(os.Getenv("GORILLA_TEST_MARKER")); !os.IsNotExist(err) {
			t.Fatal("pre-install script ran for an unsupported installer")
		}
	})
	for _, tc := range []struct{ name, target string }{
		{"external script changes installer", install.Location},
		{"inline script changes companion", "packages/settings.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := t.TempDir()
			marker := filepath.Join(t.TempDir(), "marker")
			t.Setenv("GORILLA_TEST_MARKER", marker)
			t.Setenv("GORILLA_TEST_TARGET", filepath.Join(cache, tc.target))
			const change = `
Set-Content $env:GORILLA_TEST_MARKER 'pre'
Add-Content -LiteralPath $env:GORILLA_TEST_TARGET -Value '# changed' -ErrorAction Stop`
			bad := item
			if tc.target == install.Location {
				bad.PreScriptFile = write("shared/change.ps1", change)
			} else {
				bad.Installer.AdditionalFiles = []catalog.FileRef{*write(tc.target, "original")}
				bad.PreScriptFile = nil
				bad.PreScript = change
			}
			r := InstallResult(bad, "install", base, cache, false)
			if r.Outcome != OutcomeFailed || r.ErrorCode != "download_failed" || !strings.Contains(r.Message, tc.target) {
				t.Fatalf("expected verification to fail for %s: %+v", tc.target, r)
			}
			if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != "pre" {
				t.Fatalf("expected only the pre-install script to run, got %q: %v", data, err)
			}
		})
	}
	run := func(action string, checkOnly bool, want Outcome) {
		t.Helper()
		if r := InstallResult(item, action, base, cache, checkOnly); r.Outcome != want {
			t.Fatalf("%s: %+v", action, r)
		}
	}
	run("install", true, OutcomeSucceeded)
	for _, name := range []string{install.Location, item.PreScriptFile.Location, item.PostScriptFile.Location} {
		if _, err := os.Stat(filepath.Join(cache, name)); !os.IsNotExist(err) {
			t.Fatalf("CheckOnly retrieved %s", name)
		}
	}
	run("install", false, OutcomeSucceeded)
	if data, err := os.ReadFile(os.Getenv("GORILLA_TEST_MARKER")); err != nil || strings.TrimSpace(string(data)) != "done" {
		t.Fatalf("post-install marker %q: %v", data, err)
	}
	run("update", false, OutcomeAlreadyCurrent)
	run("uninstall", false, OutcomeSucceeded)
	run("uninstall", false, OutcomeAlreadyCurrent)
}
