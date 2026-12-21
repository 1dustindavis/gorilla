namespace Gorilla.UI.Client;

public enum OperationState
{
    Queued,
    Validating,
    Downloading,
    Installing,
    Removing,
    Completed,
}

public enum OptionalInstallStatus
{
    Installed,
    NotInstalled,
    InstallPending,
    RemovePending,
    UpdateAvailable,
    Unknown,
}

public enum CatalogRefreshState
{
    Idle,
    Queued,
    Running,
    Failed,
}

public sealed record OptionalInstallItem(
    string ItemName,
    string DisplayName,
    string Version,
    string Catalog,
    string InstallerType,
    string InstallerPackageId,
    string InstallerLocation,
    bool IsManaged,
    bool IsInstalled,
    OptionalInstallStatus Status,
    DateTimeOffset StatusUpdatedAtUtc,
    string? LastOperationId,
    string? TargetVersion = null,
    AppCatalog.Observation? Observation = null,
    AppCatalog.Policy? Policy = null,
    AppCatalog.Actions? Actions = null,
    string? Description = null,
    string? IconPath = null
);

public sealed record OptionalInstallsSnapshotResult(
    IReadOnlyList<OptionalInstallItem> Items,
    bool SnapshotAvailable,
    DateTimeOffset? SnapshotGeneratedAtUtc,
    CatalogRefreshState RefreshState,
    DateTimeOffset? RefreshRequestedAtUtc,
    DateTimeOffset? RefreshCompletedAtUtc,
    string? RefreshErrorCode
);

public sealed record OperationAccepted(
    string OperationId,
    bool Accepted,
    DateTimeOffset QueuedAtUtc
);

public sealed record OperationStatusEvent(
    string OperationId,
    OperationState State,
    int? ProgressPercent,
    string Message,
    DateTimeOffset TimestampUtc,
    string ItemName,
    AppCatalog.Action Action,
    AppCatalog.Result? Result = null
);

public interface IGorillaServiceClient
{
    Task<bool> IsExecutionBusyAsync(CancellationToken cancellationToken)
        => throw new NotSupportedException("Execution status is unavailable.");

    Task<OptionalInstallsSnapshotResult> ListOptionalInstallsAsync(
        bool refresh,
        CancellationToken cancellationToken
    );

    Task<OperationAccepted> InstallItemAsync(string itemName, CancellationToken cancellationToken);

    Task<OperationAccepted> RemoveItemAsync(string itemName, CancellationToken cancellationToken);

    Task<IReadOnlyList<OperationStatusEvent>> ListOperationsAsync(CancellationToken cancellationToken)
        => Task.FromResult<IReadOnlyList<OperationStatusEvent>>([]);

    IAsyncEnumerable<OperationStatusEvent> StreamOperationStatusAsync(
        string operationId,
        CancellationToken cancellationToken
    );
}
