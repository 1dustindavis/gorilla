//go:build windows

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

	host := value.Host
	urlPath := value.Path
	if isDriveHost(host) {
		return filepath.FromSlash(host + "/" + strings.TrimPrefix(urlPath, "/")), nil
	}

	if host != "" && !strings.EqualFold(host, "localhost") {
		if strings.ContainsAny(host, `:/\`) {
			return "", errors.New("file URL has an invalid UNC host")
		}
		if urlPath == "" || urlPath == "/" {
			return "", errors.New("UNC file URL must include a share")
		}
		return `\\` + host + filepath.FromSlash("/"+strings.TrimPrefix(urlPath, "/")), nil
	}

	if len(urlPath) >= 3 && urlPath[0] == '/' && isDriveLetter(urlPath[1]) && urlPath[2] == ':' {
		urlPath = urlPath[1:]
	}
	filePath := filepath.FromSlash(urlPath)
	if !filepath.IsAbs(filePath) || filepath.VolumeName(filePath) == "" {
		return "", errors.New("file URL must use an absolute drive or UNC path")
	}
	return filePath, nil
}

func isDriveHost(value string) bool {
	return len(value) == 2 && isDriveLetter(value[0]) && value[1] == ':'
}

func isDriveLetter(value byte) bool {
	return value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z'
}
