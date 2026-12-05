//go:build !windows

package service

import "os"

func replaceFile(source, destination string) error {
	return os.Rename(source, destination)
}

func preserveManifestPermissions(candidate *os.File, path string) error {
	file, err := os.Stat(path)
	if err != nil {
		return err
	}
	return candidate.Chmod(file.Mode().Perm())
}
