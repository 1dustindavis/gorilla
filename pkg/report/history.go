package report

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/process"
	"github.com/1dustindavis/gorilla/pkg/status"
	"github.com/1dustindavis/gorilla/pkg/version"
)

// Keep the export allowlist separate from legacy reports. In particular,
// never serialize catalog definitions, command output or error messages.
type metadata struct {
	ID        string `json:"run_id"`
	Seq       int64  `json:"seq,omitempty"`
	Source    string `json:"source"`
	Scope     string `json:"scope"`
	Version   string `json:"client_version"`
	Operation string `json:"operation_id,omitempty"`
	Requested string `json:"requested_item,omitempty"`
	Action    string `json:"requested_action,omitempty"`
}

type itemRecord struct {
	Ordinal  int                  `json:"ordinal"`
	Name     string               `json:"item_name"`
	Action   string               `json:"action"`
	Target   string               `json:"target_version,omitempty"`
	Checked  int64                `json:"checked_at,omitempty"`
	State    status.ObservedState `json:"observed_state,omitempty"`
	Version  *string              `json:"observed_version,omitempty"`
	Needed   *int                 `json:"action_needed,omitempty"`
	Outcome  installer.Outcome    `json:"outcome"`
	Code     string               `json:"error_code,omitempty"`
	Blocker  string               `json:"blocker,omitempty"`
	Restart  installer.Restart    `json:"restart,omitempty"`
	Launched int                  `json:"installer_started"`
	Duration *int64               `json:"duration_ms,omitempty"`
}

type completion struct {
	State    string `json:"state"`
	Code     string `json:"run_error_code,omitempty"`
	Count    int    `json:"result_count"`
	Exported int    `json:"exported_count"`
	Duration int64  `json:"duration_ms"`
}

type history struct {
	metadata
	start      time.Time
	end        time.Time
	items      []itemRecord
	completion completion
	dir        string
	jsonl      bool
}

func (h *history) record(entry process.ItemResult) {
	r := entry.Result
	e := r.Evidence
	i := itemRecord{Ordinal: len(h.items) + 1, Name: entry.ItemName, Action: r.Action, Outcome: r.Outcome, Code: r.ErrorCode, Restart: r.Restart, Blocker: e.Blocker}
	if entry.Item != nil && r.Action != "uninstall" {
		i.Target = entry.Item.Version
	}
	if e.Started {
		i.Launched = 1
	}
	if e.Duration > 0 {
		ms := e.Duration.Milliseconds()
		i.Duration = &ms
	}
	if o := e.Observation; !o.CheckedAtUTC.IsZero() {
		i.Checked = o.CheckedAtUTC.Unix()
		i.State = o.State
		i.Version = o.InstalledVersion
		if o.State != status.DetectionFailed && o.DetailCode != "no_check" {
			needed := 0
			if o.ActionNeeded {
				needed = 1
			}
			i.Needed = &needed
		}
	}
	h.items = append(h.items, i)
}

func warn(output string, err error) {
	if err != nil {
		gorillalog.Warn("Unable to write", output, err)
	}
}

// BeginHistory and FinishHistory run inside the existing managed lock. No
// transaction or database handle spans downloads, scripts or installers.
func (r *Report) BeginHistory(cfg config.Configuration, service bool, item, action string) {
	if r.CheckOnly || cfg.AppDataPath == "" || !historySupported {
		return
	}
	h := &history{dir: filepath.Join(cfg.AppDataPath, "reporting"), jsonl: cfg.ReportingJSONL, start: time.Now()}
	if err := prepareDirectory(h.dir); err != nil {
		warn("reporting directory", err)
		return
	}
	h.metadata = metadata{ID: rand.Text(), Source: "cli", Scope: "full", Version: version.Version().Version}
	if service {
		h.Source = "service"
	}
	if action != "" {
		h.Scope = "targeted"
		h.Requested = item
		h.Action = action
		h.Operation = cfg.OperationID
	}
	r.history = h
	warn("history start", h.persist(true))
	if h.jsonl {
		warn("JSONL start", h.emit("start", nil, nil, h.start))
	}
}

func (r *Report) FinishHistory() {
	h := r.history
	if h == nil {
		return
	}
	r.history = nil
	h.end = time.Now()
	c := completion{State: "complete", Code: r.RunErrorCode, Count: len(h.items), Duration: h.end.Sub(h.start).Milliseconds()}
	if c.Code != "" {
		c.State = "failed"
	}
	for _, i := range h.items {
		if i.Restart == installer.RestartInitiated {
			c.State = "interrupted"
		}
	}
	h.completion = c
	if h.Seq != 0 {
		warn("history finish", h.persist(false))
	}
	if h.jsonl {
		warn("JSONL finish", h.export())
	}
}

func (h *history) export() error {
	for idx := range h.items {
		i := &h.items[idx]
		if h.Scope == "full" && h.completion.State == "complete" && i.Outcome == installer.OutcomeAlreadyCurrent {
			continue
		}
		h.completion.Exported++
		if err := h.emit("item", i, nil, h.end); err != nil {
			return err
		}
	}
	return h.emit("finish", nil, &h.completion, h.end)
}

const maxLog = 10 << 20

func (h *history) emit(kind string, item *itemRecord, finish *completion, ts time.Time) error {
	// Only one of item and finish is present. Marshal separately to avoid
	// conflicting embedded names such as duration_ms.
	type event struct {
		Schema int    `json:"schema"`
		Event  string `json:"event"`
		Time   int64  `json:"ts"`
		metadata
	}
	header := event{1, kind, ts.Unix(), h.metadata}
	var record any = header
	if item != nil {
		record = struct {
			event
			*itemRecord
		}{header, item}
	}
	if finish != nil {
		record = struct {
			event
			*completion
		}{header, finish}
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return appendLine(filepath.Join(h.dir, "events.jsonl"), append(data, '\n'), maxLog)
}

func appendLine(path string, data []byte, limit int64) error {
	if int64(len(data)) > limit {
		return errors.New("event exceeds log limit")
	}
	info, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info != nil && info.Size()+int64(len(data)) > limit {
		if err := os.Rename(path+".1", path+".2"); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := f.Write(data)
	if err == nil && n != len(data) {
		err = fmt.Errorf("short event write: %d bytes", n)
	}
	return errors.Join(err, f.Close())
}
