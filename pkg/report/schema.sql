CREATE TABLE runs (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id TEXT UNIQUE NOT NULL,
    source TEXT NOT NULL,
    scope TEXT NOT NULL,
    client_version TEXT NOT NULL,
    operation_id TEXT,
    requested_item TEXT,
    requested_action TEXT,
    started_at INTEGER NOT NULL,
    state TEXT NOT NULL,
    finished_at INTEGER,
    run_error_code TEXT,
    result_count INTEGER,
    duration_ms INTEGER
);

CREATE TABLE results (
    run_id TEXT REFERENCES runs(run_id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    item_name TEXT NOT NULL,
    action TEXT NOT NULL,
    target_version TEXT,
    checked_at INTEGER,
    observed_state TEXT,
    observed_version TEXT,
    action_needed INTEGER,
    outcome TEXT NOT NULL,
    error_code TEXT,
    blocker TEXT,
    restart TEXT,
    installer_started INTEGER NOT NULL,
    duration_ms INTEGER,
    PRIMARY KEY (run_id, ordinal)
) WITHOUT ROWID;

CREATE INDEX item_history ON results(run_id,item_name,action);

CREATE VIEW gorilla_runs AS SELECT * FROM runs;

-- An empty complete run replaces the snapshot. Targeted work never does.
CREATE VIEW gorilla_items AS
SELECT r.seq, r.source, r.scope, i.*,
    -- A break in the matching sequence ends the streak. Unrelated targeted
    -- operations occupy a sequence number without contributing a check.
    CASE WHEN i.action_needed=1 AND i.outcome<>'succeeded' THEN (
        SELECT checked_at FROM (
            SELECT p.seq, j.checked_at,
                   p.seq + row_number() OVER (ORDER BY p.seq DESC) AS streak
            FROM runs p LEFT JOIN results j INDEXED BY item_history
              ON j.run_id=p.run_id AND j.item_name=i.item_name AND j.action=i.action
            WHERE p.seq<=r.seq AND p.state='complete' AND (
                (p.scope='full' AND p.source=r.source AND j.action_needed=1
                 AND j.target_version IS i.target_version AND j.outcome<>'succeeded')
                OR (p.scope='targeted' AND p.requested_item IS NOT i.item_name
                    AND NOT EXISTS (SELECT 1 FROM results t
                                    WHERE t.run_id=p.run_id AND t.item_name=i.item_name))
            )
        ) WHERE streak=r.seq+1 AND checked_at IS NOT NULL ORDER BY seq LIMIT 1
    ) END AS pending_since,
    CASE WHEN i.error_code='blocking_app_running' THEN EXISTS (
        SELECT 1 FROM runs newer JOIN results evidence INDEXED BY item_history
          ON evidence.run_id=newer.run_id AND evidence.item_name=i.item_name
        WHERE newer.seq>r.seq
    ) ELSE 0 END AS newer_evidence
FROM runs r JOIN results i USING(run_id)
WHERE r.seq = (
    SELECT seq FROM runs WHERE scope='full' AND state='complete'
    ORDER BY (source='service') DESC, seq DESC LIMIT 1
);

-- ATC materializes its configured result before applying outer predicates.
CREATE VIEW gorilla_activity AS
SELECT r.seq, r.source, r.scope, r.state, i.*
FROM runs r JOIN results i USING(run_id)
WHERE r.scope='targeted' OR r.state<>'complete' OR i.outcome<>'already_current'
ORDER BY r.seq DESC, i.ordinal DESC LIMIT 5000;

PRAGMA user_version=1;
