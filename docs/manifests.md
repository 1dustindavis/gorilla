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

Upgrade clients **and cleanup tooling** before using this key. Older clients ignore the entire block and older cleanup tools can delete packages referenced only inside it.

```yaml
managed_installs: [SecurityAgent]
conditional_items:
  - condition: 'hardware.chassis == "laptop"'
    managed_installs: [CorporateVPN]
  - condition: 'os.build >= 26100 && hardware.architecture == "amd64"'
    optional_installs: [DeveloperTools]
  - condition: '"department" in custom && custom.department == "engineering"'
    included_manifests: [engineering]
  - condition: '"rings" in custom && "pilot" in custom.rings'
    managed_updates: [PilotClient]
  - condition: '"environment" in custom && custom.environment == "production"'
    managed_uninstalls: [DebugTools]
```

Quote every condition as a YAML string. Each matching block appends its lists after unconditional entries in document order. Remote includes use the same queue as unconditional includes. Local manifests can condition the four software lists only. Keep catalogs at the top level. Nesting and unknown block fields cause errors.

Gorilla collects facts once when it encounters the first condition in a resolution. A syntax, type, collection or evaluation failure stops resolution before software processing. A false condition withdraws its contribution. Software stays installed unless separately removed. The service clears saved selections that lose optional eligibility, including when an unconditional optional assignment is withdrawn. Users must select the app again if eligibility returns. An existing App Catalog snapshot can show old data until refresh succeeds. Actions check current policy.

### Check a condition

Run `gorilla admin validate --repo PATH` before publishing. On a configured Windows endpoint, run `gorilla facts` for YAML or `gorilla facts --json` for JSON. Treat the output as sensitive. Use `gorilla -C -debug` to preview actions and see each condition, one-based block number and match result. Keep secrets out of expressions and facts.

The supported Expr subset includes comparisons, boolean operators, membership in lists and maps, string tests such as `startsWith`, and numeric multiplication, subtraction, division and remainder. Functions, ranges, loops and concatenation are disabled. Conditions must return a boolean and fit 4096 bytes and 1000 syntax nodes. Compare builds numerically. String comparisons are case sensitive. Missing custom keys yield nil, so even a typo can make `custom.key != "value"` true. Guard optional keys with `"key" in custom && ...`. Unknown built-in fields fail compilation.

| Field | Value |
| --- | --- |
| `facts.schema_version` | Integer 1 |
| `os.platform`, `os.version`, `os.build`, `os.edition` | `windows`, version string, integer build, mapped SKU such as `Enterprise` or `unknown` |
| `hardware.architecture` | Native `amd64`, `arm64`, `x86` or `unknown` |
| `hardware.manufacturer`, `hardware.model` | Firmware strings, empty if unavailable |
| `hardware.chassis` | Firmware classification of `laptop`, `desktop`, `tablet`, `server` or `unknown` |
| `hardware.memory_bytes` | Integer physical memory available to Windows |
| `system.hostname`, `system.domain_joined`, `system.domain` | Hostname, boolean AD join status, joined domain name or empty string |

### Organization facts

Have elevated management tooling atomically replace `custom-facts.yaml` in the configured absolute local `app_data_path` (normally `%ProgramData%\gorilla`). Its contents appear under `custom`. An absent file gives an empty object.

```yaml
department: engineering
rings: [stable, vpn]
kiosk: false
```

Use a trusted directory tree. SYSTEM or local Administrators must own the file and containing directory. Only these principals may have write, delete or permission-changing rights. Disable inheritance on the file, grant SYSTEM and Administrators full control, and restrict other accounts to read access if needed. Run inspection elevated if read access is restricted. Reparse points and multiply linked files are unsupported.

Use one YAML mapping or equivalent JSON object up to 64 KiB. Values can be strings, booleans, signed 64-bit integers, finite floats, lists or string-keyed objects. Quote dates. Nulls, duplicate keys, aliases and anchors are invalid. Limits are eight levels, 256 entries per collection and 4096 bytes per string.
