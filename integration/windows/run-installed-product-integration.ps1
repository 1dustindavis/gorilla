param(
    [Parameter(Mandatory = $true)]
    [string]$GorillaMsixPath,
    [string]$GorillaReleaseExePath = "",
    [string]$WorkRoot = "$env:RUNNER_TEMP\gorilla-installed-product",
    [string]$PreviousGorillaMsixPath = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "../..")).Path
$prepareScript = Join-Path $PSScriptRoot "prepare-release-integration.ps1"
$uiTestScript = Join-Path $repoRoot "gorilla-ui\tests\Gorilla.UI.App.WindowsUiTests\run-tests.ps1"
$packageIdentityName = "133b2116-358b-42fb-8bc8-35009cc5d5af"
$serviceName = "gorilla"
$executionAlias = "gorilla.exe"
$executionAliasPath = Join-Path $env:LOCALAPPDATA "Microsoft\WindowsApps\$executionAlias"
$root = [System.IO.Path]::GetFullPath($WorkRoot)
$msixPath = [System.IO.Path]::GetFullPath($GorillaMsixPath)
if (-not (Test-Path -LiteralPath $msixPath)) {
    throw "Produced Gorilla MSIX not found: $msixPath"
}

$upgrade = -not [string]::IsNullOrWhiteSpace($PreviousGorillaMsixPath)
if ($upgrade) {
    $previousPath = [System.IO.Path]::GetFullPath($PreviousGorillaMsixPath)
    $readIdentity = Join-Path $PSScriptRoot "get-msix-identity.ps1"
    $previous = & $readIdentity -Path $previousPath
    $candidate = & $readIdentity -Path $msixPath
    if ($previous.Name -ne $packageIdentityName -or $candidate.Name -ne $packageIdentityName -or
        $previous.Publisher -ne $candidate.Publisher -or [version]$previous.Version -ge [version]$candidate.Version) {
        throw "Upgrade validation needs two Gorilla packages with the same publisher and increasing versions"
    }
}

$fixtureRoot = Join-Path $root "fixture"
$repoFixtureRoot = Join-Path $fixtureRoot "repo"
$serverExe = Join-Path $fixtureRoot "tools\fixture-server.exe"
$catalogPath = Join-Path $repoFixtureRoot "catalogs\integration.yaml"
$manifestPath = Join-Path $repoFixtureRoot "manifests\ui-e2e.yaml"
$configPath = "C:\ProgramData\gorilla\config.yaml"
$configDirectory = Split-Path -Parent $configPath
$appDataPath = "C:\ProgramData\gorilla-it"
$markerPath = Join-Path $appDataPath "ps1.txt"
$failureMarkerPath = Join-Path $appDataPath "ps1-failure.txt"
$slowMarkerPath = Join-Path $appDataPath "ui-slow.txt"
$updateRegistryPath = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiUpdateFixture"
$installedRegistryPath = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiInstalledFixture"
$serviceLogPath = Join-Path $appDataPath "gorilla.log"
$evidenceRoot = Join-Path $root "installed-product-evidence"
$installedByHarness = $false
$configCreatedByHarness = $false
$configDirectoryCreatedByHarness = $false
$appDataCreatedByHarness = $false

function Set-FixtureUninstallEntry {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$DisplayName,
        [Parameter(Mandatory = $true)][string]$DisplayVersion
    )

    New-Item -Path $Path -Force | Out-Null
    Set-ItemProperty -Path $Path -Name DisplayName -Value $DisplayName
    Set-ItemProperty -Path $Path -Name DisplayVersion -Value $DisplayVersion
}

function Wait-ServiceState {
    param(
        [Parameter(Mandatory = $true)][string]$Expected,
        [int]$TimeoutSeconds = 30
    )

    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    do {
        $service = Get-Service -Name $serviceName -ErrorAction SilentlyContinue
        if ($Expected -eq "Absent" -and -not $service) {
            return
        }
        if ($service -and $service.Status.ToString() -eq $Expected) {
            return
        }
        Start-Sleep -Milliseconds 250
    } while ((Get-Date) -lt $deadline)

    $actual = (Get-Service -Name $serviceName -ErrorAction SilentlyContinue)?.Status
    throw "Timed out waiting for service '$serviceName' state '$Expected'. Actual: $actual"
}

function Stop-ServiceBounded {
    param(
        [int]$RequestTimeoutSeconds = 5,
        [int]$StopTimeoutSeconds = 30
    )

    $stdoutPath = Join-Path $evidenceRoot "service-stop-sc.stdout.txt"
    $stderrPath = Join-Path $evidenceRoot "service-stop-sc.stderr.txt"
    Remove-Item -LiteralPath $stdoutPath, $stderrPath -Force -ErrorAction SilentlyContinue

    Write-Host "[INFO] Requesting stop for service '$serviceName' with a bounded SCM request"
    $process = Start-Process -FilePath (Join-Path $env:SystemRoot "System32\sc.exe") `
        -ArgumentList @("stop", $serviceName) `
        -PassThru `
        -WindowStyle Hidden `
        -RedirectStandardOutput $stdoutPath `
        -RedirectStandardError $stderrPath

    if (-not $process.WaitForExit($RequestTimeoutSeconds * 1000)) {
        try {
            $process.Kill()
        } catch {
            Write-Warning "Unable to terminate hung sc.exe stop request: $_"
        }
        throw "Timed out after $RequestTimeoutSeconds seconds while asking SCM to stop service '$serviceName'"
    }

    $stdout = ""
    if (Test-Path -LiteralPath $stdoutPath) {
        $stdoutContent = Get-Content -LiteralPath $stdoutPath -Raw
        if ($null -ne $stdoutContent) {
            $stdout = $stdoutContent.Trim()
        }
    }

    $stderr = ""
    if (Test-Path -LiteralPath $stderrPath) {
        $stderrContent = Get-Content -LiteralPath $stderrPath -Raw
        if ($null -ne $stderrContent) {
            $stderr = $stderrContent.Trim()
        }
    }
    if ($stdout) {
        Write-Host $stdout
    }
    if ($stderr) {
        Write-Warning $stderr
    }
    if ($process.ExitCode -ne 0) {
        throw "SCM stop request for service '$serviceName' failed with sc.exe exit code $($process.ExitCode). stdout='$stdout' stderr='$stderr'"
    }

    try {
        Wait-ServiceState -Expected "Stopped" -TimeoutSeconds $StopTimeoutSeconds
    } catch {
        $service = Get-CimInstance Win32_Service -Filter "Name='$serviceName'" -ErrorAction SilentlyContinue
        $state = if ($service) { $service.State } else { "Absent" }
        $processId = if ($service) { $service.ProcessId } else { 0 }
        throw "Service '$serviceName' did not stop within $StopTimeoutSeconds seconds after SCM accepted the stop request. State=$state ProcessId=$processId. $($_.Exception.Message)"
    }
}

function Wait-ExecutionAlias {
    param([int]$TimeoutSeconds = 30)

    $expectedPath = [System.IO.Path]::GetFullPath($executionAliasPath)
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    do {
        $command = Get-Command $executionAlias -CommandType Application -ErrorAction SilentlyContinue
        if ($command) {
            $resolvedPath = [System.IO.Path]::GetFullPath($command.Source)
            if ($resolvedPath -ieq $expectedPath) {
                return $resolvedPath
            }
        }
        Start-Sleep -Milliseconds 250
    } while ((Get-Date) -lt $deadline)

    $resolved = Get-Command $executionAlias -CommandType Application -ErrorAction SilentlyContinue
    if ($resolved) {
        throw "Expected Gorilla MSIX execution alias at '$expectedPath', but '$executionAlias' resolves to '$($resolved.Source)'"
    }
    throw "Installing the Gorilla MSIX did not expose the expected execution alias at '$expectedPath'"
}

function Assert-ExecutionAliasVersion {
    param(
        [Parameter(Mandatory = $true)][string]$AliasPath,
        [Parameter(Mandatory = $true)][version]$PackageVersion,
        [Parameter(Mandatory = $true)][string]$PhaseDirectory
    )

    # The WindowsApps path stays the same across upgrades. A compatible older
    # CLI can still list apps, so check the executable the alias actually runs.
    $expected = "gorilla v$($PackageVersion.ToString(3))"
    $observed = (& $AliasPath -version) -join "`n"
    $exitCode = $LASTEXITCODE
    New-Item -ItemType Directory -Path $PhaseDirectory -Force | Out-Null
    @("Expected: $expected", "Observed: $observed", "Exit code: $exitCode") |
        Set-Content -LiteralPath (Join-Path $PhaseDirectory "alias-version.txt")
    if ($exitCode -ne 0 -or $observed -cne $expected) {
        throw "Expected execution alias '$AliasPath' to report '$expected', got '$observed' (exit $exitCode)."
    }
    Write-Host "[PASS] Execution alias reported $observed"
}

function Remove-TestPackage {
    if (-not $script:installedByHarness) {
        return
    }

    $packages = @(Get-AppxPackage -Name $packageIdentityName -ErrorAction SilentlyContinue)
    foreach ($package in $packages) {
        Write-Host "[INFO] Removing test-installed Gorilla package $($package.PackageFullName)"
        Remove-AppxPackage -Package $package.PackageFullName -ErrorAction Stop
    }
    if (Get-AppxPackage -Name $packageIdentityName -ErrorAction SilentlyContinue) {
        throw "Gorilla MSIX package is still registered after uninstall"
    }
    Wait-ServiceState -Expected "Absent"
    $script:installedByHarness = $false
}

function Assert-CleanMachine {
    if (Get-AppxPackage -Name $packageIdentityName -ErrorAction SilentlyContinue) {
        throw "Installed-product validation requires a disposable machine with no existing Gorilla MSIX installation."
    }
    if (Get-Service -Name $serviceName -ErrorAction SilentlyContinue) {
        throw "Installed-product validation requires a disposable machine with no existing '$serviceName' service."
    }
    if (Test-Path -LiteralPath $configPath) {
        throw "Installed-product validation will not overwrite existing Gorilla configuration: $configPath"
    }
    if (Test-Path -LiteralPath $appDataPath) {
        throw "Installed-product validation will not overwrite existing Gorilla integration data: $appDataPath"
    }
}

function Copy-InstalledProductEvidence {
    param([Parameter(Mandatory = $true)][string]$PhaseDirectory)

    New-Item -ItemType Directory -Path $PhaseDirectory -Force | Out-Null
    try {
        if (Test-Path -LiteralPath $serviceLogPath) {
            Copy-Item -LiteralPath $serviceLogPath -Destination (Join-Path $PhaseDirectory "gorilla.log") -Force
        }
    } catch {
        Write-Warning "Unable to copy Gorilla service log: $_"
    }

    try {
        $service = Get-CimInstance Win32_Service -Filter "Name='$serviceName'" -ErrorAction SilentlyContinue
        if ($service) {
            $service | Format-List * | Out-String | Set-Content -LiteralPath (Join-Path $PhaseDirectory "service-info.txt")
        }
    } catch {
        Write-Warning "Unable to capture service information: $_"
    }

    try {
        Get-AppxPackage -Name $packageIdentityName -ErrorAction SilentlyContinue |
            Format-List * | Out-String | Set-Content -LiteralPath (Join-Path $PhaseDirectory "package-info.txt")
    } catch {
        Write-Warning "Unable to capture package information: $_"
    }
}

function Invoke-TestPhase {
    param(
        [Parameter(Mandatory = $true)][string]$Phase,
        [Parameter(Mandatory = $true)][string]$AppUserModelId
    )

    $phaseDirectory = Join-Path $evidenceRoot $Phase
    New-Item -ItemType Directory -Path $phaseDirectory -Force | Out-Null
    $env:GORILLA_UI_DEBUG = "1"
    $env:GORILLA_UI_LOG_PATH = Join-Path $phaseDirectory "ui-client.log"
    try {
        & $uiTestScript `
            -ResultsDirectory $phaseDirectory `
            -ArtifactsDirectory $phaseDirectory `
            -Phase $Phase `
            -ResultPrefix "tests" `
            -AppUserModelId $AppUserModelId `
            -SkipBuild
        if ($LASTEXITCODE -ne 0) {
            throw "Installed-package FlaUI phase '$Phase' failed with exit code $LASTEXITCODE"
        }
    } finally {
        Copy-InstalledProductEvidence -PhaseDirectory $phaseDirectory
        Remove-Item Env:GORILLA_UI_LOG_PATH -ErrorAction SilentlyContinue
    }
}

$serverProc = $null
$primaryError = $null
$cleanupError = $null
Assert-CleanMachine
try {
    Remove-Item -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Path $root, $evidenceRoot -Force | Out-Null

    Write-Host "[INFO] Reusing Windows integration fixture preparation for installed-product validation"
    & $prepareScript -WorkRoot $root
    if ($LASTEXITCODE -ne 0) {
        throw "prepare-release-integration.ps1 failed with exit code $LASTEXITCODE"
    }

    $scriptsRoot = Join-Path $repoFixtureRoot "packages\scripts"

    $failureScriptPath = Join-Path $scriptsRoot "intentional-failure.ps1"
    @'
Write-Error "Intentional App Catalog E2E installer failure"
exit 7
'@ | Set-Content -LiteralPath $failureScriptPath -NoNewline
    $failureScriptHash = (Get-FileHash -LiteralPath $failureScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $updateInstallScriptPath = Join-Path $scriptsRoot "ui-update-install.ps1"
    @'
$path = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiUpdateFixture"
New-Item -Path $path -Force | Out-Null
Set-ItemProperty -Path $path -Name DisplayName -Value "Gorilla UI Update Fixture"
Set-ItemProperty -Path $path -Name DisplayVersion -Value "2.0.0"
'@ | Set-Content -LiteralPath $updateInstallScriptPath -NoNewline
    $updateInstallScriptHash = (Get-FileHash -LiteralPath $updateInstallScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $updateUninstallScriptPath = Join-Path $scriptsRoot "ui-update-uninstall.ps1"
    @'
$path = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiUpdateFixture"
Remove-Item -Path $path -Recurse -Force -ErrorAction SilentlyContinue
'@ | Set-Content -LiteralPath $updateUninstallScriptPath -NoNewline
    $updateUninstallScriptHash = (Get-FileHash -LiteralPath $updateUninstallScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $installedInstallScriptPath = Join-Path $scriptsRoot "ui-installed-install.ps1"
    @'
$path = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiInstalledFixture"
New-Item -Path $path -Force | Out-Null
Set-ItemProperty -Path $path -Name DisplayName -Value "Gorilla UI Installed Fixture"
Set-ItemProperty -Path $path -Name DisplayVersion -Value "1.0.0"
'@ | Set-Content -LiteralPath $installedInstallScriptPath -NoNewline
    $installedInstallScriptHash = (Get-FileHash -LiteralPath $installedInstallScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $installedUninstallScriptPath = Join-Path $scriptsRoot "ui-installed-uninstall.ps1"
    @'
$path = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiInstalledFixture"
Remove-Item -Path $path -Recurse -Force -ErrorAction SilentlyContinue
'@ | Set-Content -LiteralPath $installedUninstallScriptPath -NoNewline
    $installedUninstallScriptHash = (Get-FileHash -LiteralPath $installedUninstallScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $slowInstallScriptPath = Join-Path $scriptsRoot "ui-slow-install.ps1"
    @"
Start-Sleep -Seconds 6
`$marker = '$slowMarkerPath'
New-Item -Path (Split-Path -Path `$marker -Parent) -ItemType Directory -Force | Out-Null
Set-Content -LiteralPath `$marker -Value 'installed' -NoNewline
"@ | Set-Content -LiteralPath $slowInstallScriptPath -NoNewline
    $slowInstallScriptHash = (Get-FileHash -LiteralPath $slowInstallScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $slowUninstallScriptPath = Join-Path $scriptsRoot "ui-slow-uninstall.ps1"
    @"
Remove-Item -LiteralPath '$slowMarkerPath' -Force -ErrorAction SilentlyContinue
"@ | Set-Content -LiteralPath $slowUninstallScriptPath -NoNewline
    $slowUninstallScriptHash = (Get-FileHash -LiteralPath $slowUninstallScriptPath -Algorithm SHA256).Hash.ToLowerInvariant()

    $catalogRaw = Get-Content -LiteralPath $catalogPath -Raw
    if ($catalogRaw -notmatch '(?m)^Ps1Failure:') {
        @"

Ps1Failure:
  display_name: Ps1Failure
  check:
    file:
      - path: '$failureMarkerPath'
  installer:
    type: ps1
    location: packages/scripts/intentional-failure.ps1
    hash: $failureScriptHash
  version: 1.0.0
"@ | Add-Content -LiteralPath $catalogPath -NoNewline
    }

    @"

RegistryUpdateFixture:
  display_name: Update Fixture
  description: Exercises the real update-available App Catalog presentation path.
  check:
    registry:
      name: Gorilla UI Update Fixture
      version: 2.0.0
  installer:
    type: ps1
    location: packages/scripts/ui-update-install.ps1
    hash: $updateInstallScriptHash
  uninstaller:
    type: ps1
    location: packages/scripts/ui-update-uninstall.ps1
    hash: $updateUninstallScriptHash
  version: 2.0.0

RegistryInstalledFixture:
  display_name: Installed Fixture
  description: Celestial amber telescope utility for description-only search coverage.
  check:
    registry:
      name: Gorilla UI Installed Fixture
      version: 1.0.0
  installer:
    type: ps1
    location: packages/scripts/ui-installed-install.ps1
    hash: $installedInstallScriptHash
  uninstaller:
    type: ps1
    location: packages/scripts/ui-installed-uninstall.ps1
    hash: $installedUninstallScriptHash
  version: 1.0.0

SlowInstallFixture:
  display_name: Slow Install Fixture
  description: Deliberately slow fixture used to observe an active operation.
  check:
    file:
      - path: '$slowMarkerPath'
  installer:
    type: ps1
    location: packages/scripts/ui-slow-install.ps1
    hash: $slowInstallScriptHash
  uninstaller:
    type: ps1
    location: packages/scripts/ui-slow-uninstall.ps1
    hash: $slowUninstallScriptHash
  version: 1.0.0
"@ | Add-Content -LiteralPath $catalogPath -NoNewline

    # Both cards truncate before the distinguishing suffix. Reuse the harmless failure installer.
    foreach ($edition in 'East', 'West') {
        @"

LongName${edition}:
  display_name: Regional Software Distribution and Inventory Management Console $edition
  check:
    file:
      - path: '$failureMarkerPath-$edition'
  installer:
    type: ps1
    location: packages/scripts/intentional-failure.ps1
    hash: $failureScriptHash
  version: 1.0.0
"@ | Add-Content -LiteralPath $catalogPath -NoNewline
    }

    @'
name: ui-e2e
optional_installs:
  - Ps1V1
  - Ps1Failure
  - RegistryUpdateFixture
  - RegistryInstalledFixture
  - SlowInstallFixture
  - LongNameEast
  - LongNameWest
'@ | Set-Content -LiteralPath $manifestPath -NoNewline

    $serverPort = Get-Random -Minimum 19000 -Maximum 19999
    $serverProc = Start-Process -FilePath $serverExe `
        -ArgumentList @("-addr", "127.0.0.1:$serverPort", "-root", $repoFixtureRoot) `
        -PassThru -WindowStyle Hidden
    Start-Sleep -Seconds 1
    if ($serverProc.HasExited) {
        throw "Fixture HTTP server exited during startup"
    }

    if (-not (Test-Path -LiteralPath $configDirectory)) {
        New-Item -ItemType Directory -Path $configDirectory -Force | Out-Null
        $configDirectoryCreatedByHarness = $true
    }
    New-Item -ItemType Directory -Path $appDataPath -Force | Out-Null
    $appDataCreatedByHarness = $true
    Remove-Item -LiteralPath $slowMarkerPath -Force -ErrorAction SilentlyContinue
    Remove-Item -Path $updateRegistryPath -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item -Path $installedRegistryPath -Recurse -Force -ErrorAction SilentlyContinue
    Set-FixtureUninstallEntry -Path $updateRegistryPath -DisplayName "Gorilla UI Update Fixture" -DisplayVersion "1.0.0"
    Set-FixtureUninstallEntry -Path $installedRegistryPath -DisplayName "Gorilla UI Installed Fixture" -DisplayVersion "1.0.0"

    $fileUrl = "http://127.0.0.1:$serverPort/"
    @"
url: $fileUrl
manifest: ui-e2e
catalogs:
  - integration
app_data_path: C:/ProgramData/gorilla-it
service_interval: 24h
debug: true
"@ | Set-Content -LiteralPath $configPath -NoNewline
    $configCreatedByHarness = $true

    if ($upgrade) {
        Write-Host "[INFO] Testing upgrade from $($previous.Version) to $($candidate.Version)"
        Add-AppxPackage -Path $previousPath -ErrorAction Stop
        $installedByHarness = $true
        $oldPackage = Get-AppxPackage -Name $packageIdentityName -ErrorAction Stop
        if ([version]$oldPackage.Version -ne [version]$previous.Version) {
            throw "The requested previous version was not installed"
        }
        if ((Get-Service -Name $serviceName).Status -ne "Running") {
            Start-Service -Name $serviceName
        }
        Wait-ServiceState -Expected "Running"
        $oldAlias = Wait-ExecutionAlias
        Assert-ExecutionAliasVersion -AliasPath $oldAlias -PackageVersion $previous.Version -PhaseDirectory (Join-Path $evidenceRoot "before")
        & $oldAlias -config $configPath -servicecmd InstallItem:Ps1V1 | Out-Host
        if ($LASTEXITCODE -ne 0) {
            throw "Previous service did not accept Ps1V1"
        }
        # v2.31.0 lacks GetExecutionStatus. The CLI list runs behind the install
        # under the service execution lock. Verify the actual fixture as well.
        & $oldAlias -config $configPath -servicecmd ListOptionalInstalls | Out-Host
        if ($LASTEXITCODE -ne 0 -or (Get-Content -LiteralPath $markerPath -Raw) -ne "1.0.0") {
            throw "Previous service did not install Ps1V1"
        }
        $selectionPath = Join-Path $appDataPath "service-manifest.yaml"
        $selectionHash = (Get-FileHash -LiteralPath $selectionPath).Hash
        $configHash = (Get-FileHash -LiteralPath $configPath).Hash
        Copy-InstalledProductEvidence -PhaseDirectory (Join-Path $evidenceRoot "before")
        Stop-ServiceBounded
        # Only a retained selection can restore this optional marker on startup.
        Remove-Item -LiteralPath $markerPath
    }

    Write-Host "[INFO] Installing produced Gorilla MSIX: $msixPath"
    Add-AppxPackage -Path $msixPath -ErrorAction Stop
    $installedByHarness = $true
    $installedPackage = Get-AppxPackage -Name $packageIdentityName -ErrorAction Stop
    if ($null -eq $installedPackage) {
        throw "Gorilla MSIX installation did not register package identity '$packageIdentityName'"
    }

    $installedGorilla = Join-Path $installedPackage.InstallLocation "gorilla.exe"
    if (-not (Test-Path -LiteralPath $installedGorilla)) {
        throw "Installed Gorilla package does not contain gorilla.exe at $installedGorilla"
    }

    if (-not [string]::IsNullOrWhiteSpace($GorillaReleaseExePath)) {
        $releaseExe = [System.IO.Path]::GetFullPath($GorillaReleaseExePath)
        if (-not (Test-Path -LiteralPath $releaseExe)) {
            throw "Produced standalone gorilla.exe not found: $releaseExe"
        }
        $packagedHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $installedGorilla).Hash
        $releaseHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $releaseExe).Hash
        if ($packagedHash -cne $releaseHash) {
            throw "The gorilla.exe inside the produced MSIX does not match the produced standalone gorilla.exe"
        }
    }

    $service = Get-CimInstance Win32_Service -Filter "Name='$serviceName'" -ErrorAction Stop
    if ($null -eq $service) {
        throw "Installing the Gorilla MSIX did not register the '$serviceName' service"
    }
    if ($service.StartName -ne "LocalSystem") {
        throw "Gorilla service account is '$($service.StartName)'; expected LocalSystem"
    }
    if ($service.StartMode -ne "Auto") {
        throw "Gorilla service startup mode is '$($service.StartMode)'; expected Auto"
    }
    if ($service.PathName -notlike "*$installedGorilla*") {
        throw "Gorilla service is not registered to the packaged executable. PathName: $($service.PathName)"
    }

    if ((Get-Service -Name $serviceName).Status -ne "Running") {
        Start-Service -Name $serviceName
    }
    Wait-ServiceState -Expected "Running"

    $aliasPath = Wait-ExecutionAlias
    Write-Host "[INFO] Using installed Gorilla execution alias: $aliasPath"
    if ($upgrade) {
        Assert-ExecutionAliasVersion -AliasPath $aliasPath -PackageVersion $candidate.Version -PhaseDirectory (Join-Path $evidenceRoot "after")
        # Wait for startup to reach the fixture before the serialized list call.
        $deadline = (Get-Date).AddSeconds(30)
        while (-not (Test-Path -LiteralPath $markerPath) -and (Get-Date) -lt $deadline) {
            Start-Sleep -Milliseconds 250
        }
    }
    & $aliasPath -config $configPath -servicecmd ListOptionalInstalls | Out-Host
    if ($LASTEXITCODE -ne 0) {
        throw "Packaged gorilla.exe execution alias could not communicate with the installed Gorilla service over the real named pipe"
    }

    if ($upgrade) {
        if ([version]$installedPackage.Version -ne [version]$candidate.Version -or
            (Get-FileHash -LiteralPath $configPath).Hash -ne $configHash -or
            (Get-FileHash -LiteralPath $selectionPath).Hash -ne $selectionHash -or
            (Get-Content -LiteralPath $markerPath -Raw) -ne "1.0.0") {
            throw "Gorilla upgrade did not preserve the configuration and converge the existing Ps1V1 selection"
        }
        Copy-InstalledProductEvidence -PhaseDirectory (Join-Path $evidenceRoot "after")
        Stop-ServiceBounded
        Write-Host "[PASS] Upgraded Gorilla restored the selected optional app"
    } else {
        $appUserModelId = "$($installedPackage.PackageFamilyName)!App"
        $uiCachePath = Join-Path $env:LOCALAPPDATA "Packages\$($installedPackage.PackageFamilyName)\LocalCache\Local\Gorilla\ui\optional-installs-cache.json"
        $env:GORILLA_UI_E2E_MARKER_PATH = $markerPath
        $env:GORILLA_UI_E2E_CACHE_PATH = $uiCachePath
        $env:GORILLA_UI_E2E_FIXTURE_ROOT = $repoFixtureRoot
        $env:GORILLA_UI_E2E_SLOW_MARKER_PATH = $slowMarkerPath

        Invoke-TestPhase -Phase "healthy" -AppUserModelId $appUserModelId

        Stop-ServiceBounded
        Invoke-TestPhase -Phase "service-unavailable" -AppUserModelId $appUserModelId
    }
} catch {
    $primaryError = $_
    try {
        New-Item -ItemType Directory -Path $evidenceRoot -Force | Out-Null
        $primaryError | Out-String | Set-Content -LiteralPath (Join-Path $evidenceRoot "harness-failure.txt")
        Copy-InstalledProductEvidence -PhaseDirectory $evidenceRoot
    } catch {
        Write-Warning "Unable to capture installed-product failure evidence: $_"
    }
} finally {
    try {
        Remove-TestPackage
    } catch {
        $cleanupError = $_
        try {
            New-Item -ItemType Directory -Path $evidenceRoot -Force | Out-Null
            $cleanupError | Out-String | Set-Content -LiteralPath (Join-Path $evidenceRoot "cleanup-failure.txt")
            Copy-InstalledProductEvidence -PhaseDirectory $evidenceRoot
        } catch {
            Write-Warning "Unable to capture installed-product cleanup failure evidence: $_"
        }
    }
    Remove-Item -Path $updateRegistryPath -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item -Path $installedRegistryPath -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $slowMarkerPath -Force -ErrorAction SilentlyContinue
    if ($serverProc -and -not $serverProc.HasExited) {
        Stop-Process -Id $serverProc.Id -Force -ErrorAction SilentlyContinue
    }
    if ($appDataCreatedByHarness) {
        Remove-Item -LiteralPath $appDataPath -Recurse -Force -ErrorAction SilentlyContinue
    }
    if ($configCreatedByHarness) {
        Remove-Item -LiteralPath $configPath -Force -ErrorAction SilentlyContinue
    }
    if ($configDirectoryCreatedByHarness -and (Test-Path -LiteralPath $configDirectory) -and -not (Get-ChildItem -LiteralPath $configDirectory -Force)) {
        Remove-Item -LiteralPath $configDirectory -Force -ErrorAction SilentlyContinue
    }
}

if ($null -ne $primaryError) {
    if ($null -ne $cleanupError) {
        Write-Warning "Installed-product cleanup also failed: $cleanupError"
    }
    throw $primaryError
}
if ($null -ne $cleanupError) {
    throw $cleanupError
}

Write-Host "Installed-product integration passed"
