package report

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Gorilla needs fixed SQL, integer pragmas and bound writes. Keep native
// pointers local to a single call and never pass application data as SQL.
type database uintptr

var (
	sqlite     = windows.NewLazySystemDLL("winsqlite3.dll")
	openDB     = sqlite.NewProc("sqlite3_open_v2")
	closeDB    = sqlite.NewProc("sqlite3_close")
	execute    = sqlite.NewProc("sqlite3_exec")
	prepare    = sqlite.NewProc("sqlite3_prepare_v2")
	finalize   = sqlite.NewProc("sqlite3_finalize")
	bind       = sqlite.NewProc("sqlite3_bind_text")
	step       = sqlite.NewProc("sqlite3_step")
	column     = sqlite.NewProc("sqlite3_column_int")
	changes    = sqlite.NewProc("sqlite3_changes")
	loadSQLite = sync.OnceValue(func() error {
		// LazyProc.Call panics on unavailable exports. Resolve them before use.
		for _, p := range []*windows.LazyProc{openDB, closeDB, execute, prepare, finalize, bind, step, column, changes} {
			if err := p.Find(); err != nil {
				return err
			}
		}
		return nil
	})
)

const (
	sqliteCorrupt = 11
	sqliteFull    = 13
	sqliteNotADB  = 26
)

type sqliteFailure struct {
	op   string
	code uintptr
}

func (e sqliteFailure) Error() string { return fmt.Sprintf("SQLite %s returned %d", e.op, e.code) }

func hasSQLiteCode(err error, code uintptr) bool {
	var failure sqliteFailure
	return errors.As(err, &failure) && failure.code&0xff == code
}

func sqliteError(op string, rc uintptr) error {
	if rc == 0 {
		return nil
	}
	return sqliteFailure{op, rc}
}

func open(path string, create bool) (database, error) {
	if err := loadSQLite(); err != nil {
		return 0, err
	}
	name, err := windows.BytePtrFromString(path)
	if err != nil {
		return 0, err
	}
	flags := uintptr(2) // READWRITE
	if create {
		flags |= 4 // CREATE only when starting a run
	}
	var db database
	rc, _, _ := openDB.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&db)), flags, 0)
	if rc != 0 {
		if db != 0 {
			_ = db.close()
		}
		return 0, sqliteError("open", rc)
	}
	return db, nil
}

func (db database) close() error {
	rc, _, _ := closeDB.Call(uintptr(db))
	return sqliteError("close", rc)
}

func (db database) exec(sql string) error {
	query, err := windows.BytePtrFromString(sql)
	if err != nil {
		return err
	}
	rc, _, _ := execute.Call(uintptr(db), uintptr(unsafe.Pointer(query)), 0, 0, 0)
	return sqliteError("exec", rc)
}

// statement executes one fixed statement. Reads return a single 32-bit
// integer. Writes must affect a single row. nil parameters remain SQL NULL.
func (db database) statement(sql string, read bool, args ...any) (int, error) {
	query, err := windows.BytePtrFromString(sql)
	if err != nil {
		return 0, err
	}
	var stmt uintptr
	rc, _, _ := prepare.Call(uintptr(db), uintptr(unsafe.Pointer(query)), ^uintptr(0), uintptr(unsafe.Pointer(&stmt)), 0)
	if rc != 0 {
		return 0, sqliteError("prepare", rc)
	}
	defer finalize.Call(stmt)
	for i, arg := range args {
		if arg == nil {
			continue
		}
		text := fmt.Sprint(arg)
		value, err := windows.BytePtrFromString(text)
		if err != nil {
			return 0, err
		}
		// SQLITE_TRANSIENT copies the bytes before this call returns. SQLite
		// converts decimal strings using the declared INTEGER column affinity.
		rc, _, _ = bind.Call(stmt, uintptr(i+1), uintptr(unsafe.Pointer(value)), uintptr(len(text)), ^uintptr(0))
		if rc != 0 {
			return 0, sqliteError("bind", rc)
		}
	}
	rc, _, _ = step.Call(stmt)
	if read && rc == 100 { // SQLITE_ROW
		n, _, _ := column.Call(stmt, 0)
		return int(int32(n)), nil
	}
	if !read && rc == 101 { // SQLITE_DONE
		n, _, _ := changes.Call(uintptr(db))
		if n != 1 {
			return 0, errors.New("unexpected reporting row count")
		}
		return 0, nil
	}
	return 0, sqliteError("step", rc)
}

func (db database) integer(sql string) (int, error) { return db.statement(sql, true) }
func (db database) write(sql string, args ...any) error {
	_, err := db.statement(sql, false, args...)
	return err
}
