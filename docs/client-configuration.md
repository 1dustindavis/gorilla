# Client configuration

Gorilla reads YAML configuration from `%ProgramData%\gorilla\config.yaml` by default. To use another file:

```powershell
gorilla.exe -config C:\path\to\config.yaml
```

## Example

```yaml
url: https://example.com/gorilla/
manifest: example
catalogs:
  - production
app_data_path: C:/ProgramData/gorilla
service_interval: 1h
```

`url` and `manifest` are required for normal managed runs. Repository URLs must include a trailing slash because Gorilla appends paths such as `manifests/example.yaml`.

HTTP and HTTPS downloads time out after 60 seconds without receiving data. There is no overall time limit for a download that keeps making progress.

## Keys

- `url`: Base URL containing the `manifests/` and `catalogs/` directories. A local repository may use `file://C:/example/gorilla/` or `file:///C:/example/gorilla/`. Use `file://server/share/gorilla/` for a UNC share.
- `manifest`: Primary manifest assigned to the computer.
- `catalogs`: Optional ordered list of catalogs. Catalogs may instead be supplied by manifests.
- `url_packages`: Optional alternate base URL for package downloads. Defaults to `url`.
- `local_manifests`: Optional list of local manifest paths processed after remote manifests.
- `app_data_path`: Working directory for cache, logs, reports, and the service manifest. Defaults to `%ProgramData%\gorilla`.
  If Gorilla cannot open `gorilla.log`, it warns on stderr, continues the run and retries file logging on the next run. The working directory must still be usable.
  Package downloads enter the cache only after their hash matches. A failed download leaves the previous cached file alone.
  Gorilla writes the latest [run report](#run-report) to `GorillaReport.json` in this directory.
- `service_interval`: Interval between service runs in Go duration format, such as `30m`, `1h`, or `2h`. Defaults to `1h`.
- `auth_user` and `auth_pass`: Optional HTTP Basic Authentication credentials.
- `tls_auth`: Enables mutual TLS when `true`.
- `tls_client_cert`, `tls_client_key`, and `tls_server_cert`: PEM paths used for mutual TLS.
- `verbose`, `debug`, and `checkonly`: Optional runtime behavior flags.

Repository administration does not use client configuration. See [Repository administration](repo-admin-tools.md).

## Run report

Each managed run, including an App Catalog install or removal, replaces `GorillaReport.json`.

- `Manifest` is the configured starting manifest. `Manifests`, `LocalManifests`, and `Catalog` list what Gorilla successfully loaded, in order.
- `Conditions` shows the manifest, block number, line, and outcome for each [conditional assignment](manifests.md#conditional-assignments). It omits expressions and fact values.
- `Results` shows each item's action, outcome, and error code. `InstalledItems` includes successful installs and updates. `UninstalledItems` lists successful removals.
- `RunErrorCode` identifies a run-wide failure. If a file failed to load, check `FailedManifest` or `FailedCatalog`.

Run `gorilla -C` to preview changes without replacing the saved report. Planned actions show up as `planned`. If a file fails to load, Gorilla prints a partial report and exits with an error.
