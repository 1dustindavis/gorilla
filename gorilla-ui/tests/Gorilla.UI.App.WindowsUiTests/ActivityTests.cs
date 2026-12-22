using System.Security.Cryptography;
using Xunit;

namespace Gorilla.UI.App.WindowsUiTests;

public sealed class ActivityTests
{
    private const string FailureFixtureItemName = "Ps1Failure";
    private const string SlowFixtureItemName = "SlowInstallFixture";

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void ActiveOperationTransitionsInPlaceAndNavigatesToSameDetailsOperation()
    {
        RunWithDiagnostics(nameof(ActiveOperationTransitionsInPlaceAndNavigatesToSameDetailsOperation), session =>
        {
            var slowMarkerPath = RequiredPath("GORILLA_UI_E2E_SLOW_MARKER_PATH");
            var home = new HomePageDriver(session);
            SlowInstallFixture.EnsureAbsent(session, home, slowMarkerPath);

            home.EnabledInstallButton(SlowFixtureItemName).Invoke();
            home.WaitForOperationContaining(SlowFixtureItemName, "Installing", TimeSpan.FromSeconds(30));
            var operationId = home.OperationId(SlowFixtureItemName);
            Assert.False(string.IsNullOrWhiteSpace(operationId));

            var activity = ActivityPageDriver.OpenFromCatalog(session);
            activity.WaitForOperationState(operationId, "Installing", TimeSpan.FromSeconds(30));
            Assert.Equal(1, activity.CountEntries(operationId));
            Assert.Equal("Install", activity.ActionText(operationId));
            session.CaptureCheckpoint("activity-active", includeAutomationTree: true);

            activity.OpenDetails(operationId);
            var details = new AppDetailsPageDriver(session);
            details.WaitForActiveOperation("Install", TimeSpan.FromSeconds(30));
            Assert.Equal(operationId, details.ActiveOperationId);
            session.CaptureCheckpoint("activity-details-same-operation");

            session.WaitUntil(() => File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));
            details.WaitForObservation("Installed", TimeSpan.FromSeconds(30));
            details.GoBack();

            activity = new ActivityPageDriver(session);
            activity.WaitForOperationState(operationId, "Succeeded", TimeSpan.FromSeconds(30));
            Assert.Equal(1, activity.CountEntries(operationId));
            session.CaptureCheckpoint("activity-terminal-same-entry", includeAutomationTree: true);
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void CatalogRefreshPreservesActiveOperationAndActivityIdentity()
    {
        RunWithDiagnostics(nameof(CatalogRefreshPreservesActiveOperationAndActivityIdentity), session =>
        {
            var slowMarkerPath = RequiredPath("GORILLA_UI_E2E_SLOW_MARKER_PATH");
            if (!TryResolveMutableFixture(out var installScriptPath, out var catalogPath))
            {
                // This scenario requires the mutable HTTP fixture repository so the
                // installer can be gated deterministically while refresh is queued.
                return;
            }

            var originalScript = File.ReadAllText(installScriptPath);
            var originalCatalog = File.ReadAllText(catalogPath);
            var originalHash = Sha256(installScriptPath);
            var gateStartedPath = slowMarkerPath + ".gate-started";
            var gateReleasePath = slowMarkerPath + ".gate-release";

            try
            {
                var home = new HomePageDriver(session);
                var shell = new CatalogShellDriver(session);
                SlowInstallFixture.EnsureAbsent(session, home, slowMarkerPath);
                File.Delete(gateStartedPath);
                File.Delete(gateReleasePath);

                var started = gateStartedPath.Replace("'", "''", StringComparison.Ordinal);
                var release = gateReleasePath.Replace("'", "''", StringComparison.Ordinal);
                var marker = slowMarkerPath.Replace("'", "''", StringComparison.Ordinal);
                File.WriteAllText(
                    installScriptPath,
                    $"$started = '{started}'\r\n" +
                    $"$release = '{release}'\r\n" +
                    "New-Item -Path (Split-Path -Path $started -Parent) -ItemType Directory -Force | Out-Null\r\n" +
                    "Set-Content -LiteralPath $started -Value 'started' -NoNewline\r\n" +
                    "$deadline = (Get-Date).AddSeconds(45)\r\n" +
                    "while (-not (Test-Path -LiteralPath $release)) {\r\n" +
                    "    if ((Get-Date) -ge $deadline) { throw 'Timed out waiting for UI E2E gate release' }\r\n" +
                    "    Start-Sleep -Milliseconds 100\r\n" +
                    "}\r\n" +
                    $"$marker = '{marker}'\r\n" +
                    "Set-Content -LiteralPath $marker -Value 'installed' -NoNewline\r\n"
                );

                var gatedHash = Sha256(installScriptPath);
                Assert.Contains(originalHash, originalCatalog, StringComparison.OrdinalIgnoreCase);
                File.WriteAllText(
                    catalogPath,
                    originalCatalog.Replace(originalHash, gatedHash, StringComparison.OrdinalIgnoreCase)
                );

                // Publish the gated fixture before starting the operation. Once the
                // installer creates gateStartedPath, managed execution is guaranteed
                // to remain active until this test creates gateReleasePath.
                shell.Refresh();
                shell.WaitForRefreshComplete(TimeSpan.FromSeconds(30));

                home.EnabledInstallButton(SlowFixtureItemName).Invoke();
                session.WaitUntil(() => File.Exists(gateStartedPath), TimeSpan.FromSeconds(30));
                home.WaitForOperationContaining(SlowFixtureItemName, "Installing", TimeSpan.FromSeconds(30));
                var operationId = home.OperationId(SlowFixtureItemName);
                Assert.False(string.IsNullOrWhiteSpace(operationId));

                shell.Refresh();
                shell.WaitForRefreshStarted(TimeSpan.FromSeconds(30));
                Assert.False(File.Exists(gateReleasePath));
                Assert.Equal(operationId, home.OperationId(SlowFixtureItemName));

                var activity = ActivityPageDriver.OpenFromCatalog(session);
                activity.WaitForOperationState(operationId, "Installing", TimeSpan.FromSeconds(30));
                Assert.Equal(1, activity.CountEntries(operationId));
                Assert.Equal("Install", activity.ActionText(operationId));
                session.CaptureCheckpoint("activity-during-catalog-refresh", includeAutomationTree: true);

                File.WriteAllText(gateReleasePath, "release");
                session.WaitUntil(() => File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));
                activity.WaitForOperationState(operationId, "Succeeded", TimeSpan.FromSeconds(30));
                Assert.Equal(1, activity.CountEntries(operationId));

                shell.WaitForRefreshComplete(TimeSpan.FromSeconds(30));
                Assert.Equal(1, activity.CountEntries(operationId));
                Assert.Equal("Succeeded", activity.StateText(operationId));
                session.CaptureCheckpoint("activity-after-catalog-refresh", includeAutomationTree: true);
            }
            finally
            {
                // Always release a possibly blocked installer before restoring the
                // shared mutable fixture. The gate files are harmless to the normal
                // slow installer, but remove them after a successful completion.
                Directory.CreateDirectory(Path.GetDirectoryName(gateReleasePath)!);
                File.WriteAllText(gateReleasePath, "release");
                File.WriteAllText(installScriptPath, originalScript);
                File.WriteAllText(catalogPath, originalCatalog);
                if (File.Exists(slowMarkerPath))
                {
                    File.Delete(gateStartedPath);
                    File.Delete(gateReleasePath);
                }
            }
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void RetainedFailureStaysLocalAndShowsStructuredDetail()
    {
        RunWithDiagnostics(nameof(RetainedFailureStaysLocalAndShowsStructuredDetail), session =>
        {
            var home = new HomePageDriver(session);
            _ = home.WaitForItem(FailureFixtureItemName);
            var existingOperationIds = FixtureOperations.RetainedIds(FailureFixtureItemName);
            home.EnabledInstallButton(FailureFixtureItemName).Invoke();
            var failedInstallId = home.WaitForNewInstallFailure(
                FailureFixtureItemName, existingOperationIds, "Installation error: exit status 7"
            );
            Assert.DoesNotContain("Operation failed", home.WarningText, StringComparison.OrdinalIgnoreCase);

            var activity = ActivityPageDriver.OpenFromCatalog(session);
            var operationId = activity.WaitForNewOperationId(
                FailureFixtureItemName,
                "Install",
                existingOperationIds,
                TimeSpan.FromSeconds(30),
                retryableFailureDetail: "Installation error: exit status 7"
            );
            Assert.Equal(failedInstallId, operationId);
            Assert.False(string.IsNullOrWhiteSpace(operationId));
            activity.WaitForOperationState(operationId, "Failed", TimeSpan.FromSeconds(30));
            Assert.Equal("Installation failed", activity.FailureTitle(operationId));
            Assert.True(activity.HasRetryButton(operationId));
            var technical = activity.OpenAndReadTechnicalDetails(operationId);
            Assert.Contains($"Operation ID: {operationId}", technical, StringComparison.OrdinalIgnoreCase);
            Assert.Contains("Outcome: Failed", technical, StringComparison.OrdinalIgnoreCase);
            Assert.Contains("Installation error: exit status 7", technical, StringComparison.OrdinalIgnoreCase);
            Assert.Equal(1, activity.CountEntries(operationId));
            session.CaptureCheckpoint("activity-retained-failure", includeAutomationTree: true);
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void UiRelaunchRecoversRetainedOperationWithoutCreatingDuplicateActivity()
    {
        var slowMarkerPath = RequiredPath("GORILLA_UI_E2E_SLOW_MARKER_PATH");
        string operationId;

        using (var first = GorillaAppSession.Launch())
        {
            try
            {
                var home = new HomePageDriver(first);
                SlowInstallFixture.EnsureAbsent(first, home, slowMarkerPath);

                var existingOperationIds = SlowInstallFixture.RetainedOperationIds();
                home.EnabledInstallButton(SlowFixtureItemName).Invoke();

                var activity = ActivityPageDriver.OpenFromCatalog(first);
                operationId = activity.WaitForNewOperationId(
                    "Slow Install Fixture",
                    "Install",
                    existingOperationIds,
                    TimeSpan.FromSeconds(30)
                );
                Assert.False(string.IsNullOrWhiteSpace(operationId));
                first.CaptureCheckpoint("activity-before-ui-relaunch", includeAutomationTree: true);
            }
            catch (Exception ex)
            {
                first.CaptureFailure(ex, nameof(UiRelaunchRecoversRetainedOperationWithoutCreatingDuplicateActivity));
                throw;
            }
        }

        using var second = GorillaAppSession.Launch();
        try
        {
            var home = new HomePageDriver(second);
            _ = home.WaitForItem(SlowFixtureItemName);
            var activity = ActivityPageDriver.OpenFromCatalog(second);
            _ = activity.WaitForOperation(operationId, TimeSpan.FromSeconds(30));

            // Activity is a virtualized ListView, so UI Automation only exposes
            // currently realized containers. The stable duplicate invariant is that
            // the recovered service OperationId appears exactly once.
            Assert.Equal(1, activity.CountEntries(operationId));
            Assert.True(
                activity.StateText(operationId).Contains("Installing", StringComparison.OrdinalIgnoreCase)
                || activity.StateText(operationId).Contains("Succeeded", StringComparison.OrdinalIgnoreCase),
                $"Expected recovered operation {operationId} to be active or retained terminal, got '{activity.StateText(operationId)}'."
            );
            second.CaptureCheckpoint("activity-after-ui-relaunch", includeAutomationTree: true);

            // The relaunch assertion above intentionally observes an operation that
            // may still be active. Finish that same recovered operation before this
            // test releases the shared E2E service/fixture state to the next test.
            second.WaitUntil(() => File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));
            activity.WaitForOperationState(operationId, "Succeeded", TimeSpan.FromSeconds(30));
        }
        catch (Exception ex)
        {
            second.CaptureFailure(ex, nameof(UiRelaunchRecoversRetainedOperationWithoutCreatingDuplicateActivity));
            throw;
        }
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void FailedInstallRelaunchRetryCreatesNewOperationAndSucceeds()
    {
        var slowMarkerPath = RequiredPath("GORILLA_UI_E2E_SLOW_MARKER_PATH");
        if (!TryResolveMutableFixture(out var installScriptPath, out var catalogPath))
        {
            // This scenario requires the mutable HTTP fixture repository. Harnesses
            // that do not provide that explicit contract cannot exercise it safely.
            return;
        }

        var originalScript = File.ReadAllText(installScriptPath);
        var originalCatalog = File.ReadAllText(catalogPath);
        var originalHash = Sha256(installScriptPath);
        string failedOperationId = string.Empty;
        var operationMayBeActive = false;

        try
        {
            using (var first = GorillaAppSession.Launch())
            {
                try
                {
                    var home = new HomePageDriver(first);
                    var shell = new CatalogShellDriver(first);
                    SlowInstallFixture.EnsureAbsent(first, home, slowMarkerPath);

                    File.WriteAllText(
                        installScriptPath,
                        "Write-Error \"Intentional retry fixture failure\"\r\nexit 9"
                    );
                    var failingHash = Sha256(installScriptPath);
                    Assert.Contains(originalHash, originalCatalog, StringComparison.OrdinalIgnoreCase);
                    File.WriteAllText(
                        catalogPath,
                        originalCatalog.Replace(originalHash, failingHash, StringComparison.OrdinalIgnoreCase)
                    );

                    shell.Refresh();
                    shell.WaitForRefreshComplete(TimeSpan.FromSeconds(30));
                    var beforeFailure = SlowInstallFixture.RetainedOperationIds();
                    var install = home.EnabledInstallButton(SlowFixtureItemName);
                    operationMayBeActive = true;
                    install.Invoke();
                    var failedInstallId = home.WaitForNewInstallFailure(SlowFixtureItemName, beforeFailure, "exit status 9");

                    var activity = ActivityPageDriver.OpenFromCatalog(first);
                    failedOperationId = activity.WaitForNewOperationId(
                        "Slow Install Fixture",
                        "Install",
                        beforeFailure,
                        TimeSpan.FromSeconds(30),
                        retryableFailureDetail: "exit status 9"
                    );
                    Assert.Equal(failedInstallId, failedOperationId);
                    Assert.False(string.IsNullOrWhiteSpace(failedOperationId));
                    activity.WaitForOperationState(failedOperationId, "Failed", TimeSpan.FromSeconds(30));
                    operationMayBeActive = false;
                    Assert.Equal("Installation failed", activity.FailureTitle(failedOperationId));
                    Assert.True(activity.HasRetryButton(failedOperationId));

                    var technical = activity.OpenAndReadTechnicalDetails(failedOperationId);
                    Assert.Contains($"Operation ID: {failedOperationId}", technical, StringComparison.OrdinalIgnoreCase);
                    Assert.Contains("Outcome: Failed", technical, StringComparison.OrdinalIgnoreCase);
                    Assert.Contains("exit status 9", technical, StringComparison.OrdinalIgnoreCase);

                    activity.OpenDetails(failedOperationId);
                    var details = new AppDetailsPageDriver(first);
                    Assert.Equal("Installation failed", details.FailureTitle(failedOperationId));
                    Assert.True(details.HasRetryButton(failedOperationId));
                    Assert.Contains(
                        $"Operation ID: {failedOperationId}",
                        details.OpenAndReadTechnicalDetails(failedOperationId),
                        StringComparison.OrdinalIgnoreCase
                    );
                    details.GoBack();

                    // A Refresh must be able to remove Retry when current truth changes,
                    // without rewriting the retained failure. Simulate an external
                    // install: the failed request left the item selected, so present +
                    // selected makes current Install disallowed as already_selected.
                    Directory.CreateDirectory(Path.GetDirectoryName(slowMarkerPath)!);
                    File.WriteAllText(slowMarkerPath, "externally-installed");
                    try
                    {
                        shell.Refresh();
                        shell.WaitForRefreshComplete(TimeSpan.FromSeconds(30));
                        first.WaitUntil(() => !activity.HasRetryButton(failedOperationId), TimeSpan.FromSeconds(30));
                        Assert.Contains("already selected", activity.RetryUnavailableText(failedOperationId), StringComparison.OrdinalIgnoreCase);
                        Assert.Equal("Failed", activity.StateText(failedOperationId));
                    }
                    finally
                    {
                        File.Delete(slowMarkerPath);
                    }

                    shell.Refresh();
                    shell.WaitForRefreshComplete(TimeSpan.FromSeconds(30));
                    first.WaitUntil(() => activity.HasRetryButton(failedOperationId), TimeSpan.FromSeconds(30));
                    first.CaptureCheckpoint("retry-failure-before-relaunch", includeAutomationTree: true);
                }
                catch (Exception ex)
                {
                    first.CaptureFailure(ex, nameof(FailedInstallRelaunchRetryCreatesNewOperationAndSucceeds) + "-before-relaunch");
                    throw;
                }
            }

            // Restore the successful installer before relaunch. The retained failed
            // operation remains service truth, while current catalog truth now permits
            // the user to submit a new Install intent.
            File.WriteAllText(installScriptPath, originalScript);
            File.WriteAllText(catalogPath, originalCatalog);

            using var second = GorillaAppSession.Launch();
            try
            {
                var home = new HomePageDriver(second);
                var shell = new CatalogShellDriver(second);
                _ = home.WaitForItem(SlowFixtureItemName);
                shell.Refresh();
                shell.WaitForRefreshComplete(TimeSpan.FromSeconds(30));

                var activity = ActivityPageDriver.OpenFromCatalog(second);
                activity.WaitForOperationState(failedOperationId, "Failed", TimeSpan.FromSeconds(30));
                Assert.Equal(1, activity.CountEntries(failedOperationId));
                Assert.True(activity.HasRetryButton(failedOperationId));

                var existingOperationIds = SlowInstallFixture.RetainedOperationIds();
                var retry = activity.RetryButton(failedOperationId);
                operationMayBeActive = true;
                retry.Invoke();

                var retryOperationId = activity.WaitForNewOperationId(
                    "Slow Install Fixture",
                    "Install",
                    existingOperationIds,
                    TimeSpan.FromSeconds(30)
                );

                Assert.False(string.IsNullOrWhiteSpace(retryOperationId));
                Assert.NotEqual(failedOperationId, retryOperationId);
                Assert.Equal("Install", activity.ActionText(retryOperationId));

                // Installing is intentionally transient and can complete before UIA
                // realizes the new Activity row. The durable contract is a distinct
                // new Install operation that reaches terminal success.
                activity.WaitForOperationState(retryOperationId, "Succeeded", TimeSpan.FromSeconds(60));
                operationMayBeActive = false;
                Assert.Equal("Failed", activity.StateText(failedOperationId));
                Assert.Equal(1, activity.CountEntries(failedOperationId));
                Assert.Equal(1, activity.CountEntries(retryOperationId));
                second.WaitUntil(() => File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));

                // Force the Activity viewport away from the newest retry row before
                // navigating. The driver must be able to locate the immutable
                // OperationId again even when WinUI has recycled that ListViewItem.
                activity.ScrollToEnd();
                activity.OpenDetails(retryOperationId);
                var details = new AppDetailsPageDriver(second);
                details.WaitForObservation("Installed", TimeSpan.FromSeconds(30));
                details.GoBack();
                activity = new ActivityPageDriver(second);
                activity.GoBack();

                home = new HomePageDriver(second);
                home.WaitForItemStatus(SlowFixtureItemName, "Installed", TimeSpan.FromSeconds(30));
                var remove = home.EnabledRemoveButton(SlowFixtureItemName);
                operationMayBeActive = true;
                remove.Invoke();
                second.WaitUntil(() => !File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));
                home.WaitForItemStatus(SlowFixtureItemName, "Not installed", TimeSpan.FromSeconds(30));
                second.CaptureCheckpoint("retry-success-new-operation", includeAutomationTree: true);
            }
            catch (Exception ex)
            {
                second.CaptureFailure(ex, nameof(FailedInstallRelaunchRetryCreatesNewOperationAndSucceeds) + "-after-relaunch");
                throw;
            }
        }
        catch (Exception failure) when (operationMayBeActive)
        {
            // An install can outlive a failed UI assertion. Leave its real marker
            // for the next setup to remove through the UI.
            try
            {
                SlowInstallFixture.WaitForIdle();
            }
            catch (Exception cleanupFailure)
            {
                throw new AggregateException(failure, cleanupFailure);
            }
            throw;
        }
        finally
        {
            File.WriteAllText(installScriptPath, originalScript);
            File.WriteAllText(catalogPath, originalCatalog);
        }
        SlowInstallFixture.WaitForIdle();
    }

    private static bool TryResolveMutableFixture(out string installScriptPath, out string catalogPath)
    {
        installScriptPath = string.Empty;
        catalogPath = string.Empty;
        var fixtureRoot = Environment.GetEnvironmentVariable("GORILLA_UI_E2E_FIXTURE_ROOT");
        if (string.IsNullOrWhiteSpace(fixtureRoot))
        {
            return false;
        }

        fixtureRoot = Path.GetFullPath(fixtureRoot);
        installScriptPath = Path.Combine(fixtureRoot, "packages", "scripts", "ui-slow-install.ps1");
        catalogPath = Path.Combine(fixtureRoot, "catalogs", "integration.yaml");
        return File.Exists(installScriptPath) && File.Exists(catalogPath);
    }

    private static string Sha256(string path)
        => Convert.ToHexString(SHA256.HashData(File.ReadAllBytes(path))).ToLowerInvariant();

    private static string RequiredPath(string variableName)
    {
        var value = Environment.GetEnvironmentVariable(variableName);
        if (string.IsNullOrWhiteSpace(value))
        {
            throw new InvalidOperationException($"{variableName} must be set by the E2E harness.");
        }
        return value;
    }

    private static void RunWithDiagnostics(string testName, Action<GorillaAppSession> test)
    {
        using var session = GorillaAppSession.Launch();
        try
        {
            test(session);
        }
        catch (Exception ex)
        {
            session.CaptureFailure(ex, testName);
            throw;
        }
    }
}
