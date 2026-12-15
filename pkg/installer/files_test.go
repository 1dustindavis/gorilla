package installer

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
)

func fixtureFile(location, body string) catalog.FileRef {
	return catalog.FileRef{Location: location, Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(body)))}
}

func TestInstallerFiles(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache with spaces")
	dir := filepath.Join(cache, "packages", "Example")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/base/packages/Example/setup.msi":
			fmt.Fprint(w, "msi")
		case "/base/packages/Example/site.mst":
			fmt.Fprint(w, "transform")
		case "/base/packages/Example/site settings.xml":
			fmt.Fprint(w, "config")
		case "/base/packages/Example/partial.xml":
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, "partial")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	primary := fixtureFile("packages/Example/setup.msi", "msi")
	mst := fixtureFile("packages/Example/site.mst", "transform")
	xml := fixtureFile("packages/Example/site settings.xml", "config")
	item := catalog.Item{
		Check: catalog.InstallCheck{File: []catalog.FileCheck{{Path: filepath.Join(cache, "absent")}}},
		Installer: catalog.InstallerItem{Type: "msi", Location: primary.Location, Hash: primary.Hash,
			Arguments: []string{"TRANSFORMS=site.mst"}, AdditionalFiles: []catalog.FileRef{mst, xml}},
	}
	run := func(checkOnly bool) Result {
		return InstallResult(item, "install", server.URL+"/base/", cache, checkOnly)
	}
	old := execCommand
	t.Cleanup(func() { execCommand = old })
	var commands []*exec.Cmd
	execCommand = func(command string, args ...string) *exec.Cmd {
		if command != commandMsi || !slices.Equal(args, []string{"/i", filepath.Join(dir, "setup.msi"), "/qn", "/norestart", "TRANSFORMS=site.mst"}) {
			t.Fatalf("unexpected launch %s %q", command, args)
		}
		cmd := fakeExecCommand(command, args...)
		commands = append(commands, cmd)
		return cmd
	}
	if r := run(true); r.Outcome != OutcomeSucceeded || requests.Load() != 0 || len(commands) != 0 {
		t.Fatal(r)
	}
	for i := 1; i <= 2; i++ {
		if r := run(false); r.Outcome != OutcomeSucceeded || len(commands) != i || commands[i-1].Dir != dir || requests.Load() != 3 {
			t.Fatalf("run %d: %+v, %d commands, %d requests", i, r, len(commands), requests.Load())
		}
	}
	item.PreScript = "exit 0"
	for _, bad := range []catalog.FileRef{
		fixtureFile(xml.Location, "changed"), fixtureFile("packages/Example/missing.xml", "missing"), fixtureFile("packages/Example/partial.xml", "partial"),
	} {
		item.Installer.AdditionalFiles[1] = bad
		if r := run(false); r.ErrorCode != "download_failed" || !strings.Contains(r.Message, bad.Location) {
			t.Fatalf("%s: %+v", bad.Location, r)
		}
	}
	item.Installer.AdditionalFiles[1] = xml
	post := fixtureFile("packages/scripts/post.ps1", "exit 0")
	item.PostScriptFile = &post
	if r := run(false); r.ErrorCode != "download_failed" || !strings.Contains(r.Message, post.Location) {
		t.Fatal(r)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "site settings.xml")); err != nil || string(b) != "config" {
		t.Fatalf("lost verified file: %q %v", b, err)
	}
}

func TestUninstallRejectsMSICodeWithFiles(t *testing.T) {
	cache := t.TempDir()
	msi := fixtureFile("remove.msi", "msi")
	extra := fixtureFile("settings.xml", "config")
	for name, body := range map[string]string{msi.Location: "msi", extra.Location: "config"} {
		if err := os.WriteFile(filepath.Join(cache, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	item := catalog.Item{
		Check: catalog.InstallCheck{File: []catalog.FileCheck{{Path: filepath.Join(cache, msi.Location)}}},
		Uninstaller: catalog.InstallerItem{
			Type: "msi", Location: msi.Location, Hash: msi.Hash, AdditionalFiles: []catalog.FileRef{extra},
			UpgradeCode: "{4BB76213-C480-4B66-BB00-5D66FC791F09}",
		},
	}
	old := execCommand
	t.Cleanup(func() { execCommand = old })
	execCommand = func(string, ...string) *exec.Cmd {
		t.Fatal("ran an uninstaller with both an MSI code and files")
		return nil
	}
	r := InstallResult(item, "uninstall", "https://example.invalid/", cache, false)
	if r.Outcome != OutcomeFailed || r.ErrorCode != "invalid_uninstall_definition" {
		t.Fatalf("expected invalid uninstall definition, got %+v", r)
	}
}

func TestMissingDetectorDoesNotFallBack(t *testing.T) {
	cache := t.TempDir()
	file := fixtureFile("packages/detect.ps1", "exit 0")
	item := catalog.Item{Check: catalog.InstallCheck{ScriptFile: &file, File: []catalog.FileCheck{{Path: filepath.Join(cache, "missing")}}}}
	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	for _, action := range []string{"install", "update", "uninstall"} {
		if r := InstallResult(item, action, s.URL+"/", cache, true); r.ErrorCode != "detection_failed" {
			t.Fatalf("%s: %+v", action, r)
		}
	}
}
