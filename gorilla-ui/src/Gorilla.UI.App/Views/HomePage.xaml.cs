using System;
using System.Collections.Specialized;
using System.ComponentModel;
using System.Linq;
using System.Threading.Tasks;
using Gorilla.UI.App.Services;
using Gorilla.UI.Client;
using Gorilla.UI.Core.Models;
using Gorilla.UI.Core.ViewModels;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Windows.UI.ViewManagement;
using AppCatalog = Gorilla.UI.Client.AppCatalog;

namespace Gorilla.UI.App.Views;

public sealed partial class HomePage : Page
{
    private readonly AppCatalogSession _session;
    private readonly UISettings _uiSettings = new();
    private bool _isObservingPageState;

    public HomeViewModel ViewModel { get; }

    public HomePage()
    {
        this.InitializeComponent();
        _session = App.CurrentSession;
        ViewModel = _session.ViewModel;
        DataContext = ViewModel;
        Loaded += HomePage_Loaded;
        Unloaded += HomePage_Unloaded;
        UpdateEmptyStates();
    }

    private async void HomePage_Loaded(object sender, RoutedEventArgs e)
    {
        StartObservingPageState();
        await RunSafelyAsync(_session.EnsureInitializedAsync);
        if (!IsLoaded)
        {
            return;
        }

        UpdateEmptyStates();
        UpdateCardLayout(CatalogItems.ActualWidth);
        await RestoreNavigationFocusAsync();
    }

    private void HomePage_Unloaded(object sender, RoutedEventArgs e)
    {
        StopObservingPageState();
    }

    private void StartObservingPageState()
    {
        if (_isObservingPageState)
        {
            return;
        }

        _uiSettings.TextScaleFactorChanged += TextScaleFactorChanged;
        ViewModel.PropertyChanged += ViewModel_PropertyChanged;
        ViewModel.Items.CollectionChanged += Items_CollectionChanged;
        _isObservingPageState = true;
    }

    private void StopObservingPageState()
    {
        if (!_isObservingPageState)
        {
            return;
        }

        _uiSettings.TextScaleFactorChanged -= TextScaleFactorChanged;
        ViewModel.PropertyChanged -= ViewModel_PropertyChanged;
        ViewModel.Items.CollectionChanged -= Items_CollectionChanged;
        _isObservingPageState = false;
    }

    private void ViewModel_PropertyChanged(object? sender, PropertyChangedEventArgs e)
    {
        if (e.PropertyName == nameof(HomeViewModel.SearchQuery) ||
            e.PropertyName == nameof(HomeViewModel.CatalogState))
        {
            UpdateEmptyStates();
        }
    }

    private void Items_CollectionChanged(object? sender, NotifyCollectionChangedEventArgs e)
    {
        UpdateEmptyStates();
    }

    private void UpdateEmptyStates()
    {
        var state = ViewModel.CatalogState;
        var initialLoading = state.IsInitialLoading && !state.HasUsableData;
        var loadFailed = state.HasLoadFailure;
        var successfulEmpty = state.IsSuccessfulEmpty;
        var query = ViewModel.SearchQuery.Trim();
        var noVisibleItems = ViewModel.Items.Count == 0;
        var hasSearch = !string.IsNullOrWhiteSpace(query);

        InitialLoadingState.Visibility = initialLoading
            ? Visibility.Visible
            : Visibility.Collapsed;
        LoadFailedState.Visibility = loadFailed
            ? Visibility.Visible
            : Visibility.Collapsed;
        NoCachedDataText.Visibility = loadFailed && state.HasNoUsableCache
            ? Visibility.Visible
            : Visibility.Collapsed;

        SearchNoResults.Visibility = !initialLoading &&
            !loadFailed &&
            state.HasUsableData &&
            !successfulEmpty &&
            hasSearch &&
            noVisibleItems
                ? Visibility.Visible
                : Visibility.Collapsed;
        SearchNoResults.Text = hasSearch ? $"No apps match \"{query}\"." : string.Empty;

        CatalogEmpty.Visibility = successfulEmpty
            ? Visibility.Visible
            : Visibility.Collapsed;

        CatalogItems.Visibility = state.HasUsableData && !successfulEmpty
            ? Visibility.Visible
            : Visibility.Collapsed;
    }

    private void CatalogItems_ContainerContentChanging(
        ListViewBase sender,
        ContainerContentChangingEventArgs args
    )
    {
        if (!ReferenceEquals(sender, CatalogItems))
        {
            return;
        }
        if (args.ItemContainer is null || args.Item is not UiOptionalInstallItem item)
        {
            return;
        }

        AutomationProperties.SetAutomationId(args.ItemContainer, item.ItemName);
        AutomationProperties.SetName(args.ItemContainer, item.DisplayName);
    }

    private void CatalogItems_ItemClick(object sender, ItemClickEventArgs e)
    {
        if (e.ClickedItem is not UiOptionalInstallItem item)
        {
            return;
        }

        OpenDetails(item);
    }

    private void OpenDetails(UiOptionalInstallItem item)
    {
        if (!ViewModel.SelectItem(item.ItemName))
        {
            return;
        }

        NavigationFocusState.RememberCatalogItem(item.ItemName);
        Frame.Navigate(typeof(AppDetailsPage), item.ItemName);
    }

    private void CatalogItems_SizeChanged(object sender, SizeChangedEventArgs e)
    {
        UpdateCardLayout(e.NewSize.Width);
    }

    private void TextScaleFactorChanged(UISettings sender, object args)
    {
        DispatcherQueue.TryEnqueue(() => UpdateCardLayout(CatalogItems.ActualWidth));
    }

    private const double FixedSlotWidth = 120; // 10 margin + 30 border/padding + 64 icon + 16 gap

    internal static double MinimumSlotWidth(double textScale) => FixedSlotWidth + 180 * textScale;

    private void UpdateCardLayout(double availableWidth)
    {
        if (availableWidth <= 0 || CatalogItems.ItemsPanelRoot is not ItemsWrapGrid panel)
        {
            return;
        }

        // ItemsWrapGrid needs a uniform slot, even when its first item has a short name.
        // Scale the text area independently of display DPI. Padding, icon and margins stay fixed.
        var scale = _uiSettings.TextScaleFactor;
        var minimumCardWidth = MinimumSlotWidth(scale);
        var maximumCardWidth = FixedSlotWidth + 220 * scale;
        panel.ItemHeight = Math.Ceiling(176 * scale) + 10; // include the bottom margin
        var columns = Math.Max(1, (int)Math.Floor(availableWidth / minimumCardWidth));
        panel.ItemWidth = Math.Max(1, Math.Min(maximumCardWidth, availableWidth / columns));
    }

    private async Task RestoreNavigationFocusAsync()
    {
        if (!IsLoaded)
        {
            return;
        }

        var requestedItemName = NavigationFocusState.ConsumeCatalogItem();
        var fallbackRequested = NavigationFocusState.ConsumeCatalogFallbackRequest();
        if (string.IsNullOrWhiteSpace(requestedItemName))
        {
            if (fallbackRequested)
            {
                SearchBox.Focus(FocusState.Programmatic);
            }
            return;
        }

        var item = ViewModel.Items.FirstOrDefault(candidate =>
            string.Equals(candidate.ItemName, requestedItemName, StringComparison.OrdinalIgnoreCase));
        if (item is null)
        {
            SearchBox.Focus(FocusState.Programmatic);
            return;
        }

        var container = await VirtualizedContainerRealizer.RealizeAsync(
            CatalogItems,
            item,
            TimeSpan.FromSeconds(2)
        );

        if (!IsLoaded)
        {
            return;
        }

        if (container is GridViewItem realized)
        {
            realized.Focus(FocusState.Programmatic);
        }
        else
        {
            SearchBox.Focus(FocusState.Programmatic);
        }
    }

    private void PreserveLogicalActionFocus(Button button, UiOptionalInstallItem item)
    {
        if (button.FocusState == FocusState.Unfocused)
        {
            return;
        }

        // Starting an operation disables/replaces the invoked action. Letting WinUI
        // choose the next focus target can jump to an unrelated shell control. Move
        // focus to the stable logical card before that transition instead. This is
        // action-specific focus continuity, not focus movement for ordinary state or
        // live-region updates.
        if (CatalogItems.ContainerFromItem(item) is GridViewItem container)
        {
            var focusState = button.FocusState == FocusState.Keyboard
                ? FocusState.Keyboard
                : FocusState.Programmatic;
            container.Focus(focusState);
        }
    }

    private async void ActionButton_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not Button button || button.DataContext is not UiOptionalInstallItem item)
        {
            return;
        }

        var action = button.Tag switch
        {
            CatalogCardActionKind kind => kind,
            string text when Enum.TryParse<CatalogCardActionKind>(text, out var parsed) => parsed,
            _ => (CatalogCardActionKind?)null,
        };
        if (action is null)
        {
            return;
        }

        var isPrimary = string.Equals(
            AutomationProperties.GetAutomationId(button),
            "PrimaryActionButton",
            StringComparison.Ordinal
        );
        var currentAction = isPrimary
            ? item.CardPresentation.PrimaryAction
            : item.CardPresentation.SecondaryAction;
        if (currentAction is null || !currentAction.Enabled || currentAction.Kind != action)
        {
            return;
        }

        // Long names can still share the same two visible lines. Show the full
        // identity before submitting an action when the card can't display it.
        if (CatalogItems.ContainerFromItem(item) is not GridViewItem container ||
            container.ContentTemplateRoot is not FrameworkElement root ||
            root.FindName("CardName") is not TextBlock { IsTextTrimmed: false })
        {
            OpenDetails(item);
            return;
        }

        PreserveLogicalActionFocus(button, item);

        switch (action.Value)
        {
            case CatalogCardActionKind.Install:
                await RunActionSafelyAsync(() => ViewModel.InstallAsync(item, _session.LifetimeToken), item, AppCatalog.Action.Install);
                break;
            case CatalogCardActionKind.Remove:
                await RunActionSafelyAsync(() => ViewModel.RemoveAsync(item, _session.LifetimeToken), item, AppCatalog.Action.Remove);
                break;
        }
    }

    private async Task RunSafelyAsync(Func<Task> action)
    {
        try
        {
            await action();
        }
        catch (OperationCanceledException) when (_session.LifetimeToken.IsCancellationRequested)
        {
            // Closing the UI cancels only its wait/tracking work. The service operation
            // remains service-owned and is not presented as canceled by navigation.
        }
        catch (Exception ex)
        {
            ViewModel.ReportInfrastructureWarning(
                "App Catalog is temporarily unavailable. Refresh and try again.",
                "Unexpected catalog-page initialization failure",
                ex
            );
        }
    }

    private async Task RunActionSafelyAsync(
        Func<Task> action,
        UiOptionalInstallItem item,
        AppCatalog.Action expectedAction
    )
    {
        try
        {
            await action();
            ViewModel.ClearActionStartInfrastructureWarning(expectedAction, item.ItemName);
        }
        catch (OperationCanceledException) when (_session.LifetimeToken.IsCancellationRequested)
        {
        }
        catch (ServiceErrorException ex) when (ViewModel.TryPresentActionAdmissionFailure(item, ex))
        {
            // Known service-owned admission/policy rejection remains app-specific.
        }
        catch (Exception ex)
        {
            ViewModel.SetActionStartInfrastructureWarning(expectedAction, item.ItemName, ex);
        }
    }
}
