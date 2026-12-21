using Gorilla.UI.Client;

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

    // UIA only sees realized rows. Snapshot all retained IDs before submitting
    // so scrolling cannot turn an old installation into a new one.
    public static IReadOnlySet<string> RetainedOperationIds()
        => WaitForIdle().Select(operation => operation.OperationId).ToHashSet(StringComparer.Ordinal);

    public static IReadOnlyList<OperationStatusEvent> WaitForIdle()
    {
        var options = NamedPipeClientOptions.Default;
        var pipe = Environment.GetEnvironmentVariable("GORILLA_UI_E2E_PIPE_NAME");
        if (!string.IsNullOrWhiteSpace(pipe))
        {
            options = options with { PipeName = pipe };
        }

        var client = new NamedPipeGorillaServiceClient(options);
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        try
        {
            while (true)
            {
                deadline.Token.ThrowIfCancellationRequested();
                var operations = client.ListOperationsAsync(deadline.Token).GetAwaiter().GetResult();
                if (!operations.Any(op => op.State != OperationState.Completed &&
                    string.Equals(op.ItemName, ItemName, StringComparison.OrdinalIgnoreCase)))
                {
                    return operations;
                }
                Thread.Sleep(250);
            }
        }
        catch (OperationCanceledException ex) when (deadline.IsCancellationRequested)
        {
            throw new TimeoutException($"Timed out waiting for {ItemName} operations to complete.", ex);
        }
    }
}
