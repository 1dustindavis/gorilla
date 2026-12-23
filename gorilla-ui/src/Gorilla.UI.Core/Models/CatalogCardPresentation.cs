using Gorilla.UI.Client;
using Gorilla.UI.Client.AppCatalog;
using CatalogAction = Gorilla.UI.Client.AppCatalog.Action;

namespace Gorilla.UI.Core.Models;

public enum CatalogCardActionKind
{
    Install,
    Remove,
}

public sealed record CatalogCardActionPresentation(
    CatalogCardActionKind Kind,
    string Label,
    bool Enabled,
    string? HelpText = null
);

public sealed record CatalogCardPresentation(
    string ObservationText,
    string? VersionText,
    string? OperationText,
    string? TerminalFeedbackText,
    string? TerminalFeedbackSummary,
    int? ProgressPercent,
    CatalogCardActionPresentation? PrimaryAction,
    CatalogCardActionPresentation? SecondaryAction
)
{
    public bool HasVersion => !string.IsNullOrWhiteSpace(VersionText);
    public bool HasOperation => !string.IsNullOrWhiteSpace(OperationText);
    public bool HasTerminalFeedback => !string.IsNullOrWhiteSpace(TerminalFeedbackText);
    public bool IsProgressIndeterminate => ProgressPercent is null;
    public double ProgressValue => ProgressPercent ?? 0;
    public bool HasPrimaryAction => PrimaryAction is not null;
    public bool HasSecondaryAction => SecondaryAction is not null;
}

public static class CatalogCardPresentationMapper
{
    public static CatalogCardPresentation Map(UiOptionalInstallItem item)
    {
        var (primary, secondary) = MapActions(item);
        var (summary, feedback) = TerminalFeedback(item);
        return new CatalogCardPresentation(
            ObservationText: CatalogObservationPresentation.StatusText(item),
            VersionText: VersionText(item),
            OperationText: OperationText(item),
            TerminalFeedbackText: feedback,
            TerminalFeedbackSummary: summary,
            ProgressPercent: item.ActiveOperation?.ProgressPercent,
            PrimaryAction: primary,
            SecondaryAction: secondary
        );
    }

    private static (CatalogCardActionPresentation? Primary, CatalogCardActionPresentation? Secondary) MapActions(
        UiOptionalInstallItem item
    )
    {
        var install = item.InstallAllowed
            ? new CatalogCardActionPresentation(
                CatalogCardActionKind.Install,
                InstallLabel(item),
                item.CanInstall
            )
            : null;
        var withdrawing = item.ObservedState == ObservedState.Absent && item.Policy?.Selection == Selection.Install;
        var remove = item.RemoveAllowed
            ? new CatalogCardActionPresentation(
                CatalogCardActionKind.Remove,
                "Remove",
                item.CanRemove,
                withdrawing ? "Clear this install request and uninstall the app if it is now installed." : null
            )
            : null;

        if (install is null)
        {
            return (remove, null);
        }
        if (remove is null)
        {
            return (install, null);
        }

        // Allowedness is service-owned. This only chooses presentation hierarchy
        // between two actions the service already authorized.
        return (install, remove);
    }

    private static string InstallLabel(UiOptionalInstallItem item)
    {
        if (item.ObservedState == ObservedState.UpdateAvailable)
        {
            return "Update";
        }

        if (CatalogObservationPresentation.PresentsAsInstalled(item) && item.Policy?.Selection == Selection.None)
        {
            return "Enable Updates";
        }

        return "Install";
    }

    private static string? VersionText(UiOptionalInstallItem item)
    {
        if (string.IsNullOrWhiteSpace(item.TargetVersion))
        {
            return null;
        }

        if (item.ObservedState == ObservedState.UpdateAvailable && !string.IsNullOrWhiteSpace(item.InstalledVersion))
        {
            return $"{item.InstalledVersion} → {item.TargetVersion}";
        }

        return $"Version {item.TargetVersion}";
    }

    private static string? OperationText(UiOptionalInstallItem item)
    {
        var operation = item.ActiveOperation;
        if (operation is not null)
        {
            return operation.State switch
            {
                OperationState.Queued or OperationState.Validating => "Preparing…",
                OperationState.Downloading => "Downloading…",
                OperationState.Installing => "Installing…",
                OperationState.Removing => "Removing…",
                OperationState.Completed => operation.Action == CatalogAction.Remove ? "Removing…" : "Installing…",
                _ => "Working…",
            };
        }

        return item.InitiatingAction is not null ? "Preparing…" : null;
    }

    private static (string? Summary, string? Feedback) TerminalFeedback(UiOptionalInstallItem item)
    {
        // Current work supersedes both transient admission feedback and retained
        // terminal feedback from a prior operation, including client-owned initiation.
        if (item.HasCurrentActivity)
        {
            return default;
        }

        if (!string.IsNullOrWhiteSpace(item.TransientFeedback))
        {
            return (item.TransientFeedback, item.TransientFeedback);
        }

        if (item.LatestOperation is not { Result: { } result } operation)
        {
            return default;
        }

        var summary = result.Outcome switch
        {
            Outcome.Failed => operation.Action == CatalogAction.Remove ? "Removal failed" : "Installation failed",
            Outcome.Unverified => "Unable to verify",
            Outcome.Interrupted => "Interrupted",
            _ => null,
        };
        if (summary is null)
        {
            return default;
        }

        // Tooltips and live announcements follow the same diagnostic boundary as Details.
        var message = OperationRecoveryPresentationMapper.UserMessage(result, operation.Message);
        var prefix = result.Outcome == Outcome.Failed ? "Failed" : summary;
        return (summary, message is null ? summary : $"{prefix}: {message}");
    }
}
