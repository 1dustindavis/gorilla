# Windows service

The [App Catalog contract](../gorilla-ui/docs/app-catalog-contract.md) defines the state, policy, action, and result model used by the live v1 protocol. [App Catalog operation recovery](../gorilla-ui/docs/app-catalog-recovery.md) documents mutation identity, bounded in-memory operation retention, reconnect behavior, and service-restart semantics.

The Gorilla service runs managed application processing on a schedule and exposes a named-pipe endpoint for App Catalog and command-line requests.

- Service name: `gorilla`
- Named pipe: `\\.\pipe\gorilla-service`
- Account: `LocalSystem` for the packaged service
- Configuration: `%ProgramData%\gorilla\config.yaml`
- Local service manifest: `<app_data_path>\service-manifest.yaml`
- Default interval: `1h`

Set another interval with Go duration syntax:

```yaml
service_interval: 30m
```

The service opens its named pipe before reporting that it is running. If the
listener later fails, the service logs the error and stops cleanly. Startup and
scheduled failures include the trigger and failure stage. HTTP warnings do not
include repository URLs.

Named-pipe requests are limited to 64 KiB and must arrive within 30 seconds.
Clients that stall before sending a request are disconnected so they do not
permanently consume request handlers.
Error envelopes for malformed, oversized, or timed-out requests are best
effort. Gorilla disconnects these clients without waiting for them to read, so
they may see either `invalid_request` or a closed connection.

If a targeted action stops unexpectedly, Gorilla marks the operation as failed
and releases the managed execution lock. A verification failure does not hide
an earlier installer failure. A failed refresh keeps the previous catalog
snapshot, and an icon failure affects only that icon.

## Official installation

The versioned `gorilla-<version>.msix` release artifact installs App Catalog and registers the automatic Gorilla service. To let Windows restart the service during an upgrade, follow the [MSIX upgrade instructions](app-catalog.md#upgrading-an-existing-msix-installation).

## Standalone deployment

The standalone `gorilla-<version>.exe` supports custom service deployment. Run these commands from an elevated PowerShell or Command Prompt:

```powershell
gorilla.exe -c C:\ProgramData\gorilla\config.yaml -serviceinstall
gorilla.exe -c C:\ProgramData\gorilla\config.yaml -servicestart
gorilla.exe -c C:\ProgramData\gorilla\config.yaml -servicestatus
gorilla.exe -c C:\ProgramData\gorilla\config.yaml -servicestop
gorilla.exe -c C:\ProgramData\gorilla\config.yaml -serviceremove
```

Windows uses `-service` when the Service Control Manager launches Gorilla.
Running it directly from a console fails because there is no connection to the
service controller. To troubleshoot, check `-servicestatus` from an elevated shell
and inspect `<app_data_path>\gorilla.log`.

Managed runs that share an `app_data_path` do not run at the same time. If the
service or another standalone process already owns execution, Gorilla fails the
new run immediately instead of waiting. The persistent
`.gorilla-execution.lock` file only identifies the shared state; Windows releases
its active file lock when the owning process exits or stops unexpectedly.

## Service commands

Use `-S` or `-servicecmd` to communicate with the running service:

```powershell
gorilla.exe -S ListOptionalInstalls
gorilla.exe -S GetExecutionStatus
gorilla.exe -S InstallItem:VLC
gorilla.exe -S RemoveItem:VLC
gorilla.exe -S StreamOperationStatus:<operationId>
```

A standard user may see **Access is denied** from `-servicestatus`, which queries
the Windows Service Control Manager. Use `-S GetExecutionStatus` to check for
active work through Gorilla's named pipe. The CLI retries opening the pipe for
up to five seconds for `GetExecutionStatus` and `ListOptionalInstalls`, and
30 seconds for other commands. These limits apply only to connecting.

`GetExecutionStatus` reports `busy` or `idle` immediately for service work and
standalone Gorilla runs sharing the service's `app_data_path`. If the service
cannot check the execution lock, the command returns an error.

`InstallItem` and `RemoveItem` report acceptance and an `operationId`; acceptance
means the service queued the request, not that installation or removal finished.
The service owns accepted work before replying. Operations remain queued while
waiting for another managed run to release the execution lock.
`StreamOperationStatus` reports only that the status stream was acknowledged.
An explicitly unavailable catalog snapshot is reported as unavailable, not as an
empty optional-install list. Older service responses without that field still work.

Process logs are written to `<app_data_path>\gorilla.log`, which defaults to `%ProgramData%\gorilla\gorilla.log`.

`ListOptionalInstalls` resolves effective optional assignments using manifest and
catalog precedence. Missing or invalid entries remain visible with an unknown
state and disabled actions. Detection failures remain distinct from absence.
Multiple plausible registry substring matches are reported as unknown without
an installed version instead of exposing a map-order-dependent match.
`installRequirement` separately carries the selected check's Satisfied or
NotSatisfied result. This allows script-check items to remain installable without
claiming that the script proved physical presence or a version. Gorilla's
script-first check precedence is unchanged.
`InstallItem` and `RemoveItem` re-resolve policy before changing local selection,
so the same restrictions apply to App Catalog and direct command-line requests.
Install authorization validates the complete dependency graph and rejects
missing or invalid dependencies, cycles, and dependencies assigned to managed
uninstall. Before each scheduled or requested managed run, the service removes
local install selections superseded by administrator-managed uninstall policy.

Installing adds a persistent local managed install. Removing clears that
selection and supplies a service-owned temporary uninstall manifest to the next
serialized managed run. The temporary manifest is removed after the run and is
not added to configured local manifests. Old `managed_uninstalls` written inside
`service-manifest.yaml` are cleared when the service starts; administrator-owned
managed uninstalls in other manifests are unchanged. This automatic migration
prevents an old UI removal request from repeatedly uninstalling software. If the
service-owned manifest cannot be read, parsed, or rewritten, startup stops with
the manifest path, reason for the migration, and underlying filesystem/YAML error.

The service writes and flushes a complete temporary file before replacing the
local manifest. If the write or replacement fails, the old manifest stays in
place.

On Windows, the replacement keeps the existing owner, permissions, and explicit
integrity label. The service account must be able to read and set that metadata
and replace files in the directory. A manifest symbolic link must point to an
existing file.

Inherited permissions and protected custom access lists are supported. Gorilla
rejects a custom access list that still has inheritance enabled because Windows
may merge inherited entries during replacement. Protect the custom list or
restore the directory's inherited permissions before retrying.
