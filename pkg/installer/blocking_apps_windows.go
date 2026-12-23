//go:build windows

package installer

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Take a fresh machine-wide snapshot for each action. A previous installer
// may have started or stopped a process since the last check.
func runningBlockingApp(names map[string]bool) (string, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(snapshot)

	var process windows.ProcessEntry32
	process.Size = uint32(unsafe.Sizeof(process))
	for err = windows.Process32First(snapshot, &process); err == nil; err = windows.Process32Next(snapshot, &process) {
		image := windows.UTF16ToString(process.ExeFile[:])
		if names[processName(image)] {
			return image, nil
		}
	}
	if err == windows.ERROR_NO_MORE_FILES {
		return "", nil
	}
	return "", err
}
