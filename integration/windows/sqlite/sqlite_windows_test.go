//go:build windows

// Exercise the Windows SQLite API without linking a driver into Gorilla.
package sqlite

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var sqlite = windows.NewLazySystemDLL("winsqlite3.dll")

const (
	sqliteRow       = 100
	sqliteDone      = 101
	sqliteTransient = ^uintptr(0) // SQLite copies the bound bytes during the call.
)

type database uintptr

func openDB(t *testing.T, path string) database {
	t.Helper()
	name, err := windows.BytePtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var db database
	rc, _, _ := sqlite.NewProc("sqlite3_open").Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&db)))
	if db != 0 {
		t.Cleanup(func() {
			if rc, _, _ := sqlite.NewProc("sqlite3_close").Call(uintptr(db)); rc != 0 {
				t.Errorf("sqlite3_close returned %d", rc)
			}
		})
	}
	if rc != 0 {
		t.Fatalf("sqlite3_open returned %d", rc)
	}
	return db
}

// Only fixed SQL goes through exec. Bind all application data in prepared statements.
func (db database) exec(t *testing.T, sql string) {
	t.Helper()
	query, err := windows.BytePtrFromString(sql)
	if err != nil {
		t.Fatal(err)
	}
	rc, _, _ := sqlite.NewProc("sqlite3_exec").Call(uintptr(db), uintptr(unsafe.Pointer(query)), 0, 0, 0)
	if rc != 0 {
		t.Fatalf("sqlite3_exec returned %d for %s", rc, sql)
	}
}

// Run one statement with text parameters. Queries here return one integer.
func (db database) statement(t *testing.T, sql string, args ...string) int {
	t.Helper()
	query, err := windows.BytePtrFromString(sql)
	if err != nil {
		t.Fatal(err)
	}
	var stmt uintptr
	rc, _, _ := sqlite.NewProc("sqlite3_prepare_v2").Call(uintptr(db), uintptr(unsafe.Pointer(query)), ^uintptr(0), uintptr(unsafe.Pointer(&stmt)), 0)
	if rc != 0 {
		t.Fatalf("sqlite3_prepare_v2 returned %d for %s", rc, sql)
	}
	defer sqlite.NewProc("sqlite3_finalize").Call(stmt)
	for i, arg := range args {
		value, err := windows.BytePtrFromString(arg)
		if err != nil {
			t.Fatal(err)
		}
		rc, _, _ := sqlite.NewProc("sqlite3_bind_text").Call(stmt, uintptr(i+1), uintptr(unsafe.Pointer(value)), uintptr(len(arg)), sqliteTransient)
		if rc != 0 {
			t.Fatalf("sqlite3_bind_text returned %d", rc)
		}
	}
	rc, _, _ = sqlite.NewProc("sqlite3_step").Call(stmt)
	switch rc {
	case sqliteRow:
		n, _, _ := sqlite.NewProc("sqlite3_column_int").Call(stmt, 0)
		return int(n)
	case sqliteDone:
		return 0
	default:
		t.Fatalf("sqlite3_step returned %d for %s", rc, sql)
		return 0
	}
}

const item = "O'Brien – 東京"

func createHistory(t *testing.T, path string) database {
	t.Helper()
	db := openDB(t, path)
	db.exec(t, `PRAGMA journal_mode=WAL;
		CREATE TABLE runs(id INTEGER PRIMARY KEY, scope TEXT);
		CREATE TABLE results(run_id INTEGER REFERENCES runs(id) ON DELETE CASCADE, item TEXT);
		INSERT INTO runs VALUES(1,'full');
		PRAGMA user_version=1;`)
	db.statement(t, "INSERT INTO results VALUES(1,?)", item)

	db.exec(t, `PRAGMA foreign_keys=ON;
		BEGIN;
		ALTER TABLE results ADD COLUMN outcome TEXT DEFAULT 'unknown';
		CREATE VIEW gorilla_items AS
			SELECT item, outcome FROM results
			WHERE run_id=(SELECT max(id) FROM runs WHERE scope='full');
		PRAGMA user_version=2;
		COMMIT;`)
	if db.statement(t, "SELECT count(*) FROM pragma_journal_mode WHERE journal_mode='wal'") != 1 {
		t.Fatal("WAL mode unavailable")
	}
	return db
}

func TestNativeSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Gorilla.db")
	db := createHistory(t, path)
	reader := openDB(t, path)
	if reader.statement(t, "PRAGMA user_version") != 2 ||
		reader.statement(t, "SELECT count(*) FROM gorilla_items WHERE item=? AND outcome='unknown'", item) != 1 {
		t.Fatal("schema upgrade lost the previous result")
	}

	db.exec(t, "BEGIN; DELETE FROM runs; ROLLBACK;")
	db.exec(t, "BEGIN; INSERT INTO runs VALUES(2,'full');")
	db.statement(t, "INSERT INTO results VALUES(2,?,?)", item, "skipped")
	if reader.statement(t, "SELECT count(*) FROM gorilla_items WHERE outcome='unknown'") != 1 {
		t.Fatal("reader lost the committed result during a write")
	}
	db.exec(t, `COMMIT;
		INSERT INTO runs VALUES(3,'targeted'),(4,'targeted');
		INSERT INTO results VALUES(3,'Other','succeeded'),(4,'Another','skipped');
		-- Keep the latest full run even when both recent runs were targeted.
		DELETE FROM runs
		WHERE id NOT IN (SELECT id FROM runs ORDER BY id DESC LIMIT 2)
		  AND id IS NOT (SELECT max(id) FROM runs WHERE scope='full');`)
	if reader.statement(t, "SELECT count(*) FROM results") != 3 ||
		reader.statement(t, "SELECT count(*) FROM results WHERE run_id=1") != 0 ||
		reader.statement(t, "SELECT count(*) FROM gorilla_items WHERE item=? AND outcome='skipped'", item) != 1 {
		t.Fatal("retention or targeted work changed the full-run snapshot")
	}
}

func TestOsqueryATC(t *testing.T) {
	shell := os.Getenv("GORILLA_OSQUERYI")
	if shell == "" {
		t.Skip("set GORILLA_OSQUERYI to the path of osqueryi.exe")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "Gorilla.db")
	config := filepath.Join(dir, "osquery.conf")
	quotedPath, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	data := `{"auto_table_construction":{"gorilla_items":{
		"path":` + string(quotedPath) + `,
		"columns":["item","outcome"],"query":"SELECT item, outcome FROM gorilla_items"
	}}}`
	if err := os.WriteFile(config, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, shell, "--config_path="+config, "--json", "SELECT item, outcome FROM gorilla_items;")
		out, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				t.Logf("osqueryi stderr: %s", exit.Stderr)
			}
			t.Fatal(err)
		}
		var rows []struct{ Item, Outcome string }
		if err := json.Unmarshal(out, &rows); err != nil || len(rows) != 1 || rows[0].Item != item || rows[0].Outcome != want {
			t.Fatalf("wanted %q for %q, got %s (%v)", want, item, out, err)
		}
	}

	t.Run("writer open", func(t *testing.T) {
		db := createHistory(t, path)
		db.exec(t, "BEGIN; UPDATE results SET outcome='succeeded';")
		check(t, "unknown")
		db.exec(t, "COMMIT;")
		check(t, "succeeded")
	})
	check(t, "succeeded")
}
