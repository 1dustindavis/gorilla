using System.IO.Pipes;
using Gorilla.UI.Client;
using Xunit;

namespace Gorilla.UI.Client.Tests;

public class TransportCloseTests
{
    [Fact]
    public async Task ListOperations_ReportsTransportCloseWithoutEnvelope()
    {
        using var cancellation = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        var pipeName = $"gorilla-close-test-{Guid.NewGuid():N}";
        using var server = new NamedPipeServerStream(pipeName, PipeDirection.InOut, 1,
            PipeTransmissionMode.Byte, PipeOptions.Asynchronous);
        var serve = CloseAfterRequestAsync();
        var client = new NamedPipeGorillaServiceClient(new NamedPipeClientOptions(
            pipeName, TimeSpan.FromSeconds(5), TimeSpan.FromSeconds(5)));

        await Assert.ThrowsAsync<IOException>(() => client.ListOperationsAsync(cancellation.Token));
        await serve;

        async Task CloseAfterRequestAsync()
        {
            await server.WaitForConnectionAsync(cancellation.Token);
            using var reader = new StreamReader(server, leaveOpen: true);
            Assert.NotNull(await reader.ReadLineAsync(cancellation.Token));
            server.Disconnect();
        }
    }
}
