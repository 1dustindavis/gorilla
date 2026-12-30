using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Threading.Tasks;
using Gorilla.UI.App.Services;
using Gorilla.UI.App.Views;
using Gorilla.UI.Core.Models;
using Gorilla.UI.Core.ViewModels;
using Microsoft.UI.Windowing;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Navigation;
using Microsoft.Win32;
using Windows.ApplicationModel;
using Windows.UI.ViewManagement;

namespace Gorilla.UI.App
{
    public sealed partial class MainWindow : Window
    {
        private const string DefaultWindowTitle = "App Catalog";

        private enum ShellHeaderMode
        {
            None,
            Home,
            Details,
            Activity,
        }

        private readonly UISettings _settings = new();
        private readonly AppCatalogSession _session;
        private readonly HomeViewModel _viewModel;

        public MainWindow()
        {
            InitializeComponent();
            Title = ResolveWindowTitle();
            _session = App.CurrentSession;
            _viewModel = _session.ViewModel;
            _viewModel.PropertyChanged += ViewModel_PropertyChanged;
            RootFrame.Navigated += RootFrame_Navigated;
            Activated += MainWindow_Activated;
            Closed += MainWindow_Closed;
            UpdateShellStatus();
            UpdateInfrastructureWarningPresentation();
            RootFrame.Navigate(typeof(HomePage));
        }

        private void Shell_Loaded(object sender, RoutedEventArgs e)
        {
            Shell.Loaded -= Shell_Loaded;
            Shell.XamlRoot.Changed += Root_Changed;
            _settings.TextScaleFactorChanged += TextScaleChanged;
            UpdateWindowLayout();
        }

        private void Root_Changed(XamlRoot sender, XamlRootChangedEventArgs args)
            => UpdateWindowLayout();

        private void TextScaleChanged(UISettings sender, object args)
            => DispatcherQueue.TryEnqueue(UpdateWindowLayout);

        private void UpdateWindowLayout()
        {
            if (!Shell.IsLoaded || AppWindow.Presenter is not OverlappedPresenter presenter)
            {
                return;
            }

            var root = Shell.XamlRoot;
            var scale = _settings.TextScaleFactor;
            // Allow one full card plus page insets, or Activity and Refresh with a busy ring.
            const double insets = 40;
            const double refreshGroup = 18 + 8 + 32;
            var navigation = refreshGroup + 24 + 100 * scale;
            var clientWidth = insets + Math.Max(HomePage.MinimumSlotWidth(scale), navigation);
            var chrome = Math.Max(0, AppWindow.Size.Width - AppWindow.ClientSize.Width);
            var minimum = (int)Math.Ceiling(clientWidth * root.RasterizationScale) + chrome;
            if (presenter.PreferredMinimumWidth != minimum)
            {
                presenter.PreferredMinimumWidth = minimum;
            }

            // Give the heading and navigation priority over the timestamp.
            var compact = root.Size.Width < insets + navigation + 260 * scale + CatalogFreshnessStatus.MaxWidth + 8;
            if (compact != (Grid.GetRow(CatalogFreshnessStatus) == 1))
            {
                Grid.SetRow(CatalogFreshnessStatus, compact ? 1 : 0);
                Grid.SetColumn(CatalogFreshnessStatus, compact ? 0 : 1);
                Grid.SetColumnSpan(CatalogFreshnessStatus, compact ? 3 : 1);
            }
        }

        private static string ResolveWindowTitle()
        {
            try
            {
                var displayName = Package.Current.DisplayName;
                return string.IsNullOrWhiteSpace(displayName) ? DefaultWindowTitle : displayName;
            }
            catch (InvalidOperationException)
            {
                // Source-built/unpackaged development runs do not have package identity.
                return DefaultWindowTitle;
            }
        }

        private async void RefreshButton_Click(object sender, RoutedEventArgs e)
        {
            try
            {
                await _viewModel.RefreshCatalogAsync(_session.LifetimeToken);
            }
            catch (OperationCanceledException) when (_session.LifetimeToken.IsCancellationRequested)
            {
                return;
            }
            catch
            {
                // CatalogDataState owns the user-facing failure state and retains
                // the underlying exception for the troubleshooting disclosure.
            }

            if (!_viewModel.IsActivityLoaded)
            {
                try
                {
                    await _viewModel.RetryActivityLoadAsync(_session.LifetimeToken);
                }
                catch (OperationCanceledException) when (_session.LifetimeToken.IsCancellationRequested)
                {
                }
            }
        }

        private void ActivityNavigationButton_Click(object sender, RoutedEventArgs e)
        {
            RootFrame.Navigate(typeof(ActivityPage));
        }

        private void DetailsBackButton_Click(object sender, RoutedEventArgs e)
        {
            NavigateBackOrCatalog();
        }

        private void ActivityBackButton_Click(object sender, RoutedEventArgs e)
        {
            NavigateBackOrCatalog();
        }

        private void NavigateBackOrCatalog()
        {
            if (RootFrame.CanGoBack)
            {
                RootFrame.GoBack();
            }
            else
            {
                NavigationFocusState.RequestCatalogFallback();
                RootFrame.Navigate(typeof(HomePage));
            }
        }

        private void RootFrame_Navigated(object sender, NavigationEventArgs e)
        {
            var mode = e.SourcePageType == typeof(HomePage)
                ? ShellHeaderMode.Home
                : e.SourcePageType == typeof(AppDetailsPage)
                    ? ShellHeaderMode.Details
                    : e.SourcePageType == typeof(ActivityPage)
                        ? ShellHeaderMode.Activity
                        : ShellHeaderMode.None;

            SetShellHeaderMode(mode);

            if (mode == ShellHeaderMode.Details)
            {
                DispatcherQueue.TryEnqueue(() => DetailsBackButton.Focus(FocusState.Programmatic));
            }
            else if (mode == ShellHeaderMode.Activity)
            {
                DispatcherQueue.TryEnqueue(() => ActivityBackButton.Focus(FocusState.Programmatic));
            }
        }

        private void SetShellHeaderMode(ShellHeaderMode mode)
        {
            HomeHeaderContext.Visibility = mode == ShellHeaderMode.Home
                ? Visibility.Visible
                : Visibility.Collapsed;
            DetailsHeaderContext.Visibility = mode == ShellHeaderMode.Details
                ? Visibility.Visible
                : Visibility.Collapsed;
            ActivityHeaderContext.Visibility = mode == ShellHeaderMode.Activity
                ? Visibility.Visible
                : Visibility.Collapsed;
        }

        private void ViewModel_PropertyChanged(object? sender, PropertyChangedEventArgs e)
        {
            if (e.PropertyName == nameof(HomeViewModel.CatalogState))
            {
                UpdateShellStatus();
            }
            else if (e.PropertyName == nameof(HomeViewModel.InfrastructureWarning))
            {
                UpdateInfrastructureWarningPresentation();
            }
        }

        private void MainWindow_Activated(object sender, WindowActivatedEventArgs args)
        {
            if (args.WindowActivationState != WindowActivationState.Deactivated)
            {
                UpdateShellStatus();
            }
        }

        private static bool IsRestartRequired()
        {
            try
            {
                // Gorilla's volatile marker belongs to this boot, independent of cached catalog data.
                using var machine = RegistryKey.OpenBaseKey(RegistryHive.LocalMachine, RegistryView.Registry64);
                using var marker = machine.OpenSubKey(@"SOFTWARE\Gorilla\RestartRequired");
                return marker is not null;
            }
            catch (Exception ex) when (ex is UnauthorizedAccessException or System.Security.SecurityException or System.IO.IOException)
            {
                // An unreadable marker must not prevent the catalog from opening.
                return false;
            }
        }

        private async void RestartButton_Click(object sender, RoutedEventArgs e)
        {
            var cancellationToken = _session.LifetimeToken;
            RestartButton.IsEnabled = false;
            try
            {
                var prompt = new ContentDialog
                {
                    XamlRoot = RootFrame.XamlRoot,
                    Title = "Restart this PC?",
                    Content = "Save your work before restarting. Windows will close your apps and restart to finish applying software changes.",
                    PrimaryButtonText = "Restart now",
                    CloseButtonText = "Cancel",
                    DefaultButton = ContentDialogButton.Close,
                };
                if (await prompt.ShowAsync() != ContentDialogResult.Primary || !IsRestartRequired())
                {
                    return;
                }

                if (!await _viewModel.TryRestartAsync(RequestWindowsRestartAsync, cancellationToken))
                {
                    await new ContentDialog
                    {
                        XamlRoot = RootFrame.XamlRoot,
                        Title = "Gorilla is busy",
                        Content = "Wait for Gorilla to finish, then try restarting again.",
                        CloseButtonText = "OK",
                    }.ShowAsync();
                }
            }
            catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested)
            {
            }
            catch (Exception ex)
            {
                _viewModel.ReportInfrastructureWarning(
                    "App Catalog couldn't restart this PC. Please try again.",
                    "App Catalog restart request", ex);
            }
            finally
            {
                RestartButton.IsEnabled = true;
            }
        }

        private static async Task RequestWindowsRestartAsync()
        {
            // Run as the current user. A nonzero timeout would imply forced app closure.
            using var restart = Process.Start(new ProcessStartInfo(
                Path.Combine(Environment.SystemDirectory, "shutdown.exe"), "/r /t 0 /d p:4:2")
            {
                UseShellExecute = false,
                CreateNoWindow = true,
            });
            if (restart is null)
            {
                throw new InvalidOperationException("Windows did not start shutdown.exe.");
            }
            await restart.WaitForExitAsync();
            if (restart.ExitCode != 0)
            {
                throw new InvalidOperationException($"shutdown.exe exited with code {restart.ExitCode}.");
            }
        }

        private void PageArea_SizeChanged(object sender, SizeChangedEventArgs e)
        {
            // Expanded diagnostics should scroll instead of displacing the entire page.
            WarningArea.MaxHeight = e.NewSize.Height / 2;
        }

        private void UpdateShellStatus()
        {
            RestartRequiredBanner.Visibility = IsRestartRequired() ? Visibility.Visible : Visibility.Collapsed;

            var state = _viewModel.CatalogState;
            var now = DateTimeOffset.Now;
            var culture = CultureInfo.CurrentCulture;

            RefreshButton.IsEnabled = !state.IsRefreshing;
            CatalogRefreshProgress.IsActive = state.IsRefreshing;
            CatalogRefreshProgress.Visibility = state.IsRefreshing
                ? Visibility.Visible
                : Visibility.Collapsed;

            CatalogFreshnessStatus.Text = CatalogFreshnessPresentation.BuildStatusText(state, now, culture);
            ToolTipService.SetToolTip(
                CatalogFreshnessStatus,
                CatalogFreshnessPresentation.BuildToolTip(state, culture));

            var warning = CatalogFreshnessPresentation.BuildDegradedWarning(state, now, culture);
            CatalogDegradedText.Text = warning;
            CatalogDegradedBanner.Visibility = string.IsNullOrWhiteSpace(warning)
                ? Visibility.Collapsed
                : Visibility.Visible;

            var technicalDetails = CatalogTroubleshootingPresentation.BuildTechnicalDetails(state);
            CatalogTechnicalDetailsText.Text = technicalDetails;
            CatalogTechnicalDetails.Visibility = string.IsNullOrWhiteSpace(technicalDetails)
                ? Visibility.Collapsed
                : Visibility.Visible;
        }

        private void UpdateInfrastructureWarningPresentation()
        {
            var warning = _viewModel.InfrastructureWarning;
            InfrastructureWarningText.Text = warning.Message;
            InfrastructureWarningBanner.Visibility = string.IsNullOrWhiteSpace(warning.Message)
                ? Visibility.Collapsed
                : Visibility.Visible;

            InfrastructureTechnicalDetailsText.Text = warning.TechnicalDetails;
            InfrastructureTechnicalDetails.Visibility = warning.HasTechnicalDetails
                ? Visibility.Visible
                : Visibility.Collapsed;
        }

        private void MainWindow_Closed(object sender, WindowEventArgs args)
        {
            _viewModel.PropertyChanged -= ViewModel_PropertyChanged;
            RootFrame.Navigated -= RootFrame_Navigated;
            Activated -= MainWindow_Activated;
            _settings.TextScaleFactorChanged -= TextScaleChanged;
            if (Shell.XamlRoot is { } root)
            {
                root.Changed -= Root_Changed;
            }
            Closed -= MainWindow_Closed;
        }
    }
}
