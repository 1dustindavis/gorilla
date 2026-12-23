using FlaUI.Core.AutomationElements;
using FlaUI.Core.Definitions;
using FlaUI.Core.Exceptions;

namespace Gorilla.UI.App.WindowsUiTests;

internal sealed class AppDetailsPageDriver
{
    private readonly GorillaAppSession _session;

    public AppDetailsPageDriver(GorillaAppSession session)
    {
        _session = session;
    }

    public AutomationElement Root => WaitById("AppDetailsRoot");
    public AutomationElement DisplayName => WaitById("DetailsDisplayName");
    public AutomationElement Observation => WaitById("DetailsObservation");
    public Button BackButton => WaitNamedButton("DetailsBackButton");
    public Button PrimaryAction => WaitNamedButton("DetailsPrimaryAction");

    public string Name => SafeName(DisplayName);
    public string ObservationText => SafeName(Observation);
    public string Description => OptionalText("DetailsDescription");
    public string AvailableVersion => OptionalText("DetailsAvailableVersion");
    public string InstalledVersion => OptionalText("DetailsInstalledVersion");
    public string ActiveOperation => OptionalText("DetailsActiveOperation");
    public string ActiveOperationId => OptionalHelpText("DetailsActiveOperation");
    public string ActiveOperationAnnouncement => OptionalName("DetailsActiveOperationAnnouncement");
    public string LatestResult => OptionalText("DetailsLatestResult");
    public string LatestResultHeading => OptionalName("DetailsLatestResult");
    public Button SecondaryAction => WaitNamedButton("DetailsSecondaryAction");

    public void GoBack() => BackButton.Invoke();

    public void WaitForObservation(string expected, TimeSpan? timeout = null)
        => _session.WaitUntil(
            () => string.Equals(ObservationText.Trim(), expected, StringComparison.OrdinalIgnoreCase),
            timeout
        );

    public void WaitForActiveOperation(string expected, TimeSpan? timeout = null)
        => _session.WaitUntil(
            () => ActiveOperation.Contains(expected, StringComparison.OrdinalIgnoreCase),
            timeout
        );

    public string WaitForNewFailure(IReadOnlySet<string> existingOperationIds, string expected, TimeSpan timeout)
    {
        const string prefix = "DetailsFailureTitle-";
        return _session.WaitFor(() =>
        {
            var titleId = FindById("DetailsLatestResult")?.FindAllDescendants(cf => cf.ByControlType(ControlType.Text))
                .Select(SafeAutomationId)
                .FirstOrDefault(id => id.StartsWith(prefix, StringComparison.Ordinal));
            var operationId = titleId?[prefix.Length..];
            return !string.IsNullOrWhiteSpace(operationId)
                && !existingOperationIds.Contains(operationId)
                && LatestResult.Contains(expected, StringComparison.OrdinalIgnoreCase)
                ? operationId
                : null;
        }, timeout);
    }

    public Button RetryButton(string operationId)
        => WaitNamedButton($"DetailsRetry-{operationId}");

    public bool HasRetryButton(string operationId)
        => FindById($"DetailsRetry-{operationId}") is not null;

    // Behavior tests use the visible coarse title. The same TextBlock intentionally
    // exposes a richer semantic UIA Name for Stage 7 live announcements; callers that
    // need that accessibility contract use SemanticFailureTitle.
    public string FailureTitle(string operationId)
        => LeadingSentence(OptionalName($"DetailsFailureTitle-{operationId}"));

    public string SemanticFailureTitle(string operationId)
        => OptionalName($"DetailsFailureTitle-{operationId}");

    public string RetryUnavailableText(string operationId)
        => OptionalName($"DetailsRetryUnavailable-{operationId}");

    public string OpenAndReadTechnicalDetails(string operationId)
    {
        // Navigation can still be moving the disclosure when UIA first exposes it.
        var disclosure = _session.WaitFor(() =>
        {
            var element = FindById($"DetailsTechnicalDetails-{operationId}");
            return element is { IsEnabled: true } ? element.Patterns.ExpandCollapse.PatternOrDefault : null;
        });
        disclosure.Expand();
        return WaitById($"DetailsTechnicalDetailsContent-{operationId}").AsTextBox().Text;
    }

    private AutomationElement WaitById(string automationId)
        => _session.WaitFor(() => _session.MainWindow.FindFirstDescendant(cf => cf.ByAutomationId(automationId)));

    private Button WaitNamedButton(string automationId)
        => _session.WaitFor(() =>
        {
            var element = FindById(automationId);
            if (element is null || string.IsNullOrWhiteSpace(SafeName(element)))
            {
                return null;
            }
            return element.AsButton();
        });

    private AutomationElement? FindById(string automationId)
        => _session.MainWindow.FindFirstDescendant(cf => cf.ByAutomationId(automationId));

    private string OptionalText(string automationId)
    {
        var element = FindById(automationId);
        if (element is null)
        {
            return string.Empty;
        }

        var texts = element.FindAllDescendants(cf => cf.ByControlType(ControlType.Text));
        if (texts.Length == 0)
        {
            return SafeName(element);
        }
        return string.Join(" ", texts.Select(SafeName).Where(value => !string.IsNullOrWhiteSpace(value)));
    }

    private string OptionalName(string automationId)
    {
        var element = FindById(automationId);
        return element is null ? string.Empty : SafeName(element);
    }

    private string OptionalHelpText(string automationId)
    {
        var element = FindById(automationId);
        return element is null ? string.Empty : SafeHelpText(element);
    }

    private static string LeadingSentence(string value)
    {
        var separator = value.IndexOf(". ", StringComparison.Ordinal);
        return separator < 0 ? value : value[..separator];
    }

    private static string SafeAutomationId(AutomationElement element)
    {
        try
        {
            return element.AutomationId;
        }
        catch (PropertyNotSupportedException)
        {
            return string.Empty;
        }
    }

    private static string SafeName(AutomationElement element)
    {
        try
        {
            return element.Name;
        }
        catch (PropertyNotSupportedException)
        {
            return string.Empty;
        }
    }

    private static string SafeHelpText(AutomationElement element)
    {
        try
        {
            return element.Properties.HelpText.ValueOrDefault ?? string.Empty;
        }
        catch (PropertyNotSupportedException)
        {
            return string.Empty;
        }
    }
}
