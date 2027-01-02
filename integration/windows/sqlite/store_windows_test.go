//go:build windows

// Test-only reporting store. Keep the native boundary limited to the operations
// the writer needs. Queries return either one scalar or the three-column item view.
package sqlite

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var sqlite = windows.NewLazySystemDLL("winsqlite3.dll")

type database uintptr
type code int

func (c code) Error() string { return fmt.Sprintf("SQLite code %d", c) }

func status(op string, rc uintptr) error {
	if rc != 0 {
		return fmt.Errorf("%s: %w", op, code(rc))
	}
	return nil
}

func open(path string) (database, error) {
	name, err := windows.BytePtrFromString(path)
	if err != nil {
		return 0, err
	}
	var db database
	rc, _, _ := sqlite.NewProc("sqlite3_open").Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&db)))
	if rc != 0 {
		if db != 0 {
			_ = db.close()
		}
		return 0, status("open", rc)
	}
	if err := db.exec("PRAGMA foreign_keys=ON; PRAGMA busy_timeout=250;"); err != nil {
		_ = db.close()
		return 0, err
	}
	return db, nil
}

func (db database) close() error {
	rc, _, _ := sqlite.NewProc("sqlite3_close").Call(uintptr(db))
	return status("close", rc)
}

type result struct {
	Item, Outcome string
	Target        *string
}

type output struct {
	value string
	rows  []result
}

// sqlite3_exec invokes this synchronously. Copy strings before returning.
// Register a single callback because Windows callbacks live for the process.
var collect = windows.NewCallbackCDecl(func(out *output, n uintptr, values **byte, _ **byte) uintptr {
	if n == 1 {
		out.value = windows.BytePtrToString(*values)
		return 0
	}
	if n != 3 {
		return 1
	}
	v := unsafe.Slice(values, 3)
	r := result{Item: windows.BytePtrToString(v[0]), Outcome: windows.BytePtrToString(v[1])}
	if v[2] != nil {
		s := windows.BytePtrToString(v[2])
		r.Target = &s
	}
	out.rows = append(out.rows, r)
	return 0
})

// Only fixture SQL goes through exec. Application values use insert below.
func (db database) exec(sql string) error { return db.run(sql, nil) }

func (db database) run(sql string, out *output) error {
	query, err := windows.BytePtrFromString(sql)
	if err != nil {
		return err
	}
	var cb uintptr
	if out != nil {
		cb = collect
	}
	rc, _, _ := sqlite.NewProc("sqlite3_exec").Call(uintptr(db), uintptr(unsafe.Pointer(query)), cb, uintptr(unsafe.Pointer(out)), 0)
	return status("exec", rc)
}

func (db database) items() ([]result, error) {
	var out output
	err := db.run("SELECT item,outcome,target FROM gorilla_items ORDER BY item", &out)
	return out.rows, err
}

func (db database) scalar(sql string) (string, error) {
	var out output
	err := db.run(sql, &out)
	return out.value, err
}

func (db database) insert(r result) error {
	query, err := windows.BytePtrFromString("INSERT INTO results(run_id,item,outcome,target) VALUES((SELECT max(id) FROM runs),?,?,?)")
	if err != nil {
		return err
	}
	var stmt uintptr
	rc, _, _ := sqlite.NewProc("sqlite3_prepare_v2").Call(uintptr(db), uintptr(unsafe.Pointer(query)), ^uintptr(0), uintptr(unsafe.Pointer(&stmt)), 0)
	if rc != 0 {
		return status("prepare", rc)
	}
	defer sqlite.NewProc("sqlite3_finalize").Call(stmt)
	for i, arg := range []*string{&r.Item, &r.Outcome, r.Target} {
		if arg == nil {
			continue // unbound parameters are NULL
		}
		value, err := windows.BytePtrFromString(*arg)
		if err != nil {
			return err
		}
		// SQLITE_TRANSIENT copies the Go bytes during the call.
		rc, _, _ = sqlite.NewProc("sqlite3_bind_text").Call(stmt, uintptr(i+1), uintptr(unsafe.Pointer(value)), uintptr(len(*arg)), ^uintptr(0))
		if rc != 0 {
			return status("bind", rc)
		}
	}
	rc, _, _ = sqlite.NewProc("sqlite3_step").Call(stmt)
	if rc != 101 {
		return fmt.Errorf("insert: %w", code(rc))
	}
	return nil
}

func (db database) transaction(write func() error) error {
	if err := db.exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	err := write()
	if err == nil {
		err = db.exec("COMMIT")
	}
	if err != nil {
		// SQLITE_FULL can already have rolled back the transaction.
		if active, _, _ := sqlite.NewProc("sqlite3_get_autocommit").Call(uintptr(db)); active == 0 {
			return errors.Join(err, db.exec("ROLLBACK"))
		}
	}
	return err
}

const schema = `
 CREATE TABLE runs(id INTEGER PRIMARY KEY,scope TEXT NOT NULL);
 CREATE TABLE results(run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,item TEXT NOT NULL,outcome TEXT NOT NULL);
 CREATE INDEX by_run ON results(run_id);
 CREATE VIEW gorilla_items AS SELECT item,outcome,NULL AS target FROM results
 WHERE run_id=(SELECT max(id) FROM runs WHERE scope='full');
 PRAGMA user_version=1;`

var errNewer = errors.New("newer reporting schema")

func (db database) migrate() error {
	return db.transaction(func() error {
		version, err := db.scalar("PRAGMA user_version")
		if err != nil {
			return err
		}
		if version == "" {
			return errors.New("missing schema version")
		}
		switch version {
		case "0":
			if err := db.exec(schema); err != nil {
				return err
			}
			fallthrough
		case "1":
			return db.exec(`ALTER TABLE results ADD COLUMN target TEXT;
 DROP VIEW gorilla_items;
 CREATE VIEW gorilla_items AS SELECT item,outcome,target FROM results
 WHERE run_id=(SELECT max(id) FROM runs WHERE scope='full');
 PRAGMA user_version=2;`)
		case "2":
			return nil
		default:
			return errNewer
		}
	})
}

func (db database) save(rows []result) error {
	return db.transaction(func() error {
		if err := db.exec("INSERT INTO runs(scope) VALUES('full')"); err != nil {
			return err
		}
		for _, row := range rows {
			if err := db.insert(row); err != nil {
				return err
			}
		}
		return nil
	})
}
