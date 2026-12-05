//go:build windows

package service

import (
	"os"

	"golang.org/x/sys/windows"
)

func preserveManifestPermissions(candidate *os.File, path string) error {
	destination, err := windowsNativeFilePath(path)
	if err != nil {
		return err
	}
	descriptor, err := windows.GetNamedSecurityInfo(destination, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}

	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	information := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		information |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	source, err := windowsNativeFilePath(candidate.Name())
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(source, windows.SE_FILE_OBJECT, information, nil, nil, dacl, nil)
}
