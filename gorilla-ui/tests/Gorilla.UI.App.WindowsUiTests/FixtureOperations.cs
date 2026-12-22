using Gorilla.UI.Client;

namespace Gorilla.UI.App.WindowsUiTests;

internal static class FixtureOperations
{
    // UIA only sees realized rows. Snapshot all retained IDs before submitting
    // so scrolling cannot turn an old installation into a new one.
    public static IReadOnlySet<string> RetainedIds(string itemName)
        => WaitForIdle(itemName).Select(operation => operation.OperationId).ToHashSet(StringComparer.Ordinal);

    public static IReadOnlyList<OperationStatusEvent> WaitForIdle(string itemName)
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
                    string.Equals(op.ItemName, itemName, StringComparison.OrdinalIgnoreCase)))
                {
                    return operations;
                }
                Thread.Sleep(250);
            }
        }
        catch (OperationCanceledException ex) when (deadline.IsCancellationRequested)
        {
            throw new TimeoutException($"Timed out waiting for {itemName} operations to complete.", ex);
        }
    }
}
