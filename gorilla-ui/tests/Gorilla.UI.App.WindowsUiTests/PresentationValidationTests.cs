using FlaUI.Core.AutomationElements;
using Xunit;

namespace Gorilla.UI.App.WindowsUiTests;

public sealed class PresentationValidationTests
{
    private const string FixtureItemName = "Ps1V1";
    private const string FailureFixtureItemName = "Ps1Failure";

    [Fact]
    [Trait("E2EPhase", "Healthy")]
    public void RepresentativeCatalogActivityAndDetailsSurfacesRemainVisibleAndReachable()
    {
        RunWithDiagnostics(nameof(RepresentativeCatalogActivityAndDetailsSurfacesRemainVisibleAndReachable), session =>
        {
            var home = new HomePageDriver(session);

            AssertVisible(home.Heading, "Catalog heading");
            AssertVisible(home.SearchBox, "Catalog search");
            AssertVisible(ById(session, "ActivityNavigationButton"), "Activity navigation");
            AssertVisible(ById(session, "CatalogRefreshButton"), "Refresh action");

            home.EnsureItemVisible(FixtureItemName);
            AssertVisible(home.WaitForItem(FixtureItemName), "Catalog item");
            AssertVisible(home.PrimaryActionButton(FixtureItemName), "Catalog primary action");
            session.CaptureCheckpoint("stage7-presentation-catalog", includeAutomationTree: true);

            var activity = ActivityPageDriver.OpenFromCatalog(session);
            AssertVisible(activity.Root, "Activity root");
            AssertVisible(activity.Heading, "Activity heading");
            AssertVisible(ById(session, "ActivityBackButton"), "Activity back action");
            AssertVisible(ById(session, "CatalogRefreshButton"), "Activity refresh action");
            session.CaptureCheckpoint("stage7-presentation-activity", includeAutomationTree: true);
            activity.GoBack();
            _ = home.SearchBox;

            home.OpenDetails(FailureFixtureItemName);
            var details = new AppDetailsPageDriver(session);

            AssertVisible(details.Root, "Details root");
            AssertVisible(details.BackButton, "Details back action");
            AssertVisible(details.DisplayName, "Details heading");
            AssertVisible(ById(session, "CatalogRefreshButton"), "Details refresh action");

            var existingOperationIds = FixtureOperations.RetainedIds(FailureFixtureItemName);
            var primaryAction = details.PrimaryAction;
            primaryAction.Patterns.ScrollItem.PatternOrDefault?.ScrollIntoView();
            var visiblePrimaryAction = WaitForVisibleById(session, "DetailsPrimaryAction");
            AssertVisible(visiblePrimaryAction, "Details primary action");
            visiblePrimaryAction.AsButton().Invoke();
            _ = details.WaitForNewFailure(
                existingOperationIds,
                "Installation error: exit status 7",
                TimeSpan.FromSeconds(60)
            );
            session.WaitUntil(
                () => FindById(session, "DetailsActiveOperation") is null,
                TimeSpan.FromSeconds(30)
            );

            var latestResult = ById(session, "DetailsLatestResult");
            latestResult.Patterns.ScrollItem.PatternOrDefault?.ScrollIntoView();
            latestResult = WaitForVisibleById(session, "DetailsLatestResult");
            AssertVisible(latestResult, "Details failure result");

            // UIA can reflect the terminal state before WinUI's compositor has
            // presented the corresponding frame. Give the rendered tree a brief
            // chance to catch up so screenshot evidence reflects the settled UI.
            Thread.Sleep(500);
            session.CaptureCheckpoint("stage7-presentation-details-failure", includeAutomationTree: true);
        });
    }

    private static AutomationElement ById(GorillaAppSession session, string automationId)
        => session.WaitFor(() => FindById(session, automationId));

    private static AutomationElement? FindById(GorillaAppSession session, string automationId)
        => session.MainWindow.FindFirstDescendant(cf => cf.ByAutomationId(automationId));

    private static AutomationElement WaitForVisibleById(GorillaAppSession session, string automationId)
        => session.WaitFor(() =>
        {
            var element = FindById(session, automationId);
            if (element is null || element.IsOffscreen)
            {
                return null;
            }

            var bounds = element.BoundingRectangle;
            return bounds.Width > 0 && bounds.Height > 0 ? element : null;
        });

    private static void AssertVisible(AutomationElement element, string description)
    {
        Assert.False(element.IsOffscreen, $"{description} should be on-screen.");

        var bounds = element.BoundingRectangle;
        Assert.True(
            bounds.Width > 0 && bounds.Height > 0,
            $"{description} should have a non-empty UIA bounding rectangle; actual={bounds}."
        );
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
