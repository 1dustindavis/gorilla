# Manifests

A manifest assigns catalog items to a computer and may include other manifests or catalogs.

```yaml
name: example
managed_installs:
  - GoogleChrome
managed_uninstalls:
  - Firefox
managed_updates:
  - Jre8
optional_installs:
  - VLC
included_manifests:
  - printers
catalogs:
  - production
```

- `name`: Manifest name.
- `managed_installs`: Items installed when missing or older than the catalog version.
- `managed_uninstalls`: Items removed when installed.
- `managed_updates`: Items updated only when already installed and older than the catalog version.
- `optional_installs`: Items exposed for on-demand installation or removal through service commands and App Catalog.
- `included_manifests`: Additional manifests processed once in discovered order.
- `catalogs`: Catalogs added after those listed in client configuration.

Remote manifests are loaded from `<url>manifests/<name>.yaml`. Files listed in the configuration's `local_manifests` are processed afterward. See [the example manifest](../examples/example_manifest.yaml).

Included manifests are loaded once by their requested name. Repeating an item in the same managed action also processes it once, in first-seen order. Assignments in different actions stay separate, so avoid assigning one item to conflicting actions.

## Conditional assignments

Conditional manifest assignments require Gorilla 2.32.0 or later.

Use `conditional_items` to assign software based on what Gorilla knows about the computer. Gorilla calls these details *facts*.

### Example

This manifest installs Google Chrome on every computer. On laptops, it also installs CorporateVPN and BackupClient.

```yaml
managed_installs:
  - GoogleChrome
conditional_items:
  - condition: 'hardware.chassis == "laptop"'
    managed_installs:
      - CorporateVPN
      - BackupClient
```

List all the items that share a condition under the same key. You can also use `managed_updates`, `managed_uninstalls`, and `optional_installs` in the same block.

Gorilla starts with the items listed outside `conditional_items`, then adds the items from every matching block in order. It uses the same facts for all the manifests it reads during that check.

If a condition stops matching, Gorilla leaves installed software in place. Use `managed_uninstalls` to remove it.

If an app drops off the optional list, Gorilla clears the user's saved selection. If the app becomes available again, the user needs to select it again. App Catalog may show the old list until the next successful refresh. Gorilla checks the current manifest before installing or removing an app.

### Check your manifest

- Run `gorilla facts` on the computer to see which facts you can use. Add `--json` for JSON output.
- Run `gorilla admin validate` from the repository root to check your manifests. Use `--repo PATH` to check another repository.
- Run `gorilla -C -debug` on the computer to see which conditions matched and preview what Gorilla would do.

If Gorilla can't collect the required facts or evaluate a condition, it stops before making any software changes. Debug output includes the manifest name and block number, starting at 1. Keep secrets out of conditions and facts.

### Built-in facts

| Field | Value |
| --- | --- |
| `facts.schema_version` | Integer 1 |
| `os.platform`, `os.version`, `os.build`, `os.edition` | `windows`, version string, integer build, mapped SKU such as `Enterprise` or `unknown` |
| `hardware.architecture` | Native `amd64`, `arm64`, `x86` or `unknown` |
| `hardware.manufacturer`, `hardware.model` | Firmware strings, empty if unavailable |
| `hardware.chassis` | Firmware classification of `laptop`, `desktop`, `tablet`, `server` or `unknown` |
| `hardware.memory_bytes` | Integer physical memory available to Windows |
| `system.hostname`, `system.domain_joined`, `system.domain` | Hostname, boolean AD join status, joined domain name or empty string |

### Custom facts

You can add your own facts to `custom-facts.yaml` in the computer's [`app_data_path`](client-configuration.md). The default location is `%ProgramData%\gorilla\custom-facts.yaml`.

For example, a computer in the engineering department might have this file.

```yaml
department: engineering
rings: [stable, vpn]
kiosk: false
```

Use `custom` to refer to these values in a manifest. This example includes the `engineering` manifest when the department matches.

```yaml
conditional_items:
  - condition: '"department" in custom && custom.department == "engineering"'
    included_manifests:
      - engineering
```

The first part checks that `department` exists. If the file is missing, `custom` is empty. A missing key has the value `nil`, so a comparison like `custom.department != "engineering"` can be true even if nobody set the department.

Use a local, absolute path. Have your management tool replace the whole file in one step so Gorilla never reads a partial update.

- SYSTEM or the local Administrators group must own the file and its folder. Only those accounts can have permission to write, delete, or change permissions.
- Disable permission inheritance on the file. Give SYSTEM and Administrators full control and other accounts at most read access. If needed, run `gorilla facts` as an administrator.
- Avoid reparse points in the path and hard links to the file.

Use a single YAML mapping or JSON object up to 64 KiB. Values can be strings, booleans, signed 64-bit integers, finite floats, lists, or objects with string keys. Quote dates. Gorilla rejects nulls, duplicate keys, aliases, and anchors. The limits are eight levels, 256 entries per list or object, and 4,096 bytes per string.

### Writing conditions

Quote the condition in YAML. It must evaluate to `true` or `false`.

| Example | Matches |
| --- | --- |
| `os.build >= 26100 && hardware.architecture == "amd64"` | Computers running build 26100 or later on AMD64 |
| `system.hostname startsWith "LAB-"` | Computers whose names start with `LAB-` |
| `"rings" in custom && "vpn" in custom.rings` | Computers with `vpn` in their custom list of rings |

String comparisons are case sensitive. Use `os.build` for numeric comparisons. Gorilla reports an error if you misspell a built-in fact.

Repository manifests can use `included_manifests` inside a condition. Local manifests load after Gorilla finishes processing includes, so they can only use the four software lists. Keep `catalogs` at the top level. Gorilla rejects nested conditions and unknown keys inside a block.

Gorilla supports a subset of [Expr](https://expr-lang.org/) with comparisons, boolean operators, list and map membership, string tests, and numeric multiplication, subtraction, division, and remainder. Functions, ranges, loops, and concatenation are disabled. Each condition can use up to 4,096 bytes and 1,000 syntax nodes.
