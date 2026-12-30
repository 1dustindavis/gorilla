using FlaUI.Core.AutomationElements;
using Microsoft.Win32;
using Xunit;

namespace Gorilla.UI.App.WindowsUiTests;

public sealed class AppDetailsTests
{
    private const string FailureFixtureItemName = "Ps1Failure";
    private const string UpdateFixtureItemName = "RegistryUpdateFixture";
    private const string InstalledFixtureItemName = "RegistryInstalledFixture";
    private const string SlowFixtureItemName = "SlowInstallFixture";
    private const string UpdateRegistrySubKey = @"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiUpdateFixture";
    private const string InstalledRegistrySubKey = @"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\GorillaUiInstalledFixture";

    private static readonly string[] Editions = { "West", "East" };

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void TrimmedCardActionOpensCorrectDetailsWithoutInstalling()
    {
        RunWithDiagnostics(nameof(TrimmedCardActionOpensCorrectDetailsWithoutInstalling), session =>
        {
            var shell = new CatalogShellDriver(session);
            shell.WaitForRefreshComplete();
            session.ResizeWindow(198, (int)Math.Ceiling(650 * session.WindowScale));
            var home = new HomePageDriver(session);
            home.Search("Regional Software");
            _ = home.WaitForCard("LongNameEast");
            _ = home.WaitForCard("LongNameWest");
            session.CaptureCheckpoint("trimmed-cards", includeAutomationTree: true);

            foreach (var edition in Editions)
            {
                var item = "LongName" + edition;
                home.EnsureItemVisible(item);
                home.EnabledInstallButton(item).Invoke();
                var details = new AppDetailsPageDriver(session);
                Assert.Equal("Regional Software Distribution and Inventory Management Console " + edition, details.Name);
                Assert.Equal("1.0.0", details.AvailableVersion);
                Assert.Equal("Install", details.PrimaryAction.Name);
                AssertVisibleInDetails(details, details.DisplayName);
                AssertVisibleInDetails(details, details.Root.FindFirstDescendant(cf => cf.ByAutomationId("DetailsAvailableVersion")));
                AssertVisibleInDetails(details, details.PrimaryAction);
                session.CaptureCheckpoint("trimmed-details-" + edition, includeAutomationTree: true);

                // Refresh from the service to catch even a fast failed submission.
                shell.Refresh();
                shell.WaitForRefreshComplete();
                Assert.Empty(details.ActiveOperationId);
                Assert.Empty(details.LatestResult);
                Assert.True(details.PrimaryAction.IsEnabled);
                details.GoBack();
                _ = home.WaitForCard(item);
            }
        });
    }

    private static void AssertVisibleInDetails(AppDetailsPageDriver details, AutomationElement element)
    {
        var bounds = element.BoundingRectangle;
        var viewport = details.Root.BoundingRectangle;
        // Enlarged text can require vertical scrolling. Horizontal clipping is never expected.
        var enlarged = new global::Windows.UI.ViewManagement.UISettings().TextScaleFactor > 1;
        Assert.True(bounds.Width > 0 && bounds.Height > 0 &&
            bounds.Left >= viewport.Left && bounds.Right <= viewport.Right &&
            (enlarged || viewport.Contains(bounds)),
            $"Expected {element.AutomationId} ({bounds}) inside {viewport}.");
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void DetailsNavigationShowsIdentityFullDescriptionAndPreservesSearchOnBack()
    {
        SeedRegistryFixture(InstalledRegistrySubKey, "Gorilla UI Installed Fixture", "1.0.0");

        RunWithDiagnostics(nameof(DetailsNavigationShowsIdentityFullDescriptionAndPreservesSearchOnBack), session =>
        {
            var home = new HomePageDriver(session);
            home.Search("celestial amber telescope");
            home.WaitForItemStatus(InstalledFixtureItemName, "Installed", TimeSpan.FromSeconds(30));
            Assert.False(home.HasDescriptionElement(InstalledFixtureItemName));

            home.OpenDetails(InstalledFixtureItemName);
            var details = new AppDetailsPageDriver(session);
            _ = details.Root;

            Assert.Equal("Installed Fixture", details.Name);
            Assert.Contains("Celestial amber telescope utility", details.Description, StringComparison.OrdinalIgnoreCase);
            Assert.Equal("Installed", details.ObservationText);
            Assert.Equal("1.0.0", details.InstalledVersion);
            session.CaptureCheckpoint("details-installed-description", includeAutomationTree: true);
            details.GoBack();

            var returnedHome = new HomePageDriver(session);
            _ = returnedHome.WaitForItem(InstalledFixtureItemName);
            Assert.Equal("celestial amber telescope", returnedHome.SearchBox.Text);
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void DetailsShowsTruthfulVersionsAndBothContextualActions()
    {
        SeedRegistryFixture(UpdateRegistrySubKey, "Gorilla UI Update Fixture", "1.0.0");
        SeedRegistryFixture(InstalledRegistrySubKey, "Gorilla UI Installed Fixture", "1.0.0");

        RunWithDiagnostics(nameof(DetailsShowsTruthfulVersionsAndBothContextualActions), session =>
        {
            var home = new HomePageDriver(session);
            home.WaitForItemStatus(UpdateFixtureItemName, "Update available", TimeSpan.FromSeconds(30));
            home.OpenDetails(UpdateFixtureItemName);

            var updateDetails = new AppDetailsPageDriver(session);
            updateDetails.WaitForObservation("Update available");
            Assert.Equal("2.0.0", updateDetails.AvailableVersion);
            Assert.Equal("1.0.0", updateDetails.InstalledVersion);
            Assert.Equal("Update", updateDetails.PrimaryAction.Name);
            Assert.Equal("Remove", updateDetails.SecondaryAction.Name);
            session.CaptureCheckpoint("details-update-dual-actions", includeAutomationTree: true);
            updateDetails.GoBack();

            home = new HomePageDriver(session);
            home.WaitForItemStatus(InstalledFixtureItemName, "Installed", TimeSpan.FromSeconds(30));
            home.OpenDetails(InstalledFixtureItemName);

            var installedDetails = new AppDetailsPageDriver(session);
            installedDetails.WaitForObservation("Installed");
            Assert.Equal("Enable Updates", installedDetails.PrimaryAction.Name);
            Assert.Equal("Remove", installedDetails.SecondaryAction.Name);
            session.CaptureCheckpoint("details-installed-dual-actions");
            session.ResizeWindow(198, (int)Math.Ceiling(650 * session.WindowScale));
            session.WaitUntil(() => installedDetails.SecondaryAction.BoundingRectangle.Top >=
                installedDetails.PrimaryAction.BoundingRectangle.Bottom);
            AssertVisibleInDetails(installedDetails, installedDetails.PrimaryAction);
            AssertVisibleInDetails(installedDetails, installedDetails.SecondaryAction);
            AssertVisibleInDetails(installedDetails, installedDetails.Root.FindFirstDescendant(cf => cf.ByAutomationId("DetailsInstalledVersion")));
            session.CaptureCheckpoint("details-narrow-dual-actions", includeAutomationTree: true);
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void CatalogOperationContinuesAcrossDetailsAndBack()
    {
        RunWithDiagnostics(nameof(CatalogOperationContinuesAcrossDetailsAndBack), session =>
        {
            var slowMarkerPath = RequiredPath("GORILLA_UI_E2E_SLOW_MARKER_PATH");
            var home = new HomePageDriver(session);
            SlowInstallFixture.EnsureAbsent(session, home, slowMarkerPath);

            session.ResizeWindow(198, (int)Math.Ceiling(650 * session.WindowScale));
            home.EnsureItemVisible(SlowFixtureItemName);
            home.EnabledInstallButton(SlowFixtureItemName).Invoke();
            home.WaitForOperationContaining(SlowFixtureItemName, "Installing", TimeSpan.FromSeconds(30));
            var operationId = home.OperationId(SlowFixtureItemName);
            Assert.False(string.IsNullOrWhiteSpace(operationId));
            session.ResizeWindow((int)Math.Ceiling(900 * session.WindowScale), (int)Math.Ceiling(650 * session.WindowScale));
            session.CaptureCheckpoint("catalog-active-before-details");
            home.OpenDetails(SlowFixtureItemName);

            var details = new AppDetailsPageDriver(session);
            details.WaitForActiveOperation("Install", TimeSpan.FromSeconds(30));
            Assert.Equal(operationId, details.ActiveOperationId);
            session.CaptureCheckpoint("details-active-from-catalog", includeAutomationTree: true);
            details.GoBack();

            home = new HomePageDriver(session);
            home.WaitForOperationContaining(SlowFixtureItemName, "Installing", TimeSpan.FromSeconds(30));
            Assert.Equal(operationId, home.OperationId(SlowFixtureItemName));
            session.CaptureCheckpoint("catalog-active-after-details");
            session.WaitUntil(() => File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));
            home.WaitForItemStatus(SlowFixtureItemName, "Installed", TimeSpan.FromSeconds(30));
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void DetailsOperationContinuesAfterNavigatingBackToCatalog()
    {
        RunWithDiagnostics(nameof(DetailsOperationContinuesAfterNavigatingBackToCatalog), session =>
        {
            var slowMarkerPath = RequiredPath("GORILLA_UI_E2E_SLOW_MARKER_PATH");
            var home = new HomePageDriver(session);
            SlowInstallFixture.EnsureAbsent(session, home, slowMarkerPath);
            home.OpenDetails(SlowFixtureItemName);

            var details = new AppDetailsPageDriver(session);
            var primaryAction = session.WaitFor(() =>
            {
                var action = details.PrimaryAction;
                return action.IsEnabled && string.Equals(SafeName(action), "Install", StringComparison.Ordinal)
                    ? action
                    : null;
            });
            primaryAction.Invoke();
            details.WaitForActiveOperation("Install", TimeSpan.FromSeconds(30));
            session.WaitUntil(
                () => !string.IsNullOrWhiteSpace(details.ActiveOperationId),
                TimeSpan.FromSeconds(30)
            );
            var operationId = details.ActiveOperationId;
            Assert.False(string.IsNullOrWhiteSpace(operationId));
            session.CaptureCheckpoint("details-active-started-details", includeAutomationTree: true);
            details.GoBack();

            home = new HomePageDriver(session);
            home.WaitForOperationContaining(SlowFixtureItemName, "Installing", TimeSpan.FromSeconds(30));
            Assert.Equal(operationId, home.OperationId(SlowFixtureItemName));
            session.CaptureCheckpoint("catalog-active-from-details");
            session.WaitUntil(() => File.Exists(slowMarkerPath), TimeSpan.FromSeconds(30));
            home.WaitForItemStatus(SlowFixtureItemName, "Installed", TimeSpan.FromSeconds(30));
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void DetailsShowsRetainedStructuredFailureWithoutGlobalOperationWarning()
    {
        RunWithDiagnostics(nameof(DetailsShowsRetainedStructuredFailureWithoutGlobalOperationWarning), session =>
        {
            var home = new HomePageDriver(session);
            _ = home.WaitForItem(FailureFixtureItemName);
            home.OpenDetails(FailureFixtureItemName);

            var details = new AppDetailsPageDriver(session);
            var existingOperationIds = FixtureOperations.RetainedIds(FailureFixtureItemName);
            details.PrimaryAction.Invoke();
            var operationId = details.WaitForNewFailure(
                existingOperationIds,
                "Installation error: exit status 7",
                TimeSpan.FromSeconds(60)
            );
            Assert.Equal("Installation failed", details.LatestResultHeading);
            Assert.Contains("Installation error: exit status 7", details.LatestResult, StringComparison.OrdinalIgnoreCase);
            session.CaptureCheckpoint("details-retained-failure", includeAutomationTree: true);
            details.GoBack();

            home = new HomePageDriver(session);
            _ = home.WaitForItem(FailureFixtureItemName);
            Assert.DoesNotContain("Operation failed", home.WarningText, StringComparison.OrdinalIgnoreCase);
            home.OpenDetails(FailureFixtureItemName);

            details = new AppDetailsPageDriver(session);
            session.WaitUntil(
                () => details.FailureTitle(operationId) == "Installation failed"
                    && details.LatestResult.Contains("Installation error: exit status 7", StringComparison.OrdinalIgnoreCase),
                TimeSpan.FromSeconds(30)
            );
            Assert.Equal("Installation failed", details.LatestResultHeading);
            Assert.Contains("Installation error: exit status 7", details.LatestResult, StringComparison.OrdinalIgnoreCase);
            session.CaptureCheckpoint("details-retained-failure-reopened");
        });
    }

    private static void SeedRegistryFixture(string subKey, string displayName, string displayVersion)
    {
        using var baseKey = RegistryKey.OpenBaseKey(RegistryHive.LocalMachine, RegistryView.Registry64);
        using var key = baseKey.CreateSubKey(subKey, writable: true)
            ?? throw new InvalidOperationException($"Unable to create registry fixture HKLM\\{subKey}.");
        key.SetValue("DisplayName", displayName, RegistryValueKind.String);
        key.SetValue("DisplayVersion", displayVersion, RegistryValueKind.String);
        key.SetValue("UninstallString", "cmd.exe /c exit 0", RegistryValueKind.String);
    }

    private static string SafeName(AutomationElement element)
    {
        try
        {
            return element.Name;
        }
        catch
        {
            return string.Empty;
        }
    }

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
