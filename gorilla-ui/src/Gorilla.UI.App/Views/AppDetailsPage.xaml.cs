using System;
using System.ComponentModel;
using System.Threading.Tasks;
using Gorilla.UI.App.Services;
using Gorilla.UI.Client;
using Gorilla.UI.Core.Models;
using Gorilla.UI.Core.ViewModels;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Navigation;
using AppCatalog = Gorilla.UI.Client.AppCatalog;

namespace Gorilla.UI.App.Views;

public sealed partial class AppDetailsPage : Page
{
    private readonly AppCatalogSession _session;
    private readonly HomeViewModel _viewModel;
    private string? _itemName;

    public AppDetailsPage()
    {
        this.InitializeComponent();
        _session = App.CurrentSession;
        _viewModel = _session.ViewModel;
    }

    private void DetailsArea_SizeChanged(object sender, SizeChangedEventArgs e)
    {
        // Reserve 48 DIP of padding, the 128 DIP icon, its 32 DIP gap and
        // enough room for two actions with enlarged text.
        var compact = e.NewSize.Width < 48 + 128 + 32 + 440;
        HeaderIcon.Visibility = compact ? Visibility.Collapsed : Visibility.Visible;
        Identity.Margin = new Thickness(compact ? 0 : 32, 0, 0, 0);
        Actions.Orientation = compact ? Orientation.Vertical : Orientation.Horizontal;
        PositionVersion(AvailableVersion, compact);
        PositionVersion(InstalledVersion, compact);
    }

    private static void PositionVersion(TextBlock value, bool compact)
    {
        Grid.SetRow(value, compact ? 1 : 0);
        Grid.SetColumn(value, compact ? 0 : 1);
        Grid.SetColumnSpan(value, compact ? 2 : 1);
    }

    protected override async void OnNavigatedTo(NavigationEventArgs e)
    {
        base.OnNavigatedTo(e);
        _itemName = e.Parameter as string;
        _viewModel.PropertyChanged += ViewModel_PropertyChanged;

        await RunSafelyAsync(_session.EnsureInitializedAsync);
        if (!string.IsNullOrWhiteSpace(_itemName))
        {
            _viewModel.SelectItem(_itemName);
        }
        ResolveCanonicalItem();
    }

    protected override void OnNavigatedFrom(NavigationEventArgs e)
    {
        _viewModel.PropertyChanged -= ViewModel_PropertyChanged;
        base.OnNavigatedFrom(e);
    }

    private void ViewModel_PropertyChanged(object? sender, PropertyChangedEventArgs e)
    {
        if (e.PropertyName == nameof(HomeViewModel.SelectedItem) ||
            e.PropertyName == nameof(HomeViewModel.SelectedItemName))
        {
            ResolveCanonicalItem();
        }
    }

    private void ResolveCanonicalItem()
    {
        var selected = _viewModel.SelectedItem;
        var item = !string.IsNullOrWhiteSpace(_itemName) &&
            selected is not null &&
            string.Equals(selected.ItemName, _itemName, StringComparison.OrdinalIgnoreCase)
                ? selected
                : null;

        DataContext = item;
        DetailsContent.Visibility = item is null ? Visibility.Collapsed : Visibility.Visible;
        UnavailableContent.Visibility = item is null ? Visibility.Visible : Visibility.Collapsed;
    }

    private async void RetryButton_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not Button button || DataContext is not UiOptionalInstallItem item)
        {
            return;
        }

        var presentation = item.DetailsPresentation;
        if (!presentation.CanRetryLatest || string.IsNullOrWhiteSpace(presentation.LatestOperationId))
        {
            return;
        }

        button.IsEnabled = false;
        try
        {
            await _viewModel.RetryAsync(presentation.LatestOperationId, _session.LifetimeToken);
        }
        catch (OperationCanceledException) when (_session.LifetimeToken.IsCancellationRequested)
        {
        }
        catch
        {
            item.TransientFeedback = "Retry could not be started. Refresh and try again.";
        }
        finally
        {
            button.IsEnabled = item.DetailsPresentation.CanRetryLatest;
        }
    }

    private async void ActionButton_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not Button button || DataContext is not UiOptionalInstallItem item)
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
            "DetailsPrimaryAction",
            StringComparison.Ordinal
        );
        var presentation = item.DetailsPresentation;
        var currentAction = isPrimary ? presentation.PrimaryAction : presentation.SecondaryAction;
        if (currentAction is null || !currentAction.Enabled || currentAction.Kind != action)
        {
            return;
        }

        switch (action.Value)
        {
            case CatalogCardActionKind.Install:
                await RunActionSafelyAsync(() => _viewModel.InstallAsync(item, _session.LifetimeToken), item, AppCatalog.Action.Install);
                break;
            case CatalogCardActionKind.Remove:
                await RunActionSafelyAsync(() => _viewModel.RemoveAsync(item, _session.LifetimeToken), item, AppCatalog.Action.Remove);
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
            // Application shutdown cancels UI tracking only; the service owns the operation.
        }
        catch (Exception ex)
        {
            _viewModel.ReportInfrastructureWarning(
                "App details are temporarily unavailable. Refresh and try again.",
                "Unexpected App Details initialization failure",
                ex,
                itemName: _itemName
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
            _viewModel.ClearActionStartInfrastructureWarning(expectedAction, item.ItemName);
        }
        catch (OperationCanceledException) when (_session.LifetimeToken.IsCancellationRequested)
        {
        }
        catch (ServiceErrorException ex) when (_viewModel.TryPresentActionAdmissionFailure(item, ex))
        {
            // Known service-owned admission/policy rejection remains app-specific.
        }
        catch (Exception ex)
        {
            _viewModel.SetActionStartInfrastructureWarning(expectedAction, item.ItemName, ex);
        }
    }
}
