package fyneui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appsvc "github.com/obalunenko/fallout/internal/app"
)

// fakeUpdater is an in-memory appsvc.Updater.
type fakeUpdater struct {
	mu        sync.Mutex
	status    appsvc.UpdateStatus
	listeners []func(appsvc.UpdateStatus)

	checks int
	// checkBlock, when not nil, holds CheckNow until it is closed.
	checkBlock chan struct{}
	// checkErr is what CheckNow returns.
	checkErr     error
	defers       []string
	accepts      []string
	autoChecks   []bool
	autoCheckErr error
	restarts     []string
	postpones    []string
	// onStartAutomaticCheck, when not nil, runs on StartAutomaticCheck.
	onStartAutomaticCheck func()
}

var _ appsvc.Updater = (*fakeUpdater)(nil)

func (f *fakeUpdater) Status() appsvc.UpdateStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeUpdater) OnStatusChange(fn func(appsvc.UpdateStatus)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listeners = append(f.listeners, fn)
	return func() {}
}

func (f *fakeUpdater) StartAutomaticCheck(context.Context) {
	if f.onStartAutomaticCheck != nil {
		f.onStartAutomaticCheck()
	}
}

func (f *fakeUpdater) CheckNow(context.Context) error {
	f.mu.Lock()
	f.checks++
	block := f.checkBlock
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return f.checkErr
}

func (f *fakeUpdater) Accept(attemptID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accepts = append(f.accepts, attemptID)
	return nil
}

func (f *fakeUpdater) Defer(attemptID string) error {
	f.mu.Lock()
	f.defers = append(f.defers, attemptID)
	st := f.status
	f.mu.Unlock()
	if st.State != appsvc.UpdateAvailable || st.AttemptID != attemptID {
		return appsvc.ErrUpdateStaleDecision
	}
	st.State = appsvc.UpdateDeferred
	f.set(st)
	return nil
}

func (f *fakeUpdater) RequestRestart(attemptID string) error {
	f.mu.Lock()
	f.restarts = append(f.restarts, attemptID)
	st := f.status
	f.mu.Unlock()
	if st.State != appsvc.UpdateReadyToRestart || st.AttemptID != attemptID {
		return appsvc.ErrUpdateStaleDecision
	}
	st.State = appsvc.UpdateApplying
	f.set(st)
	return nil
}

func (f *fakeUpdater) PostponeRestart(attemptID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.postpones = append(f.postpones, attemptID)
	return nil
}

func (f *fakeUpdater) SetAutoCheck(_ context.Context, on bool) error {
	f.mu.Lock()
	f.autoChecks = append(f.autoChecks, on)
	err, st := f.autoCheckErr, f.status
	f.mu.Unlock()
	if err != nil {
		return err
	}
	st.AutoCheck = on
	f.set(st)
	return nil
}

// set publishes st to the listeners, as UpdateService does after a
// transition.
func (f *fakeUpdater) set(st appsvc.UpdateStatus) {
	f.mu.Lock()
	st.Revision = f.status.Revision + 1
	f.status = st
	fns := slices.Clone(f.listeners)
	f.mu.Unlock()
	for _, fn := range fns {
		fn(st)
	}
}

func (f *fakeUpdater) calls() (checks int, defers, accepts []string, autoChecks []bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checks, slices.Clone(f.defers), slices.Clone(f.accepts), slices.Clone(f.autoChecks)
}

func (f *fakeUpdater) restartCalls() (restarts, postpones []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.restarts), slices.Clone(f.postpones)
}

// officialStatus is the status of an official v0.6.0 build with automatic
// checks on.
func officialStatus(state appsvc.UpdateState) appsvc.UpdateStatus {
	return appsvc.UpdateStatus{State: state, Installed: "v0.6.0", Official: true, AutoCheck: true}
}

// availableStatus offers v0.7.0 in attemptID.
func availableStatus(attemptID string) appsvc.UpdateStatus {
	st := officialStatus(appsvc.UpdateAvailable)
	st.AttemptID = attemptID
	st.Available = "v0.7.0"
	st.Changelog = []appsvc.ChangelogEntry{
		{Version: "v0.7.0", Notes: "Faster turns. See [notes](https://example.com/notes)."},
		{Version: "v0.6.1"},
	}
	return st
}

// readyStatus has v0.7.0 of attemptID ready to restart.
func readyStatus(attemptID string) appsvc.UpdateStatus {
	st := availableStatus(attemptID)
	st.State = appsvc.UpdateReadyToRestart
	return st
}

// failedStatus is a failure at step in attemptID, with the service's fixed
// text.
func failedStatus(attemptID string, step appsvc.UpdateFailedStep, message, next string) appsvc.UpdateStatus {
	st := officialStatus(appsvc.UpdateFailed)
	st.AttemptID, st.Available = attemptID, "v0.7.0"
	st.FailedStep, st.Message, st.NextStep = step, message, next
	return st
}

// withOutcome returns st with o as the previous attempt's outcome.
func withOutcome(st appsvc.UpdateStatus, o appsvc.UpdateOutcome) appsvc.UpdateStatus {
	st.LastOutcome = &o
	return st
}

type updateHarness struct {
	c         *uiController
	w         fyne.Window
	refreshes int
}

// newUpdateHarness builds a controller wired to updates the way Run wires
// it. updates may be nil.
func newUpdateHarness(t *testing.T, updates appsvc.Updater) *updateHarness {
	t.Helper()
	test.NewTempApp(t)
	w := test.NewTempWindow(t, nil)
	w.Resize(fyne.NewSize(900, 700))
	h := &updateHarness{w: w}
	h.c = newUIController(t.Context(), w, nil, &uiState{})
	h.c.refresh = func() { h.refreshes++ }
	h.c.updates = updates
	h.c.updateBtn = widget.NewButton("", nil)
	if updates != nil {
		updates.OnStatusChange(h.c.onUpdateStatus)
	}
	h.c.onUpdateStatus(updateStatusOf(updates))
	return h
}

// overlay returns the objects of the topmost dialog, or nil when no dialog
// is open.
func (h *updateHarness) overlay() []fyne.CanvasObject {
	top := h.w.Canvas().Overlays().Top()
	if top == nil {
		return nil
	}
	return test.LaidOutObjects(top)
}

func (h *updateHarness) dialogs() int { return len(h.w.Canvas().Overlays().List()) }

func (h *updateHarness) button(t *testing.T, text string) *widget.Button {
	t.Helper()
	for _, o := range h.overlay() {
		switch b := o.(type) {
		case *widget.Button:
			if b.Text == text {
				return b
			}
		case *decisionButton:
			if b.Text == text {
				return &b.Button
			}
		}
	}
	require.Failf(t, "button not found", "no %q button in the open dialog", text)
	return nil
}

func (h *updateHarness) labels() []string {
	var out []string
	for _, o := range h.overlay() {
		if l, ok := o.(*widget.Label); ok {
			out = append(out, l.Text)
		}
	}
	return out
}

// labelContaining returns the text of the open dialog's label that contains
// substr.
func (h *updateHarness) labelContaining(t *testing.T, substr string) string {
	t.Helper()
	for _, text := range h.labels() {
		if strings.Contains(text, substr) {
			return text
		}
	}
	require.Failf(t, "label not found", "no label with %q in the open dialog: %q", substr, h.labels())
	return ""
}

func (h *updateHarness) pressEscape(t *testing.T) {
	t.Helper()
	onKey := h.w.Canvas().OnTypedKey()
	require.NotNil(t, onKey, "Escape is handled while the dialog is open")
	onKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
}

func TestUpdateButtonLabel(t *testing.T) {
	downloading := func(done, total int64) appsvc.UpdateStatus {
		st := officialStatus(appsvc.UpdateDownloading)
		st.Available, st.BytesDone, st.BytesTotal = "v0.7.0", done, total
		return st
	}
	for _, tc := range []struct {
		name      string
		status    appsvc.UpdateStatus
		label     string
		attention bool
	}{
		{name: "unavailable", status: appsvc.UpdateStatus{State: appsvc.UpdateUnavailable}, label: "UPDATE"},
		{name: "idle", status: officialStatus(appsvc.UpdateIdle), label: "UPDATE"},
		{name: "up to date", status: officialStatus(appsvc.UpdateUpToDate), label: "UPDATE"},
		{name: "deferred", status: func() appsvc.UpdateStatus {
			st := availableStatus("attempt-1")
			st.State = appsvc.UpdateDeferred
			return st
		}(), label: "UPDATE"},
		{name: "checking", status: officialStatus(appsvc.UpdateChecking), label: "UPDATE: CHECKING"},
		{name: "available", status: availableStatus("attempt-1"), label: "UPDATE: v0.7.0", attention: true},
		{name: "preparing", status: officialStatus(appsvc.UpdatePreparing), label: "UPDATE: PREPARING"},
		{name: "downloading", status: downloading(42, 100), label: "UPDATE: 42%"},
		{name: "downloading without a size", status: downloading(42, 0), label: "UPDATE: 0%"},
		{name: "downloading done", status: downloading(100, 100), label: "UPDATE: 100%"},
		{name: "verifying", status: officialStatus(appsvc.UpdateVerifying), label: "UPDATE: VERIFYING"},
		{name: "ready to restart", status: officialStatus(appsvc.UpdateReadyToRestart), label: "UPDATE: RESTART", attention: true},
		{name: "applying", status: officialStatus(appsvc.UpdateApplying), label: "UPDATE: RESTARTING"},
		{name: "failed", status: officialStatus(appsvc.UpdateFailed), label: "UPDATE: FAILED", attention: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			label, role := updateButtonLabel(tc.status)
			assert.Equal(t, tc.label, label)
			want := uiActionSubtle
			if tc.attention {
				want = uiActionPrimary
			}
			assert.Equal(t, want, role)
		})
	}
}

func TestUpdateButtonFollowsStatus(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
	h := newUpdateHarness(t, up)
	require.Equal(t, "UPDATE", h.c.updateBtn.Text)
	require.Equal(t, widget.LowImportance, h.c.updateBtn.Importance)

	up.set(officialStatus(appsvc.UpdateChecking))
	assert.Equal(t, "UPDATE: CHECKING", h.c.updateBtn.Text)
	assert.Equal(t, widget.LowImportance, h.c.updateBtn.Importance)

	up.set(officialStatus(appsvc.UpdateFailed))
	assert.Equal(t, "UPDATE: FAILED", h.c.updateBtn.Text)
	assert.Equal(t, widget.HighImportance, h.c.updateBtn.Importance, "a failure needs the GM's attention")
	assert.Zero(t, h.dialogs(), "a background check failure opens no dialog (FR-027)")
}

func TestMainScreenPlacesUpdateBeforeAssistant(t *testing.T) {
	for _, tc := range []struct {
		name      string
		assistant bool
	}{
		{name: "with assistant", assistant: true},
		{name: "without assistant"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			test.NewTempApp(t).Settings().SetTheme(newPipBoyTheme())
			state := &uiState{}
			labels := newMainScreenLabels()
			order := newEncounterOrderView(&state.enc, &state.selectedIndex, &state.expandedCombatantID, labels.selectedLabel, func(int) {}, func(int) {})
			opened := 0
			actions := mainScreenActions{
				showCampaignList: func() {}, showCreateCampaign: func() {},
				showEncounterList: func() {}, showCreateEncounter: func() {},
				showUpdates: func() { opened++ },
			}
			if tc.assistant {
				actions.showAssistant = func() {}
			}
			screen := newMainScreen(order, labels, actions, mainScreenControls{
				nextTurnBtn: widget.NewButton("", nil), partyAddBtn: widget.NewButton("", nil),
				partySpendBtn: widget.NewButton("", nil), threatAddBtn: widget.NewButton("", nil),
				threatSpendBtn: widget.NewButton("", nil), applyDamageBtn: widget.NewButton("", nil),
				healBtn: widget.NewButton("", nil),
			})

			texts := buttonTexts(collectButtons(screen.content))
			at := slices.Index(texts, "UPDATE")
			require.GreaterOrEqual(t, at, 0, "the UPDATE control is in every build: %v", texts)
			if tc.assistant {
				assert.Equal(t, "ASSISTANT · OFF", texts[at+1], "UPDATE sits immediately before ASSISTANT")
			}
			assert.Equal(t, widget.LowImportance, screen.updateBtn.Importance)
			test.Tap(screen.updateBtn)
			assert.Equal(t, 1, opened)
		})
	}
}

func TestUpdatesDialogWhenUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name          string
		updates       func() appsvc.Updater
		wantInstalled string
		wantStatus    string
	}{
		{
			name:          "no updater wired",
			updates:       func() appsvc.Updater { return nil },
			wantInstalled: "Installed version: development build",
			wantStatus:    "Updates are available only for official release builds.",
		},
		{
			name: "unofficial build",
			updates: func() appsvc.Updater {
				return &fakeUpdater{status: appsvc.UpdateStatus{
					State: appsvc.UpdateUnavailable, Installed: "v0.5.0-12-gabc-dirty", AutoCheck: true,
					Message: "Updates are available only for official release builds.",
				}}
			},
			wantInstalled: "Installed version: development build",
			wantStatus:    "Updates are available only for official release builds.",
		},
		{
			name: "unsupported platform",
			updates: func() appsvc.Updater {
				return &fakeUpdater{status: appsvc.UpdateStatus{
					State: appsvc.UpdateUnavailable, Installed: "v0.6.0", Official: true, AutoCheck: true,
					Message: "No update path for this system",
				}}
			},
			wantInstalled: "Installed version: v0.6.0",
			wantStatus:    "No update path for this system",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newUpdateHarness(t, tc.updates())
			assert.Equal(t, "UPDATE", h.c.updateBtn.Text, "the control renders as unavailable")

			h.c.showUpdatesDialog()

			p := h.c.updatePanel
			require.NotNil(t, p)
			assert.Equal(t, tc.wantInstalled, p.installed.Text)
			assert.Equal(t, tc.wantStatus, p.status.Text)
			assert.False(t, p.check.Visible(), "Check is hidden")
			assert.False(t, p.autoCheck.Visible(), "the checkbox is hidden")
			assert.False(t, p.showUpdate.Visible())
			assert.Contains(t, h.labels(), tc.wantStatus)

			test.Tap(h.button(t, "Close"))
			assert.Nil(t, h.c.updatePanel)
		})
	}
}

func TestUpdatesDialogCheckButton(t *testing.T) {
	for _, tc := range []struct {
		state   appsvc.UpdateState
		enabled bool
	}{
		{state: appsvc.UpdateIdle, enabled: true},
		{state: appsvc.UpdateUpToDate, enabled: true},
		{state: appsvc.UpdateDeferred, enabled: true},
		{state: appsvc.UpdateAvailable, enabled: true},
		{state: appsvc.UpdateFailed, enabled: true},
		{state: appsvc.UpdateChecking},
		{state: appsvc.UpdatePreparing},
		{state: appsvc.UpdateDownloading},
		{state: appsvc.UpdateVerifying},
		{state: appsvc.UpdateReadyToRestart},
		{state: appsvc.UpdateApplying},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
			h := newUpdateHarness(t, up)
			h.c.showUpdatesDialog()
			p := h.c.updatePanel

			st := officialStatus(tc.state)
			st.AttemptID, st.Available = "attempt-1", "v0.7.0"
			up.set(st)

			assert.True(t, p.check.Visible())
			assert.Equal(t, tc.enabled, !p.check.Disabled())
			assert.Equal(t, "Installed version: v0.6.0", p.installed.Text)
		})
	}
}

func TestUpdatesDialogCheckIsDisabledWhileItRuns(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateUpToDate), checkBlock: make(chan struct{})}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()
	p := h.c.updatePanel
	require.False(t, p.check.Disabled())

	test.Tap(p.check)
	assert.True(t, p.check.Disabled(), "disabled while CheckNow runs (FR-019)")
	test.Tap(p.check)

	close(up.checkBlock)
	p.checks.Wait()
	checks, _, _, _ := up.calls()
	assert.Equal(t, 1, checks, "a disabled button starts no second check")
	assert.False(t, p.check.Disabled())
}

func TestUpdatesDialogBusyCheckShowsNoError(t *testing.T) {
	// The automatic check started a moment ago, before the dialog saw it.
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle), checkErr: appsvc.ErrUpdateBusy}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()
	p := h.c.updatePanel
	require.Equal(t, 1, h.dialogs())

	test.Tap(p.check)
	p.checks.Wait()

	assert.Equal(t, 1, h.dialogs(), "the running check is shown in the status line, not as an error (FR-019)")
}

func TestUpdatesDialogAutoCheckBox(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()
	p := h.c.updatePanel
	require.True(t, p.autoCheck.Visible())
	require.True(t, p.autoCheck.Checked, "the box shows the setting")

	p.autoCheck.SetChecked(false)

	_, _, _, autoChecks := up.calls()
	assert.Equal(t, []bool{false}, autoChecks)
	assert.False(t, p.autoCheck.Checked)
	assert.False(t, up.Status().AutoCheck)
}

func TestUpdatesDialogAutoCheckBoxRevertsOnError(t *testing.T) {
	saveErr := errors.New("database is locked")
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle), autoCheckErr: saveErr}
	test.NewTempApp(t)
	var shown []error
	p := newUpdatePanel(t.Context(), up, func(err error) { shown = append(shown, err) }, func(appsvc.UpdateStatus) {}, func(appsvc.UpdateStatus) {})

	p.autoCheck.SetChecked(false)

	_, _, _, autoChecks := up.calls()
	assert.Equal(t, []bool{false}, autoChecks, "SetAutoCheck is called once")
	assert.True(t, p.autoCheck.Checked, "a failed save reverts the box")
	require.Len(t, shown, 1)
	assert.ErrorIs(t, shown[0], saveErr)
}

func TestUpdatesDialogShowsFailure(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()

	st := officialStatus(appsvc.UpdateFailed)
	st.FailedStep, st.Message, st.NextStep = appsvc.UpdateStepCheck, "Could not check for updates.", "Try again later."
	up.set(st)

	text := h.c.updatePanel.status.Text
	assert.Contains(t, text, "check")
	assert.Contains(t, text, "Could not check for updates.")
	assert.Contains(t, text, "Try again later.")
}

func TestUpdateOfferOpensOncePerAttempt(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)
	require.Zero(t, h.dialogs())

	up.set(availableStatus("attempt-1"))
	require.Equal(t, 1, h.dialogs(), "automatic discovery opens the offer")
	up.set(availableStatus("attempt-1"))
	assert.Equal(t, 1, h.dialogs(), "the same attempt opens it once")

	test.Tap(h.button(t, "Later"))
	assert.Zero(t, h.dialogs())
	assert.Equal(t, appsvc.UpdateDeferred, up.Status().State)

	up.set(officialStatus(appsvc.UpdateChecking))
	up.set(availableStatus("attempt-2"))
	assert.Equal(t, 1, h.dialogs(), "a manual check offers it again")
}

func TestUpdateOfferContent(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)

	up.set(availableStatus("attempt-1"))

	assert.Contains(t, h.labels(), "Update available")
	assert.Contains(t, h.labels(), "Installed: v0.6.0")
	assert.Contains(t, h.labels(), "Available: v0.7.0")
	var notes *widget.Entry
	for _, o := range h.overlay() {
		if e, ok := o.(*widget.Entry); ok {
			notes = e
		}
		_, isLink := o.(*widget.Hyperlink)
		assert.False(t, isLink, "notes never become hyperlinks (FR-010)")
	}
	require.NotNil(t, notes)
	assert.Equal(t, "## v0.7.0\nFaster turns. See [notes](https://example.com/notes).\n\n## v0.6.1", notes.Text,
		"plain text, one heading per release, empty notes keep their heading")
	assert.True(t, notes.MultiLine)
	assert.True(t, notes.Disabled(), "read-only")
	assert.True(t, notes.TextStyle.Monospace)
	_, _, accepts, _ := up.calls()
	assert.Empty(t, accepts, "nothing starts before Update now (FR-013)")
}

func TestUpdateOfferEscapeDefers(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)
	up.set(availableStatus("attempt-1"))

	h.pressEscape(t)

	_, defers, accepts, _ := up.calls()
	assert.Equal(t, []string{"attempt-1"}, defers)
	assert.Empty(t, accepts)
	assert.Zero(t, h.dialogs())
	assert.Nil(t, h.w.Canvas().OnTypedKey(), "the window's key handler is restored")
}

// TestUpdateOfferEscapeWithAFocusedButtonDefers covers the keyboard path of
// FR-011: Fyne sends Escape to the focused widget, not to the canvas.
func TestUpdateOfferEscapeWithAFocusedButtonDefers(t *testing.T) {
	for _, focus := range []string{"Later", "Update now"} {
		t.Run(focus, func(t *testing.T) {
			up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
			h := newUpdateHarness(t, up)
			up.set(availableStatus("attempt-1"))
			canvas := h.w.Canvas()
			for canvas.Focused() == nil || canvas.Focused().(*decisionButton).Text != focus {
				canvas.FocusNext()
			}

			canvas.Focused().TypedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})

			_, defers, accepts, _ := up.calls()
			assert.Equal(t, []string{"attempt-1"}, defers)
			assert.Empty(t, accepts)
			assert.Zero(t, h.dialogs())
		})
	}
}

// TestUpdateOfferEscapeOverAnotherDialog checks that Escape belongs to the
// topmost dialog: it never defers an offer hidden under another one.
func TestUpdateOfferEscapeOverAnotherDialog(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)
	up.set(availableStatus("attempt-1"))
	dialog.ShowInformation("Assistant", "Confirm the change?", h.w)

	h.pressEscape(t)

	_, defers, _, _ := up.calls()
	assert.Empty(t, defers)
	assert.Equal(t, 2, h.dialogs(), "the offer stays open")
}

func TestUpdateOfferStaleLaterShowsNoError(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)
	up.set(availableStatus("attempt-1"))
	// The attempt on offer ends while the offer is still open.
	up.set(officialStatus(appsvc.UpdateUpToDate))
	require.Equal(t, 1, h.dialogs())

	test.Tap(h.button(t, "Later"))

	_, defers, _, _ := up.calls()
	assert.Equal(t, []string{"attempt-1"}, defers)
	assert.Zero(t, h.dialogs(), "a stale Later closes the offer without an error")
}

func TestUpdateOfferUpdateNowAccepts(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)
	up.set(availableStatus("attempt-1"))

	test.Tap(h.button(t, "Update now"))

	_, defers, accepts, _ := up.calls()
	assert.Equal(t, []string{"attempt-1"}, accepts)
	assert.Empty(t, defers)
	assert.Zero(t, h.dialogs())
}

func TestUpdatesDialogShowUpdateOpensTheOffer(t *testing.T) {
	deferred := availableStatus("attempt-1")
	deferred.State = appsvc.UpdateDeferred
	up := &fakeUpdater{status: deferred}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()
	p := h.c.updatePanel
	assert.False(t, p.showUpdate.Visible(), "only an available update can be shown")

	// The offer of attempt-2 opened by itself already and was closed.
	h.c.offeredAttemptID = "attempt-2"
	up.set(availableStatus("attempt-2"))
	require.Equal(t, 1, h.dialogs())
	require.True(t, p.showUpdate.Visible())

	test.Tap(p.showUpdate)

	assert.Equal(t, 2, h.dialogs(), "the offer opens over the Updates dialog")
	assert.Contains(t, h.labels(), "Available: v0.7.0")
	test.Tap(h.button(t, "Later"))
	_, defers, _, _ := up.calls()
	assert.Equal(t, []string{"attempt-2"}, defers)
	assert.Equal(t, 1, h.dialogs())
}

func TestUpdateStatusNeverRefreshesTrackerViews(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()

	for _, st := range []appsvc.UpdateStatus{
		officialStatus(appsvc.UpdateChecking),
		availableStatus("attempt-1"),
		officialStatus(appsvc.UpdateDownloading),
		officialStatus(appsvc.UpdateFailed),
		officialStatus(appsvc.UpdateUpToDate),
	} {
		up.set(st)
	}

	assert.Zero(t, h.refreshes, "update events redraw only the UPDATE control and its dialogs")
}

// wantRestartPrompt is the restart dialog's warning for v0.7.0 (FR-018).
const wantRestartPrompt = "v0.7.0 is ready. The tracker will close and start again. " +
	"Unsaved input in open dialogs will be lost. Saved combat state is kept."

func TestRestartDialogOpensOnceWhenReady(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateVerifying)}
	h := newUpdateHarness(t, up)
	require.Zero(t, h.dialogs())

	up.set(readyStatus("attempt-1"))

	require.Equal(t, 1, h.dialogs(), "the restart prompt opens by itself")
	assert.Contains(t, h.labels(), "Restart to update")
	assert.Contains(t, h.labels(), wantRestartPrompt, "it warns about unsaved input (FR-018)")
	h.button(t, "Later")
	h.button(t, "Restart now")

	up.set(readyStatus("attempt-1"))
	assert.Equal(t, 1, h.dialogs(), "it opens once")
	test.Tap(h.button(t, "Later"))
	up.set(readyStatus("attempt-1"))
	assert.Zero(t, h.dialogs(), "after Later only the Updates dialog reopens it")
}

func TestRestartDialogLaterPostpones(t *testing.T) {
	for _, tc := range []struct {
		name    string
		dismiss func(t *testing.T, h *updateHarness)
	}{
		{name: "Later", dismiss: func(t *testing.T, h *updateHarness) { test.Tap(h.button(t, "Later")) }},
		{name: "Escape", dismiss: func(t *testing.T, h *updateHarness) { h.pressEscape(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &fakeUpdater{status: officialStatus(appsvc.UpdateVerifying)}
			h := newUpdateHarness(t, up)
			up.set(readyStatus("attempt-1"))

			tc.dismiss(t, h)

			restarts, postpones := up.restartCalls()
			assert.Equal(t, []string{"attempt-1"}, postpones, "the GM keeps working (FR-017)")
			assert.Empty(t, restarts)
			assert.Zero(t, h.dialogs())
			assert.Nil(t, h.w.Canvas().OnTypedKey(), "the window's key handler is restored")
		})
	}
}

func TestRestartDialogRestartNowRequestsTheRestart(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateVerifying)}
	h := newUpdateHarness(t, up)
	up.set(readyStatus("attempt-1"))

	test.Tap(h.button(t, "Restart now"))

	restarts, postpones := up.restartCalls()
	assert.Equal(t, []string{"attempt-1"}, restarts)
	assert.Empty(t, postpones)
	assert.Zero(t, h.dialogs())
	assert.Equal(t, "UPDATE: RESTARTING", h.c.updateBtn.Text)
}

func TestUpdatesDialogRestartNowButton(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateDownloading)}
	h := newUpdateHarness(t, up)
	h.c.showUpdatesDialog()
	p := h.c.updatePanel
	assert.False(t, p.restart.Visible(), "nothing to restart for yet")

	up.set(readyStatus("attempt-1"))
	require.Equal(t, 2, h.dialogs(), "the restart prompt opens over the Updates dialog")
	test.Tap(h.button(t, "Later"))
	require.Equal(t, 1, h.dialogs())
	require.True(t, p.restart.Visible())
	assert.Equal(t, "Restart now…", p.restart.Text)
	assert.False(t, p.showUpdate.Visible())

	test.Tap(p.restart)

	require.Equal(t, 2, h.dialogs(), "the GM reopens the prompt from the Updates dialog")
	assert.Contains(t, h.labels(), wantRestartPrompt)
	test.Tap(h.button(t, "Restart now"))
	restarts, postpones := up.restartCalls()
	assert.Equal(t, []string{"attempt-1"}, restarts)
	assert.Equal(t, []string{"attempt-1"}, postpones)
	assert.False(t, p.restart.Visible(), "hidden while applying")
}

func TestUpdatesDialogShowsASuccessfulUpdate(t *testing.T) {
	updated := func(st appsvc.UpdateStatus) appsvc.UpdateStatus {
		st.LastOutcome = &appsvc.UpdateOutcome{FromVersion: "v0.5.0", ToVersion: "v0.6.0", Succeeded: true}
		return st
	}

	t.Run("known when the dialog opens", func(t *testing.T) {
		up := &fakeUpdater{status: updated(officialStatus(appsvc.UpdateUpToDate))}
		h := newUpdateHarness(t, up)

		h.c.showUpdatesDialog()

		text := h.c.updatePanel.status.Text
		assert.Contains(t, text, "Updated from v0.5.0 to v0.6.0")
		assert.Contains(t, text, "Up to date", "the current state stays visible")
		assert.Equal(t, 1, h.dialogs(), "a success opens no dialog of its own")
	})

	t.Run("arrives while the dialog is open", func(t *testing.T) {
		up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
		h := newUpdateHarness(t, up)
		h.c.showUpdatesDialog()
		require.NotContains(t, h.c.updatePanel.status.Text, "Updated from")

		up.set(updated(officialStatus(appsvc.UpdateIdle)))

		assert.Contains(t, h.c.updatePanel.status.Text, "Updated from v0.5.0 to v0.6.0")
		assert.Equal(t, 1, h.dialogs())
		assert.Zero(t, h.refreshes, "the outcome redraws only the update surfaces")
	})
}

func TestStartedHookRunsOnStartedBeforeTheAutomaticCheck(t *testing.T) {
	var order []string
	up := &fakeUpdater{
		status:                officialStatus(appsvc.UpdateIdle),
		onStartAutomaticCheck: func() { order = append(order, "check") },
	}
	started := startedHook(t.Context(), Options{Updates: up, OnStarted: func() { order = append(order, "started") }},
		func() { order = append(order, "window") })

	started()
	started()

	assert.Equal(t, []string{"started", "window", "check"}, order, "once, the health signal first (R11)")

	assert.NotPanics(t, startedHook(t.Context(), Options{}, func() {}), "both are optional")
	calls := 0
	startedHook(t.Context(), Options{OnStarted: func() { calls++ }}, func() {})()
	assert.Equal(t, 1, calls, "OnStarted runs without an updater")
}

func TestBackgroundCheckFailureOpensNoDialog(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateChecking)}
	h := newUpdateHarness(t, up)
	h.c.onWindowStarted()

	up.set(failedStatus("attempt-1", appsvc.UpdateStepCheck, "Could not reach the release service.", "Try again later."))

	assert.Equal(t, "UPDATE: FAILED", h.c.updateBtn.Text)
	assert.Equal(t, widget.HighImportance, h.c.updateBtn.Importance)
	assert.Zero(t, h.dialogs(), "only the header and the Updates dialog show it (FR-027)")
	h.c.showUpdatesDialog()
	text := h.c.updatePanel.status.Text
	assert.Contains(t, text, "check")
	assert.Contains(t, text, "Could not reach the release service.")
	assert.Contains(t, text, "Try again later.")
}

func TestFailureAfterAcceptShowsANotice(t *testing.T) {
	for _, tc := range []struct {
		step          appsvc.UpdateFailedStep
		message, next string
	}{
		{
			step:    appsvc.UpdateStepPrepare,
			message: "The tracker folder is not writable, so the tracker cannot replace itself there.",
			next:    "Download the new version manually from the releases page.",
		},
		{step: appsvc.UpdateStepDownload, message: "The update could not be downloaded.", next: "Try again later."},
		{step: appsvc.UpdateStepVerify, message: "The downloaded file did not match the release and was removed.", next: "Try again later."},
	} {
		t.Run(string(tc.step), func(t *testing.T) {
			up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
			h := newUpdateHarness(t, up)
			running := readyStatus("attempt-1")
			running.State = appsvc.UpdateDownloading
			up.set(running)
			require.Zero(t, h.dialogs())

			up.set(failedStatus("attempt-1", tc.step, tc.message, tc.next))

			require.Equal(t, 1, h.dialogs(), "the failure of an accepted update is reported (contracts/desktop-ui.md §5)")
			assert.Contains(t, h.labels(), "Update failed")
			notice := h.labelContaining(t, tc.message)
			assert.Contains(t, notice, string(tc.step), "the notice names the step")
			assert.Contains(t, notice, tc.next, "and the next step")
			assert.Equal(t, "UPDATE: FAILED", h.c.updateBtn.Text)

			up.set(failedStatus("attempt-1", tc.step, tc.message, tc.next))
			assert.Equal(t, 1, h.dialogs(), "once per attempt")
			test.Tap(h.button(t, "OK"))
			assert.Zero(t, h.dialogs())
			up.set(failedStatus("attempt-1", tc.step, tc.message, tc.next))
			assert.Zero(t, h.dialogs(), "a closed notice stays closed")

			up.set(failedStatus("attempt-2", tc.step, tc.message, tc.next))
			assert.Equal(t, 1, h.dialogs(), "a later attempt that fails is reported again")
			assert.Zero(t, h.refreshes, "a failure redraws only the update surfaces")
		})
	}
}

func TestFailedUpdateIsReportedOnceAfterStart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome appsvc.UpdateOutcome
		want    []string
	}{
		{
			name: "rolled back",
			outcome: appsvc.UpdateOutcome{
				FromVersion: "v0.6.0", ToVersion: "v0.7.0",
				FailedStep: appsvc.UpdateStepStart, NextStep: appsvc.UpdateNextRetryLater,
			},
			want: []string{"start"},
		},
		{
			name: "restore by hand",
			outcome: appsvc.UpdateOutcome{
				FromVersion: "v0.6.0", ToVersion: "v0.7.0",
				FailedStep: appsvc.UpdateStepRecovery, NextStep: appsvc.UpdateNextManualRestore,
			},
			want: []string{"recovery", "docs/self-update.md"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message, next := tc.outcome.FailureText()
			want := append([]string{"v0.6.0", "v0.7.0", message, next}, tc.want...)
			up := &fakeUpdater{status: withOutcome(officialStatus(appsvc.UpdateIdle), tc.outcome)}
			h := newUpdateHarness(t, up)
			require.Zero(t, h.dialogs(), "nothing opens before the main window has started")

			h.c.onWindowStarted()

			require.Equal(t, 1, h.dialogs(), "the restored version reports the failed update (FR-024)")
			assert.Contains(t, h.labels(), "Update failed")
			notice := h.labelContaining(t, "v0.7.0")
			for _, s := range want {
				assert.Contains(t, notice, s)
			}

			h.c.onWindowStarted()
			up.set(up.Status())
			assert.Equal(t, 1, h.dialogs(), "it is shown once")
			test.Tap(h.button(t, "OK"))
			up.set(up.Status())
			assert.Zero(t, h.dialogs(), "it is shown once per launch")

			h.c.showUpdatesDialog()
			status := h.c.updatePanel.status.Text
			for _, s := range want {
				assert.Contains(t, status, s, "the Updates dialog keeps the notice (contracts/desktop-ui.md §2)")
			}
			assert.Contains(t, status, "Not checked yet", "the current state stays visible")
		})
	}
}

func TestFailedUpdateArrivingAfterStartIsReported(t *testing.T) {
	up := &fakeUpdater{status: officialStatus(appsvc.UpdateIdle)}
	h := newUpdateHarness(t, up)
	h.c.onWindowStarted()
	require.Zero(t, h.dialogs())

	up.set(withOutcome(officialStatus(appsvc.UpdateIdle), appsvc.UpdateOutcome{
		FromVersion: "v0.6.0", ToVersion: "v0.7.0", FailedStep: appsvc.UpdateStepStart, NextStep: appsvc.UpdateNextRetryLater,
	}))

	assert.Equal(t, 1, h.dialogs())
	assert.Contains(t, h.labels(), "Update failed")
}

func TestSuccessfulUpdateOpensNoNotice(t *testing.T) {
	up := &fakeUpdater{status: withOutcome(officialStatus(appsvc.UpdateIdle),
		appsvc.UpdateOutcome{FromVersion: "v0.5.0", ToVersion: "v0.6.0", Succeeded: true})}
	h := newUpdateHarness(t, up)

	h.c.onWindowStarted()

	assert.Zero(t, h.dialogs(), "a success shows only in the Updates dialog")
}

func TestWindowStartedWithoutAnUpdater(t *testing.T) {
	h := newUpdateHarness(t, nil)

	assert.NotPanics(t, h.c.onWindowStarted)
	assert.Zero(t, h.dialogs())
}
