using System.Collections.Concurrent;
using System.Collections.ObjectModel;
using System.ComponentModel;
using System.Runtime.CompilerServices;
using Gorilla.UI.Client;
using Gorilla.UI.Client.AppCatalog;
using Gorilla.UI.Core.Models;
using Gorilla.UI.Core.Services;
using AppCatalog = Gorilla.UI.Client.AppCatalog;

namespace Gorilla.UI.Core.ViewModels;

public sealed partial class HomeViewModel : INotifyPropertyChanged
{
    private static readonly TimeSpan RecoveryRetryDelay = TimeSpan.FromSeconds(1);
    private readonly IGorillaServiceClient _client;
    private readonly OptionalInstallsCacheCoordinator _cacheCoordinator;
    private readonly OptionalInstallsStartupLoader _startupLoader;
    private readonly OperationTracker _operationTracker;
    private readonly ConcurrentDictionary<string, byte> _recoveryTracking = new(StringComparer.Ordinal);
    private readonly Dictionary<string, UiOptionalInstallItem> _catalogItems = new(StringComparer.OrdinalIgnoreCase);
    private readonly Dictionary<string, ActivityOperationPresentation> _activityItems = new(StringComparer.Ordinal);
    private readonly object _projectionStateLock = new();

    private InfrastructureWarningPresentation _infrastructureWarning = InfrastructureWarningPresentation.None;
    private string _searchQuery = string.Empty;
    private string? _selectedItemName;
    private bool _isActivityLoaded;

    public HomeViewModel(
        IGorillaServiceClient client,
        OptionalInstallsCacheCoordinator cacheCoordinator,
        OperationTracker operationTracker
    )
    {
        _client = client;
        _cacheCoordinator = cacheCoordinator;
        _startupLoader = new OptionalInstallsStartupLoader(cacheCoordinator);
        _operationTracker = operationTracker;
        _operationTracker.OperationsChanged += OperationTracker_OperationsChanged;
    }

    public ObservableCollection<UiOptionalInstallItem> Items { get; } = [];
    public ObservableCollection<ActivityOperationPresentation> ActivityItems { get; } = [];

    public bool IsActivityLoaded
    {
        get => _isActivityLoaded;
        private set
        {
            if (_isActivityLoaded == value)
            {
                return;
            }

            _isActivityLoaded = value;
            OnPropertyChanged();
        }
    }

    // Items is the ordered, searchable presentation projection. _catalogItems is
    // the canonical catalog and remains the source of selection and reconciliation.
    public string SearchQuery
    {
        get => _searchQuery;
        set
        {
            var normalized = value ?? string.Empty;
            if (string.Equals(_searchQuery, normalized, StringComparison.Ordinal))
            {
                return;
            }

            _searchQuery = normalized;
            OnPropertyChanged();
            RebuildVisibleItems();
        }
    }

    public string? SelectedItemName
    {
        get => _selectedItemName;
        private set
        {
            if (string.Equals(_selectedItemName, value, StringComparison.Ordinal))
            {
                return;
            }

            _selectedItemName = value;
            OnPropertyChanged();
            OnPropertyChanged(nameof(SelectedItem));
        }
    }

    public UiOptionalInstallItem? SelectedItem => SelectedItemName is null ? null : FindItem(SelectedItemName);

    public InfrastructureWarningPresentation InfrastructureWarning
    {
        get => _infrastructureWarning;
        private set
        {
            if (Equals(_infrastructureWarning, value))
            {
                return;
            }

            _infrastructureWarning = value;
            OnPropertyChanged();
            OnPropertyChanged(nameof(WarningBanner));
        }
    }

    // Temporary compatibility surface for tests and callers that only need the
    // authored primary text. InfrastructureWarning remains the authoritative state.
    public string WarningBanner => InfrastructureWarning.Message;

    public event PropertyChangedEventHandler? PropertyChanged;

    public async Task InitializeAsync(CancellationToken cancellationToken)
    {
        var catalogInitialization = _startupLoader.InitializeAsync(
            applyCachedItems: ApplyItems,
            applyRefreshedItems: ApplyItems,
            cancellationToken: cancellationToken
        );

        try
        {
            var operations = await _operationTracker.RefreshKnownOperationsAsync(cancellationToken);
            IsActivityLoaded = true;
            RebuildActivityProjection();
            foreach (var operation in operations)
            {
                ProjectOperation(operation);
                if (operation.State != OperationState.Completed)
                {
                    StartRecoveredTracking(operation, cancellationToken);
                }
            }
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            // Do not mark Activity loaded: an unavailable retained-operation query
            // is not truthful evidence that no recent activity exists.
            SetInfrastructureWarning(
                "Operation status is temporarily unavailable.",
                "Retained operation lookup during App Catalog initialization",
                ex
            );
        }

        var startupWarning = await catalogInitialization;
        if (!string.IsNullOrWhiteSpace(startupWarning))
        {
            SetInfrastructureWarning(startupWarning, "App Catalog startup warning");
        }
    }

    public async Task<bool> TryRestartAsync(Func<Task> restart, CancellationToken cancellationToken)
    {
        // Scheduled runs never appear in Activity. Check the service on every
        // confirmation, then catch local requests still waiting for admission.
        if (await _client.IsExecutionBusyAsync(cancellationToken) ||
            ActivityItems.Any(item => item.IsActive) ||
            _catalogItems.Values.Any(item => item.IsBusy))
        {
            return false;
        }

        cancellationToken.ThrowIfCancellationRequested();
        await restart();
        return true;
    }

    public async Task InstallAsync(UiOptionalInstallItem item, CancellationToken cancellationToken)
    {
        item.TransientFeedback = null;
        item.InitiatingAction = AppCatalog.Action.Install;
        item.IsBusy = true;
        try
        {
            var accepted = await _client.InstallItemAsync(item.ItemName, cancellationToken);
            if (!accepted.Accepted)
            {
                item.InitiatingAction = null;
                item.TransientFeedback = $"Install was not accepted for {item.DisplayName}.";
                return;
            }

            await TrackAndRefreshAsync(
                item.ItemName,
                item.DisplayName,
                accepted.OperationId,
                AppCatalog.Action.Install,
                streamFailureMessage: "Install was accepted, but Gorilla can't currently confirm its status.",
                cancellationToken,
                initiatingItem: item
            );
        }
        finally
        {
            item.InitiatingAction = null;
            item.IsBusy = false;
            var current = FindItem(item.ItemName);
            if (current is not null && _operationTracker.GetActiveForItem(item.ItemName) is null)
            {
                current.InitiatingAction = null;
                current.IsBusy = false;
            }
        }
    }

    public async Task RemoveAsync(UiOptionalInstallItem item, CancellationToken cancellationToken)
    {
        item.TransientFeedback = null;
        item.InitiatingAction = AppCatalog.Action.Remove;
        item.IsBusy = true;
        try
        {
            var accepted = await _client.RemoveItemAsync(item.ItemName, cancellationToken);
            if (!accepted.Accepted)
            {
                item.InitiatingAction = null;
                item.TransientFeedback = $"Remove was not accepted for {item.DisplayName}.";
                return;
            }

            await TrackAndRefreshAsync(
                item.ItemName,
                item.DisplayName,
                accepted.OperationId,
                AppCatalog.Action.Remove,
                streamFailureMessage: "Remove was accepted, but Gorilla can't currently confirm its status.",
                cancellationToken,
                initiatingItem: item
            );
        }
        finally
        {
            item.InitiatingAction = null;
            item.IsBusy = false;
            var current = FindItem(item.ItemName);
            if (current is not null && _operationTracker.GetActiveForItem(item.ItemName) is null)
            {
                current.InitiatingAction = null;
                current.IsBusy = false;
            }
        }
    }

    public UiOptionalInstallItem? FindItem(string itemName)
    {
        lock (_projectionStateLock)
        {
            if (_catalogItems.TryGetValue(itemName, out var item))
            {
                return item;
            }

            // Supports the existing Stage 4 action entry points while callers migrate
            // from manually supplied list items to canonical catalog state.
            return Items.FirstOrDefault(i => string.Equals(i.ItemName, itemName, StringComparison.OrdinalIgnoreCase));
        }
    }

    public bool SelectItem(string? itemName)
    {
        lock (_projectionStateLock)
        {
            if (string.IsNullOrWhiteSpace(itemName))
            {
                SelectedItemName = null;
                return true;
            }

            if (!_catalogItems.TryGetValue(itemName, out var item))
            {
                return false;
            }

            SelectedItemName = item.ItemName;
            return true;
        }
    }

    public void SetWarningBanner(string message)
    {
        SetInfrastructureWarning(message, "App Catalog UI warning");
    }

    public void SetActionStartInfrastructureWarning(
        AppCatalog.Action action,
        string itemName,
        Exception exception
    )
    {
        SetInfrastructureWarning(
            "Gorilla couldn't start that action. Refresh and try again.",
            $"Unexpected {action} action-start failure",
            exception,
            itemName: itemName,
            expectedAction: action.ToString()
        );
    }

    public void ClearInfrastructureWarning()
    {
        InfrastructureWarning = InfrastructureWarningPresentation.None;
    }

    private void SetInfrastructureWarning(
        string message,
        string context,
        Exception? exception = null,
        string? operationId = null,
        string? itemName = null,
        string? expectedAction = null,
        string? additionalTechnicalDetails = null
    )
    {
        InfrastructureWarning = InfrastructureWarningPresentation.Create(
            message,
            context,
            exception,
            operationId,
            itemName,
            expectedAction,
            additionalTechnicalDetails
        );
    }

    private async Task TrackAndRefreshAsync(
        string itemName,
        string displayName,
        string operationId,
        AppCatalog.Action expectedAction,
        string streamFailureMessage,
        CancellationToken cancellationToken,
        UiOptionalInstallItem? initiatingItem = null
    )
    {
        // Initiated and recovered work share ownership of the status stream.
        if (!_recoveryTracking.TryAdd(operationId, 0))
        {
            return;
        }
        try
        {
            await TrackAndRefreshCoreAsync(itemName, displayName, operationId, expectedAction,
                streamFailureMessage, initiatingItem, cancellationToken);
        }
        finally
        {
            _recoveryTracking.TryRemove(operationId, out _);
        }
    }

    private async Task TrackAndRefreshCoreAsync(
        string itemName,
        string displayName,
        string operationId,
        AppCatalog.Action expectedAction,
        string streamFailureMessage,
        UiOptionalInstallItem? initiatingItem,
        CancellationToken cancellationToken
    )
    {
        while (true)
        {
            var completedObserved = false;
            try
            {
                await _operationTracker.TrackAsync(
                    operationId,
                    update =>
                    {
                        ValidateOperationIdentity(itemName, expectedAction, update);
                        ClearOperationStatusInfrastructureWarning(operationId, itemName, expectedAction);
                        ProjectOperation(update, initiatingItem);
                        completedObserved |= update.State == OperationState.Completed;
                    },
                    cancellationToken
                );
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
                throw;
            }
            catch (InvalidOperationException ex)
            {
                // A malformed or mismatched service event is a protocol/status error,
                // not evidence that the service restarted or forgot the operation.
                SetInfrastructureWarning(
                    streamFailureMessage,
                    "Malformed or mismatched operation-status event",
                    ex,
                    operationId,
                    itemName,
                    expectedAction.ToString()
                );
                return;
            }
            catch (Exception ex)
            {
                var continueTracking = await ReconcileTrackingLossAsync(
                    operationId,
                    itemName,
                    displayName,
                    expectedAction,
                    streamFailureMessage,
                    ex,
                    cancellationToken,
                    initiatingItem
                );
                if (continueTracking)
                {
                    await Task.Delay(RecoveryRetryDelay, cancellationToken);
                    continue;
                }
                return;
            }

            if (!completedObserved)
            {
                return;
            }

            await RefreshCatalogAfterOperationAsync(cancellationToken);
            return;
        }
    }

    private void StartRecoveredTracking(OperationStatusEvent operation, CancellationToken cancellationToken)
    {
        _ = TrackRecoveredOperationAsync(operation, cancellationToken);
    }

    private async Task TrackRecoveredOperationAsync(OperationStatusEvent operation, CancellationToken cancellationToken)
    {
        try
        {
            await TrackAndRefreshAsync(
                operation.ItemName,
                FindItem(operation.ItemName)?.DisplayName ?? operation.ItemName,
                operation.OperationId,
                operation.Action,
                streamFailureMessage: "Recovered operation is still known, but Gorilla can't currently confirm its status.",
                cancellationToken
            );
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
        }
        catch (Exception ex)
        {
            SetInfrastructureWarning(
                "Recovered operation status is temporarily unavailable.",
                "Recovered-operation tracking failure",
                ex,
                operation.OperationId,
                operation.ItemName,
                operation.Action.ToString()
            );
        }
    }

    private async Task<bool> ReconcileTrackingLossAsync(
        string operationId,
        string itemName,
        string displayName,
        AppCatalog.Action expectedAction,
        string uncertaintyMessage,
        Exception trackingException,
        CancellationToken cancellationToken,
        UiOptionalInstallItem? fallbackItem = null
    )
    {
        try
        {
            await _operationTracker.RefreshKnownOperationsAsync(cancellationToken);
            IsActivityLoaded = true;
            RebuildActivityProjection();
            if (_operationTracker.TryGetLatest(operationId, out var latest) && latest is not null)
            {
                ValidateOperationIdentity(itemName, expectedAction, latest);
                ClearOperationStatusInfrastructureWarning(operationId, itemName, expectedAction);
                ProjectOperation(latest, fallbackItem);
                if (latest.State == OperationState.Completed)
                {
                    await RefreshCatalogAfterOperationAsync(cancellationToken);
                    return false;
                }

                SetInfrastructureWarning(
                    uncertaintyMessage,
                    "Operation status stream lost; operation remains known and active",
                    trackingException,
                    operationId,
                    itemName,
                    expectedAction.ToString()
                );
                return true;
            }

            SetInfrastructureWarning(
                $"Operation tracking for {displayName} is no longer available. Gorilla refreshed current installation state without assuming the previous operation succeeded or failed.",
                "Operation disappeared during tracking-loss reconciliation; the service may have restarted",
                trackingException,
                operationId,
                itemName,
                expectedAction.ToString()
            );
            await RefreshCatalogAfterOperationAsync(cancellationToken, preserveExistingWarning: true);
            return false;
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch (Exception ex)
        {
            // The outcome is unknown, not a failed install/remove. Do not leave
            // the card busy indefinitely when both status channels are unavailable.
            _operationTracker.ForgetOperation(operationId);
            var item = FindItem(itemName) ?? fallbackItem;
            if (item is not null)
            {
                lock (_projectionStateLock)
                {
                    ReprojectOperation(item);
                }
            }
            SetInfrastructureWarning(
                "Operation status is unavailable. Refresh to check the current installation state; the result of the previous action is unknown.",
                "Operation tracking-loss reconciliation failed",
                ex,
                operationId,
                itemName,
                expectedAction.ToString(),
                additionalTechnicalDetails: $"Original tracking exception type: {trackingException.GetType().FullName}\nOriginal tracking exception message: {trackingException.Message}"
            );
            await RefreshCatalogAfterOperationAsync(cancellationToken, preserveExistingWarning: true);
            return false;
        }
    }

    private async Task RefreshCatalogAfterOperationAsync(
        CancellationToken cancellationToken,
        bool preserveExistingWarning = false
    )
    {
        try
        {
            await _cacheCoordinator.ReadLatestAsync(
                (items, _) =>
                {
                    ApplyItems(items);
                    return Task.CompletedTask;
                },
                cancellationToken
            );
        }
        catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
        {
            throw;
        }
        catch
        {
            // Ordinary catalog-refresh failures are fully represented by
            // CatalogDataState. InfrastructureWarning is reserved for independent
            // operation-tracking uncertainty and must not duplicate refresh errors.
            _ = preserveExistingWarning;
        }
    }

    private void OperationTracker_OperationsChanged(object? sender, EventArgs e)
    {
        RebuildActivityProjection();
    }

    private void ProjectOperation(OperationStatusEvent update, UiOptionalInstallItem? fallbackItem = null)
    {
        lock (_projectionStateLock)
        {
            RebuildActivityProjection();
            var item = FindItem(update.ItemName);
            if (item is null && fallbackItem is not null &&
                string.Equals(fallbackItem.ItemName, update.ItemName, StringComparison.OrdinalIgnoreCase))
            {
                item = fallbackItem;
            }
            if (item is null)
            {
                return;
            }

            if (update.State == OperationState.Completed)
            {
                item.PreferOperationStatus();
            }

            // OperationTracker owns the structured per-item terminal result. The card
            // presentation consumes LatestOperation directly; shell warnings are reserved
            // for service/catalog/status infrastructure problems. Passing the received
            // action lets projection hand client-owned initiation to real service state
            // only after a validated operation event actually exists.
            ReprojectOperation(item, update.Action);
        }
    }

    private static void ValidateOperationIdentity(
        string itemName,
        AppCatalog.Action expectedAction,
        OperationStatusEvent update
    )
    {
        if (!string.Equals(update.ItemName, itemName, StringComparison.OrdinalIgnoreCase))
        {
            throw new InvalidOperationException(
                $"Operation status identity mismatch. Expected item '{itemName}', got '{update.ItemName}'."
            );
        }

        if (update.Action != expectedAction)
        {
            throw new InvalidOperationException(
                $"Operation status action mismatch. Expected '{expectedAction}', got '{update.Action}'."
            );
        }
    }

    private void ApplyItems(IReadOnlyList<OptionalInstallItem> source)
    {
        lock (_projectionStateLock)
        {
            var incoming = source.ToDictionary(item => item.ItemName, StringComparer.OrdinalIgnoreCase);

            foreach (var itemName in _catalogItems.Keys.Where(itemName => !incoming.ContainsKey(itemName)).ToArray())
            {
                _catalogItems.Remove(itemName);
            }

            foreach (var snapshot in incoming.Values)
            {
                if (!_catalogItems.TryGetValue(snapshot.ItemName, out var item))
                {
                    item = new UiOptionalInstallItem { ItemName = snapshot.ItemName };
                    _catalogItems.Add(snapshot.ItemName, item);
                }

                ApplyCatalogSnapshot(item, snapshot);
                ReprojectOperation(item);
                item.PreferObservedStatus();
            }

            if (SelectedItemName is not null && !_catalogItems.ContainsKey(SelectedItemName))
            {
                SelectedItemName = null;
            }
            else
            {
                OnPropertyChanged(nameof(SelectedItem));
            }

            RebuildVisibleItems();
            // Catalog arrival/removal may change Activity display name, navigation, and
            // recovery eligibility. RebuildActivityProjection owns all current recovery truth.
            RebuildActivityProjection();
        }
    }

    private static void ApplyCatalogSnapshot(UiOptionalInstallItem item, OptionalInstallItem snapshot)
    {
        item.DisplayName = snapshot.DisplayName;
        item.Description = snapshot.Description;
        item.ApplyIconPath(snapshot.IconPath);
        item.TargetVersion = snapshot.TargetVersion ??
            (string.IsNullOrEmpty(snapshot.Version) ? null : snapshot.Version);
        item.Observation = snapshot.Observation ?? LegacyObservation(snapshot);
        item.Policy = snapshot.Policy;
        item.InstallDecision = snapshot.Actions?.Install ?? new AppCatalog.ActionDecision(false, "Refresh required before installing.");
        item.RemoveDecision = snapshot.Actions?.Remove ?? new AppCatalog.ActionDecision(false, "Refresh required before removing.");
    }

    private static AppCatalog.Observation LegacyObservation(OptionalInstallItem item)
    {
        var state = item.Status switch
        {
            OptionalInstallStatus.Installed => AppCatalog.ObservedState.Installed,
            OptionalInstallStatus.UpdateAvailable => AppCatalog.ObservedState.UpdateAvailable,
            OptionalInstallStatus.NotInstalled => AppCatalog.ObservedState.Absent,
            _ => AppCatalog.ObservedState.Unknown,
        };
        return new AppCatalog.Observation(
            state,
            InstalledVersion: null,
            CheckedAtUtc: item.StatusUpdatedAtUtc,
            DetailCode: string.Empty,
            InstallRequirement: AppCatalog.RequirementState.Unknown
        );
    }

    private void ReprojectOperation(UiOptionalInstallItem item, AppCatalog.Action? receivedAction = null)
    {
        var active = _operationTracker.GetActiveForItem(item.ItemName);
        var latest = _operationTracker.GetLatestTerminalForItem(item.ItemName);

        // Project real service state first. If this is the first received event for
        // the initiated action, clearing InitiatingAction afterwards cannot expose an
        // intermediate idle presentation.
        item.ActiveOperation = active is null ? null : ToPresentation(active);
        item.LatestOperation = latest is null ? null : ToPresentation(latest);
        if (receivedAction is not null && item.InitiatingAction == receivedAction)
        {
            item.InitiatingAction = null;
        }
        item.IsBusy = active is not null || item.InitiatingAction is not null;
    }

    private static UiOperationPresentation ToPresentation(OperationStatusEvent operation) => new(
        operation.OperationId,
        operation.Action,
        operation.State,
        operation.ProgressPercent,
        operation.Result,
        operation.Message,
        operation.TimestampUtc
    );

    private void RebuildActivityProjection()
    {
        lock (_projectionStateLock)
        {
            var retained = _operationTracker.GetRetainedOperations();
            var retainedIds = retained.Select(operation => operation.OperationId).ToHashSet(StringComparer.Ordinal);

            foreach (var operationId in _activityItems.Keys.Where(id => !retainedIds.Contains(id)).ToArray())
            {
                _activityItems.Remove(operationId);
            }

            foreach (var operation in retained)
            {
                if (!_activityItems.TryGetValue(operation.OperationId, out var presentation))
                {
                    presentation = new ActivityOperationPresentation(operation.OperationId);
                    _activityItems.Add(operation.OperationId, presentation);
                }

                // Activity authority must use the same canonical catalog as Retry dispatch.
                // Presentation-only Items fallbacks may preserve legacy display behavior in
                // other entry points, but they must never authorize Retry or navigation.
                var item = FindCanonicalItem(operation.ItemName);
                presentation.Apply(
                    operation,
                    item?.DisplayName ?? operation.ItemName,
                    canNavigate: item is not null
                );

                var active = _operationTracker.GetActiveForItem(operation.ItemName);
                var conflictingCurrentActivity = item?.InitiatingAction is not null ||
                    (active is not null && !string.Equals(active.OperationId, operation.OperationId, StringComparison.Ordinal));
                presentation.ApplyRecovery(OperationRecoveryPresentationMapper.Map(
                    operation,
                    item,
                    conflictingCurrentActivity
                ));
            }

            var desired = retained
                .OrderBy(operation => operation.State == OperationState.Completed ? 1 : 0)
                .ThenByDescending(operation => operation.TimestampUtc)
                .ThenByDescending(operation => operation.OperationId, StringComparer.Ordinal)
                .Select(operation => _activityItems[operation.OperationId])
                .ToArray();

            foreach (var existing in ActivityItems.Where(item => !desired.Contains(item)).ToArray())
            {
                ActivityItems.Remove(existing);
            }

            for (var index = 0; index < desired.Length; index++)
            {
                if (index < ActivityItems.Count && ReferenceEquals(ActivityItems[index], desired[index]))
                {
                    continue;
                }

                var existingIndex = ActivityItems.IndexOf(desired[index]);
                if (existingIndex >= 0)
                {
                    ActivityItems.Move(existingIndex, index);
                }
                else
                {
                    ActivityItems.Insert(index, desired[index]);
                }
            }
        }
    }

    private void RebuildVisibleItems()
    {
        lock (_projectionStateLock)
        {
            var query = SearchQuery.Trim();
            var desired = _catalogItems.Values
                .Where(item => MatchesSearch(item, query))
                .OrderBy(item => item.DisplayName, StringComparer.OrdinalIgnoreCase)
                .ThenBy(item => item.ItemName, StringComparer.OrdinalIgnoreCase)
                .ThenBy(item => item.ItemName, StringComparer.Ordinal)
                .ToArray();

            foreach (var existing in Items.Where(item => !desired.Contains(item)).ToArray())
            {
                Items.Remove(existing);
            }

            for (var index = 0; index < desired.Length; index++)
            {
                if (index < Items.Count && ReferenceEquals(Items[index], desired[index]))
                {
                    continue;
                }

                var existingIndex = Items.IndexOf(desired[index]);
                if (existingIndex >= 0)
                {
                    Items.Move(existingIndex, index);
                }
                else
                {
                    Items.Insert(index, desired[index]);
                }
            }
        }
    }

    private static bool MatchesSearch(UiOptionalInstallItem item, string query)
    {
        if (string.IsNullOrWhiteSpace(query))
        {
            return true;
        }

        return item.DisplayName.Contains(query, StringComparison.OrdinalIgnoreCase)
            || item.ItemName.Contains(query, StringComparison.OrdinalIgnoreCase)
            || (!string.IsNullOrEmpty(item.Description) && item.Description.Contains(query, StringComparison.OrdinalIgnoreCase));
    }

    private void OnPropertyChanged([CallerMemberName] string? propertyName = null)
    {
        PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(propertyName));
    }
}
