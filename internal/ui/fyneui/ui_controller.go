package fyneui

import (
	"context"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	appsvc "github.com/obalunenko/fallout/internal/app"
)

type uiController struct {
	ctx    context.Context
	window fyne.Window
	svc    *appsvc.Service
	state  *uiState

	encounterOrder *encounterOrderView
	refresh        func()

	// assistant is the assistant (MCP) connection; nil when not wired.
	assistant      appsvc.AssistantConnection
	assistantBtn   *widget.Button
	assistantPanel *assistantPanel
	// encounterListReload reloads the open encounter list; nil when closed.
	encounterListReload func()

	// updates is the self-update port; nil shows updates as unavailable.
	updates   appsvc.Updater
	updateBtn *widget.Button
	// updatePanel is the open Updates dialog; nil when closed.
	updatePanel *updatePanel
	// offeredAttemptID is the attempt whose offer has opened by itself.
	offeredAttemptID string
	// restartPromptedAttemptID is the attempt whose restart prompt has
	// opened by itself.
	restartPromptedAttemptID string
	// failureNoticeAttemptID is the attempt whose failure notice has opened.
	failureNoticeAttemptID string
	// windowStarted is set once the main window has started.
	windowStarted bool
	// outcomeNoticeShown is set once the failed previous update is reported.
	outcomeNoticeShown bool
}

func newUIController(ctx context.Context, window fyne.Window, svc *appsvc.Service, state *uiState) *uiController {
	return &uiController{
		ctx:    ctx,
		window: window,
		svc:    svc,
		state:  state,
	}
}

func (c *uiController) handleErr(err error) {
	if err != nil {
		dialog.ShowError(err, c.window)
	}
}

func (c *uiController) newEncounterOrderView(selectedLabel *widget.Label) *encounterOrderView {
	c.encounterOrder = newEncounterOrderView(
		&c.state.enc,
		&c.state.selectedIndex,
		&c.state.expandedCombatantID,
		selectedLabel,
		func(idx int) { c.showApplyDamageDialogForIndex(idx) },
		func(idx int) { c.showHealDialogForIndex(idx) },
	)
	return c.encounterOrder
}

func (c *uiController) mainScreenActions() mainScreenActions {
	actions := mainScreenActions{
		showCampaignList:    c.showCampaignListDialog,
		showCreateCampaign:  c.showCreateCampaignDialog,
		showEncounterList:   c.showEncounterListDialog,
		showCreateEncounter: c.showCreateEncounterDialog,
		showUpdates:         c.showUpdatesDialog,
	}
	if c.assistant != nil {
		actions.showAssistant = c.showAssistantDialog
	}
	return actions
}

func (c *uiController) mainScreenControls() mainScreenControls {
	return mainScreenControls{
		nextTurnBtn:    c.newActionButton("Next Turn", uiActionPrimary, c.advanceTurn),
		partyAddBtn:    c.newActionButton("+ AP", uiActionSecondary, c.addPartyAP),
		partySpendBtn:  c.newActionButton("- AP", uiActionSubtle, c.spendPartyAP),
		threatAddBtn:   c.newActionButton("+ Threat", uiActionSecondary, c.addThreat),
		threatSpendBtn: c.newActionButton("- Threat", uiActionSubtle, c.spendThreat),
		applyDamageBtn: newRoleButton("APPLY DAMAGE", uiActionDestructive, func() {
			c.encounterOrder.CollapseDetails()
			c.showApplyDamageDialogForIndex(c.state.selectedIndex)
		}),
		healBtn: newRoleButton("HEAL", uiActionSuccess, func() {
			c.encounterOrder.CollapseDetails()
			c.showHealDialogForIndex(c.state.selectedIndex)
		}),
	}
}

func (c *uiController) newActionButton(label string, role uiActionRole, run func() error) *widget.Button {
	return styleButtonRole(
		newRefreshingActionButton(label, c.encounterOrder.CollapseDetails, c.handleErr, c.refreshAfterAction, run),
		role,
	)
}

func (c *uiController) advanceTurn() error {
	enc, err := c.svc.AdvanceTurn(c.ctx)
	if err == nil && enc != nil {
		c.state.selectedIndex = enc.TurnIndex
	}
	return err
}

func (c *uiController) addPartyAP() error {
	_, _, err := c.svc.AddPartyAP(c.ctx, 1)
	return err
}

func (c *uiController) spendPartyAP() error {
	_, err := c.svc.SpendPartyAP(c.ctx, 1)
	return err
}

func (c *uiController) addThreat() error {
	_, err := c.svc.AddThreat(c.ctx, 1)
	return err
}

func (c *uiController) spendThreat() error {
	_, err := c.svc.SpendThreat(c.ctx, 1)
	return err
}

func (c *uiController) refreshAfterAction() {
	if c.refresh != nil {
		c.refresh()
	}
}

func (c *uiController) showCreateCampaignDialog() {
	showCreateCampaignDialogWindow(c.ctx, c.window, c.svc, c.refresh)
}

func (c *uiController) showCampaignListDialog() {
	showCampaignListDialogWindow(c.ctx, c.window, c.svc, c.state.activeCampaign, c.showCreateCampaignDialog, c.refresh, c.handleErr)
}

func (c *uiController) showCreateEncounterDialog() {
	showCreateEncounterDialogWindow(c.ctx, c.window, c.svc, c.refresh)
}

func (c *uiController) showEncounterListDialog() {
	showEncounterListDialogWindow(c.ctx, c.window, c.svc, c.refresh, c.handleErr, c.trackEncounterList)
}

func (c *uiController) showApplyDamageDialogForIndex(targetIndex int) {
	showApplyDamageDialog(c.ctx, c.window, c.svc, c.state.enc, targetIndex, c.refresh)
}

func (c *uiController) showHealDialogForIndex(targetIndex int) {
	showHealDialog(c.ctx, c.window, c.svc, c.state.enc, targetIndex, c.refresh)
}
