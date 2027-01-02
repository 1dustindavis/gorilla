//go:build windows

package sqlite

import (
	"context"
	"encoding/json"
	"errors"

	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const item = "O'Brien – 東京"

var modes = []string{"delete", "wal"}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func connect(t *testing.T, path string) database {
	t.Helper()
	db, err := open(path)
	must(t, err)
	t.Cleanup(func() {
		if err := db.close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func journal(t *testing.T, db database, mode string) {
	t.Helper()
	if mode != "delete" && mode != "wal" {
		t.Fatal(mode)
	}
	got, err := db.scalar("PRAGMA journal_mode=" + mode)
	must(t, err)
	if got != mode {
		t.Fatalf("journal mode %s, wanted %s", got, mode)
	}
}

func expect(t *testing.T, db database, want ...result) {
	t.Helper()
	got, err := db.items()
	must(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

const prune = `DELETE FROM runs WHERE id NOT IN (SELECT id FROM runs ORDER BY id DESC LIMIT 2)
 AND id IS NOT (SELECT max(id) FROM runs WHERE scope='full')`

func TestNativeSQLite(t *testing.T) {
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "Gorilla.db")
			db := connect(t, path)
			journal(t, db, mode)
			must(t, db.exec(schema+"INSERT INTO runs VALUES(1,'full'); INSERT INTO results VALUES(1,'Old','unknown');"))
			must(t, db.migrate())
			reader := connect(t, path)
			expect(t, reader, result{"Old", "unknown", nil})
			target := "1.0"
			current := result{item, "skipped", &target}
			must(t, db.save([]result{current}))
			must(t, db.exec(`INSERT INTO runs VALUES(3,'targeted'),(4,'targeted');
 INSERT INTO results VALUES(3,'Other','succeeded',NULL),(4,'Another','skipped',NULL);`))
			expect(t, reader, current)
			must(t, db.exec(prune))
			expect(t, reader, current)
			retained, err := reader.scalar("SELECT group_concat(run_id) FROM (SELECT run_id FROM results ORDER BY run_id)")
			must(t, err)
			if retained != "2,3,4" {
				t.Fatalf("retained %s", retained)
			}
		})
	}
}

func readATC(t *testing.T, path string) ([]result, error) {
	t.Helper()
	shell := os.Getenv("GORILLA_OSQUERYI")
	dir := t.TempDir()
	config := filepath.Join(dir, "osquery.conf")
	quoted, err := json.Marshal(path)
	must(t, err)
	data := `{"auto_table_construction":{"gorilla_items":{
 "path":` + string(quoted) + `,"columns":["item","outcome"],"query":"SELECT item,outcome FROM gorilla_items"}}}`
	must(t, os.WriteFile(config, []byte(data), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "--config_path="+config, "--verbose", "--json", "SELECT item,outcome FROM gorilla_items;")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	t.Logf("immutable retry: %t", strings.Contains(stderr.String(), "immutable=1"))
	var rows []result
	if err != nil {
		t.Log(stderr.String())
		return nil, err
	}
	err = json.Unmarshal(out, &rows)
	return rows, err
}

func checkATC(t *testing.T, path, want string) {
	t.Helper()
	rows, err := readATC(t, path)
	must(t, err)
	if !reflect.DeepEqual(rows, []result{{item, want, nil}}) {
		t.Fatalf("wanted %q, got %v", want, rows)
	}
}

func TestOsqueryATC(t *testing.T) {
	shell := os.Getenv("GORILLA_OSQUERYI")
	if shell == "" {
		t.Skip("set GORILLA_OSQUERYI to osqueryi.exe")
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			dataDir := t.TempDir()
			path := filepath.Join(dataDir, "Gorilla.db")
			t.Run("writer open", func(t *testing.T) {
				db := connect(t, path)
				journal(t, db, mode)
				must(t, db.migrate())
				must(t, db.save([]result{{item, "unknown", nil}}))
				must(t, db.exec("BEGIN; UPDATE results SET outcome='succeeded'"))
				checkATC(t, path, "unknown")
				must(t, db.exec("COMMIT"))
				checkATC(t, path, "succeeded")
			})
			// Check the restricted reader first. A normal read can recreate WAL sidecars.
			t.Run("read-only directory", func(t *testing.T) {
				acl := func(args ...string) {
					t.Helper()
					if out, err := exec.CommandContext(t.Context(), "icacls.exe", append([]string{dataDir}, args...)...).CombinedOutput(); err != nil {
						t.Fatalf("icacls: %v %s", err, out)
					}
				}
				acl("/deny", "*S-1-1-0:(OI)(CI)(WD,AD)")
				defer acl("/remove:d", "*S-1-1-0")
				if err := os.WriteFile(filepath.Join(dataDir, "probe"), nil, 0600); !os.IsPermission(err) {
					t.Fatalf("expected denied write, got %v", err)
				}
				for _, suffix := range []string{"-wal", "-shm"} {
					if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
						t.Fatalf("expected no %s after close, got %v", suffix, err)
					}
				}
				checkATC(t, path, "succeeded")
			})
			checkATC(t, path, "succeeded")
		})
	}
}

func TestFailures(t *testing.T) {
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "Gorilla.db")
			db := connect(t, path)
			journal(t, db, mode)
			must(t, db.migrate())
			old := result{item, "blocked", nil}
			must(t, db.save([]result{old}))
			other := connect(t, path)
			must(t, other.exec("BEGIN EXCLUSIVE"))
			start := time.Now()
			err := db.save(nil)
			if !errors.Is(err, code(5)) || time.Since(start) > 3*time.Second {
				t.Fatalf("expected bounded SQLITE_BUSY, got %v", err)
			}
			must(t, other.exec("ROLLBACK"))
			expect(t, db, old)

			// Fail after the first insert and verify the whole run rolls back.
			if err := db.save([]result{old, {Item: "bad\x00name"}}); err == nil {
				t.Fatal("accepted embedded NUL")
			}
			expect(t, db, old)
			// Cap SQLite at its current page count instead of filling the runner disk.
			must(t, db.exec("PRAGMA max_page_count=1"))
			if err := db.save([]result{{Item: strings.Repeat("x", 1<<20)}}); !errors.Is(err, code(13)) {
				t.Fatalf("expected SQLITE_FULL, got %v", err)
			}
			must(t, db.exec("PRAGMA max_page_count=1000000"))
			expect(t, db, old)
			must(t, db.exec("PRAGMA user_version=99"))
			if !errors.Is(db.migrate(), errNewer) {
				t.Fatal("accepted newer schema")
			}
			expect(t, db, old)
			version, err := db.scalar("PRAGMA user_version")
			must(t, err)
			if version != "99" {
				t.Fatalf("rewrote newer version as %s", version)
			}
			must(t, db.exec("PRAGMA user_version=2"))
			must(t, db.save(nil))
			expect(t, db)
		})
	}
}

func TestInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Gorilla.db")
	bad := strings.Repeat("broken", 100)
	must(t, os.WriteFile(path, []byte(bad), 0600))
	db := connect(t, path)
	if !errors.Is(db.migrate(), code(26)) {
		t.Fatal("expected SQLITE_NOTADB")
	}
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != bad {
		t.Fatal("overwrote invalid database")
	}
}

func TestDeniedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Gorilla.db")
	old := result{item, "blocked", nil}
	t.Run("setup", func(t *testing.T) {
		db := connect(t, path)
		must(t, db.migrate())
		must(t, db.save([]result{old}))
	})
	must(t, os.Chmod(path, 0400))
	t.Run("read only", func(t *testing.T) {
		db := connect(t, path)
		if err := db.save(nil); !errors.Is(err, code(8)) {
			t.Fatalf("expected SQLITE_READONLY, got %v", err)
		}
		expect(t, db, old)
	})
	must(t, os.Chmod(path, 0600))
	must(t, connect(t, path).save(nil))
}

func TestCrash(t *testing.T) {
	if os.Getenv("GORILLA_SQLITE_CRASH_FIXTURE") == "1" {
		db := connect(t, "Gorilla.db")
		must(t, db.exec("PRAGMA cache_size=5; BEGIN; DELETE FROM runs; INSERT INTO runs VALUES(2,'full'); INSERT INTO results VALUES(2,zeroblob(1048576),'partial',NULL);"))
		os.Exit(42) // leave dirty pages and no sqlite3_close
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "Gorilla.db")
			old := result{item, "blocked", nil}
			t.Run("setup", func(t *testing.T) {
				db := connect(t, path)
				journal(t, db, mode)
				must(t, db.migrate())
				must(t, db.save([]result{old}))
			})
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrash$")
			cmd.Dir = filepath.Dir(path)
			cmd.Env = append(os.Environ(), "GORILLA_SQLITE_CRASH_FIXTURE=1")
			if out, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 42 {
				t.Fatalf("child: %s %v", out, err)
			}
			shell := os.Getenv("GORILLA_OSQUERYI")
			if shell != "" {
				// A read-only connection may be unable to recover a hot journal.
				rows, err := readATC(t, path)
				t.Logf("ATC before writer recovery: %.160v err=%v", rows, err)
			}
			db := connect(t, path)
			expect(t, db, old)
			if shell != "" {
				checkATC(t, path, old.Outcome)
			}
			must(t, db.save(nil))
			expect(t, db)
		})
	}
}
