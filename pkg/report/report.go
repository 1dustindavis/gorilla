package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/manifest"
	"github.com/1dustindavis/gorilla/pkg/process"
)

const timestampLayout = "2006-01-02 15:04:05 -0700"

const outcomePlanned installer.Outcome = "planned"

type ItemResult struct {
	ItemName  string
	Action    string
	Outcome   installer.Outcome
	Restart   installer.Restart `json:",omitempty"`
	ErrorCode string            `json:",omitempty"`
}

// Report describes the latest managed run. The legacy item lists keep their
// catalog item representation. Results describes execution for every item,
// including items for which no catalog definition could be resolved.
type Report struct {
	history *history
	manifest.Trace
	FailedCatalog    string `json:",omitempty"`
	Manifest         string
	Catalog          []string
	StartTime        string `json:",omitempty"`
	CurrentUser      string `json:",omitempty"`
	HostName         string `json:",omitempty"`
	EndTime          string `json:",omitempty"`
	InstalledItems   []catalog.Item
	UninstalledItems []catalog.Item
	CheckOnly        bool `json:",omitempty"`
	Results          []ItemResult
	RunErrorCode     string `json:",omitempty"`
}

func Start(manifest string, catalogs []string, checkOnly bool) *Report {
	r := &Report{
		Manifest:  manifest,
		Catalog:   slices.Clone(catalogs),
		CheckOnly: checkOnly,
		Results:   []ItemResult{},
	}
	if !checkOnly {
		r.StartTime = time.Now().UTC().Format(timestampLayout)
		if current, err := user.Current(); err == nil {
			r.CurrentUser = current.Username
		}
		r.HostName, _ = os.Hostname()
	}
	return r
}

func (r *Report) Record(results []process.ItemResult) {
	for _, entry := range results {
		if r.history != nil {
			r.history.record(entry)
		}
		result := entry.Result
		outcome := result.Outcome
		if r.CheckOnly && outcome == installer.OutcomeSucceeded {
			outcome = outcomePlanned
		}
		r.Results = append(r.Results, ItemResult{
			ItemName:  entry.ItemName,
			Action:    result.Action,
			Outcome:   outcome,
			Restart:   result.Restart,
			ErrorCode: result.ErrorCode,
		})
		if entry.Item == nil || result.Outcome != installer.OutcomeSucceeded {
			continue
		}
		switch result.Action {
		case "install", "update":
			r.InstalledItems = append(r.InstalledItems, *entry.Item)
		case "uninstall":
			r.UninstalledItems = append(r.UninstalledItems, *entry.Item)
		}
	}
}

// Save encodes the complete report before opening the destination.
func (r *Report) Save(appDataPath string) error {
	r.EndTime = time.Now().UTC().Format(timestampLayout)
	data, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode GorillaReport.json: %w", err)
	}

	if appDataPath == "" {
		appDataPath = filepath.Join(os.Getenv("ProgramData"), "gorilla")
	}
	path := filepath.Join(appDataPath, "GorillaReport.json")
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("write report %s: %w", path, err)
	}
	return nil
}

func (r *Report) Print(out io.Writer) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "    ")
	return encoder.Encode(r)
}
