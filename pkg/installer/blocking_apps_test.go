package installer

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

func TestBlockingAppsDeferOnlyNeededActions(t *testing.T) {
	previousStatus, previousFind := statusCheckStatus, findBlockingApp
	previousInstall, previousUninstall := installItemFunc, uninstallItemFunc
	t.Cleanup(func() {
		statusCheckStatus, findBlockingApp = previousStatus, previousFind
		installItemFunc, uninstallItemFunc = previousInstall, previousUninstall
	})
	dir := t.TempDir()
	if err := gorillalog.NewLog(config.Configuration{AppDataPath: dir}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gorillalog.Close)
	needed := true
	statusCheckStatus = fixedDecision(needed)
	calls := 0
	installItemFunc = func(catalog.Item, string, string) (string, error) {
		calls++
		return "", nil
	}
	uninstallItemFunc = installItemFunc
	running := "Editor.exe"
	var checkErr error
	findBlockingApp = func(names map[string]bool) (string, error) {
		if !needed || len(names) != 2 || !names["editor"] || !names["editor.helper"] {
			t.Fatalf("unexpected process lookup: %v", names)
		}
		return running, checkErr
	}

	item := catalog.Item{
		DisplayName: "Editor", BlockingApps: []string{"", " EDITOR.ExE ", "editor", "Editor.Helper"},
		PreScript: "must not run", PostScript: "must not run",
	}
	for _, action := range []string{"install", "update", "uninstall"} {
		for _, checkOnly := range []bool{false, true} {
			got := InstallResult(item, action, "", dir, checkOnly)
			if got.Outcome != OutcomeSkipped || got.Evidence.Blocker != running || got.Evidence.Started || got.ErrorCode != CodeBlockingAppRunning || !strings.Contains(got.Message, running) {
				t.Fatalf("%s (checkOnly=%t): %+v", action, checkOnly, got)
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "gorilla.log"))
	if err != nil || !strings.Contains(string(data), "INFO:") || !strings.Contains(string(data), `Skipping install of "Editor" this run because "Editor.exe" is running`) || strings.Contains(string(data), "WARN:") {
		t.Fatalf("expected an informational skip: %s, %v", data, err)
	}
	needed = false
	statusCheckStatus = fixedDecision(false)
	if got := InstallResult(item, "install", "", dir, false); got.Outcome != OutcomeAlreadyCurrent {
		t.Fatalf("already current item: %+v", got)
	}
	needed, running, checkErr = true, "", errors.New("snapshot failed")
	statusCheckStatus = fixedDecision(true)
	if got := InstallResult(item, "install", "", dir, false); got.Outcome != OutcomeFailed || got.ErrorCode != "blocking_app_check_failed" {
		t.Fatalf("snapshot failure: %+v", got)
	}
	if calls != 0 {
		t.Fatalf("ran %d actions before blocker cleared", calls)
	}
	checkErr = nil
	item.PreScript, item.PostScript = "", ""
	if got := InstallResult(item, "install", "", dir, false); got.Outcome != OutcomeSucceeded || !got.Evidence.Started || calls != 1 {
		t.Fatalf("next run after blocker closed: %+v, calls=%d", got, calls)
	}
}

func TestEmptyBlockingAppsAvoidLookup(t *testing.T) {
	previous := findBlockingApp
	t.Cleanup(func() { findBlockingApp = previous })
	findBlockingApp = func(map[string]bool) (string, error) {
		t.Fatal("unexpected process snapshot")
		return "", nil
	}
	for _, names := range [][]string{nil, {}, {" ", ""}} {
		if app, err := blockingApp(names); app != "" || err != nil {
			t.Fatalf("blockingApp(%v): %q, %v", names, app, err)
		}
	}
}

func TestBlockingAppStartsDuringDownload(t *testing.T) {
	oldStatus, oldFind, oldExec := statusCheckStatus, findBlockingApp, execCommand
	oldInstall, oldUninstall := installItemFunc, uninstallItemFunc
	t.Cleanup(func() {
		statusCheckStatus, findBlockingApp, execCommand = oldStatus, oldFind, oldExec
		installItemFunc, uninstallItemFunc = oldInstall, oldUninstall
	})
	installItemFunc, uninstallItemFunc = installItemResult, uninstallItemResult
	statusCheckStatus = fixedDecision(true)
	for _, tc := range []struct {
		action string
		extra  bool
	}{
		{"install", false}, {"update", false}, {"update", true}, {"uninstall", false}, {"uninstall", true},
	} {
		t.Run(fmt.Sprintf("%s/extra=%t", tc.action, tc.extra), func(t *testing.T) {
			cache := t.TempDir()
			var running atomic.Bool
			findBlockingApp = func(map[string]bool) (string, error) {
				if running.Load() {
					return "editor.exe", nil
				}
				return "", nil
			}
			launches := 0
			execCommand = func(command string, args ...string) *exec.Cmd {
				launches++
				return fakeExecCommand(command, args...)
			}
			primary := fixtureFile("setup.exe", "setup")
			action := catalog.InstallerItem{Type: "exe", Location: primary.Location, Hash: primary.Hash}
			if tc.extra {
				action.AdditionalFiles = []catalog.FileRef{fixtureFile("layout.xml", "setup")}
			}
			item := catalog.Item{DisplayName: "Editor", BlockingApps: []string{"editor.exe"}, Installer: action, Uninstaller: action}
			wantLaunches := 1
			if tc.action == "update" {
				item.PreScript = "exit 0"
				wantLaunches++
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tc.extra || r.URL.Path == "/layout.xml" {
					running.Store(true)
				}
				fmt.Fprint(w, "setup")
			}))
			defer server.Close()
			run := func() Result { return InstallResult(item, tc.action, server.URL+"/", cache, false) }
			if got := run(); got.Outcome != OutcomeSkipped || got.Evidence.Blocker != "editor.exe" || got.Evidence.Started || got.ErrorCode != CodeBlockingAppRunning || !strings.Contains(got.Message, "editor.exe") || launches != 0 {
				t.Fatalf("late blocker: %+v, launches=%d", got, launches)
			}
			running.Store(false)
			if got := run(); got.Outcome != OutcomeSucceeded || launches != wantLaunches {
				t.Fatalf("after closing blocker: %+v, launches=%d", got, launches)
			}
		})
	}
}
