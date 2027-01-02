//go:build windows

package sqlite

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

var phase = flag.String("writer-phase", "", "LocalSystem fixture step")
var mode = flag.String("journal", "", "fixture journal mode")

// run.ps1 launches a fresh writer for each step, leaving osqueryd running.
func TestServiceWriter(t *testing.T) {
	if *phase == "" {
		t.Skip("run via run.ps1 on a disposable runner")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	must(t, err)
	if !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		t.Fatal("writer must run as LocalSystem")
	}
	path := filepath.Join(filepath.Dir(os.Args[0]), "history-"+*mode+".db")
	db := connect(t, path)
	journal(t, db, *mode)
	if *phase == "initial" {
		must(t, db.exec(schema+"INSERT INTO runs VALUES(1,'full'); INSERT INTO results VALUES(1,'Browser','initial');"))
		return
	}
	must(t, db.migrate())
	must(t, db.save([]result{{"Browser", *phase, nil}}))
}

// Include any journal and shared memory files present at this instant.
func diskBytes(t *testing.T, path string) int64 {
	var n int64
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, err := os.Stat(path + suffix)
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		must(t, err)
		n += info.Size()
	}
	return n
}

func TestHistoryScale(t *testing.T) {
	root := os.Getenv("GORILLA_SQLITE_SCALE")
	if root == "" {
		t.Skip("set GORILLA_SQLITE_SCALE to a fresh output directory")
	}
	for _, journalMode := range modes {
		for _, size := range []struct{ runs, items int }{{2160, 100}, {2160, 500}, {1000, 1000}} {
			name := fmt.Sprintf("%s-%d", journalMode, size.items)
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(root, name+".db")
				db := connect(t, path)
				journal(t, db, journalMode)
				must(t, db.migrate())
				// Seed hourly runs in bulk. Time a separate run through the bound writer.
				must(t, db.exec(fmt.Sprintf(`
 BEGIN;
 ALTER TABLE runs ADD COLUMN started_at INTEGER;
 ALTER TABLE results ADD COLUMN observed TEXT;
 ALTER TABLE results ADD COLUMN duration_ms INTEGER;
 WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<%d)
 INSERT INTO runs SELECT i,'full',1700000000+i*3600 FROM seq;
 WITH RECURSIVE apps(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM apps WHERE i<%d)
 INSERT INTO results SELECT id,printf('Managed app %%04d',i),
 CASE WHEN (i+id)%%100=0 THEN 'failed' ELSE 'already_current' END,
 '126.0.6478.114','126.0.6478.113',i*10 FROM runs CROSS JOIN apps;
 COMMIT;`, size.runs+size.runs/10-1, size.items)))
				rows := make([]result, size.items)
				target := "126.0.6478.114"
				for i := range rows {
					rows[i] = result{fmt.Sprintf("Managed app %04d", i+1), "already_current", &target}
				}
				start := time.Now()
				must(t, db.save(rows))
				write := time.Since(start)
				afterWrite := diskBytes(t, path)
				start = time.Now()
				must(t, db.exec(fmt.Sprintf("DELETE FROM runs WHERE id<=%d", size.runs/10)))
				elapsed := time.Since(start)
				afterPrune := diskBytes(t, path)
				count, err := db.scalar("SELECT count(*) FROM results")
				must(t, err)
				if count != fmt.Sprint(size.runs*size.items) {
					t.Fatalf("unexpected row count %s", count)
				}
				got, err := db.items()
				must(t, err)
				if len(got) != len(rows) {
					t.Fatalf("got %d items", len(got))
				}
				t.Logf("%s retained=%s write=%s prune_extra_10pct=%s bytesAfterWrite=%d bytesAfterPrune=%d", name, count, write, elapsed, afterWrite, afterPrune)
			})
		}
	}
}
