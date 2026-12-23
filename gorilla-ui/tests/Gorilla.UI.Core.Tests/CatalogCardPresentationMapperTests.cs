using Gorilla.UI.Client;
using Gorilla.UI.Client.AppCatalog;
using Gorilla.UI.Core.Models;
using Xunit;
using CatalogAction = Gorilla.UI.Client.AppCatalog.Action;

namespace Gorilla.UI.Core.Tests;

public sealed class CatalogCardPresentationMapperTests
{
    [Fact]
    public void Absent_WithInstallOnly_PresentsOnePrimaryInstallAction()
    {
        var item = Item(ObservedState.Absent, installAllowed: true, removeAllowed: false);

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("Install", presentation.PrimaryAction?.Label);
        Assert.Equal(CatalogCardActionKind.Install, presentation.PrimaryAction?.Kind);
        Assert.Null(presentation.SecondaryAction);
    }

    [Theory]
    [InlineData(ObservedState.Absent)]
    [InlineData(ObservedState.Installed)]
    [InlineData(ObservedState.Unknown)]
    public void SelectedItem_OnlyConfirmedAbsenceAddsRemoveHelp(ObservedState state)
    {
        var item = Item(state, installAllowed: true, removeAllowed: true);
        item.Policy = new Policy(true, false, false, false, Selection.Install);

        var action = item.CardPresentation.SecondaryAction;
        Assert.Equal("Remove", action?.Label);
        Assert.Equal(CatalogCardActionKind.Remove, action?.Kind);
        Assert.Equal(action, item.DetailsPresentation.SecondaryAction);
        if (state == ObservedState.Absent)
        {
            Assert.Equal("Clear this install request and uninstall the app if it is now installed.", action?.HelpText);
        }
        else
        {
            Assert.Null(action?.HelpText);
        }

        item.RemoveDecision = new ActionDecision(false, "required_dependency");
        Assert.Null(item.CardPresentation.SecondaryAction);
        Assert.Null(item.DetailsPresentation.SecondaryAction);
    }

    [Fact]
    public void Installed_WithRemoveOnly_PresentsOnePrimaryRemoveAction()
    {
        var item = Item(ObservedState.Installed, installAllowed: false, removeAllowed: true);

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("Remove", presentation.PrimaryAction?.Label);
        Assert.Equal(CatalogCardActionKind.Remove, presentation.PrimaryAction?.Kind);
        Assert.Null(presentation.SecondaryAction);
    }

    [Fact]
    public void UnknownSatisfied_PresentsInstalledWithoutChangingObservation()
    {
        var item = Item(ObservedState.Unknown, installAllowed: true, removeAllowed: true);
        item.Observation = item.Observation with { InstallRequirement = RequirementState.Satisfied };
        item.Policy = new Policy(true, false, false, false, Selection.None);

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal(ObservedState.Unknown, item.ObservedState);
        Assert.Equal("Installed", presentation.ObservationText);
        Assert.Equal("Enable Updates", presentation.PrimaryAction?.Label);
        Assert.Equal("Remove", presentation.SecondaryAction?.Label);
    }

    [Fact]
    public void UnknownNotSatisfied_PresentsNotInstalledOrUpdateNeeded()
    {
        var item = Item(ObservedState.Unknown, installAllowed: true, removeAllowed: false);
        item.Observation = item.Observation with { InstallRequirement = RequirementState.NotSatisfied };

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal(ObservedState.Unknown, item.ObservedState);
        Assert.Equal("Not installed or update needed", presentation.ObservationText);
        Assert.Equal("Install", presentation.PrimaryAction?.Label);
    }

    [Fact]
    public void UnknownRequirementUnknown_RemainsStatusUnavailable()
    {
        var presentation = CatalogCardPresentationMapper.Map(
            Item(ObservedState.Unknown, installAllowed: false, removeAllowed: false)
        );

        Assert.Equal("Status unavailable", presentation.ObservationText);
    }

    [Fact]
    public void UpdateAvailable_WithBothAllowed_PresentsUpdateThenRemove()
    {
        var item = Item(ObservedState.UpdateAvailable, installAllowed: true, removeAllowed: true);

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("Update", presentation.PrimaryAction?.Label);
        Assert.Equal(CatalogCardActionKind.Install, presentation.PrimaryAction?.Kind);
        Assert.Equal("Remove", presentation.SecondaryAction?.Label);
        Assert.Equal(CatalogCardActionKind.Remove, presentation.SecondaryAction?.Kind);
    }

    [Fact]
    public void InstalledUnselected_WithBothAllowed_PresentsEnableUpdatesThenRemove()
    {
        var item = Item(ObservedState.Installed, installAllowed: true, removeAllowed: true);
        item.Policy = new Policy(
            Optional: true,
            RequiredInstall: false,
            RequiredUninstall: false,
            RequiredDependency: false,
            Selection: Selection.None
        );

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("Enable Updates", presentation.PrimaryAction?.Label);
        Assert.Equal(CatalogCardActionKind.Install, presentation.PrimaryAction?.Kind);
        Assert.Equal("Remove", presentation.SecondaryAction?.Label);
    }

    [Fact]
    public void NeitherAllowed_PresentsNoAction()
    {
        var presentation = CatalogCardPresentationMapper.Map(
            Item(ObservedState.Installed, installAllowed: false, removeAllowed: false)
        );

        Assert.Null(presentation.PrimaryAction);
        Assert.Null(presentation.SecondaryAction);
    }

    [Fact]
    public void BusyItem_PreservesActionsDisabledAndShowsOperationSeparately()
    {
        var item = Item(ObservedState.Installed, installAllowed: true, removeAllowed: true);
        item.IsBusy = true;
        item.ActiveOperation = new UiOperationPresentation(
            OperationId: "op-1",
            Action: CatalogAction.Remove,
            State: OperationState.Removing,
            ProgressPercent: null,
            Result: null,
            Message: "Removing files",
            TimestampUtc: DateTimeOffset.Parse("2026-09-11T15:00:00Z")
        );

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("Installed", presentation.ObservationText);
        Assert.Equal("Removing…", presentation.OperationText);
        Assert.True(presentation.IsProgressIndeterminate);
        Assert.False(presentation.PrimaryAction!.Enabled);
        Assert.False(presentation.SecondaryAction!.Enabled);
    }

    [Theory]
    [InlineData(Outcome.Failed, "Installer exited with code 1", "Failed: Installer exited with code 1")]
    [InlineData(Outcome.Unverified, "Unable to confirm installed state", "Unable to verify: Unable to confirm installed state")]
    [InlineData(Outcome.Interrupted, "Service operation was interrupted", "Interrupted: Service operation was interrupted")]
    public void TerminalProblem_IsPresentedOnCard(
        Outcome outcome,
        string message,
        string expected
    )
    {
        var item = Item(ObservedState.Absent, installAllowed: true, removeAllowed: false);
        item.LatestOperation = TerminalOperation(outcome, message);

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal(expected, presentation.TerminalFeedbackText);
        Assert.True(presentation.HasTerminalFeedback);
    }

    [Theory]
    [InlineData(CatalogAction.Install, "Installation failed")]
    [InlineData(CatalogAction.Remove, "Removal failed")]
    public void Failure_ShortensVisibleTextButKeepsFeedbackForAnnouncements(CatalogAction action, string summary)
    {
        var item = Item(ObservedState.Absent, installAllowed: true, removeAllowed: true);
        item.LatestOperation = TerminalOperation(Outcome.Failed, "Installer returned exit status 7") with { Action = action };

        Assert.Equal(summary, item.CardPresentation.TerminalFeedbackSummary);
        Assert.Equal("Failed: Installer returned exit status 7", item.CardPresentation.TerminalFeedbackText);
    }

    [Fact]
    public void Failure_UnknownResultCodeFallsBackToRemovalSummary()
    {
        var item = Item(ObservedState.Installed, installAllowed: false, removeAllowed: true);
        item.LatestOperation = TerminalOperation(Outcome.Failed, "Diagnostic") with
        {
            Action = CatalogAction.Remove,
            Result = new Result(Outcome.Failed, "future_result"),
        };

        Assert.Equal("Removal failed", item.CardPresentation.TerminalFeedbackText);
    }

    [Theory]
    [InlineData(Outcome.Succeeded)]
    [InlineData(Outcome.AlreadySatisfied)]
    public void SuccessfulTerminalOutcome_DoesNotAddCardFeedback(Outcome outcome)
    {
        var item = Item(ObservedState.Installed, installAllowed: false, removeAllowed: true);
        item.LatestOperation = TerminalOperation(outcome, "Done");

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Null(presentation.TerminalFeedbackText);
        Assert.False(presentation.HasTerminalFeedback);
    }

    [Fact]
    public void NewActiveOperation_SuppressesStaleTerminalFeedback()
    {
        var item = Item(ObservedState.Absent, installAllowed: true, removeAllowed: false);
        item.LatestOperation = TerminalOperation(Outcome.Failed, "Previous failure");
        item.ActiveOperation = new UiOperationPresentation(
            OperationId: "op-new",
            Action: CatalogAction.Install,
            State: OperationState.Installing,
            ProgressPercent: null,
            Result: null,
            Message: "Installing",
            TimestampUtc: DateTimeOffset.Parse("2026-09-11T15:01:00Z")
        );

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("Installing…", presentation.OperationText);
        Assert.Null(presentation.TerminalFeedbackText);
    }

    [Fact]
    public void UpdateVersion_UsesProvidedVersionsWithoutComparingThem()
    {
        var item = Item(ObservedState.UpdateAvailable, installAllowed: true, removeAllowed: true);
        item.Observation = item.Observation with { InstalledVersion = "1.7" };
        item.TargetVersion = "2.0";

        var presentation = CatalogCardPresentationMapper.Map(item);

        Assert.Equal("1.7 → 2.0", presentation.VersionText);
    }

    private static UiOperationPresentation TerminalOperation(Outcome outcome, string message) => new(
        OperationId: "op-terminal",
        Action: CatalogAction.Install,
        State: OperationState.Completed,
        ProgressPercent: null,
        Result: new Result(outcome, outcome switch
        {
            Outcome.Failed => "execution_failed",
            Outcome.Unverified => "verification_unavailable",
            Outcome.Interrupted => "execution_interrupted",
            _ => "completed",
        }, Message: message),
        Message: message,
        TimestampUtc: DateTimeOffset.Parse("2026-09-11T15:00:00Z")
    );

    private static UiOptionalInstallItem Item(
        ObservedState observedState,
        bool installAllowed,
        bool removeAllowed
    ) => new()
    {
        ItemName = "Fixture",
        DisplayName = "Fixture App",
        Observation = new Observation(
            observedState,
            InstalledVersion: null,
            CheckedAtUtc: null,
            DetailCode: string.Empty,
            InstallRequirement: RequirementState.Unknown
        ),
        InstallDecision = new ActionDecision(installAllowed, string.Empty),
        RemoveDecision = new ActionDecision(removeAllowed, string.Empty),
    };
}
