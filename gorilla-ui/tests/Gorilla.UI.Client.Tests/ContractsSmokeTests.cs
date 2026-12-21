using System.Text.Json;
using System.Reflection;
using Gorilla.UI.Client;
using Gorilla.UI.Client.AppCatalog;
using Xunit;

namespace Gorilla.UI.Client.Tests;

public class ContractsSmokeTests
{
    [Fact]
    public void ExecutionStatus_RequiresAnExplicitBusyFlag()
    {
        Assert.Throws<JsonException>(() => JsonSerializer.Deserialize<GetExecutionStatusResponse>(
            "{}", ProtocolJson.Options));
        Assert.False(JsonSerializer.Deserialize<GetExecutionStatusResponse>(
            """{"busy":false}""", ProtocolJson.Options)!.Busy);
    }

    [Fact]
    public void NamedPipeClientOptions_DefaultUsesCanonicalProductPipe()
    {
        Assert.Equal("gorilla-service", NamedPipeClientOptions.Default.PipeName);
    }

    [Fact]
    public void OperationState_UsesCompletedAsSoleTerminalState()
    {
        var states = Enum.GetValues<OperationState>();
        Assert.Contains(OperationState.Completed, states);
        Assert.DoesNotContain("Succeeded", states.Select(state => state.ToString()));
        Assert.DoesNotContain("Failed", states.Select(state => state.ToString()));
        Assert.DoesNotContain("Canceled", states.Select(state => state.ToString()));
    }

    [Fact]
    public void Envelope_RoundTrips_WithProtocolJsonOptions()
    {
        var generatedAt = DateTimeOffset.Parse("2026-02-14T18:10:00Z");
        var item = new OptionalInstallItem(
            ItemName: "GoogleChrome",
            DisplayName: "Google Chrome",
            Version: "68.0.3440.106",
            Catalog: "testcatalog",
            InstallerType: "nupkg",
            InstallerPackageId: "GoogleChrome",
            InstallerLocation: "packages/google-chrome/GoogleChrome.68.0.3440.106.nupkg",
            IsManaged: true,
            IsInstalled: false,
            Status: OptionalInstallStatus.NotInstalled,
            StatusUpdatedAtUtc: generatedAt,
            LastOperationId: null,
            IconPath: @"C:\ProgramData\Gorilla\cache\catalog-icons\icon.png"
        );

        var envelope = new ServiceEnvelope<ListOptionalInstallsResponse>(
            Version: ProtocolConstants.Version,
            MessageType: ProtocolMessageType.Response,
            Operation: ProtocolConstants.Operation.ListOptionalInstalls,
            RequestId: "req-1",
            OperationId: string.Empty,
            TimestampUtc: generatedAt,
            Payload: new ListOptionalInstallsResponse(
                Items: new[] { item },
                SnapshotAvailable: true,
                SnapshotGeneratedAtUtc: generatedAt,
                RefreshState: "Idle"
            )
        );

        var json = JsonSerializer.Serialize(envelope, ProtocolJson.Options);
        var copy = JsonSerializer.Deserialize<ServiceEnvelope<ListOptionalInstallsResponse>>(json, ProtocolJson.Options);

        Assert.NotNull(copy);
        Assert.Equal(ProtocolConstants.Version, copy!.Version);
        Assert.Equal(ProtocolMessageType.Response, copy.MessageType);
        Assert.Equal(ProtocolConstants.Operation.ListOptionalInstalls, copy.Operation);
        Assert.Single(copy.Payload.Items);
        Assert.True(copy.Payload.SnapshotAvailable);
        Assert.Equal(generatedAt, copy.Payload.SnapshotGeneratedAtUtc);
        Assert.Equal("Idle", copy.Payload.RefreshState);
        Assert.Equal(OptionalInstallStatus.NotInstalled, copy.Payload.Items[0].Status);
        Assert.Null(copy.Payload.Items[0].Description);
        Assert.Equal(@"C:\ProgramData\Gorilla\cache\catalog-icons\icon.png", copy.Payload.Items[0].IconPath);
    }

    [Fact]
    public void TransitionalListItem_ExposesServiceOwnedObservationPolicyAndActions()
    {
        const string json = """
        {
          "itemName":"Example","displayName":"Example App","description":"An example application.","iconPath":"C:\\ProgramData\\Gorilla\\cache\\catalog-icons\\example.png","version":"2.0","catalog":"production",
          "installerType":"msi","installerPackageId":"Example","installerLocation":"example.msi",
          "isManaged":false,"isInstalled":true,"status":"UpdateAvailable",
          "statusUpdatedAtUtc":"2026-09-07T08:00:00Z","lastOperationId":null,"targetVersion":"2.0",
          "observation":{"state":"UpdateAvailable","installedVersion":"1.7","checkedAtUtc":"2026-09-07T08:00:00Z","detailCode":"","installRequirement":"NotSatisfied"},
          "policy":{"optional":true,"requiredInstall":false,"requiredUninstall":false,"requiredDependency":false,"selection":"None"},
          "actions":{"install":{"allowed":true,"reason":""},"remove":{"allowed":true,"reason":""}}
        }
        """;

        var item = JsonSerializer.Deserialize<OptionalInstallItem>(json, ProtocolJson.Options)!;
        Assert.Equal(OptionalInstallStatus.UpdateAvailable, item.Status);
        Assert.Equal(ObservedState.UpdateAvailable, item.Observation!.State);
        Assert.Equal(RequirementState.NotSatisfied, item.Observation.InstallRequirement);
        Assert.Equal("1.7", item.Observation.InstalledVersion);
        Assert.Equal(Selection.None, item.Policy!.Selection);
        Assert.True(item.Actions!.Install.Allowed);
        Assert.True(item.Actions.Remove.Allowed);
        Assert.Equal("An example application.", item.Description);
        Assert.Equal(@"C:\ProgramData\Gorilla\cache\catalog-icons\example.png", item.IconPath);
    }

    [Fact]
    public void OptionalDescription_IsOptionalAndUsesCamelCase()
    {
        const string oldJson = """
        {"itemName":"Example","displayName":"Example App","version":"2.0","catalog":"production","installerType":"msi","installerPackageId":"Example","installerLocation":"example.msi","isManaged":false,"isInstalled":false,"status":"NotInstalled","statusUpdatedAtUtc":"2026-09-07T08:00:00Z","lastOperationId":null}
        """;

        var oldItem = JsonSerializer.Deserialize<OptionalInstallItem>(oldJson, ProtocolJson.Options)!;
        ProtocolValidation.ValidateOptionalInstallItem(oldItem);
        Assert.Null(oldItem.Description);

        var item = oldItem with { Description = "An example application." };
        using var json = JsonDocument.Parse(JsonSerializer.Serialize(item, ProtocolJson.Options));
        Assert.Equal("An example application.", json.RootElement.GetProperty("description").GetString());
    }

    [Fact]
    public void OptionalIconPath_IsOptionalAndUsesCamelCase()
    {
        const string oldJson = """
        {"itemName":"Example","displayName":"Example App","version":"2.0","catalog":"production","installerType":"msi","installerPackageId":"Example","installerLocation":"example.msi","isManaged":false,"isInstalled":false,"status":"NotInstalled","statusUpdatedAtUtc":"2026-09-07T08:00:00Z","lastOperationId":null}
        """;

        var oldItem = JsonSerializer.Deserialize<OptionalInstallItem>(oldJson, ProtocolJson.Options)!;
        ProtocolValidation.ValidateOptionalInstallItem(oldItem);
        Assert.Null(oldItem.IconPath);

        var item = oldItem with { IconPath = @"C:\ProgramData\Gorilla\cache\catalog-icons\example.png" };
        using var json = JsonDocument.Parse(JsonSerializer.Serialize(item, ProtocolJson.Options));
        Assert.Equal(@"C:\ProgramData\Gorilla\cache\catalog-icons\example.png", json.RootElement.GetProperty("iconPath").GetString());
    }

    [Fact]
    public void ValidateEnvelopeHeader_RejectsUnknownOperation()
    {
        var envelope = new ServiceEnvelope<ListOptionalInstallsRequest>(
            Version: ProtocolConstants.Version,
            MessageType: ProtocolMessageType.Request,
            Operation: "UnknownOperation",
            RequestId: "req-2",
            OperationId: string.Empty,
            TimestampUtc: DateTimeOffset.UtcNow,
            Payload: new ListOptionalInstallsRequest(Refresh: false)
        );

        var ex = Assert.Throws<ProtocolValidationException>(() => ProtocolValidation.ValidateEnvelopeHeader(envelope));
        Assert.Contains("Unsupported operation", ex.Message);
    }

    [Fact]
    public void ValidateStatusEvent_RejectsOutOfRangeProgress()
    {
        var payload = new OperationStatusEventPayload(
            State: OperationState.Downloading,
            ProgressPercent: 101,
            Message: "Downloading package",
            ItemName: "Example",
            Action: Gorilla.UI.Client.AppCatalog.Action.Install
        );

        var ex = Assert.Throws<ProtocolValidationException>(() => ProtocolValidation.ValidateStatusEvent(payload));
        Assert.Contains("progressPercent", ex.Message);
    }

    [Fact]
    public void ValidateOperationAccepted_RejectsMissingOperationIdWhenAccepted()
    {
        var payload = new OperationAcceptedResponse(true, DateTimeOffset.Parse("2026-02-14T18:10:00Z"));
        var ex = Assert.Throws<ProtocolValidationException>(() => ProtocolValidation.ValidateOperationAccepted(string.Empty, payload));
        Assert.Contains("operationId", ex.Message);
    }

    [Fact]
    public void ValidateOperationAccepted_RejectsMissingQueuedAtUtcWhenAccepted()
    {
        var payload = new OperationAcceptedResponse(true, default);
        var ex = Assert.Throws<ProtocolValidationException>(() => ProtocolValidation.ValidateOperationAccepted("op-1", payload));
        Assert.Contains("queuedAtUtc", ex.Message);
    }

    [Fact]
    public void ValidateOperationAccepted_AllowsCompleteAcceptedResponse()
    {
        ProtocolValidation.ValidateOperationAccepted("op-1", new OperationAcceptedResponse(true, DateTimeOffset.Parse("2026-02-14T18:10:00Z")));
    }

    [Fact]
    public void ValidateOperationAccepted_AllowsRejectedResponseWithoutOperationMetadata()
    {
        ProtocolValidation.ValidateOperationAccepted(string.Empty, new OperationAcceptedResponse(false, default));
    }

    [Fact]
    public void HandleErrorEnvelopeIfPresent_NullPayload_ThrowsProtocolError()
    {
        using var doc = JsonDocument.Parse(
            "{\"version\":\"v1\",\"messageType\":\"Error\",\"operation\":\"InstallItem\",\"requestId\":\"req-1\",\"operationId\":\"\",\"timestampUtc\":\"2026-02-14T18:10:00Z\",\"payload\":null}"
        );

        var method = typeof(NamedPipeGorillaServiceClient).GetMethod(
            "HandleErrorEnvelopeIfPresent",
            BindingFlags.NonPublic | BindingFlags.Static
        );
        Assert.NotNull(method);

        var ex = Assert.Throws<TargetInvocationException>(() => method!.Invoke(null, new object[] { doc }));
        Assert.NotNull(ex.InnerException);
        Assert.Contains("missing payload", ex.InnerException!.Message);
    }
}
