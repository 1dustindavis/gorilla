package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1dustindavis/gorilla/pkg/catalog"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/process"
	"github.com/1dustindavis/gorilla/pkg/status"
)

const sampleName = "O'Brien – 東京"

func sample() process.ItemResult {
	observed := "1.0"
	return process.ItemResult{ItemName: sampleName, Item: &catalog.Item{Version: "2.0", PreScript: "secret-script", Installer: catalog.InstallerItem{Arguments: []string{"secret-argument"}}},
		Result: installer.Result{Action: "update", Outcome: installer.OutcomeSkipped, ErrorCode: installer.CodeBlockingAppRunning, Message: "secret-message", Evidence: installer.Evidence{
			Observation: status.Observation{State: status.UpdateAvailable, ActionNeeded: true, InstalledVersion: &observed, CheckedAtUTC: time.Now()}, Duration: 13 * time.Millisecond, Blocker: "Editor.exe",
		}}}
}

func readEvents(t *testing.T, dir string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret") || data[len(data)-1] != '\n' {
		t.Fatalf("unexpected export: %s", data)
	}
	var rows []map[string]any
	for line := range strings.Lines(string(data)) {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, event)
	}
	return rows
}

func TestHistoryExport(t *testing.T) {
	h := &history{metadata: metadata{Scope: "full", ID: "abc", Source: "cli", Version: "test"}, dir: t.TempDir(), start: time.Now(), jsonl: true}
	r := &Report{history: h}
	if err := h.emit("start", nil, nil, h.start); err != nil {
		t.Fatal(err)
	}
	current := sample()
	current.Result.Outcome = installer.OutcomeAlreadyCurrent
	r.Record([]process.ItemResult{current, sample(), {ItemName: "missing", Result: installer.Result{Action: "uninstall", Outcome: installer.OutcomeFailed}}})
	r.FinishHistory()
	rows := readEvents(t, h.dir)
	if len(rows) != 4 || rows[0]["event"] != "start" || rows[3]["event"] != "finish" || rows[3]["result_count"] != float64(3) || rows[3]["exported_count"] != float64(2) {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row["run_id"] != "abc" || row["schema"] != float64(1) || row["seq"] != nil {
			t.Fatal(row)
		}
	}
	i := rows[1]
	if i["item_name"] != sampleName || i["ordinal"] != float64(2) || i["observed_version"] != "1.0" || i["target_version"] != "2.0" || i["blocker"] != "Editor.exe" || i["action_needed"] != float64(1) || i["installer_started"] != float64(0) || i["duration_ms"] != float64(13) {
		t.Fatal(i)
	}
	if rows[2]["action_needed"] != nil || rows[2]["duration_ms"] != nil || rows[2]["target_version"] != nil {
		t.Fatal(rows[2])
	}
}

func TestRotateHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	for _, line := range []string{"a", "b", "c", "d"} {
		if err := appendLine(path, []byte(line+"\n"), 2); err != nil {
			t.Fatal(err)
		}
	}
	for suffix, want := range map[string]string{"": "d\n", ".1": "c\n", ".2": "b\n"} {
		got, err := os.ReadFile(path + suffix)
		if err != nil || string(got) != want {
			t.Fatalf("archive %s: %q %v", suffix, got, err)
		}
	}
}
