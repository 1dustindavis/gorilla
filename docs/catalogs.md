# Catalogs

A catalog maps unique item names to installation, removal, and status-check metadata. Catalogs are loaded in the order configured; each catalog should contain only one entry for a given item name.

```yaml
ExampleApp:
  display_name: Example App
  supported_architectures: [amd64, arm64]
  description: A short plain-text description of the application.
  icon: icons/example-app.png
  version: 1.2.3
  dependencies:
    - ExampleDependency
  check:
    registry:
      name: Example App
      version: 1.2.3
  installer:
    type: msi
    location: packages/example-app-1.2.3.msi
    hash: <sha256>
    arguments:
      - 'INSTALLDIR=C:\Program Files\Example App'
```

See [the complete example catalog](../examples/example_catalog.yaml).

## Item keys

- `display_name`: Human-readable item name.
- `description`: Optional plain-text, concise human-readable description.
- `icon`: Optional repository-relative PNG path used by App Catalog. Square 256×256 artwork is recommended. Other PNG dimensions are supported and are scaled proportionally without cropping.
- `version`: Desired application version.
- `supported_architectures`: Optional [native architecture allowlist](#supported-architectures).
- `dependencies`: Item names that must be processed first.
- `check`: One status-check definition.
- `installer`: Installation metadata.
- `uninstaller`: Removal metadata for `managed_uninstalls` and optional removals.
- `preinstall_script`: PowerShell run before installation. A nonzero exit stops the install.
- `postinstall_script`: PowerShell run after a successful installation. A nonzero exit is reported as an error.
- `preinstall_script_file`, `postinstall_script_file`: [PowerShell files](#script) for the same steps.

## Supported architectures

Omit `supported_architectures` to allow all devices. Otherwise, list one or
more distinct values from `amd64`, `arm64` and `x86`. The builder checks
the list and preserves it regardless of the builder's own architecture.

This restriction applies independently of [manifest conditions](manifests.md).
Gorilla checks the native machine architecture after selecting the first
actionable catalog definition. It never falls back to another catalog on a
mismatch. List emulated configurations explicitly if you support them.
This check cannot determine the architecture of an installed application.

When the architecture is unknown or outside the list, Gorilla hides the item
from App Catalog and skips detection, install, update and removal. Managed
runs report `skipped` with `unsupported_architecture`. An install requiring
a skipped dependency fails. A targeted App Catalog request that becomes
ineligible records the same code on the run before starting an item. Changing the list never triggers removal.

Upgrade the builder and clients before relying on this field. Older builders
can drop it and older clients ignore it. Use distinct item names for separate
architecture builds. Catalog selection does not choose between variants.

## Status checks

Gorilla selects the first configured check in this order: `script` or `script_file`, `file`, `registry`, then `appx`.

An empty file list (`file: []`) is equivalent to omitting `file`. Gorilla continues to the next configured check. With no other check, Gorilla takes no action.

Older clients can skip registry and AppX checks when `file: []` is present. Rebuild and publish catalogs with the updated `gorilla admin build` to omit empty lists for those clients. Review affected assignments before rollout, including managed removals that may now run.

### File

```yaml
check:
  file:
    - path: C:\Program Files\Example\example.exe
      version: 1.2.3
      hash: <sha256>
```

`path` is required. `version` and `hash` are optional checks against the file's Windows metadata or content. Multiple file entries may be supplied.

### Script

```yaml
check:
  script: |
    if (Test-Path 'C:\Program Files\Example\example.exe') { exit 1 }
    exit 0
```

For installs and updates, exit `0` means action is needed and a nonzero exit means no action. Removal uses the inverse interpretation.

To keep a script in the repository, use `script_file` for a check or `preinstall_script_file` and `postinstall_script_file` for installation.

```yaml
check:
  script_file:
    location: packages/example/check.ps1
    hash: <sha256>
postinstall_script_file:
  location: packages/shared/configure.ps1
  hash: <sha256>
```

Use either a file or an inline script for each step. Several items can use the same `.ps1` file. To run a script as the installer or uninstaller, use `type: ps1`.

Keep check scripts read-only. Gorilla runs them during CheckOnly and when refreshing App Catalog. If Gorilla can't retrieve or verify a check script, the check fails.

### Registry

```yaml
check:
  registry:
    name: Example App
    version: 1.2.3
```

`name` is matched against `DisplayName` entries under the Windows uninstall registry keys. `version` is compared with `DisplayVersion`.

### AppX/MSIX

```yaml
check:
  appx:
    name: Example.Package.Name
    version: 1.2.3.0
```

`name` is the package `DisplayName` returned by `Get-AppxProvisionedPackage -Online`; `version` is the minimum acceptable version.

## Installer and uninstaller keys

- `type`: `nupkg`, `msi`, `exe`, `ps1`, or `msix`.
- `location`: Package path relative to `url_packages` or `url`.
- `hash`: Required SHA-256 for downloaded packages.
- `arguments`: Optional arguments for MSI, EXE, or MSIX installation and EXE removal.
- `additional_files`: [Files the installer or uninstaller needs](#additional-files).
- `package_id`: Optional Chocolatey package ID for `nupkg`; setting it avoids ambiguous automatic detection.

Pass each MSI property as one `NAME=value` argument, even when the value contains spaces. Gorilla adds the Windows Installer quotes. Use YAML single quotes around the entire argument to preserve backslashes.

For MSIX removal, set `uninstaller.type: msix`. No uninstaller `location` or `hash` is needed; Gorilla uses `check.appx.name` to remove the provisioned package and per-user registrations.

### MSI restarts

Gorilla passes `/norestart` to Windows Installer for installation, updates and removal. If the MSI succeeds and requires a restart (3010), Gorilla continues with post-install scripts and remaining items. If Windows Installer has already initiated a restart (1641), Gorilla stops the run without starting post-install scripts or further items. Gorilla does not schedule a restart.

The affected item in [the run report](client-configuration.md#run-report) includes `Restart` set to `required` or `initiated`. A later post-install failure still reports the restart requirement. Gorilla also records the request in the volatile registry key `HKLM\SOFTWARE\Gorilla\RestartRequired` until Windows restarts.

### MSI removal

Keep the usual `check` to detect the app. To remove a machine-wide installation without downloading the MSI, use the exact product code or the upgrade code shared across releases.

```yaml
uninstaller:
  type: msi
  upgrade_code: "{4BB76213-C480-4B66-BB00-5D66FC791F09}"
```

For an exact match, replace `upgrade_code` with `product_code` and the product's GUID. Quote the GUID and include the braces. Omit `location`, `hash`, `arguments`, `package_id` and `additional_files`.

If the check calls for removal, Gorilla requires exactly one installed machine-wide product to match. Use `product_code` when editions or architectures share an upgrade code. Existing MSI uninstallers using `location` and `hash` still work.

## Additional files

If an MSI needs a transform, put both files in the same repository directory.

```yaml
installer:
  type: msi
  location: packages/example/1.2.3/setup.msi
  hash: <sha256>
  arguments:
    - TRANSFORMS=site.mst
  additional_files:
    - location: packages/example/1.2.3/site.mst
      hash: <sha256>
```

Use `additional_files` with `msi`, `exe` or `ps1`. Give each file a unique name, ignoring case. Include the extension in EXE filenames. Use a separate directory for each version. Gorilla starts the installer in that directory in the cache, so arguments can refer to files by name. List any files needed for removal under `uninstaller.additional_files`.

Gorilla downloads the files you list. The installer decides how to use them. For example, an EXE can take `arguments: ["/configure", "settings.xml"]`. If a patch needs an absolute path, a PowerShell installer can use `$PSScriptRoot` to locate the patch.

## Repository files

Use paths relative to `url_packages` or `url`, with forward slashes. Supply the SHA-256 hash of each file. Make sure only administrators and SYSTEM can modify the cache. Gorilla reuses cached files when their hashes match. For items with additional files or external installation scripts, Gorilla verifies the installer and all required files and scripts before running the first step. CheckOnly retrieves only the check script.

Upgrade clients and [repository administration tools](repo-admin-tools.md) before using these keys. Older clients can ignore required files or scripts. If you upgrade in stages, assign a separate catalog to the upgraded clients.
