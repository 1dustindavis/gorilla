package download

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

var (
	// A package level copy of our config for the `download` package to reference
	downloadCfg config.Configuration
)

// SetConfig accepts a configuration struct that all functions in the `download` package will use
func SetConfig(cfg config.Configuration) {
	downloadCfg = cfg
}

// File downloads a provided url to the file path specified.
func File(file string, url string) error {
	// Get the absolute file path
	_, fileName := path.Split(url)
	absPath := filepath.Join(file, fileName)
	return downloadToFile(filepath.Clean(absPath), url, "", false)
}

// StatusError reports an unsuccessful repository HTTP response.
type StatusError struct {
	StatusCode int
	requestURL string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s : Download status code: %d", e.requestURL, e.StatusCode)
}

// Get downloads a URL and returns its entire body in memory. HTTP connection
// setup, TLS handshakes, and response headers have 10-second bounds. The body
// transfer has no size limit or total timeout. Only HTTP 200 is accepted.
func Get(url string) ([]byte, error) {
	body, err := openDownload(url)
	if err != nil {
		return nil, err
	}
	defer body.Close()

	responseBody, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	return responseBody, nil
}

func openDownload(url string) (io.ReadCloser, error) {
	parsedURL, err := neturl.Parse(url)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(parsedURL.Scheme, "file") {
		filePath, err := fileURLPath(parsedURL)
		if err != nil {
			return nil, err
		}
		return os.Open(filePath)
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	// Declare the http client
	var client *http.Client

	// If TLSAuth is true, configure server and client certs
	if downloadCfg.TLSAuth {
		// Load	the client certificate and private key
		clientCert, err := tls.LoadX509KeyPair(downloadCfg.TLSClientCert, downloadCfg.TLSClientKey)
		if err != nil {
			return nil, err
		}

		// Load server certificates
		serverCert, err := os.ReadFile(downloadCfg.TLSServerCert)
		if err != nil {
			return nil, err
		}
		caCertPool := x509.NewCertPool()
		caCertPool.AppendCertsFromPEM(serverCert)

		// Setup the tls configuration
		tlsConfig := &tls.Config{
			Certificates: []tls.Certificate{clientCert},
			RootCAs:      caCertPool,
			// Insecure, but might need to be an option for odd configurations in the future
			// Renegotiation: tls.RenegotiateFreelyAsClient,
		}

		// Setup the http client
		client = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: tlsConfig,
				DialContext: (&net.Dialer{
					Timeout:   10 * time.Second,
					KeepAlive: 10 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			},
		}
	} else {
		// Setup our http client without tls auth
		transport := &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 10 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}

		// Create the client using our custom transport
		client = &http.Client{Transport: transport}
	}

	// If we have a user and pass, configure basic auth
	if downloadCfg.AuthUser != "" && downloadCfg.AuthPass != "" {
		req.SetBasicAuth(downloadCfg.AuthUser, downloadCfg.AuthPass)
	}

	// Actually send the request, using the client we setup
	// Storing the response in resp
	resp, err := client.Do(req)

	if err != nil {
		return nil, err
	}

	// Check that the request was successful
	if resp.StatusCode != 200 {
		_ = resp.Body.Close()
		return nil, &StatusError{StatusCode: resp.StatusCode, requestURL: url}
	}
	return resp.Body, nil
}

// Verify compares a provided hash to the actual hash of a file
func Verify(file string, sha string) bool {
	f, err := os.Open(file)
	if err != nil {
		gorillalog.Warn("Unable to open file:", err)
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		gorillalog.Warn("Unable to verify hash due to IO error:", err)
		return false
	}
	shaHash := hex.EncodeToString(h.Sum(nil))
	if shaHash != strings.ToLower(sha) {
		gorillalog.Debug("File hash does not match expected value:", file)
		return false
	}
	return true
}

// IfNeeded checks the destination against the required SHA-256 hash. If the
// file is absent or does not match, it streams a candidate beside the
// destination and atomically publishes it only after the expected hash
// matches. An empty hash never verifies a package.
func IfNeeded(absFile string, url string, hash string) bool {
	// If the file exists, check the hash
	var verified = false
	if _, err := os.Stat(absFile); err == nil {
		verified = Verify(absFile, hash)
	}

	// If hash failed, download the installer
	if !verified {
		gorillalog.Info("Downloading", url, "to", absFile)
		err := downloadToFile(absFile, url, hash, true)
		if err != nil {
			gorillalog.Warn("Unable to retrieve package:", url, err)
			return verified
		}
		verified = true
	}

	// return the status of verified
	return verified
}
