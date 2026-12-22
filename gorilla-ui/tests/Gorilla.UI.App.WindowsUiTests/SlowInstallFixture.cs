namespace Gorilla.UI.App.WindowsUiTests;

internal static class SlowInstallFixture
{
    private const string ItemName = "SlowInstallFixture";

    public static void EnsureAbsent(GorillaAppSession session, HomePageDriver home, string markerPath)
    {
        // Closing the UI doesn't cancel service-owned work. Wait for detection
        // and the catalog to agree before choosing whether to remove the item.
        WaitForIdle();
        if (File.Exists(markerPath))
        {
            home.WaitForItemStatus(ItemName, "Installed");
            home.EnabledRemoveButton(ItemName).Invoke();
            session.WaitUntil(() => !File.Exists(markerPath));
            WaitForIdle();
        }

        home.WaitForItemStatus(ItemName, "Not installed");
        _ = home.EnabledInstallButton(ItemName);
    }

    public static IReadOnlySet<string> RetainedOperationIds() => FixtureOperations.RetainedIds(ItemName);

    public static void WaitForIdle() => FixtureOperations.WaitForIdle(ItemName);
}
