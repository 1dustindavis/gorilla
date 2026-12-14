//go:build !windows

package facts

import (
	"errors"
	"os"
)

func platform(*Snapshot) error                  { return errors.New("endpoint facts require Windows") }
func openTrusted(path string) (*os.File, error) { return os.Open(path) }
