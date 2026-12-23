param(
    [string]$ResultsDirectory = "$PSScriptRoot\TestResults",
    [string]$ArtifactsDirectory = "$PSScriptRoot\artifacts",
    [string]$TestFilter = "",
    [string]$ResultPrefix = "windows-ui-test",
    [string]$AppUserModelId = "",
    [switch]$SkipBuild,
    [ValidateSet("healthy", "service-unavailable")]
    [string]$Phase
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ($Phase -and $TestFilter) {
    throw "Specify either -Phase or -TestFilter."
}

function Invoke-DotNet {
    param([Parameter(Mandatory)][string[]]$Arguments)

    & dotnet @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "dotnet $($Arguments -join ' ') failed with exit code $LASTEXITCODE"
    }
}

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "../../..")).Path
$appProject = Join-Path $repoRoot "gorilla-ui\src\Gorilla.UI.App\Gorilla.UI.App.csproj"
$testProject = Join-Path $PSScriptRoot "Gorilla.UI.App.WindowsUiTests.csproj"
$appExe = Join-Path $repoRoot "gorilla-ui\src\Gorilla.UI.App\bin\x64\Release\net8.0-windows10.0.19041.0\win-x64\Gorilla.UI.App.exe"

New-Item -ItemType Directory -Path $ResultsDirectory -Force | Out-Null
New-Item -ItemType Directory -Path $ArtifactsDirectory -Force | Out-Null

if (-not $SkipBuild) {
    Invoke-DotNet @("restore", $appProject)
    Invoke-DotNet @("restore", $testProject)
    Invoke-DotNet @(
        "build", $appProject,
        "-c", "Release",
        "-p:Platform=x64",
        "-p:WindowsPackageType=None",
        "-p:WindowsAppSDKSelfContained=true",
        "-p:PublishReadyToRun=false",
        "-p:PublishTrimmed=false",
        "--no-restore"
    )
    Invoke-DotNet @("build", $testProject, "-c", "Release", "--no-restore")
}

if ([string]::IsNullOrWhiteSpace($AppUserModelId)) {
    if (-not (Test-Path -LiteralPath $appExe)) {
        if ($SkipBuild) {
            throw "Expected Release x64 Gorilla.UI.App.exe was not found at $appExe. Run the Windows UI build before test execution."
        }
        throw "Expected Release x64 Gorilla.UI.App.exe was not found after build: $appExe"
    }

    Write-Host "Using Windows UI executable: $appExe"
    $env:GORILLA_UI_APP_EXE = $appExe
    Remove-Item Env:GORILLA_UI_APP_ID -ErrorAction SilentlyContinue
} else {
    Write-Host "Using installed Windows UI package application: $AppUserModelId"
    $env:GORILLA_UI_APP_ID = $AppUserModelId
    Remove-Item Env:GORILLA_UI_APP_EXE -ErrorAction SilentlyContinue
}

$env:WINDOWS_UI_TEST_RESULTS_DIR = $ResultsDirectory
$env:WINDOWS_UI_TEST_ARTIFACTS_DIR = $ArtifactsDirectory

# Both harnesses run the common cases. Only the installed app can exercise
# packaged relaunch. Leave standalone -TestFilter runs independent of the phases.
$requiredTests = @()
if ($Phase -eq "healthy") {
    $TestFilter = "E2EPhase=Healthy|FullyQualifiedName~AppLaunchSmokeTests"
    $requiredTests = @(
        "ActivityTests.CatalogRefreshPreservesActiveOperationAndActivityIdentity"
        "ActivityTests.FailedInstallRelaunchRetryCreatesNewOperationAndSucceeds"
        "ActivityTests.UiRelaunchRecoversRetainedOperationWithoutCreatingDuplicateActivity"
    )
    if (-not [string]::IsNullOrWhiteSpace($AppUserModelId)) {
        $TestFilter += "|E2EPhase=InstalledHealthy"
        $requiredTests += "InstalledProductRelaunchTests.PackagedUiRelaunchRecoversSameServiceOperationWithoutResubmission"
    }
} elseif ($Phase -eq "service-unavailable") {
    $TestFilter = "E2EPhase=ServiceUnavailable"
    $requiredTests = @("CriticalPathTests.ServiceUnavailableShowsCachedThenNoCacheFailureStatesTruthfully")
}

$testArgs = @(
    "test", $testProject,
    "-c", "Release",
    "--no-build",
    "--logger", "console;verbosity=normal",
    "--logger", "trx;LogFileName=$ResultPrefix.trx",
    "--results-directory", $ResultsDirectory
)
if ($Phase) {
    # An in-process polling deadline cannot interrupt a blocked UI Automation call.
    # Keep VSTest's test sequence in the phase evidence without uploading memory dumps.
    $testArgs += @("--blame-hang-timeout", "3m", "--blame-hang-dump-type", "none")
}
if (-not [string]::IsNullOrWhiteSpace($TestFilter)) {
    $testArgs += @("--filter", $TestFilter)
}

Write-Host "Starting Windows UI tests with filter '$TestFilter'"
& dotnet @testArgs
if ($LASTEXITCODE -ne 0) {
    throw "Windows UI tests failed"
}

if ($Phase) {
    # A successful test process can still have selected no tests or skipped a required case.
    [xml]$trx = Get-Content -LiteralPath (Join-Path $ResultsDirectory "$ResultPrefix.trx") -Raw
    $passed = @($trx.SelectNodes("//*[local-name()='UnitTestResult' and @outcome='Passed']") |
        ForEach-Object { $_.GetAttribute("testName") })
    foreach ($test in $requiredTests) {
        if ($passed -notcontains "Gorilla.UI.App.WindowsUiTests.$test") {
            throw "Missing passing result for $test in the $Phase phase."
        }
    }
}
