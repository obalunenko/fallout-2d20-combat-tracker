package fyneui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	appsvc "github.com/obalunenko/fallout/internal/app"
)

const (
	// updatesOfficialOnlyText explains an unavailable update without a
	// message of its own, for example when no updater is wired (FR-012).
	updatesOfficialOnlyText = "Updates are available only for official release builds."
	// updateChangelogRows is the visible height of the offer's changelog.
	updateChangelogRows = 14
	// updateFailedTitle is the title of every update failure notice.
	updateFailedTitle = "Update failed"
)

// acceptedSteps are the steps an update runs after the GM accepted it.
var acceptedSteps = []appsvc.UpdateFailedStep{appsvc.UpdateStepPrepare, appsvc.UpdateStepDownload, appsvc.UpdateStepVerify}

// updateButtonLabel returns the UPDATE header text for st and its role. A
// status that needs the GM's attention gets the primary role
// (contracts/desktop-ui.md §1).
func updateButtonLabel(st appsvc.UpdateStatus) (string, uiActionRole) {
	switch st.State {
	case appsvc.UpdateChecking:
		return "UPDATE: CHECKING", uiActionSubtle
	case appsvc.UpdateAvailable:
		return "UPDATE: " + st.Available, uiActionPrimary
	case appsvc.UpdatePreparing:
		return "UPDATE: PREPARING", uiActionSubtle
	case appsvc.UpdateDownloading:
		return fmt.Sprintf("UPDATE: %d%%", downloadPercent(st)), uiActionSubtle
	case appsvc.UpdateVerifying:
		return "UPDATE: VERIFYING", uiActionSubtle
	case appsvc.UpdateReadyToRestart:
		return "UPDATE: RESTART", uiActionPrimary
	case appsvc.UpdateApplying:
		return "UPDATE: RESTARTING", uiActionSubtle
	case appsvc.UpdateFailed:
		return "UPDATE: FAILED", uiActionPrimary
	default:
		return "UPDATE", uiActionSubtle
	}
}

// downloadPercent is the downloaded share of the update, 0 to 100.
func downloadPercent(st appsvc.UpdateStatus) int64 {
	if st.BytesTotal <= 0 {
		return 0
	}
	return min(max(st.BytesDone, 0)*100/st.BytesTotal, 100)
}

// restartPromptText is the restart dialog's text for the staged version
// (FR-018).
func restartPromptText(version string) string {
	return version + " is ready. The tracker will close and start again. " +
		"Unsaved input in open dialogs will be lost. Saved combat state is kept."
}

// installedVersionText is the installed version as the Updates dialog shows
// it.
func installedVersionText(st appsvc.UpdateStatus) string {
	if !st.Official || st.Installed == "" {
		return "development build"
	}
	return st.Installed
}

// updateStatusText is the status line of the Updates dialog: the result of
// the previous update attempt, when there is one, and the current state.
func updateStatusText(st appsvc.UpdateStatus) string {
	state := updateStateText(st)
	if outcome := updateOutcomeText(st.LastOutcome); outcome != "" {
		return outcome + "\n" + state
	}
	return state
}

// updateOutcomeText reports the previous update attempt: its success, or
// the failure notice with the step and the next step (contracts/desktop-ui.md
// §2, §5). It is empty when there is none.
func updateOutcomeText(o *appsvc.UpdateOutcome) string {
	if o == nil {
		return ""
	}
	if o.Succeeded {
		return fmt.Sprintf("Updated from %s to %s", o.FromVersion, o.ToVersion)
	}
	message, next := o.FailureText()
	return fmt.Sprintf("The update from %s to %s failed at step %s: %s %s", o.FromVersion, o.ToVersion, o.FailedStep, message, next)
}

// updateStateText is the human-readable state of st.
func updateStateText(st appsvc.UpdateStatus) string {
	switch st.State {
	case appsvc.UpdateUnavailable:
		if st.Message != "" {
			return st.Message
		}
		return updatesOfficialOnlyText
	case appsvc.UpdateChecking:
		return "Checking for updates…"
	case appsvc.UpdateUpToDate:
		return "Up to date"
	case appsvc.UpdateAvailable:
		return "Update available: " + st.Available
	case appsvc.UpdateDeferred:
		return "Update available: " + st.Available + " (you chose Later)"
	case appsvc.UpdatePreparing:
		return "Preparing the update…"
	case appsvc.UpdateDownloading:
		return fmt.Sprintf("Downloading %s: %d%%", st.Available, downloadPercent(st))
	case appsvc.UpdateVerifying:
		return "Verifying the download…"
	case appsvc.UpdateReadyToRestart:
		return st.Available + " is ready. Restart to finish the update."
	case appsvc.UpdateApplying:
		return "Restarting…"
	case appsvc.UpdateFailed:
		return fmt.Sprintf("Failed at step %s: %s %s", st.FailedStep, st.Message, st.NextStep)
	default:
		return "Not checked yet"
	}
}

// canCheckForUpdates reports whether a check may start in state (FR-019).
func canCheckForUpdates(state appsvc.UpdateState) bool {
	switch state {
	case appsvc.UpdateIdle, appsvc.UpdateUpToDate, appsvc.UpdateDeferred, appsvc.UpdateAvailable, appsvc.UpdateFailed:
		return true
	default:
		return false
	}
}

// formatChangelog renders entries as plain text under one "## vX.Y.Z"
// heading per release, newest first (FR-009, FR-010).
func formatChangelog(entries []appsvc.ChangelogEntry) string {
	blocks := make([]string, 0, len(entries))
	for _, e := range entries {
		block := "## " + e.Version
		if e.Notes != "" {
			block += "\n" + e.Notes
		}
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n")
}

// updatePanel is the content of the Updates dialog (contracts/desktop-ui.md
// §2).
type updatePanel struct {
	ctx context.Context
	// updates is nil when no updater is wired; the panel then shows the
	// unavailable status and offers no action.
	updates     appsvc.Updater
	handleErr   func(error)
	showOffer   func(appsvc.UpdateStatus)
	showRestart func(appsvc.UpdateStatus)

	// checks tracks CheckNow calls running off the UI goroutine.
	checks sync.WaitGroup
	shown  appsvc.UpdateStatus

	installed  *widget.Label
	status     *widget.Label
	check      *widget.Button
	autoCheck  *widget.Check
	showUpdate *widget.Button
	restart    *widget.Button
	content    fyne.CanvasObject
}

func newUpdatePanel(ctx context.Context, updates appsvc.Updater, handleErr func(error), showOffer, showRestart func(appsvc.UpdateStatus)) *updatePanel {
	p := &updatePanel{ctx: ctx, updates: updates, handleErr: handleErr, showOffer: showOffer, showRestart: showRestart}
	p.installed = newMonospaceLabel("")
	p.status = newWrappedMonospaceLabel("")
	p.check = newRoleButton("Check for updates", uiActionSecondary, p.checkNow)
	p.autoCheck = widget.NewCheck("Check automatically at startup", nil)
	p.showUpdate = newRoleButton("Show update…", uiActionPrimary, func() { p.showOffer(p.shown) })
	p.restart = newRoleButton("Restart now…", uiActionPrimary, func() { p.showRestart(p.shown) })
	p.content = container.NewVBox(
		p.installed,
		p.status,
		widget.NewSeparator(),
		container.NewHBox(p.check, p.showUpdate, p.restart),
		p.autoCheck,
	)
	p.render(updateStatusOf(updates))
	return p
}

// updateStatusOf returns the status of updates, or the unavailable status
// when no updater is wired.
func updateStatusOf(updates appsvc.Updater) appsvc.UpdateStatus {
	if updates == nil {
		return appsvc.UpdateStatus{State: appsvc.UpdateUnavailable}
	}
	return updates.Status()
}

// render shows st. It runs on the UI goroutine.
func (p *updatePanel) render(st appsvc.UpdateStatus) {
	p.shown = st
	p.installed.SetText("Installed version: " + installedVersionText(st))
	p.status.SetText(updateStatusText(st))

	unavailable := st.State == appsvc.UpdateUnavailable
	setShown(p.check, !unavailable)
	setShown(p.autoCheck, !unavailable)
	setShown(p.showUpdate, st.State == appsvc.UpdateAvailable)
	setShown(p.restart, st.State == appsvc.UpdateReadyToRestart)
	if canCheckForUpdates(st.State) {
		p.check.Enable()
	} else {
		p.check.Disable()
	}
	p.setAutoCheckBox(st.AutoCheck)
}

// checkNow runs a manual check off the UI goroutine; the check can take up
// to 15 s. The result arrives as a status change, which also enables the
// button again.
func (p *updatePanel) checkNow() {
	p.check.Disable()
	p.checks.Go(func() {
		err := p.updates.CheckNow(p.ctx)
		fyne.Do(func() {
			p.render(p.updates.Status())
			// A busy service is already checking or updating, and the status
			// line shows that (FR-019).
			if err != nil && !errors.Is(err, appsvc.ErrUpdateBusy) {
				p.handleErr(err)
			}
		})
	})
}

// saveAutoCheck saves the checkbox choice. A failed save reverts the box.
func (p *updatePanel) saveAutoCheck(on bool) {
	if err := p.updates.SetAutoCheck(p.ctx, on); err != nil {
		p.setAutoCheckBox(!on)
		p.handleErr(err)
	}
}

// setAutoCheckBox shows on without saving it.
func (p *updatePanel) setAutoCheckBox(on bool) {
	p.autoCheck.OnChanged = nil
	p.autoCheck.SetChecked(on)
	p.autoCheck.OnChanged = p.saveAutoCheck
}

func setShown(o fyne.CanvasObject, shown bool) {
	if shown {
		o.Show()
	} else {
		o.Hide()
	}
}

// showUpdatesDialog opens the Updates dialog.
func (c *uiController) showUpdatesDialog() {
	p := newUpdatePanel(c.ctx, c.updates, c.handleErr, c.showUpdateOffer, c.showRestartDialog)
	c.updatePanel = p
	d := dialog.NewCustom("Updates", "Close", p.content, c.window)
	d.SetOnClosed(func() { c.updatePanel = nil })
	d.Resize(fyne.NewSize(520, 0))
	d.Show()
}

// showUpdateOffer opens the offer dialog for the update in st
// (contracts/desktop-ui.md §3). Nothing is downloaded before Update now
// (FR-013); Later and Escape keep the current version (FR-011).
func (c *uiController) showUpdateOffer(st appsvc.UpdateStatus) {
	if c.updates == nil {
		return
	}
	notes := newReadOnlyMonospaceOutput(formatChangelog(st.Changelog), updateChangelogRows)
	content := container.NewBorder(
		container.NewVBox(newMonospaceLabel("Installed: "+st.Installed), newMonospaceLabel("Available: "+st.Available)),
		nil, nil, nil,
		notes,
	)
	d := dialog.NewCustomWithoutButtons("Update available", content, c.window)
	c.showUpdateDecision(d, 640, st.AttemptID, c.updates.Defer, "Update now", c.updates.Accept)
}

// showRestartDialog asks the GM to restart into the update staged in st
// (contracts/desktop-ui.md §4). Restart now calls RequestRestart, whose quit
// hook closes the app through its ordered shutdown, so the dialog never
// quits the app itself (FR-020). Later and Escape postpone the restart
// (FR-017).
func (c *uiController) showRestartDialog(st appsvc.UpdateStatus) {
	if c.updates == nil {
		return
	}
	text := newWrappedMonospaceLabel(restartPromptText(st.Available))
	d := dialog.NewCustomWithoutButtons("Restart to update", text, c.window)
	c.showUpdateDecision(d, 520, st.AttemptID, c.updates.PostponeRestart, "Restart now", c.updates.RequestRestart)
}

// showUpdateDecision adds Later and an actionText button to d, sizes it to
// width, and shows it. Each button passes attemptID to its decision and
// closes d; both run on the UI goroutine, so a second tap cannot overlap the
// first. Later is also the Escape action; a stale Later is ignored, because
// there is nothing left to keep.
func (c *uiController) showUpdateDecision(d *dialog.CustomDialog, width float32, attemptID string, later func(string) error, actionText string, action func(string) error) {
	decide := func(call func(attemptID string) error) func() {
		return func() {
			err := call(attemptID)
			d.Hide()
			if err != nil {
				c.handleErr(err)
			}
		}
	}
	onLater := decide(func(id string) error {
		err := later(id)
		if errors.Is(err, appsvc.ErrUpdateStaleDecision) {
			return nil
		}
		return err
	})
	d.SetButtons([]fyne.CanvasObject{
		newDecisionButton("Later", uiActionSecondary, onLater, onLater),
		newDecisionButton(actionText, uiActionPrimary, decide(action), onLater),
	})
	d.Resize(fyne.NewSize(width, 0))
	d.Show()
	d.SetOnClosed(onEscape(c.window.Canvas(), onLater))
}

// decisionButton is a dialog button that also takes Escape while it has the
// keyboard focus, because Fyne sends keys to the focused widget instead of
// the canvas.
type decisionButton struct {
	widget.Button
	escape func()
}

func newDecisionButton(label string, role uiActionRole, tapped, escape func()) *decisionButton {
	b := &decisionButton{escape: escape}
	b.Text = label
	b.OnTapped = tapped
	b.Importance = buttonImportanceForRole(role)
	b.ExtendBaseWidget(b)
	return b
}

// TypedKey runs the escape action on Escape and handles other keys like a
// button.
func (b *decisionButton) TypedKey(ev *fyne.KeyEvent) {
	if ev.Name == fyne.KeyEscape {
		b.escape()
		return
	}
	b.Button.TypedKey(ev)
}

// onEscape makes Escape on canvas call fn while the topmost overlay is the
// one shown last, until the returned restore function runs, which
// reinstates the previous key handler. Escape over another dialog is left to
// that dialog. Fyne dialogs do not handle Escape themselves.
func onEscape(canvas fyne.Canvas, fn func()) (restore func()) {
	prev := canvas.OnTypedKey()
	own := canvas.Overlays().Top()
	canvas.SetOnTypedKey(func(ev *fyne.KeyEvent) {
		if ev.Name == fyne.KeyEscape && canvas.Overlays().Top() == own {
			fn()
			return
		}
		if prev != nil {
			prev(ev)
		}
	})
	return func() { canvas.SetOnTypedKey(prev) }
}

// onUpdateStatus redraws the UPDATE button and the open Updates dialog. It
// opens the offer when a check finds a new update, and the restart prompt
// when an attempt is first ready to restart. It may be called from any
// goroutine. It never refreshes the tracker views (contracts/desktop-ui.md
// §6).
func (c *uiController) onUpdateStatus(st appsvc.UpdateStatus) {
	fyne.Do(func() {
		if c.updateBtn != nil {
			label, role := updateButtonLabel(st)
			styleButtonRole(c.updateBtn, role)
			c.updateBtn.SetText(label)
		}
		if c.updatePanel != nil {
			c.updatePanel.render(st)
		}
		if st.State == appsvc.UpdateAvailable && st.AttemptID != c.offeredAttemptID {
			c.offeredAttemptID = st.AttemptID
			c.showUpdateOffer(st)
		}
		if st.State == appsvc.UpdateReadyToRestart && st.AttemptID != c.restartPromptedAttemptID {
			c.restartPromptedAttemptID = st.AttemptID
			c.showRestartDialog(st)
		}
		c.showAttemptFailure(st)
		c.showOutcomeNotice(st)
	})
}

// showAttemptFailure reports the failure of an accepted update, once per
// attempt (contracts/desktop-ui.md §5). A failed check opens nothing: the
// UPDATE control and the Updates dialog show it (FR-027).
func (c *uiController) showAttemptFailure(st appsvc.UpdateStatus) {
	if st.State != appsvc.UpdateFailed || !slices.Contains(acceptedSteps, st.FailedStep) || st.AttemptID == c.failureNoticeAttemptID {
		return
	}
	c.failureNoticeAttemptID = st.AttemptID
	dialog.ShowInformation(updateFailedTitle, updateStateText(st), c.window)
}

// showOutcomeNotice reports a failed previous update once per launch, after
// the main window has started (FR-024, contracts/desktop-ui.md §5). A
// successful one shows only in the Updates dialog.
func (c *uiController) showOutcomeNotice(st appsvc.UpdateStatus) {
	o := st.LastOutcome
	if !c.windowStarted || c.outcomeNoticeShown || o == nil || o.Succeeded {
		return
	}
	c.outcomeNoticeShown = true
	dialog.ShowInformation(updateFailedTitle, updateOutcomeText(o), c.window)
}

// onWindowStarted runs once the main window has started, on the UI
// goroutine. It shows the notice of a failed previous update, which waits for
// the window.
func (c *uiController) onWindowStarted() {
	c.windowStarted = true
	c.showOutcomeNotice(updateStatusOf(c.updates))
}
