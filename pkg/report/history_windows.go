package report

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"

	"github.com/1dustindavis/gorilla/pkg/gorillalog"
)

const historySupported = true

//go:embed schema.sql
var schema string

// Keep one completed full run per source even across long stretches of
// targeted or failed attempts. On SQLITE_FULL, make room by dropping
// unprotected history in the same transaction as the retried write.
const prune = `DELETE FROM runs WHERE seq NOT IN (
 SELECT max(seq) FROM runs WHERE scope='full' AND state='complete' GROUP BY source
) AND seq NOT IN (SELECT seq FROM runs ORDER BY seq DESC LIMIT 99)`

const pruneForSpace = `DELETE FROM runs WHERE seq NOT IN (
 SELECT max(seq) FROM runs WHERE scope='full' AND state='complete' GROUP BY source
)`

func (h *history) persist(start bool) error {
	path := filepath.Join(h.dir, "history.db")
	if _, err := os.Stat(path + ".recovering"); err == nil {
		if err := quarantine(path); err != nil {
			return err
		}
		gorillalog.Warn("Recovered interrupted reporting database reset")
	} else if !os.IsNotExist(err) {
		return err
	}

	err := h.persistOnce(path, start, false)
	if hasSQLiteCode(err, sqliteFull) {
		err = h.persistOnce(path, start, true)
	}
	if !hasSQLiteCode(err, sqliteCorrupt) && !hasSQLiteCode(err, sqliteNotADB) {
		return err
	}
	if resetErr := quarantine(path); resetErr != nil {
		return errors.Join(err, resetErr)
	}
	gorillalog.Warn("Quarantined corrupt reporting database:", err)
	if start {
		return h.persistOnce(path, true, false)
	}
	// The abandoned run cannot be reconstructed in a new database. JSONL
	// can still export it, and the next start will create fresh history.
	return err
}

func (h *history) persistOnce(path string, start, pressure bool) (err error) {
	db, err := open(path, start)
	if err != nil {
		return err
	}
	// Closing also rolls back any unfinished transaction, including a
	// SQLITE_BUSY on COMMIT. A failed finish leaves the start detectable.
	defer func() { err = errors.Join(err, db.close()) }()
	if err = db.exec("PRAGMA busy_timeout=250; PRAGMA foreign_keys=ON; PRAGMA trusted_schema=OFF;"); err != nil {
		return err
	}
	version, err := db.integer("PRAGMA user_version")
	if err != nil {
		return err
	}
	if version != 1 && !(start && version == 0) {
		return errors.New("unsupported reporting schema")
	}
	if err = db.exec("PRAGMA journal_mode=WAL; PRAGMA max_page_count=8192; PRAGMA journal_size_limit=4194304;"); err != nil {
		return err
	}
	ok, err := db.integer("SELECT count(*) FROM pragma_journal_mode, pragma_page_size WHERE journal_mode='wal' AND page_size=4096")
	if err != nil {
		return err
	}
	if ok != 1 {
		return errors.New("reporting requires WAL with 4 KiB pages")
	}
	// journal_size_limit only applies when SQLite can reset the journal.
	// A pinned reader must not allow unbounded growth between runs.
	if info, e := os.Stat(path + "-wal"); e == nil && info.Size() > 32<<20 {
		if err = db.exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			return err
		}
		if info, e = os.Stat(path + "-wal"); e == nil && info.Size() > 32<<20 {
			return errors.New("reporting WAL checkpoint blocked")
		}
	}
	if err = db.exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if version == 0 {
		if err = db.exec(schema); err != nil {
			return err
		}
	}
	if start {
		if err = db.exec("UPDATE runs SET state='interrupted',run_error_code='unfinished' WHERE state='started'"); err != nil {
			return err
		}
		retention := prune
		if pressure {
			retention = pruneForSpace
		}
		if err = db.exec(retention); err != nil {
			return err
		}
		if err = db.write(`INSERT INTO runs(run_id,source,scope,client_version,operation_id,requested_item,requested_action,started_at,state)
 VALUES(?,?,?,?,?,?,?,?,'started')`, h.ID, h.Source, h.Scope, h.Version, optional(h.Operation), optional(h.Requested), optional(h.Action), h.start.Unix()); err != nil {
			return err
		}
		seq, e := db.integer("SELECT last_insert_rowid()")
		if e != nil {
			return e
		}
		if err = db.exec("COMMIT"); err != nil {
			return err
		}
		h.Seq = int64(seq)
		return nil
	}
	c := h.completion
	if err = db.write(`UPDATE runs SET state=?,finished_at=?,run_error_code=?,result_count=?,duration_ms=?
 WHERE run_id=? AND seq=? AND state='started'`, c.State, h.end.Unix(), optional(c.Code), c.Count, c.Duration, h.ID, h.Seq); err != nil {
		return err
	}
	if pressure {
		// The updated current run supersedes its prior full snapshot only
		// if complete. Rollback preserves that snapshot if insertion fails.
		if err = db.exec(pruneForSpace + " AND seq<>(SELECT max(seq) FROM runs)"); err != nil {
			return err
		}
	}
	for _, i := range h.items {
		if err = db.write(`INSERT INTO results(run_id,ordinal,item_name,action,target_version,checked_at,observed_state,
 observed_version,action_needed,outcome,error_code,blocker,restart,installer_started,duration_ms)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, h.ID, i.Ordinal, i.Name, i.Action, optional(i.Target), optional(i.Checked), optional(i.State), value(i.Version), value(i.Needed), i.Outcome, optional(i.Code), optional(i.Blocker), optional(i.Restart), i.Launched, value(i.Duration)); err != nil {
			return err
		}
	}
	return db.exec("COMMIT")
}

func optional[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

func value[T any](v *T) any {
	if v == nil {
		return nil
	}
	return *v
}
