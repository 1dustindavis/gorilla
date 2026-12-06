package download

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var (
	downloadMkdirAll  = os.MkdirAll
	downloadCreateTmp = os.CreateTemp
	downloadOpen      = openDownload
	downloadCopy      = io.Copy
	downloadSync      = func(file *os.File) error { return file.Sync() }
	downloadClose     = func(file *os.File) error { return file.Close() }
	downloadRemove    = os.Remove
	downloadPublish   = replaceDownloadedFile
)

// downloadToFile streams a URL into a same-directory candidate. When
// verifyHash is true, the candidate is published only after its SHA-256 hash
// matches expectedHash.
func downloadToFile(destination, url, expectedHash string, verifyHash bool) (returnErr error) {
	directory := filepath.Dir(destination)
	if err := downloadMkdirAll(directory, 0755); err != nil {
		return fmt.Errorf("create download directory %s: %w", directory, err)
	}

	candidate, err := downloadCreateTmp(directory, "."+filepath.Base(destination)+".download-*")
	if err != nil {
		return fmt.Errorf("create download candidate for %s: %w", destination, err)
	}
	candidatePath := candidate.Name()
	candidateOpen := true
	defer func() {
		if candidateOpen {
			_ = candidate.Close()
		}
		if cleanupErr := downloadRemove(candidatePath); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
			cleanupErr = fmt.Errorf("remove download candidate %s: %w", candidatePath, cleanupErr)
			if returnErr == nil {
				returnErr = cleanupErr
			} else {
				returnErr = errors.Join(returnErr, cleanupErr)
			}
		}
	}()

	if err := candidate.Chmod(0644); err != nil {
		return fmt.Errorf("set download candidate permissions: %w", err)
	}

	source, err := downloadOpen(url)
	if err != nil {
		return err
	}

	hasher := sha256.New()
	_, copyErr := downloadCopy(io.MultiWriter(candidate, hasher), source)
	closeSourceErr := source.Close()
	if copyErr != nil {
		return fmt.Errorf("stream download %s: %w", url, copyErr)
	}
	if closeSourceErr != nil {
		return fmt.Errorf("close download %s: %w", url, closeSourceErr)
	}

	if verifyHash {
		actualHash := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actualHash, expectedHash) {
			return fmt.Errorf("download hash mismatch for %s", destination)
		}
	}

	if err := downloadSync(candidate); err != nil {
		return fmt.Errorf("flush download candidate: %w", err)
	}
	closeErr := downloadClose(candidate)
	if closeErr != nil {
		return fmt.Errorf("close download candidate: %w", closeErr)
	}
	candidateOpen = false

	if err := downloadPublish(candidatePath, destination); err != nil {
		return fmt.Errorf("publish download %s: %w", destination, err)
	}
	return nil
}
