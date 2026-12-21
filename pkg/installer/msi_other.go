//go:build !windows

package installer

import (
	"errors"
	"os/exec"
)

func quoteMSIProperties(*exec.Cmd) {}

func relatedMSIProducts(string) ([]string, error) {
	return nil, errors.New("MSI lookup requires Windows")
}

func machineMSIInstalled(string) (bool, error) {
	return false, errors.New("MSI lookup requires Windows")
}

func setRestartMarker() error { return nil }
