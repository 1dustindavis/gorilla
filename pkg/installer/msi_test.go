package installer

import (
	"errors"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/subprocess"
)

func TestResolveMSIProduct(t *testing.T) {
	const code = "{4BB76213-C480-4B66-BB00-5D66FC791F09}"
	lookupErr := errors.New("lookup failed")
	installed := func(product string) (bool, error) {
		if product == "unknown" {
			return false, lookupErr
		}
		return product != "advertised", nil
	}
	u := catalog.InstallerItem{Type: "msi", ProductCode: strings.ToLower(code)}
	if got, err := resolveMSIProduct(u, nil, installed); err != nil || got != code {
		t.Fatalf("product lookup = %q, %v", got, err)
	}
	u = catalog.InstallerItem{Type: "msi", UpgradeCode: strings.ToLower(code)}
	for _, tc := range []struct {
		name     string
		products []string
		err      error
		want     string
	}{
		{"one installed", []string{"advertised", "first"}, nil, "first"},
		{"no matches", nil, nil, ""},
		{"advertised only", []string{"advertised"}, nil, ""},
		{"ambiguous", []string{"first", "second"}, nil, ""},
		{"incomplete enumeration", []string{"first"}, lookupErr, ""},
		{"incomplete state", []string{"first", "unknown"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			related := func(upgrade string) ([]string, error) {
				if upgrade != code {
					t.Fatalf("upgrade code = %q", upgrade)
				}
				return tc.products, tc.err
			}
			got, err := resolveMSIProduct(u, related, installed)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestInvalidMSIUninstaller(t *testing.T) {
	const code = "{4BB76213-C480-4B66-BB00-5D66FC791F09}"
	for _, u := range []catalog.InstallerItem{
		{Type: "exe", ProductCode: code},
		{Type: "msi", ProductCode: code, UpgradeCode: code},
		{Type: "msi", ProductCode: code + " /quiet"},
		{Type: "msi", UpgradeCode: "invalid"},
		{Type: "msi", UpgradeCode: code, Location: "file.msi"},
		{Type: "msi", ProductCode: code, Hash: "abc"},
		{Type: "msi", ProductCode: code, Arguments: []string{"/qn"}},
		{Type: "msi", ProductCode: code, PackageID: "app"},
		{Type: "msi", ProductCode: code, AdditionalFiles: []catalog.FileRef{fixtureFile("settings.xml", "config")}},
		{Type: "msi", UpgradeCode: code, AdditionalFiles: []catalog.FileRef{fixtureFile("settings.xml", "config")}},
	} {
		item := catalog.Item{Uninstaller: u}
		if item.CanUninstall() {
			t.Fatalf("offered removal for %#v", u)
		}
		_, err := uninstallItemResultWithRunner(item, "", t.TempDir(), func(string, []string) (subprocess.Result, error) {
			t.Fatal("unexpected uninstall command")
			return subprocess.Result{}, nil
		})
		if resultErrorCode(err, "") != "invalid_uninstall_definition" {
			t.Fatalf("unexpected error for %#v: %v", u, err)
		}
	}
}
