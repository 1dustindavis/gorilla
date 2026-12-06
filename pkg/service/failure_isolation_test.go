package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/appcatalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/download"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/managedrun"
)

func TestManagedRunReconciliationAuthenticatesBeforeExecution(t *testing.T) {
	repo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "repo-user" || password != "repo-password" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/manifests/main.yaml" {
			t.Errorf("unexpected manifest request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, "name: main\nmanaged_uninstalls:\n  - Example\n")
	}))
	defer repo.Close()

	// Simulate the first repository read in a freshly started process.
	download.SetConfig(config.Configuration{})
	t.Cleanup(func() { download.SetConfig(config.Configuration{}) })
	cfg := config.Configuration{
		AppDataPath: t.TempDir(),
		Manifest:    "main",
		URL:         repo.URL + "/",
		AuthUser:    "repo-user",
		AuthPass:    "repo-password",
	}
	if err := addServiceManagedInstalls(cfg, []string{"Example"}); err != nil {
		t.Fatal(err)
	}
	ran := false
	if _, err := executeCommand(cfg, Command{Action: actionRun}, func(cfg config.Configuration) (managedrun.RunResult, error) {
		ran = true
		selected, err := listServiceManagedInstalls(cfg)
		if err != nil {
			return managedrun.RunResult{}, err
		}
		if len(selected) != 0 {
			t.Errorf("administrator removal policy did not clear selection: %v", selected)
		}
		return managedrun.RunResult{}, nil
	}); err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if !ran {
		t.Fatal("first run never reached execution")
	}
}

func TestVerificationFailurePreservesKnownExecutionFailure(t *testing.T) {
	execution := installer.Result{Outcome: installer.OutcomeFailed, ErrorCode: "installer_failed", Message: "Installer exited unsuccessfully"}
	result := verifyManagedItemResultFromDetails(config.Configuration{}, actionInstallItem, "Example", execution, nil, errors.New("repository unavailable"))
	if result.Outcome != appcatalog.Failed || result.Code != "execution_failed" ||
		result.DetailCode != execution.ErrorCode || result.Message != execution.Message {
		t.Fatalf("verification failure obscured execution failure: %+v", result)
	}
}

func TestIconPanicsLeaveOtherIconJobsUsable(t *testing.T) {
	original := iconResolve
	t.Cleanup(func() { iconResolve = original })
	iconResolve = func(_, _, source string) (string, error) {
		if source == "bad.png" {
			panic("icon resolver failed")
		}
		return source, nil
	}

	details := make([]optionalItemDetails, maxConcurrentIconResolutions+1)
	for i := 0; i < len(details)-1; i++ {
		details[i].iconSource = "bad.png"
	}
	details[len(details)-1].iconSource = "good.png"

	resolveOptionalIcons(config.Configuration{}, details)

	for i, item := range details {
		want := ""
		if i == len(details)-1 {
			want = "good.png"
		}
		if item.Contract.IconPath != want {
			t.Errorf("icon path %d = %q, want %q", i, item.Contract.IconPath, want)
		}
	}
}
