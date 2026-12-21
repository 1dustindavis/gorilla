package installer

import (
	"errors"
	"fmt"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

// An upgrade code can span multiple editions or architectures. Never pick
// a product by enumeration order or remove every member of a family.
func resolveMSIProduct(u catalog.InstallerItem, related func(string) ([]string, error), installed func(string) (bool, error)) (string, error) {
	code := strings.ToUpper(u.ProductCode)
	products := []string{code}
	if u.UpgradeCode != "" {
		code = strings.ToUpper(u.UpgradeCode)
		var err error
		products, err = related(code)
		if err != nil {
			return "", err
		}
	}
	var match string
	for _, product := range products {
		ok, err := installed(product)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		if match != "" {
			return "", fmt.Errorf("multiple machine-wide MSI products match %s, specify product_code", code)
		}
		match = product
	}
	if match == "" {
		return "", fmt.Errorf("no installed machine-wide MSI product matches %s", code)
	}
	return match, nil
}

type Restart string

const (
	RestartRequired  Restart = "required"
	RestartInitiated Restart = "initiated"
)

// Windows Installer reports these two successful outcomes as nonzero exits.
func msiRestart(err error) Restart {
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 3010:
			return RestartRequired
		case 1641:
			return RestartInitiated
		}
	}
	return ""
}

var markRestartRequired = setRestartMarker

func (r *Result) handleMSIExit(kind string, err error) error {
	if kind != "msi" || err == nil {
		return err
	}
	r.Restart = msiRestart(err)
	if r.Restart == "" {
		return err
	}
	gorillalog.Info(r.ItemName, "MSI", r.Action, "succeeded, restart", r.Restart, err)
	if markerErr := markRestartRequired(); markerErr != nil {
		gorillalog.Warn("Unable to record MSI restart requirement:", markerErr)
	}
	return nil
}
