# Repository administration

Use `gorilla admin` commands to manage a Gorilla repository. These commands do not use Gorilla’s client config file.

## Validate manifests

Run `gorilla admin validate --repo PATH` from any supported administration platform. The default path is the current directory. Validation compiles every conditional expression and checks included manifest paths and assignment names against repository package info. It stops at the first error. Dynamic custom values need endpoint testing with CheckOnly. Cleanup considers all branches regardless of the administrator's machine.

When checking assignment names, validation warns about each package-info file with a nonempty `blocking_apps` list. Gorilla ignores this field and can install software while those apps are running. Remove the field and handle any required process checks in your installer. The warning alone does not fail validation.

## Build catalogs

From the repository root:

```text
gorilla admin build
```

Or specify the repository explicitly:

```text
gorilla admin build --repo /srv/gorilla
gorilla admin build --repo C:\gorilla-repo
```

If `--repo` is omitted, Gorilla uses the current working directory.

The build recursively reads `.yaml` and `.yml` files under `packages-info/` and regenerates `catalogs/<catalog>.yaml`.

Every package-info record must explicitly contain:

```yaml
item_name: GoogleChrome
catalog: base
version: 145.0.7632.76
```

`item_name`, `catalog`, and `version` are required. Gorilla does not infer them from `display_name` or the filename. Catalog names cannot contain path separators, `..`, or platform-specific path syntax.

You can keep older package-info files. Gorilla publishes the newest compatible
version of each item per catalog, regardless of filename or file order.

Versions must use dotted numbers such as `1`, `1.0`, `24.09`, `2.47.1`, or `145.0.7632.76`. Values such as `latest`, `stable`, `1.2-beta`, `v2.4.1`, or `2026-Q3` are not supported.

### Architecture variants

For two Chrome installers, use the same name in both files and put `Chrome`
in your manifest once. Each file has its own installer, hash and checks.

```yaml
# chrome-x64.yaml
item_name: Chrome
catalog: base
version: "145.0"
supported_architectures: [amd64]
```

```yaml
# chrome-arm.yaml
item_name: Chrome
catalog: base
version: "145.0"
supported_architectures: [arm64]
```

If only x64 gets version 146, Arm devices still get 145. Builds at the
same version (including `145` and `145.0`) must cover different architectures.
An overlap stops the build before it replaces any catalogs.

**Upgrade clients and admin tools first.** Older cleanup tools can delete a
build another architecture still needs. Check older package-info files too.
Omitting `supported_architectures` makes that build eligible on every device.

The builder writes `architecture_variants` only when multiple builds win.
Keep using one file per build in `packages-info`.

Gorilla builds the new catalogs in a temporary directory first. It replaces `catalogs/` only after the full build succeeds.

On macOS and Linux, the first build creates `catalogs/` with mode `0755` subject to your umask. Rebuilds preserve the directory's permission bits and require owner write access.

Package-info can still use the normal catalog fields, including display name, description, icon, dependencies, checks, installer/uninstaller settings, blocking apps, and pre/post-install scripts.

See [the package-info example](../examples/example_package-info.yaml).

## Import packages with AutoPkg

[Gorilla Recipes](https://github.com/1dustindavis/gorilla-recipes) includes AutoPkg recipes and processors that download and verify Windows installers. You can run them on any platform AutoPkg supports, including macOS and Linux.

Follow the [quick start](https://github.com/1dustindavis/gorilla-recipes#quick-start) to create trusted overrides. Set `GORILLA_REPO` in each override to the same local staging directory.

For example, `VSCode-Win64.gorilla` saves the installer in `packages/` and writes a package-info record under `packages-info/`. After all imports succeed, run `MakeCatalogs.gorilla` to call `gorilla admin build`. The recipes use the `alpha` catalog by default. Review `catalogs/alpha.yaml` before publishing. The recipes leave your manifests unchanged.

## Repository cleanup

For repositories that use conditional assignments, run cleanup with Gorilla 2.32.0 or later. Older versions can delete packages referenced only in conditional blocks.

Preview repository cleanup with:

```text
gorilla admin cleanup
gorilla admin cleanup --repo /srv/gorilla --keep 2
```

Apply the cleanup with:

```text
gorilla admin cleanup --apply
gorilla admin cleanup --repo /srv/gorilla --keep 3 --apply
```

If `--repo` is omitted, Gorilla uses the current working directory. `--keep` defaults to `3` versions per active item and architecture, including the current version. Cleanup only previews changes unless `--apply` is provided.

Cleanup checks every manifest under `manifests/`, then follows dependencies from every current build. An item is active if any manifest or active dependency references it. Gorilla keeps the newest `--keep` versions per architecture. A shared file stays as long as any architecture needs it. Items that are not referenced are abandoned, regardless of `--keep`.

Upgrade every copy of Gorilla that builds or cleans up the repository before using [additional files or script files](catalogs.md#additional-files). Older builds can drop those keys from generated catalogs. Older cleanup commands can delete the files.

Cleanup tracks icons, installers, uninstallers, their `additional_files`, and files referenced by `check.script_file`, `preinstall_script_file` and `postinstall_script_file`. Inline PowerShell fields such as `check.script`, `preinstall_script`, and `postinstall_script` are script contents, not file paths. A shared file is kept as long as any surviving package-info record still uses it. Missing referenced files are reported but are not deleted.

With `--apply`, Gorilla removes superseded and abandoned package-info files, removes abandoned files under `packages/` and `icons/`, rebuilds the catalogs, and removes directories that became empty. The `packages/`, `icons/`, and `packages-info/` roots are never removed, and directories containing files such as `.gitkeep` stay in place.

Before deleting anything permanently, Gorilla moves the cleanup candidates into a temporary staging directory inside the repository. It then rebuilds the catalogs from the files that remain. If staging or catalog generation fails, Gorilla restores the staged files. After the new catalogs are in place, cleanup is committed and the staged files are deleted.

`--apply` is the only option that removes files. Cleanup does not prompt for confirmation, change manifests, create Git commits, or delete unrelated repository files.

## Interrupted or overlapping admin work

Gorilla uses `.gorilla-admin.lock` so only one build or cleanup apply runs at a
time. Cleanup also recalculates its plan after taking the lock and stops if the
plan changed. Stop other tools that write to the repository before running
either command. The lock only coordinates Gorilla commands.

If a command is interrupted, Gorilla leaves its lock and staging directories in
place and blocks another admin operation. Recover them before retrying:

1. Stop all admin commands and other repository writers. Back up any leftover `.gorilla-cleanup-*` and `.catalogs-build-*` directories.
2. If `catalogs/` is missing, `.catalogs-build-*-previous` may contain the last published catalogs. Treat other `.catalogs-build-*` directories as incomplete.
3. Restore files from `.gorilla-cleanup-*` only when they will not overwrite newer files. If the state is unclear, restore the repository from a known-good backup or revision.
4. Move the remaining staging directories out of the repository and remove the empty lock. Run `gorilla admin build`, then review a fresh cleanup preview.

## Admin binaries for macOS and Linux

Gorilla releases include repository-admin binaries for macOS (arm64) and Linux (amd64 and arm64). Download the appropriate `gorilla-admin-<version>-<os>-<arch>` file from [GitHub Releases](https://github.com/1dustindavis/gorilla/releases).

These binaries support `gorilla admin build` and `gorilla admin cleanup`, including `--apply`. They are only for repository administration. The Gorilla client and service remain Windows-only.
