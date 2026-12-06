//go:build !windows

package download

import "os"

func replaceDownloadedFile(source, destination string) error {
	return os.Rename(source, destination)
}
