package report

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/installer"
	"github.com/1dustindavis/gorilla/pkg/process"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func startRun(t *testing.T, cfg config.Configuration, service bool, target string) *Report {
	t.Helper()
	r := Start("secret-manifest", nil, false)
	action := ""
	if target != "" {
		action = "InstallItem"
	}
	r.BeginHistory(cfg, service, target, action)
	if r.history == nil || r.history.Seq == 0 {
		t.Fatal("no start row")
	}
	return r
}

func dbPath(cfg config.Configuration) string {
	return filepath.Join(cfg.AppDataPath, "reporting", "history.db")
}

func query(t *testing.T, cfg config.Configuration, sql string, want int) {
	t.Helper()
	db, err := open(dbPath(cfg), false)
	check(t, err)
	got, err := db.integer(sql)
	check(t, db.close())
	check(t, err)
	if got != want {
		t.Fatalf("%s: got %d, want %d", sql, got, want)
	}
}

func TestHistorySnapshots(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir(), ReportingJSONL: true, OperationID: "op42"}
	record := func(service bool, target string, rows ...process.ItemResult) {
		r := startRun(t, cfg, service, target)
		r.Record(rows)
		r.FinishHistory()
	}
	old := sample()
	old.Result.Evidence.Observation.CheckedAtUTC = time.Unix(1234, 0)
	record(false, "", old)
	query(t, cfg, "SELECT count(*) FROM gorilla_items WHERE source='cli'", 1)
	record(true, "", old)
	current := sample()
	current.Result.Outcome = installer.OutcomeAlreadyCurrent
	current.Result.Evidence = installer.Evidence{}
	current.ItemName = "Other"
	record(true, "Other", current)
	record(true, "", sample())
	query(t, cfg, "SELECT pending_since FROM gorilla_items", 1234)
	query(t, cfg, "SELECT count(*) FROM gorilla_items WHERE observed_version='1.0' AND target_version='2.0' AND blocker='Editor.exe' AND action_needed=1 AND duration_ms=13", 1)
	query(t, cfg, "SELECT count(*) FROM gorilla_activity WHERE item_name='Other' AND action_needed IS NULL", 1)
	query(t, cfg, "SELECT count(*) FROM gorilla_runs WHERE operation_id='op42' AND requested_item='Other'", 1)
	events := readEvents(t, filepath.Dir(dbPath(cfg)))
	if len(events) != 12 || events[7]["item_name"] != "Other" || events[7]["operation_id"] != "op42" || events[7]["seq"] != float64(3) {
		t.Fatal(events)
	}
	record(false, "", current)
	failed := startRun(t, cfg, true, "")
	failed.RunErrorCode = "repository_preparation_failed"
	failed.FinishHistory()
	startRun(t, cfg, true, "") // simulate loss of the process before finish
	interrupted := sample()
	interrupted.Result.Restart = installer.RestartInitiated
	record(true, "", interrupted)
	query(t, cfg, "SELECT count(*) FROM gorilla_runs WHERE state='interrupted'", 2)
	query(t, cfg, "SELECT count(*) FROM gorilla_items WHERE seq=4", 1)
	record(true, "", sample())
	query(t, cfg, "SELECT pending_since=checked_at FROM gorilla_items", 1)
	record(true, "")
	query(t, cfg, "SELECT count(*) FROM gorilla_items", 0)
	query(t, cfg, "SELECT count(*) FROM gorilla_runs WHERE result_count=0 AND state='complete'", 1)
}

func TestHistoryRetentionAndRollback(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	r := startRun(t, cfg, true, "")
	r.Record([]process.ItemResult{sample()})
	r.FinishHistory()
	db, err := open(dbPath(cfg), false)
	check(t, err)
	check(t, db.exec(`WITH RECURSIVE s(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM s WHERE n<102)
 INSERT INTO runs(run_id,source,scope,client_version,started_at,state)
 SELECT 'test'||n,'service','targeted','test',n,'complete' FROM s;
 INSERT INTO results(run_id,ordinal,item_name,action,outcome,installer_started)
 VALUES('test1',1,'Other','install','failed',0);`))
	check(t, db.close())
	r = startRun(t, cfg, true, "")
	bad := sample()
	bad.ItemName = "bad\x00name"
	r.Record([]process.ItemResult{sample(), bad})
	r.FinishHistory()
	query(t, cfg, "SELECT count(*) FROM runs", 101)
	query(t, cfg, "SELECT count(*) FROM results", 1)
	query(t, cfg, "SELECT seq FROM gorilla_items", 1)
	query(t, cfg, "SELECT count(*) FROM runs WHERE state='started'", 1)
	if _, err := os.Stat(filepath.Join(filepath.Dir(dbPath(cfg)), "events.jsonl")); !os.IsNotExist(err) {
		t.Fatal("JSONL enabled by default")
	}
}

func TestHistoryUnavailable(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir(), ReportingJSONL: true}
	startRun(t, cfg, true, "").FinishHistory()
	db, err := open(dbPath(cfg), false)
	check(t, err)
	check(t, db.exec("BEGIN IMMEDIATE"))
	try := func() {
		r := Start("", nil, false)
		r.BeginHistory(cfg, true, "", "")
		if r.history == nil || r.history.Seq != 0 {
			t.Fatal("unexpected SQLite start")
		}
		r.FinishHistory()
	}
	try()
	check(t, db.exec("ROLLBACK; PRAGMA user_version=99"))
	check(t, db.close())
	try()
	query(t, cfg, "PRAGMA user_version", 99)
	query(t, cfg, "SELECT count(*) FROM runs", 1)
	invalid := []byte(strings.Repeat("invalid", 100))
	check(t, os.WriteFile(dbPath(cfg), invalid, 0600))
	startRun(t, cfg, true, "").FinishHistory()
	query(t, cfg, "PRAGMA user_version", 1)
	query(t, cfg, "SELECT count(*) FROM runs WHERE state='complete'", 1)
	archived, err := os.ReadFile(filepath.Join(dbPath(cfg)+".corrupt", "history.db"))
	check(t, err)
	if string(archived) != string(invalid) {
		t.Fatal("corrupt file not preserved")
	}
	if got := readEvents(t, filepath.Dir(dbPath(cfg))); len(got) != 8 || got[7]["seq"] != float64(1) {
		t.Fatal(got)
	}
	// A second recovery replaces the single previous quarantine.
	check(t, os.WriteFile(dbPath(cfg), []byte("another invalid database"), 0600))
	startRun(t, cfg, true, "").FinishHistory()
	archived, err = os.ReadFile(filepath.Join(dbPath(cfg)+".corrupt", "history.db"))
	check(t, err)
	if string(archived) != "another invalid database" {
		t.Fatal("previous quarantine not replaced")
	}
}

func TestHistoryOsquery(t *testing.T) {
	shell := os.Getenv("GORILLA_OSQUERYI")
	if shell == "" {
		t.Skip("set GORILLA_OSQUERYI to test the example ATC and pack")
	}
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	dir := filepath.Join("..", "..", "examples", "osquery")
	raw, err := os.ReadFile(filepath.Join(dir, "gorilla.conf"))
	check(t, err)
	path, err := json.Marshal(dbPath(cfg))
	check(t, err)
	conf := filepath.Join(cfg.AppDataPath, "osquery.conf")
	check(t, os.WriteFile(conf, []byte(strings.ReplaceAll(string(raw), `"C:\\ProgramData\\gorilla\\reporting\\history.db"`, string(path))), 0600))
	raw, err = os.ReadFile(filepath.Join(dir, "gorilla-pack.json"))
	check(t, err)
	var pack struct {
		Queries map[string]struct{ Query string }
	}
	check(t, json.Unmarshal(raw, &pack))
	for range 2 {
		r := startRun(t, cfg, true, "")
		failed := sample()
		failed.ItemName = "Retry"
		failed.Result.Outcome = installer.OutcomeFailed
		failed.Result.ErrorCode = "installer_failed"
		failed.Result.Evidence.Started = true
		failed.Result.Evidence.Blocker = ""
		r.Record([]process.ItemResult{sample(), failed})
		r.FinishHistory()
	}
	// The CI runner is disposable. Do not create a production restart
	// marker during developer runs on an actual managed machine.
	restartCount := -1
	if os.Getenv("GORILLA_TEST_RESTART_MARKER") == "1" {
		parent, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Gorilla`, registry.CREATE_SUB_KEY|registry.WOW64_64KEY)
		check(t, err)
		defer parent.Close()
		key, existed, err := registry.CreateKey(parent, "RestartRequired", registry.READ|registry.WOW64_64KEY)
		check(t, err)
		check(t, key.Close())
		if !existed {
			defer registry.DeleteKey(parent, "RestartRequired")
		}
		restartCount = 1
	}
	runQuery := func(t *testing.T, name string, n int) []map[string]string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		sql := pack.Queries[name].Query
		if sql == "" {
			t.Fatal("missing query")
		}
		cmd := exec.CommandContext(ctx, shell, "--config_path="+conf, "--json", sql)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("osqueryi: %v %s", err, out)
		}
		var rows []map[string]string
		check(t, json.Unmarshal(out, &rows))
		if n >= 0 && len(rows) != n {
			t.Fatalf("expected %d rows, got %s", n, out)
		}
		return rows
	}
	want := map[string]int{"service_health": 1, "blocked": 1, "repeat_launches": 1, "failed_actions": 2, "version_gaps": 2, "pending_restart": restartCount}
	for name, n := range want {
		t.Run(name, func(t *testing.T) {
			rows := runQuery(t, name, n)
			if name == "blocked" && rows[0]["item_name"] != sampleName {
				t.Fatal(rows)
			}
			if name == "service_health" && rows[0]["freshness"] != "recent" {
				t.Fatal(rows)
			}
		})
	}
	r := startRun(t, cfg, true, sampleName)
	resolved := sample()
	resolved.Result.Outcome = installer.OutcomeSucceeded
	resolved.Result.ErrorCode = ""
	r.Record([]process.ItemResult{resolved})
	r.FinishHistory()
	runQuery(t, "blocked", 0)
	r = startRun(t, cfg, true, "Other")
	r.FinishHistory()
	db, err := open(dbPath(cfg), false)
	check(t, err)
	check(t, db.exec(`WITH RECURSIVE s(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM s WHERE n<5001)
 INSERT INTO results(run_id,ordinal,item_name,action,outcome,installer_started)
 SELECT (SELECT run_id FROM runs ORDER BY seq DESC LIMIT 1),n,'Other','install','failed',0 FROM s;`))
	check(t, db.close())
	query(t, cfg, "SELECT count(*) FROM gorilla_activity WHERE item_name='Other'", 5000)
	runQuery(t, "blocked", 0)
}

func TestHistoryPressure(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	cli := startRun(t, cfg, false, "")
	cli.Record([]process.ItemResult{sample()})
	cli.FinishHistory()
	// The item name is stored in both the result and its index. Each
	// snapshot fits individually, but two cannot fit under the page cap.
	for _, char := range []string{"a", "b", "c"} {
		r := startRun(t, cfg, true, "")
		i := sample()
		i.ItemName = strings.Repeat(char, 9<<20)
		r.Record([]process.ItemResult{i})
		r.FinishHistory()
		query(t, cfg, "SELECT count(*) FROM gorilla_items WHERE substr(item_name,1,1)='"+char+"'", 1)
		query(t, cfg, "SELECT count(*) FROM runs WHERE source='cli' AND state='complete'", 1)
	}
	// Even dropping the previous snapshot cannot fit this one. The
	// failed transaction must leave the prior complete snapshot intact.
	r := startRun(t, cfg, true, "")
	i := sample()
	i.ItemName = strings.Repeat("d", 17<<20)
	r.Record([]process.ItemResult{i})
	r.FinishHistory()
	query(t, cfg, "SELECT count(*) FROM gorilla_items WHERE substr(item_name,1,1)='c'", 1)
	query(t, cfg, "SELECT count(*) FROM runs WHERE state='started'", 1)
}

func TestHistoryPinnedWAL(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	r := startRun(t, cfg, true, "")
	r.Record([]process.ItemResult{sample()})
	r.FinishHistory()
	reader, err := open(dbPath(cfg), false)
	check(t, err)
	defer func() {
		if reader != 0 {
			_ = reader.close()
		}
	}()
	check(t, reader.exec("BEGIN"))
	_, err = reader.integer("SELECT count(*) FROM runs")
	check(t, err)
	writer, err := open(dbPath(cfg), false)
	check(t, err)
	for n := range 8 {
		check(t, writer.write("UPDATE results SET blocker=replace(hex(zeroblob(3*1024*1024)), '0', ?)", n))
	}
	check(t, writer.close())
	info, err := os.Stat(dbPath(cfg) + "-wal")
	check(t, err)
	if info.Size() <= 32<<20 {
		t.Fatalf("WAL did not reach threshold: %d", info.Size())
	}
	blocked := Start("", nil, false)
	blocked.BeginHistory(cfg, true, "", "")
	if blocked.history == nil || blocked.history.Seq != 0 {
		t.Fatal("pinned WAL did not stop history writes")
	}
	check(t, reader.exec("ROLLBACK"))
	check(t, reader.close())
	reader = 0
	startRun(t, cfg, true, "").FinishHistory()
	query(t, cfg, "SELECT count(*) FROM runs WHERE state='complete'", 2)
	if _, err := os.Stat(dbPath(cfg) + ".corrupt"); !os.IsNotExist(err) {
		t.Fatal("pinned WAL triggered corruption reset")
	}
}

func TestHistoryQuarantineGuardsAndResume(t *testing.T) {
	cfg := config.Configuration{AppDataPath: t.TempDir()}
	path := dbPath(cfg)
	check(t, prepareDirectory(filepath.Dir(path)))
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		check(t, os.WriteFile(path+suffix, []byte("bad"+suffix), 0600))
	}
	name, err := windows.UTF16PtrFromString(path + "-wal")
	check(t, err)
	reader, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	check(t, err)
	if err := quarantine(path); err == nil {
		windows.CloseHandle(reader)
		t.Fatal("quarantine moved files with active reader")
	}
	check(t, windows.CloseHandle(reader))
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_, err := os.Stat(path + suffix)
		check(t, err)
	}
	// Simulate a process stopping partway through a confirmed reset.
	staging := path + ".recovering"
	check(t, os.Mkdir(staging, 0700))
	check(t, os.Rename(path+"-journal", filepath.Join(staging, "history.db-journal")))
	startRun(t, cfg, true, "").FinishHistory()
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		data, err := os.ReadFile(filepath.Join(path+".corrupt", "history.db"+suffix))
		check(t, err)
		if string(data) != "bad"+suffix {
			t.Fatal("quarantined bytes changed")
		}
	}
	query(t, cfg, "SELECT count(*) FROM runs WHERE state='complete'", 1)
}

func TestReportingDirectoryDelegation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reporting")
	check(t, prepareDirectory(dir))
	grant := func(permissions string) {
		t.Helper()
		out, err := exec.Command("icacls", dir, "/grant:r", "*S-1-5-32-545:(OI)(CI)("+permissions+")").CombinedOutput()
		if err != nil {
			t.Fatalf("icacls: %v %s", err, out)
		}
	}
	grant("RX")
	check(t, prepareDirectory(dir))
	grant("M")
	if err := prepareDirectory(dir); err == nil {
		t.Fatal("accepted non-admin write access")
	}
}
