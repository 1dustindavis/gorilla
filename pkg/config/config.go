package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"

	"github.com/1dustindavis/gorilla/pkg/version"
)

var (
	// Define flag defaults
	aboutArg          bool
	aboutDefault      = false
	configArg         string
	configDefault     = filepath.Join(os.Getenv("ProgramData"), "gorilla/config.yaml")
	debugArg          bool
	debugDefault      = false
	helpArg           bool
	helpDefault       = false
	verboseArg        bool
	verboseDefault    = false
	runSummaryArg     bool
	checkOnlyArg      bool
	checkOnlyDefault  = false
	versionArg        bool
	versionDefault    = false
	serviceArg        bool
	serviceDefault    = false
	serviceCmdArg     string
	serviceCmdDefault = ""
	serviceInstallArg bool
	serviceRemoveArg  bool
	serviceStartArg   bool
	serviceStopArg    bool
	serviceStatusArg  bool

	// e2eIdentityArg is an internal test seam used by the
	// source-built Windows E2E harness. It is intentionally omitted from usage.
	e2eIdentityArg string

	// Use a fake function so we can override when testing
	osExit = os.Exit
)

const (
	CanonicalServiceName     = "gorilla"
	CanonicalServicePipeName = "gorilla-service"
)

const usage = `
Gorilla - Munki-like Application Management for Windows
https://github.com/1dustindavis/gorilla

Usage: gorilla.exe [options]

Options:
-c, -config         path to configuration file in yaml format
-C, -checkonly	    enable check only mode
-run-summary        write a standalone managed run summary as JSON to stdout
-v, -verbose        enable verbose output
-d, -debug          enable debug output
-a, -about          displays the version number and other build info
-V, -version        display the version number
-s, -service        Windows Service Control Manager entry point
-S, -servicecmd     send a command to a running Gorilla service (GetExecutionStatus|ListOptionalInstalls|InstallItem:itemName|RemoveItem:itemName|StreamOperationStatus:operationId)
-serviceinstall     install Gorilla as a Windows service
-serviceremove      remove Gorilla Windows service
-servicestart       start Gorilla Windows service
-servicestop        stop Gorilla Windows service
-servicestatus      show Windows service status (run elevated)
-h, -help           display this help message

Inspect facts for conditional assignments:
  gorilla facts [-c <path>] [--json]

Repository administration:
  gorilla admin validate [--repo <path>]
  gorilla admin build [--repo <path>]
  gorilla admin cleanup [--repo <path>] [--keep N] [--apply]

`

// Configuration stores all of the possible parameters a config file could contain
type Configuration struct {
	URL            string   `yaml:"url"`
	URLPackages    string   `yaml:"url_packages"`
	Manifest       string   `yaml:"manifest"`
	LocalManifests []string `yaml:"local_manifests,omitempty"`
	Catalogs       []string `yaml:"catalogs"`
	AppDataPath    string   `yaml:"app_data_path"`
	Verbose        bool     `yaml:"verbose,omitempty"`
	Debug          bool     `yaml:"debug,omitempty"`
	CheckOnly      bool     `yaml:"checkonly,omitempty"`
	AuthUser       string   `yaml:"auth_user,omitempty"`
	AuthPass       string   `yaml:"auth_pass,omitempty"`
	TLSAuth        bool     `yaml:"tls_auth,omitempty"`
	TLSClientCert  string   `yaml:"tls_client_cert,omitempty"`
	TLSClientKey   string   `yaml:"tls_client_key,omitempty"`
	TLSServerCert  string   `yaml:"tls_server_cert,omitempty"`
	ReportingJSONL bool     `yaml:"reporting_jsonl,omitempty"`
	OperationID    string   `yaml:"-" json:"-"`
	RunSummary     bool     `yaml:"-" json:"-"`
	CachePath      string
	ServiceMode    bool `yaml:"service_mode,omitempty"`
	ServiceCommand string
	ServiceInstall bool
	ServiceRemove  bool
	ServiceStart   bool
	ServiceStop    bool
	ServiceStatus  bool
	// ServiceName and ServicePipeName are product identities, not supported
	// configuration. Tests may still construct Configuration values directly.
	ServiceName     string `yaml:"-"`
	ServiceInterval string `yaml:"service_interval,omitempty"`
	ServicePipeName string `yaml:"-"`

	// E2EIdentity carries the source E2E identity into the
	// installed service command line. It is never read from YAML.
	E2EIdentity string `yaml:"-"`

	ConfigPath string
}

func init() {
	// Define flag names and defaults here

	// About
	flag.BoolVar(&aboutArg, "about", aboutDefault, "")
	flag.BoolVar(&aboutArg, "a", aboutDefault, "")
	// Config
	flag.StringVar(&configArg, "config", configDefault, "")
	flag.StringVar(&configArg, "c", configDefault, "")
	// Debug
	flag.BoolVar(&debugArg, "debug", debugDefault, "")
	flag.BoolVar(&debugArg, "d", debugDefault, "")
	flag.BoolVar(&runSummaryArg, "run-summary", false, "")
	// Checkonly
	flag.BoolVar(&checkOnlyArg, "checkonly", checkOnlyDefault, "")
	flag.BoolVar(&checkOnlyArg, "C", checkOnlyDefault, "")
	// Help
	flag.BoolVar(&helpArg, "help", helpDefault, "")
	flag.BoolVar(&helpArg, "h", helpDefault, "")
	// Verbose
	flag.BoolVar(&verboseArg, "verbose", verboseDefault, "")
	flag.BoolVar(&verboseArg, "v", verboseDefault, "")
	// Version
	flag.BoolVar(&versionArg, "version", versionDefault, "")
	flag.BoolVar(&versionArg, "V", versionDefault, "")
	// Service mode
	flag.BoolVar(&serviceArg, "service", serviceDefault, "")
	flag.BoolVar(&serviceArg, "s", serviceDefault, "")
	// Service command
	flag.StringVar(&serviceCmdArg, "servicecmd", serviceCmdDefault, "")
	flag.StringVar(&serviceCmdArg, "S", serviceCmdDefault, "")
	// Service install/remove/start/stop
	flag.BoolVar(&serviceInstallArg, "serviceinstall", false, "")
	flag.BoolVar(&serviceRemoveArg, "serviceremove", false, "")
	flag.BoolVar(&serviceStartArg, "servicestart", false, "")
	flag.BoolVar(&serviceStopArg, "servicestop", false, "")
	flag.BoolVar(&serviceStatusArg, "servicestatus", false, "")
	flag.StringVar(&e2eIdentityArg, "integration-test-service-identity", "", "")
}

func parseArguments() (string, bool, bool, bool) {
	if helpArg {
		version.Print()
		fmt.Print(usage)
		osExit(0)
	}
	if versionArg {
		version.Print()
		osExit(0)
	}
	if aboutArg {
		version.PrintFull()
		osExit(0)
	}

	return configArg, verboseArg, debugArg, checkOnlyArg
}

// Get parses the process arguments and loads the client configuration.
func Get() Configuration {
	flag.Parse()
	return FromFlags()
}

// ConfigPath returns the configured path after global flags have been parsed.
func ConfigPath() string { return configArg }

// RunSummaryRequested reports whether the global -run-summary flag is enabled.
func RunSummaryRequested() bool { return runSummaryArg }

// Read loads file settings and resolves the shared application data directory.
func Read(path string) (Configuration, error) {
	var cfg Configuration
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read configuration: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse configuration: %w", err)
	}
	if cfg.AppDataPath == "" {
		cfg.AppDataPath = filepath.Join(os.Getenv("ProgramData"), "gorilla")
	} else {
		cfg.AppDataPath = filepath.Clean(cfg.AppDataPath)
	}
	return cfg, nil
}

func validateManagedConfig(cfg Configuration) error {
	if cfg.Manifest == "" {
		return fmt.Errorf("manifest is required")
	}
	if cfg.URL == "" {
		return fmt.Errorf("url is required")
	}
	return nil
}

// FromFlags loads a managed configuration after command dispatch.
func FromFlags() Configuration {
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected argument:", flag.Arg(0))
		osExit(1)
		return Configuration{}
	}
	configPath, verbose, debug, checkonly := parseArguments()
	cfg, err := Read(configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		osExit(1)
	}

	serviceControlMode := serviceInstallArg || serviceRemoveArg || serviceStartArg || serviceStopArg || serviceStatusArg
	serviceClientMode := serviceCmdArg != ""

	// Normal run mode requires both manifest and URL.
	if !serviceControlMode && !serviceClientMode {
		if err := validateManagedConfig(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "invalid configuration %q: %v\n", configPath, err)
			osExit(1)
		}
	}

	// If URLPackages wasn't provided, use the repo URL when available.
	if cfg.URLPackages == "" && cfg.URL != "" {
		cfg.URLPackages = cfg.URL
	}

	// Set the verbosity
	if verbose && !cfg.Verbose {
		cfg.Verbose = true
	}

	// Set the debug and verbose
	if debug && !cfg.Debug {
		cfg.Debug = true
		cfg.Verbose = true
	}

	if checkonly && !cfg.CheckOnly {
		cfg.CheckOnly = true
	}
	if runSummaryArg && (cfg.CheckOnly || serviceControlMode || serviceClientMode || serviceArg) {
		fmt.Fprintln(os.Stderr, "-run-summary requires a standalone managed run without -checkonly")
		osExit(1)
		return Configuration{}
	}
	cfg.RunSummary = runSummaryArg
	cfg.ConfigPath = configPath
	cfg.ServiceMode = serviceArg
	cfg.ServiceCommand = serviceCmdArg
	cfg.ServiceInstall = serviceInstallArg
	cfg.ServiceRemove = serviceRemoveArg
	cfg.ServiceStart = serviceStartArg
	cfg.ServiceStop = serviceStopArg
	cfg.ServiceStatus = serviceStatusArg

	// Set the cache path
	cfg.CachePath = filepath.Join(cfg.AppDataPath, "cache")
	serviceManifestPath := filepath.Join(cfg.AppDataPath, "service-manifest.yaml")
	var hasServiceManifest bool
	for _, localManifest := range cfg.LocalManifests {
		if localManifest == serviceManifestPath {
			hasServiceManifest = true
			break
		}
	}
	if !hasServiceManifest {
		cfg.LocalManifests = append(cfg.LocalManifests, serviceManifestPath)
	}

	// Service and pipe names are fixed product identities. The only override is
	// an internal command-line seam for the source-built Windows E2E harness.
	cfg.ServiceName = CanonicalServiceName
	cfg.ServicePipeName = CanonicalServicePipeName
	if e2eIdentityArg != "" {
		cfg.ServiceName = e2eIdentityArg
		cfg.ServicePipeName = e2eIdentityArg
		cfg.E2EIdentity = e2eIdentityArg
	}
	if cfg.ServiceInterval == "" {
		cfg.ServiceInterval = "1h"
	}

	return cfg
}
