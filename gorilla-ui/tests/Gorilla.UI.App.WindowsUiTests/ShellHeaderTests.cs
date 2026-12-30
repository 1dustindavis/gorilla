using FlaUI.Core.AutomationElements;
using Microsoft.Win32;
using Xunit;

namespace Gorilla.UI.App.WindowsUiTests;

public sealed class ShellHeaderTests
{
    private const string FixtureItemName = "Ps1V1";

    private static readonly string[] CardLabels = { "CatalogDisplayName", "CatalogObservation" };

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void NarrowWindowKeepsNavigationAndCardTextUsable()
    {
        RunWithDiagnostics(nameof(NarrowWindowKeepsNavigationAndCardTextUsable), session =>
        {
            new CatalogShellDriver(session).WaitForRefreshComplete();
            var home = new HomePageDriver(session);
            home.Search("Ps1");
            session.WaitUntil(() => home.HasItem(FixtureItemName) && home.HasItem("Ps1Failure"));
            home.SearchBox.Focus();
            var dpi = session.WindowScale;
            var scale = new global::Windows.UI.ViewManagement.UISettings().TextScaleFactor;
            var height = (int)Math.Ceiling(550 * dpi);
            session.ResizeWindow(198, height);
            session.WaitUntil(() => ById(session, "CatalogFreshnessStatus")!.BoundingRectangle.Top >=
                ById(session, "ActivityNavigationButton")!.BoundingRectangle.Bottom);

            var window = session.MainWindow.BoundingRectangle;
            var activity = ById(session, "ActivityNavigationButton")!.BoundingRectangle;
            var refresh = ById(session, "CatalogRefreshButton")!.BoundingRectangle;
            Assert.True(window.Contains(activity) && window.Contains(refresh));
            Assert.True(activity.Width >= 50 * dpi && activity.Right <= refresh.Left);
            Assert.True(refresh.Width >= 31 * dpi);
            foreach (var item in new[] { FixtureItemName, "Ps1Failure" })
            {
                var card = home.WaitForCard(item);
                // The card excludes its 10 DIP slot margin. Its padding, icon and gap use 110 DIP.
                Assert.True(card.BoundingRectangle.Width >= (110 + 180 * scale - 2) * dpi);
                foreach (var id in CardLabels)
                {
                    var label = card.FindFirstDescendant(cf => cf.ByAutomationId(id));
                    var bounds = label.BoundingRectangle;
                    Assert.True(bounds.Width > 0 && bounds.Height > 0 && card.BoundingRectangle.Contains(bounds), id);
                }
            }
            Assert.Equal("CatalogSearchBox", session.FocusedElement().AutomationId);
            session.CaptureCheckpoint("catalog-minimum-width", includeAutomationTree: true);

            session.ResizeWindow((int)Math.Ceiling(900 * dpi), height);
            session.WaitUntil(() => session.MainWindow.BoundingRectangle.Width > window.Width);
            Assert.Equal("Ps1", home.SearchBox.Text);
            home.OpenDetails(FixtureItemName);
            _ = session.WaitFor(() => ById(session, "DetailsBackButton"));
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void RestartNoticeFollowsMachineMarkerAcrossPages()
    {
        RunWithDiagnostics(nameof(RestartNoticeFollowsMachineMarkerAcrossPages), session =>
        {
            var shell = new CatalogShellDriver(session);
            shell.WaitForRefreshComplete();
            AssertAbsent(session, "RestartRequiredText");
            AssertAbsent(session, "RestartButton");

            using var machine = RegistryKey.OpenBaseKey(RegistryHive.LocalMachine, RegistryView.Registry64);
            using var gorilla = machine.CreateSubKey(@"SOFTWARE\Gorilla");
            // Never clear a real restart request on the test machine.
            using var existing = gorilla.OpenSubKey("RestartRequired");
            Assert.Null(existing);
            gorilla.CreateSubKey("RestartRequired", true, RegistryOptions.Volatile).Dispose();
            try
            {
                shell.Refresh();
                var notice = session.WaitFor(() => ById(session, "RestartRequiredText"));
                Assert.Equal("Restart required", notice.Name);
                var description = session.WaitFor(() => ById(session, "RestartRequiredDescription"));
                Assert.Equal("Restart Windows to finish applying changes to managed software.", description.Name);
                shell.WaitForRefreshComplete();
                session.CaptureCheckpoint("restart-required-catalog");

                session.WaitFor(() => ById(session, "RestartButton")?.AsButton()).Invoke();
                // Verify the safe default and never invoke the restart action on the runner.
                var cancel = session.WaitFor(() =>
                {
                    var focused = session.FocusedElement();
                    return focused.Name == "Cancel" ? focused.AsButton() : null;
                });
                session.CaptureCheckpoint("restart-confirmation");
                cancel.Invoke();
                session.WaitUntil(() => ById(session, "RestartButton")?.IsEnabled == true);
                AssertPresent(session, "RestartRequiredText");

                session.WaitFor(() => ById(session, "ActivityNavigationButton")?.AsButton()).Invoke();
                _ = session.WaitFor(() => ById(session, "ActivityPageRoot"));
                AssertPresent(session, "RestartRequiredText");
                session.CaptureCheckpoint("restart-required-activity");
            }
            finally
            {
                gorilla.DeleteSubKey("RestartRequired");
            }

            shell.Refresh();
            AssertAbsent(session, "RestartRequiredText");
            AssertAbsent(session, "RestartButton");
        });
    }

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void SharedShellHeaderSwitchesContextAndKeepsRefreshPersistent()
    {
        RunWithDiagnostics(nameof(SharedShellHeaderSwitchesContextAndKeepsRefreshPersistent), session =>
        {
            _ = session.WaitFor(() => ById(session, "CatalogSearchBox"));
            AssertPresent(session, "HomeHeading");
            AssertPresent(session, "ActivityNavigationButton");
            AssertAbsent(session, "DetailsBackButton");
            AssertAbsent(session, "ActivityBackButton");
            AssertAbsent(session, "ActivityHeading");
            AssertRefresh(session);

            var home = new HomePageDriver(session);
            home.OpenDetails(FixtureItemName);
            _ = session.WaitFor(() => ById(session, "AppDetailsRoot"));
            AssertPresent(session, "DetailsBackButton");
            AssertAbsent(session, "HomeHeading");
            AssertAbsent(session, "ActivityNavigationButton");
            AssertAbsent(session, "ActivityBackButton");
            AssertAbsent(session, "ActivityHeading");
            AssertRefresh(session);

            session.WaitFor(() => ById(session, "DetailsBackButton")?.AsButton()).Invoke();
            _ = session.WaitFor(() => ById(session, "CatalogSearchBox"));

            session.WaitFor(() => ById(session, "ActivityNavigationButton")?.AsButton()).Invoke();
            _ = session.WaitFor(() => ById(session, "ActivityPageRoot"));
            AssertPresent(session, "ActivityBackButton");
            AssertPresent(session, "ActivityHeading");
            AssertAbsent(session, "HomeHeading");
            AssertAbsent(session, "ActivityNavigationButton");
            AssertAbsent(session, "DetailsBackButton");
            AssertRefresh(session);
        });
    }

    private static void AssertRefresh(GorillaAppSession session)
    {
        var refresh = session.WaitFor(() => ById(session, "CatalogRefreshButton")?.AsButton());
        Assert.Equal("Refresh App Catalog", refresh.Name);
    }

    private static void AssertPresent(GorillaAppSession session, string automationId)
        => Assert.NotNull(ById(session, automationId));

    private static void AssertAbsent(GorillaAppSession session, string automationId)
    {
        session.WaitUntil(() => ById(session, automationId) is null, TimeSpan.FromSeconds(5));
        Assert.Null(ById(session, automationId));
    }

    private static AutomationElement? ById(GorillaAppSession session, string automationId)
        => session.MainWindow.FindFirstDescendant(cf => cf.ByAutomationId(automationId));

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
