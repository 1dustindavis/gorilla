# App Catalog

![Gorilla App Catalog](assets/catalog-default.png)

App Catalog is Gorilla's Windows app for optional software. It gives users a simple way to find software Gorilla has made available, install it, remove it, and check what happened.

> **Pre-release:** App Catalog is still under development. Its behavior and interface may change before release.

## What you can do

App Catalog shows software assigned as `optional_installs` in Gorilla. Search matches the app name, item name, or description and ignores leading and trailing spaces.

Depending on the app's current state, you may see actions such as:

- **Install** — install the app and have Gorilla keep it installed.
- **Update** — install an available update.
- **Enable Updates** — start managing an app that is already installed so Gorilla keeps it installed and updated.
- **Remove** — stop managing the app and uninstall it once. If the app appears absent after a failed install, **Remove** clears the install request. If the app has been installed since the last refresh, Gorilla can uninstall it.

Not every action is always available. Gorilla checks the computer's current state and Gorilla's catalog before allowing a change. The app details page shows the available action buttons without a separate action availability section.

Removing an app does not create a permanent rule to keep it uninstalled. If it is installed again later outside Gorilla, App Catalog will not automatically remove it again unless another policy requires that.

## How actions run

Installing an app installs that app and any dependencies it needs. Removing an app removes only that app.

App Catalog actions do not run unrelated installs, removals, or updates. Regular Gorilla runs still manage the full set of software assigned to the computer.

## Restart required

If an MSI installation, update, or removal requires a restart, App Catalog shows **Restart required** until you restart Windows.

Save your work, then select **Restart…** and confirm with **Restart now**. **Cancel** is selected by default and leaves the notice in place. Windows asks open apps to close. Some apps can delay a restart, but you might not get a chance to save changes.

Before requesting a restart, App Catalog checks with the Gorilla service for work in progress, including scheduled runs that don't appear in Activity. If Gorilla is busy or the check fails, App Catalog leaves the notice in place and you can try again later. Windows uses your account's restart permissions.

This notice covers the whole computer. It can appear even when no optional software is assigned. It doesn't reveal the name of a managed app or add it to the catalog. If a scheduled run finishes while App Catalog is open, use **Refresh** or switch back to the window to check for the notice.

## App icons

Repositories can provide an optional icon for each catalog item. A square 256×256 PNG is recommended. If no usable icon is available, App Catalog uses Gorilla's generic application symbol.

## Activity and Retry

Open **Activity** to see installs and removals that are running or recently finished. You can close and reopen App Catalog without restarting work that is already running in the Gorilla service.

If something fails, hover over the card's status or open the app's details for more information. **Technical details** are available when more information is useful for troubleshooting.

Some failed or interrupted actions also offer **Retry**. Retry starts a new attempt using the app's current state and rules; it does not simply repeat the old request.

## Refresh and offline use

App Catalog normally shows saved information quickly when it opens, then refreshes it from the Gorilla service.

Use the refresh button next to the freshness status to ask Gorilla for the latest software and status information. If the service is temporarily unavailable, App Catalog may continue showing saved data with a warning that it could be out of date. New installs, removals, and retries still require the service to be available.

If there is no saved data and Gorilla cannot load fresh data, App Catalog shows that it could not load the catalog rather than pretending the list is empty.

## Installing App Catalog

App Catalog is included in Gorilla's versioned MSIX package. For a first installation, run this command in an elevated PowerShell window and substitute the downloaded package name.

```powershell
Add-AppxPackage -Path .\gorilla-2.31.17.msix
```

The package installs App Catalog and the Gorilla Windows service. The service does the privileged work such as checking software state and installing or removing apps; App Catalog is the user interface for requesting and viewing that work.

App Catalog needs Gorilla configuration with at least one `optional_installs` assignment before software will appear. Gorilla's normal scheduled management continues even when App Catalog is closed.

## Upgrading an existing MSIX installation

Closing App Catalog leaves the Gorilla service running. Windows can report `0x80073D02` (package in use) even when the service is idle. Use [`-ForceTargetApplicationShutdown`](https://learn.microsoft.com/en-us/powershell/module/appx/add-appxpackage?view=windows-11#-forcetargetapplicationshutdown) to let Windows restart the service during the upgrade.

**This switch can interrupt an install, removal or scheduled run.** Prevent new work from starting and wait for `gorilla.exe -S GetExecutionStatus` to report `idle`. On older releases without this command, such as v2.31.0, check Activity and the [service log](windows-service.md#service-commands). Postpone the upgrade if you cannot confirm that work has finished.

Close App Catalog in all sessions. Open PowerShell as administrator using the account that installed Gorilla. Replace the example path with the newer signed MSIX.

```powershell
Add-AppxPackage -Path .\gorilla-2.31.21.msix -ForceTargetApplicationShutdown -ErrorAction Stop
```

If you prefer to stop the service explicitly, use this alternative after the same checks.

```powershell
Stop-Service -Name gorilla -ErrorAction Stop
try {
    Add-AppxPackage -Path .\gorilla-2.31.21.msix -ErrorAction Stop
} finally {
    Start-Service -Name gorilla -ErrorAction Stop
}
```

After either method, verify the installed version and service response.

```powershell
gorilla.exe -version
gorilla.exe -S ListOptionalInstalls
```

Reopen App Catalog and check your selections. If Windows still reports the package in use, check other sessions for open Gorilla processes before retrying. Keep the existing package, configuration and service manifest in place.

For contributor and implementation details, see [`gorilla-ui/ARCHITECTURE.md`](../gorilla-ui/ARCHITECTURE.md) and [`gorilla-ui/README.md`](../gorilla-ui/README.md).
