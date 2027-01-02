package report

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Quarantine only confirmed corruption, under the managed execution lock.
// Acquire sharing guards on every existing file before moving anything.
// SQLite readers cannot open the database while these handles are held.
// Move the main file last, and leave a staging directory if interrupted so
// the next start finishes the reset before SQLite can open any remaining files.
func quarantine(path string) error {
	staging := path + ".recovering"
	archived := path + ".corrupt"
	err := moveCorruptFiles(path, staging)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(archived); err != nil {
		return err
	}
	return os.Rename(staging, archived)
}

func moveCorruptFiles(path, staging string) error {
	var files []string
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		file := path + suffix
		name, err := windows.UTF16PtrFromString(file)
		if err != nil {
			return err
		}
		// Share DELETE for renaming, but deny other readers and writers.
		handle, err := windows.CreateFile(name, windows.GENERIC_READ,
			windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL, 0)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			continue
		}
		if err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		files = append(files, file)
	}
	if err := os.Mkdir(staging, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	for i := len(files) - 1; i >= 0; i-- {
		if err := os.Rename(files[i], filepath.Join(staging, filepath.Base(files[i]))); err != nil {
			return err
		}
	}
	return nil
}
