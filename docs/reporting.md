# Windows reporting

Gorilla keeps managed history in `reporting\history.db` under [app_data_path](client-configuration.md). The default is `C:\ProgramData\gorilla\reporting\history.db`. Managed runs write this local database automatically using Windows SQLite. No osquery installation, extra driver, network destination or scheduled task is required. Previews (`-C`) leave history alone.

Use [GorillaReport.json and -run-summary](client-configuration.md#run-report) for the latest invocation. A targeted App Catalog request can replace that file. The history keeps the last complete full check separately.

## Set up osquery

1. Merge the `auto_table_construction` entries from [gorilla.conf](../examples/osquery/gorilla.conf) into the Windows osquery configuration. Change all three paths if you use another data directory. Deploy configuration through your usual management system. Gorilla never edits osquery settings.
2. After the first managed run, verify the tables. From the repository root with an elevated shell and the default data path, run the command below. For a custom path, use the edited configuration file.
3. Optionally deploy [gorilla-pack.json](../examples/osquery/gorilla-pack.json) as an osquery pack. The pack requires the ATC entries from step 1. Adjust the hourly interval and the two-hour freshness threshold for your service schedule.

```powershell
osqueryi.exe --config_path=examples/osquery/gorilla.conf "SELECT seq, source, scope, state, result_count FROM gorilla_runs ORDER BY CAST(seq AS INTEGER) DESC LIMIT 5"
```

ATC exposes text. Cast timestamps, durations and sequences for numeric comparisons. A missing optional value can appear as an empty string. The examples use read-only queries. Running them never checks software, installs anything or refreshes policy.

| Table | One row represents |
| --- | --- |
| `gorilla_runs` | One retained attempt. Use the latest full service attempt to check service health and the last complete one to date the snapshot. |
| `gorilla_items` | One result from the last complete full service run, falling back to the last complete full CLI run when no complete service run is retained. An empty complete run clears the snapshot. |
| `gorilla_activity` | One of the newest 5,000 retained results after excluding routine `already_current` results on complete full runs. Includes targeted work and interrupted results. |

The pack checks stale service runs, blocked items, repeated launches for the same target within a day, failed actions, version gaps and the volatile Windows restart marker. A repeated launch is a diagnostic lead. A historical restart request alone cannot tell you whether a reboot is still pending.

For example, to find items that were blocked for at least a day at the last check, use the following query. The `newer_evidence` flag indicates whether a retained newer result exists for a blocked item, independently of the activity limit.

```sql
SELECT item_name, blocker, checked_at, pending_since
FROM gorilla_items
WHERE error_code = 'blocking_app_running'
  AND newer_evidence = '0'
  AND CAST(checked_at AS INTEGER) - CAST(pending_since AS INTEGER) >= 86400;
```

Keep bulk filtering in the ATC definition or the underlying view. An outer WHERE can cause osquery to materialize the entire configured table. Use stable columns for differential status queries and collect additions for activity. Rows leaving history do not imply software removal. Missing tables, an inaccessible marker, an empty result without a matching complete run, and gaps in evidence are unknown.

## Field meanings (schema 1)

- Join by `run_id`. Within a host, `seq` orders retained attempts and can reset on database replacement. Identify results by host, run ID and `ordinal` (one-based execution order, including dependencies).
- `source` is `service` or `cli`. `scope` is `full` or `targeted`. Targeted runs include the requested catalog item, action and service operation ID when available. The result covers managed execution before the App Catalog's separate verification.
- `started` means the final transaction has not committed. The next writer marks an abandoned start `interrupted` with code `unfinished`. A restart that stops processing also interrupts a run. A `failed` run has a run-wide error. A `complete` run can include failed items. A failed or targeted run leaves the earlier full snapshot intact.
- Timestamps are UTC Unix seconds. Durations are milliseconds. `observed_state`, `observed_version` and `action_needed` describe the existing check **before** execution. Script checks can decide whether work is needed without detecting a version. `target_version` is the catalog version for installs and updates. A successful installer exit does not confirm the installed version.
- `pending_since` is the oldest consecutive retained check for the same pending item, action, source and target through the snapshot. Success, a missing assignment, a target change or a history gap breaks the streak. Unrelated targeted work can be skipped. Treat elapsed time as a lower bound.
- `outcome`, `error_code`, `blocker` (executable basename), `restart` and `installer_started` distinguish a launch from a skip, detection error or preparation failure. Unknown evidence stays absent. Reporting excludes command lines, scripts, raw messages, credentials, user names and arbitrary fact values. Catalog identifiers and versions remain visible to collectors.

## JSON Lines for file collectors

Enable the optional export in client configuration.

```yaml
reporting_jsonl: true
```

Configure Splunk or your file collector to read UTF-8 JSON objects, one per line, from `reporting\events.jsonl`. Follow renames and checkpoint by file identity. The active file rotates to `.1` then `.2` at 10 MiB per file. ATC is the preferred osquery interface. JSON line extensions can read the export where already deployed, but the stream omits routine full-run results.

Each record carries `schema`, `event`, `ts`, run metadata and a database sequence when available. Expect a `start`, zero or more `item` records selected by the activity rule without the SQL row cap, then a `finish` with `result_count` and `exported_count`. Deduplicate on host, run ID, event type and item ordinal. Missing boundaries or count mismatches indicate gaps. There is no replay or atomic commit across outputs.

## Storage and recovery

Use a trusted local application data directory. Gorilla creates a protected reporting subdirectory for SYSTEM and administrators. A standard LocalSystem osquery service needs no grant. Give other trusted collectors read and traverse access to the directory and read access to inherited files, including SQLite side files. Do not grant write access to collectors. Restricted readers can require an immutable retry on a closed database. Never force immutable mode against a live writer.

SQLite uses WAL with a 250 ms busy timeout. The main file is limited to 32 MiB plus journal and shared memory space. Gorilla normally retains 100 recent attempts plus the last complete full snapshot for each source. On a full-database error it retries the reporting transaction once after dropping unprotected history. A completed full run can replace its previous snapshot within that transaction, so a failed retry preserves the old snapshot. Space is reused after pruning. A single snapshot that cannot fit will still produce a warning. A reader holding a transaction open can prevent checkpoints and temporarily stop history writes.

History starts after the management lock and logging setup. The final state and results commit together. A crash can lose unfinished item details. Reporting failures produce warnings without changing management results, retrying an installation or changing `ReportSaved`. JSONL, if enabled, continues independently when the directory is usable.

On confirmed SQLite corruption Gorilla quarantines the database and its associated WAL, shared-memory and journal files into `history.db.corrupt` and starts fresh. Only one completed quarantine is retained; an interrupted reset leaves `history.db.recovering` and resumes on the next attempt. An open reader can delay recovery until it closes. History and sequence numbers can reset, but JSONL files are left in place. Temporary lock, storage, permission or I/O failures and unsupported schema versions never trigger a corruption reset.

The database uses SQLite's `user_version` (currently 1). Future schema upgrades should migrate forward in a single transaction and preserve the public osquery views where possible. An older Gorilla refuses to write a newer schema without deleting it. Use a compatible version to resume history. No routine administrative vacuum, backup or repair is required for reporting-only history.

If manual reset is necessary, stop all readers and writers and archive the whole reporting directory before the next managed run. New history starts empty.
