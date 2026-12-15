package service

import (
	"errors"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/appcatalog"
	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/installer"
)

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
