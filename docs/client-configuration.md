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
  Gorilla writes the latest [run report](#run-report) to `GorillaReport.json` in this directory.
- `service_interval`: Interval between service runs in Go duration format, such as `30m`, `1h`, or `2h`. Defaults to `1h`.
- `auth_user` and `auth_pass`: Optional HTTP Basic Authentication credentials.
- `tls_auth`: Enables mutual TLS when `true`.
- `tls_client_cert`, `tls_client_key`, and `tls_server_cert`: PEM paths used for mutual TLS.
- `verbose`, `debug`, and `checkonly`: Optional runtime behavior flags.

Repository administration does not use client configuration. See [Repository administration](repo-admin-tools.md).

## Run report

Each managed run replaces `GorillaReport.json`, including an install or removal requested from App Catalog.
Run `gorilla -C` to print a preview without replacing the saved report.

### Which files did Gorilla use?

For example, suppose the configuration above selects the `example` manifest and the `production` catalog.
The manifest includes `engineering`, which adds the `tools` catalog. A local manifest adds the `testing` catalog.
This part of the report shows the order Gorilla loaded them in.

```json
{
  "Manifest": "example",
  "Manifests": ["example", "engineering"],
  "LocalManifests": ["C:\\ProgramData\\gorilla\\local.yaml"],
  "Catalog": ["production", "tools", "testing"]
}
```

- `Manifest` is still the configured starting point. `Manifests` lists repository names in processing order, even when a file has a different `name` inside it. Gorilla processes each include once and skips includes whose conditions didn't match.
- `LocalManifests` lists the paths Gorilla read after the repository manifests. Missing optional files are skipped. You may see the service's saved selections or a temporary removal manifest here.
- `Catalog` lists the catalogs Gorilla loaded in priority order. Catalogs from the configuration come first, followed by new ones from the manifests.

If Gorilla stops while loading a file, check `FailedManifest` or `FailedCatalog`. The lists show only files that finished loading.
For example, if `tools` contains invalid YAML, `Catalog` contains only `production` and `FailedCatalog` is `tools`.
If a manifest fails, `Catalog` is empty because Gorilla loads all the manifests first.
In either case, `RunErrorCode` is `repository_preparation_failed` and Gorilla makes no software changes.

For [conditional assignments](manifests.md#conditional-assignments), `Conditions` lists each block Gorilla reached.
Use `Manifest`, `Block` (starting at 1), and `Line` to find it. `Outcome` is `matched`, `unmatched`, `invalid_block`, `compile_failed`, `facts_failed`, or `evaluation_failed`.
These entries leave out expression text and fact values.

### What changed?

`Results` lists each item's action, outcome, and any error code. `InstalledItems` includes successful installs and updates.
`UninstalledItems` lists successful removals. Check `RunErrorCode` for a failure that affected the run as a whole.

In a preview, `CheckOnly` is true and the item lists show planned work. Successful results are marked `planned`.
If repository preparation fails, Gorilla prints the partial report and still exits with an error.
