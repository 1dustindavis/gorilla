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

## Keys

- `url`: Base URL containing the `manifests/` and `catalogs/` directories. A local repository may use `file://C:/example/gorilla/` or `file:///C:/example/gorilla/`. Use `file://server/share/gorilla/` for a UNC share.
- `manifest`: Primary manifest assigned to the computer.
- `catalogs`: Optional ordered list of catalogs. Catalogs may instead be supplied by manifests.
- `url_packages`: Optional alternate base URL for package downloads. Defaults to `url`.
- `local_manifests`: Optional list of local manifest paths processed after remote manifests.
- `app_data_path`: Working directory for cache, logs, reports, and the service manifest. Defaults to `%ProgramData%\gorilla`.
  Package downloads enter the cache only after their hash matches. A failed download leaves the previous cached file alone.
  Managed runs write `GorillaReport.json` directly in this directory, including targeted App Catalog installs and removals.
  The file describes the latest run. `InstalledItems` and `UninstalledItems` list completed work. Installs and updates share the install list.
  `Results` includes every requested item, its action, outcome, and any error code. `RunErrorCode` records a repository setup failure.
  Check-only runs print the report without saving it. `CheckOnly` is true, item lists show planned work, and result outcomes are `planned`.

- `service_interval`: Interval between service runs in Go duration format, such as `30m`, `1h`, or `2h`. Defaults to `1h`.
- `auth_user` and `auth_pass`: Optional HTTP Basic Authentication credentials.
- `tls_auth`: Enables mutual TLS when `true`.
- `tls_client_cert`, `tls_client_key`, and `tls_server_cert`: PEM paths used for mutual TLS.
- `verbose`, `debug`, and `checkonly`: Optional runtime behavior flags.

Repository administration does not use client configuration. See [Repository administration](repo-admin-tools.md).
