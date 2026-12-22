using Gorilla.UI.Client;
using AppCatalog = Gorilla.UI.Client.AppCatalog;

namespace Gorilla.UI.App.WindowsUiTests;

internal static class FixtureOperations
{
    // UIA only sees realized rows. Snapshot all retained IDs before submitting
    // so scrolling cannot turn an old installation into a new one.
    public static IReadOnlySet<string> RetainedIds(string itemName)
        => WaitForIdle(itemName).Select(operation => operation.OperationId).ToHashSet(StringComparer.Ordinal);

    public static IReadOnlyList<OperationStatusEvent> WaitForIdle(string itemName)
        => WaitForSnapshot(
            operations => operations.Any(op => op.State != OperationState.Completed &&
                string.Equals(op.ItemName, itemName, StringComparison.OrdinalIgnoreCase)) ? null : operations,
            TimeSpan.FromSeconds(30),
            $"{itemName} operations to complete"
        );

    public static string WaitForFailedInstall(string itemName, IReadOnlySet<string> previousIds, TimeSpan timeout)
    {
        var install = WaitForSnapshot(
            operations => operations.SingleOrDefault(op =>
                string.Equals(op.ItemName, itemName, StringComparison.OrdinalIgnoreCase) &&
                op.Action == AppCatalog.Action.Install &&
                !previousIds.Contains(op.OperationId) &&
                op.State == OperationState.Completed),
            timeout,
            $"a new {itemName} install to complete"
        );

        if (install.Result?.Outcome != AppCatalog.Outcome.Failed)
        {
            throw new InvalidOperationException($"Expected {itemName} install {install.OperationId} to fail, got {install.Result?.Outcome}.");
        }
        return install.OperationId;
    }

    private static T WaitForSnapshot<T>(
        Func<IReadOnlyList<OperationStatusEvent>, T?> probe,
        TimeSpan timeout,
        string description
    ) where T : class
    {
        var options = NamedPipeClientOptions.Default;
        var pipe = Environment.GetEnvironmentVariable("GORILLA_UI_E2E_PIPE_NAME");
        if (!string.IsNullOrWhiteSpace(pipe))
        {
            options = options with { PipeName = pipe };
        }

        var client = new NamedPipeGorillaServiceClient(options);
        using var deadline = new CancellationTokenSource(timeout);
        try
        {
            while (true)
            {
                deadline.Token.ThrowIfCancellationRequested();
                var operations = client.ListOperationsAsync(deadline.Token).GetAwaiter().GetResult();
                var result = probe(operations);
                if (result is not null)
                {
                    return result;
                }
                Thread.Sleep(250);
            }
        }
        catch (OperationCanceledException ex) when (deadline.IsCancellationRequested)
        {
            throw new TimeoutException($"Timed out waiting for {description}.", ex);
        }
    }
}
