//go:build !windows

package download

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
)

func fileURLPath(value *url.URL) (string, error) {
	if value.User != nil {
		return "", errors.New("file URL must not include user information")
	}
	if value.Opaque != "" {
		return "", errors.New("file URL must use an absolute path")
	}
	if value.Host != "" && !strings.EqualFold(value.Host, "localhost") {
		return "", errors.New("file URL host is only supported on Windows")
	}

	filePath := filepath.FromSlash(value.Path)
	if !filepath.IsAbs(filePath) {
		return "", errors.New("file URL must use an absolute path")
	}
	return filePath, nil
}
