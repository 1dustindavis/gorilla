//go:build windows

package service

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	"golang.org/x/sys/windows"
)

func TestServiceLocalManifestReplacementPreservesDACL(t *testing.T) {
	for _, test := range []struct {
		name      string
		protected bool
		longPath  bool
	}{
		{name: "inherited"},
		{name: "protected", protected: true},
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
			before := manifestDACLSddl(t, path)

			if err := addServiceManagedInstalls(cfg, []string{"New"}); err != nil {
				t.Fatal(err)
			}

			items, err := listServiceManagedInstalls(cfg)
			if err != nil || !reflect.DeepEqual(items, []string{"Keep", "New"}) {
				t.Fatalf("replacement contents = %v, error = %v", items, err)
			}
			if after := manifestDACLSddl(t, path); after != before {
				t.Fatalf("replacement DACL = %q, want %q", after, before)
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

func manifestDACLSddl(t *testing.T, path string) string {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return descriptor.String()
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
