//go:build windows

package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	"golang.org/x/sys/windows"
)

func TestServiceLocalManifestReplacementPreservesWindowsAccess(t *testing.T) {
	for _, test := range []struct {
		name           string
		protected      bool
		labelled       bool
		alternateOwner bool
		longPath       bool
	}{
		{name: "inherited"},
		{name: "protected DACL", protected: true},
		{name: "mandatory integrity label", labelled: true},
		{name: "owner", alternateOwner: true},
		{name: "long path", longPath: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			appData := t.TempDir()
			if test.longPath {
				appData = filepath.Join(appData, strings.Repeat("a", 140), strings.Repeat("b", 140))
			}
			cfg := config.Configuration{AppDataPath: appData}
			if err := addServiceManagedInstalls(cfg, []string{"Keep"}); err != nil {
				t.Fatal(err)
			}

			path, err := windowsNativeFilePath(serviceLocalManifestPath(cfg))
			if err != nil {
				t.Fatal(err)
			}
			if test.protected {
				protectManifestDACL(t, path)
			}
			if test.labelled {
				labelManifest(t, path)
			}
			if test.alternateOwner {
				changeManifestOwner(t, path)
			}
			before, err := readManifestProtection(path)
			if err != nil {
				t.Fatal(err)
			}
			if test.protected && !before.protected {
				t.Fatal("test requires a protected DACL")
			}
			if test.labelled && before.label == nil {
				t.Fatal("test requires an explicit mandatory integrity label")
			}

			if err := addServiceManagedInstalls(cfg, []string{"New"}); err != nil {
				t.Fatal(err)
			}

			items, err := listServiceManagedInstalls(cfg)
			if err != nil || !reflect.DeepEqual(items, []string{"Keep", "New"}) {
				t.Fatalf("replacement contents = %v, error = %v", items, err)
			}
			after, err := readManifestProtection(path)
			if err != nil {
				t.Fatal(err)
			}
			same, err := before.matches(after)
			if err != nil || !same {
				t.Fatalf("replacement did not preserve Windows ownership, DACL, and integrity label: %v", err)
			}
		})
	}
}

func protectManifestDACL(t *testing.T, path string) {
	t.Helper()
	identity, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + identity.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func labelManifest(t *testing.T, path string) {
	t.Helper()
	descriptor, err := windows.SecurityDescriptorFromString("S:(ML;;NW;;;ME)")
	if err != nil {
		t.Fatal(err)
	}
	label, _, err := descriptor.SACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION,
		nil, nil, nil, label); err != nil {
		t.Fatal(err)
	}
}

func changeManifestOwner(t *testing.T, path string) {
	t.Helper()
	before, err := readManifestProtection(path)
	if err != nil {
		t.Fatal(err)
	}
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	otherOwner := tokenUser.User.Sid
	if before.owner.Equals(otherOwner) {
		otherOwner, err = windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION,
		otherOwner, nil, nil, nil); err != nil {
		if errors.Is(err, windows.ERROR_INVALID_OWNER) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Skipf("Windows test token cannot assign an alternate owner: %v", err)
		}
		t.Fatal(err)
	}
}

func TestServiceLocalManifestReplacementFailureKeepsPreviousFile(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	if err := addServiceManagedInstalls(cfg, []string{"Keep"}); err != nil {
		t.Fatal(err)
	}
	path := serviceLocalManifestPath(cfg)
	previous, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}

	// Allow ordinary reads and writes but prevent replacement by withholding
	// FILE_SHARE_DELETE from this open handle.
	handle, err := windows.CreateFile(pathPtr, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	err = addServiceManagedInstalls(cfg, []string{"New"})
	if err == nil || !strings.Contains(err.Error(), "replace manifest candidate") {
		t.Fatalf("expected replacement error with the manifest open, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, previous) {
		t.Fatalf("previous manifest changed: got %q, want %q, error = %v", after, previous, err)
	}
	entries, err := os.ReadDir(cfg.AppDataPath)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("expected only the previous manifest after failure, got %v, error = %v", entries, err)
	}
}

func TestServiceLocalManifestReplacementRejectsDifferentUnprotectedDACL(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	if err := addServiceManagedInstalls(cfg, []string{"Keep"}); err != nil {
		t.Fatal(err)
	}
	path, err := windowsNativeFilePath(serviceLocalManifestPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.SecurityDescriptorFromString(
		"D:(A;;FA;;;" + identity.User.Sid.String() + ")(A;;FR;;;BU)",
	)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	before, err := readManifestProtection(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.protected {
		t.Fatal("test requires inheritance to remain enabled")
	}

	err = addServiceManagedInstalls(cfg, []string{"New"})
	if err == nil || !strings.Contains(err.Error(), "custom unprotected manifest DACL") {
		t.Fatalf("expected fail-closed DACL error, got %v", err)
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil || !bytes.Equal(after, previous) {
		t.Fatalf("previous manifest changed: got %q, want %q, error = %v", after, previous, readErr)
	}
	afterProtection, readErr := readManifestProtection(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	same, compareErr := before.matches(afterProtection)
	if compareErr != nil || !same {
		t.Fatalf("previous manifest security changed: same=%t error=%v", same, compareErr)
	}
	entries, readErr := os.ReadDir(cfg.AppDataPath)
	if readErr != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("expected only the previous manifest after failure, got %v, error = %v", entries, readErr)
	}
}
