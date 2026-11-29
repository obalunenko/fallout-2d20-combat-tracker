package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/obalunenko/fallout/internal/domain"
)

// updateCheckTimeout bounds one check, so that a manual check reports its
// result in time (SC-005, R15).
const updateCheckTimeout = 15 * time.Second

// updateProgressInterval is the shortest time between two published download
// progress events (R13).
const updateProgressInterval = 100 * time.Millisecond

// GM-readable texts of the unavailable state (FR-012, FR-014).
const (
	updateMsgUnofficial   = "Updates are available only for official release builds."
	updateMsgNoUpdatePath = "No update path for this system"
	updateMsgDisabled     = "Updates are unavailable in this launch."
)

// UpdateServiceConfig wires the collaborators of an UpdateService.
type UpdateServiceConfig struct {
	Build    InstalledBuild
	Source   ReleaseSource
	Stager   UpdateStager
	Journal  UpdateJournal
	Settings UpdateSettingsRepository
	// Quit asks the desktop app to quit after the GM approved the restart.
	Quit func()
	// NewAttemptID returns a new attempt ID. Nil means random 128-bit hex.
	NewAttemptID func() string
	// TrialAttemptID is the attempt ID of a trial launch, the first start of
	// a new version under the apply protocol. It is empty otherwise.
	TrialAttemptID string
	// Disabled keeps updates unavailable for this launch, for example when
	// cmd cannot resolve the executable's path. cmd logs the reason.
	Disabled bool
	// Logf receives diagnostics. They never hold secrets or tracker data
	// (FR-028).
	Logf func(format string, args ...any)
}

// UpdateService runs self-update for one launch: discovery, the GM's
// decisions, and staging of the new executable. It implements Updater.
// Load, ConfirmStarted, CompleteTrial, and Shutdown are for cmd only.
type UpdateService struct {
	cfg UpdateServiceConfig
	// now is the clock of the progress throttle.
	now func() time.Time

	// bgCtx scopes the background work that Accept starts. discardPending
	// cancels it under mu; once it is cancelled, no attempt starts or
	// publishes a status.
	bgCtx    context.Context
	bgCancel context.CancelFunc
	// work tracks the attempt goroutine that Accept starts.
	work sync.WaitGroup

	// autoCheck makes StartAutomaticCheck run at most once per launch.
	autoCheck sync.Once
	// settingsMu keeps the saved setting and UpdateStatus.AutoCheck in the
	// same order when SetAutoCheck calls overlap.
	settingsMu sync.Mutex

	// notifyMu serializes transitions and their listener calls, so that
	// listeners see snapshots in revision order.
	notifyMu sync.Mutex

	mu           sync.Mutex
	status       UpdateStatus
	listeners    []updateListener
	lastListener int
	// candidate is the release offered by the current attempt. It is set
	// together with the available state.
	candidate UpdateCandidate
	// staged is the verified executable of the current attempt. It is set
	// together with the ready-to-restart state, and nil otherwise.
	staged *StagedUpdate
}

// NewUpdateService builds the service in its initial state. It has no side
// effects: no network, file, or database access.
func NewUpdateService(cfg UpdateServiceConfig) *UpdateService {
	if cfg.Quit == nil {
		cfg.Quit = func() {}
	}
	if cfg.NewAttemptID == nil {
		cfg.NewAttemptID = newUpdateAttemptID
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	s := &UpdateService{cfg: cfg, now: time.Now, bgCtx: bgCtx, bgCancel: bgCancel}
	s.status = UpdateStatus{
		State:     UpdateIdle,
		Installed: cfg.Build.Version,
		Official:  cfg.Build.Official,
		AutoCheck: domain.DefaultUpdateSettings().AutoCheck,
	}
	switch {
	case !cfg.Build.Official:
		s.status.State = UpdateUnavailable
		s.status.Message = updateMsgUnofficial
	case cfg.Build.AssetName() == "":
		s.status.State = UpdateUnavailable
		s.status.Message = updateMsgNoUpdatePath
	case cfg.Disabled:
		s.status.State = UpdateUnavailable
		s.status.Message = updateMsgDisabled
	}
	return s
}

// updateListener is a function registered with OnStatusChange.
type updateListener struct {
	id int
	fn func(UpdateStatus)
}

// Load reads the automatic-check setting and the outcome of the previous
// update attempt. A missing setting means automatic checks are on. When the
// setting cannot be read, automatic checks stay off for this launch and the
// error is returned. A journal error is only logged: the outcome is a notice,
// and the tracker starts without it (FR-027).
func (s *UpdateService) Load(ctx context.Context) error {
	settingsCtx, cancel := context.WithTimeout(ctx, defaultOperationTimeout)
	settings, found, err := s.cfg.Settings.GetUpdateSettings(settingsCtx)
	cancel()
	switch {
	case err != nil:
		settings = domain.UpdateSettings{AutoCheck: false}
	case !found:
		settings = domain.DefaultUpdateSettings()
	}
	outcome := s.takeOutcome(ctx)
	_ = s.transition(func(st *UpdateStatus) error {
		st.AutoCheck = settings.AutoCheck
		if outcome != nil && st.LastOutcome == nil {
			st.LastOutcome = outcome
		}
		return nil
	})
	return err
}

// takeOutcome returns the outcome the journal reports for this launch, or
// nil. An unofficial build leaves the journal alone: it shares the
// configuration folder with an installed official build, whose outcome it
// must not consume.
func (s *UpdateService) takeOutcome(ctx context.Context) *UpdateOutcome {
	if s.cfg.Journal == nil || !s.cfg.Build.Official {
		return nil
	}
	outcome, ok, err := s.cfg.Journal.TakeOutcome(ctx, s.cfg.Build.Version, s.cfg.TrialAttemptID)
	if err != nil {
		s.cfg.Logf("update outcome journal error: cause=%q", updateLogCause(err))
	}
	if !ok {
		return nil
	}
	return &outcome
}

// Status returns the current snapshot. Its Changelog and LastOutcome are
// shared and must not be modified.
func (s *UpdateService) Status() UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// OnStatusChange registers fn to run after every visible transition, with the
// new snapshot, until unsubscribe is called. fn runs on the goroutine that
// made the change, outside the service lock. It must not call methods that
// change the status, nor unsubscribe. Once unsubscribe returns, fn does not
// run again.
func (s *UpdateService) OnStatusChange(fn func(UpdateStatus)) (unsubscribe func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastListener++
	id := s.lastListener
	s.listeners = append(s.listeners, updateListener{id: id, fn: fn})
	return func() {
		// notifyMu waits for a notification in progress.
		s.notifyMu.Lock()
		defer s.notifyMu.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.listeners = slices.DeleteFunc(s.listeners, func(l updateListener) bool { return l.id == id })
	}
}

// StartAutomaticCheck starts the check of this launch in the background
// (FR-001, FR-004). It runs at most once per launch and does nothing when
// automatic checks are off or updates are unavailable, so no request is made
// (SC-003).
func (s *UpdateService) StartAutomaticCheck(ctx context.Context) {
	s.autoCheck.Do(func() {
		// Unavailable covers unofficial builds and unsupported platforms.
		if st := s.Status(); !st.AutoCheck || st.State == UpdateUnavailable {
			return
		}
		go func() {
			// A busy service has a check running already.
			_ = s.CheckNow(ctx)
		}()
	})
}

// CheckNow checks for an update and waits for the result: up-to-date,
// available, or failed at the check step (FR-003). The result is reported in
// the status, so CheckNow returns nil once the check ran, whatever its
// result. It returns ErrUpdateBusy, and starts nothing, while a check or an
// attempt is running and when updates are unavailable (FR-019).
func (s *UpdateService) CheckNow(ctx context.Context) error {
	var attemptID string
	err := s.transition(func(st *UpdateStatus) error {
		switch st.State {
		case UpdateIdle, UpdateUpToDate, UpdateDeferred, UpdateAvailable, UpdateFailed:
		default:
			return ErrUpdateBusy
		}
		attemptID = s.cfg.NewAttemptID()
		// A new check starts a new attempt and clears the previous result.
		*st = UpdateStatus{
			AttemptID:   attemptID,
			State:       UpdateChecking,
			Installed:   st.Installed,
			Official:    st.Official,
			AutoCheck:   st.AutoCheck,
			LastOutcome: st.LastOutcome,
		}
		s.candidate = UpdateCandidate{}
		return nil
	})
	if err != nil {
		return err
	}

	candidate, found, checkErr := s.findCandidate(ctx, attemptID)
	if checkErr != nil {
		s.cfg.Logf("update check failed: attempt=%s step=%s cause=%q", attemptID, UpdateStepCheck, updateLogCause(checkErr))
	}
	// The check owns the attempt until it reports, so the decision guard
	// fails only if the attempt was abandoned.
	_ = s.transition(func(st *UpdateStatus) error {
		if err := checkDecision(st, attemptID, UpdateChecking); err != nil {
			return err
		}
		switch {
		case checkErr != nil:
			failStatus(st, UpdateStepCheck, checkErr)
		case !found:
			st.State = UpdateUpToDate
		default:
			st.State = UpdateAvailable
			st.Available = candidate.Version
			st.Changelog = candidate.Changelog
			s.candidate = candidate
		}
		return nil
	})
	return nil
}

// findCandidate lists the releases and selects the update for this build.
// Releases skipped for breaking the release contract are logged (FR-007).
func (s *UpdateService) findCandidate(ctx context.Context, attemptID string) (UpdateCandidate, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()
	releases, err := s.cfg.Source.ListReleases(ctx)
	if err != nil {
		return UpdateCandidate{}, false, err
	}
	candidate, found, skipped := SelectCandidate(s.cfg.Build, releases)
	for _, err := range skipped {
		s.cfg.Logf("update release skipped: attempt=%s reason=%q", attemptID, err.Error())
	}
	return candidate, found, nil
}

// Defer keeps the current version for this run (FR-011). The release stays
// remembered, so a manual check offers it again. It returns
// ErrUpdateStaleDecision unless attemptID is the attempt on offer.
func (s *UpdateService) Defer(attemptID string) error {
	return s.transition(func(st *UpdateStatus) error {
		if err := checkDecision(st, attemptID, UpdateAvailable); err != nil {
			return err
		}
		st.State = UpdateDeferred
		return nil
	})
}

// Accept starts the attempt on offer in the background (FR-013): preparing,
// downloading with progress, verifying, and then ready-to-restart (FR-016).
// It returns ErrUpdateBusy while attemptID is already running (FR-019), and
// ErrUpdateStaleDecision unless attemptID is the attempt on offer.
func (s *UpdateService) Accept(attemptID string) error {
	var candidate UpdateCandidate
	err := s.transition(func(st *UpdateStatus) error {
		if attemptID == st.AttemptID && attemptRunning(st.State) {
			return ErrUpdateBusy
		}
		if err := checkDecision(st, attemptID, UpdateAvailable); err != nil {
			return err
		}
		if s.bgCtx.Err() != nil {
			return ErrUpdateStaleDecision
		}
		st.State = UpdatePreparing
		candidate = s.candidate
		// Add runs under mu, as discardPending's cancel does, so its Wait
		// covers every attempt that started.
		s.work.Add(1)
		return nil
	})
	if err != nil {
		return err
	}
	go func() {
		defer s.work.Done()
		s.runAttempt(attemptID, candidate)
	}()
	return nil
}

// runAttempt prepares, downloads, and verifies candidate for attemptID under
// bgCtx. A Stage error that wraps ErrAssetUnverified fails the verify step;
// any other fails the download step.
func (s *UpdateService) runAttempt(attemptID string, candidate UpdateCandidate) {
	if err := s.cfg.Stager.CheckInstallable(s.bgCtx); err != nil {
		s.failAttempt(attemptID, UpdateStepPrepare, err)
		return
	}
	asset := candidate.Asset
	throttle := &progressThrottle{now: s.now, lastAt: s.now()}
	if !s.advanceAttempt(attemptID, func(st *UpdateStatus) {
		st.State = UpdateDownloading
		st.BytesDone, st.BytesTotal = 0, asset.Size
	}, UpdatePreparing) {
		return
	}
	staged, err := s.cfg.Stager.Stage(s.bgCtx, asset, func(done, total int64) {
		s.reportProgress(attemptID, throttle, done, total)
	})
	if err != nil {
		step := UpdateStepDownload
		if errors.Is(err, ErrAssetUnverified) {
			step = UpdateStepVerify
		}
		s.failAttempt(attemptID, step, err)
		return
	}
	staged.AttemptID, staged.FromVersion, staged.ToVersion = attemptID, s.cfg.Build.Version, candidate.Version
	if !s.advanceAttempt(attemptID, func(st *UpdateStatus) {
		st.State = UpdateReadyToRestart
		s.staged = &staged
	}, UpdateDownloading, UpdateVerifying) {
		// discardPending ran meanwhile, so the file is still ours to remove.
		s.discard(staged)
	}
}

// reportProgress publishes download progress through throttle. The final
// event is always published and starts verifying: the stager has hashed
// every byte by then and only compares the digest and renames the file.
func (s *UpdateService) reportProgress(attemptID string, throttle *progressThrottle, done, total int64) {
	final := total > 0 && done >= total
	if !throttle.due(done, total, final) {
		return
	}
	s.advanceAttempt(attemptID, func(st *UpdateStatus) {
		st.BytesDone, st.BytesTotal = done, total
	}, UpdateDownloading)
	if final {
		s.advanceAttempt(attemptID, func(st *UpdateStatus) { st.State = UpdateVerifying }, UpdateDownloading)
	}
}

// failAttempt reports the failure of attemptID at step. A failure caused by
// discardPending is only logged.
func (s *UpdateService) failAttempt(attemptID string, step UpdateFailedStep, err error) {
	if s.bgCtx.Err() != nil {
		s.cfg.Logf("update attempt discarded: attempt=%s step=%s", attemptID, step)
		return
	}
	s.cfg.Logf("update attempt failed: attempt=%s step=%s cause=%q", attemptID, step, updateLogCause(err))
	s.advanceAttempt(attemptID, func(st *UpdateStatus) {
		failStatus(st, step, err)
	}, UpdatePreparing, UpdateDownloading, UpdateVerifying)
}

// advanceAttempt applies change when attemptID is the current attempt and in
// one of states, and reports whether it did. After discardPending it applies
// nothing.
func (s *UpdateService) advanceAttempt(attemptID string, change func(st *UpdateStatus), states ...UpdateState) bool {
	err := s.transition(func(st *UpdateStatus) error {
		if err := checkDecision(st, attemptID, states...); err != nil {
			return err
		}
		if err := s.bgCtx.Err(); err != nil {
			return err
		}
		change(st)
		return nil
	})
	return err == nil
}

// PostponeRestart keeps the staged update for the rest of the run, so that
// the GM can restart later without downloading again (FR-017). It returns
// ErrUpdateStaleDecision unless attemptID is ready to restart.
func (s *UpdateService) PostponeRestart(attemptID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return checkDecision(&s.status, attemptID, UpdateReadyToRestart)
}

// RequestRestart marks attemptID applying and then calls the quit hook. The
// desktop app quits through its ordered shutdown, and cmd applies
// Shutdown afterwards (FR-020). It returns ErrUpdateStaleDecision unless
// attemptID is ready to restart, so the quit hook runs once.
func (s *UpdateService) RequestRestart(attemptID string) error {
	err := s.transition(func(st *UpdateStatus) error {
		if err := checkDecision(st, attemptID, UpdateReadyToRestart); err != nil {
			return err
		}
		if s.bgCtx.Err() != nil {
			return ErrUpdateStaleDecision
		}
		st.State = UpdateApplying
		return nil
	})
	if err != nil {
		return err
	}
	s.cfg.Quit()
	return nil
}

// Shutdown ends the update work of this launch once the app has quit. When
// the GM approved the restart, it returns the staged update, which cmd
// applies after the shutdown (FR-020). Otherwise it discards the pending work
// (FR-017) and returns false.
func (s *UpdateService) Shutdown() (StagedUpdate, bool) {
	if staged, ok := s.pendingApply(); ok {
		return staged, true
	}
	s.discardPending()
	return StagedUpdate{}, false
}

// pendingApply returns the staged update once the GM has approved the
// restart.
func (s *UpdateService) pendingApply() (StagedUpdate, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State != UpdateApplying || s.staged == nil {
		return StagedUpdate{}, false
	}
	return *s.staged, true
}

// discardPending ends the update work of a run that quits without applying
// an update (FR-017). It cancels a running preparation, download, or
// verification, waits until the stager has removed its files, and removes a
// staged executable. Afterwards no attempt starts or publishes a status; a
// check that is running still reports its result. When the GM has approved
// the restart, it changes nothing, so that cmd can apply the staged update.
func (s *UpdateService) discardPending() {
	s.mu.Lock()
	if s.status.State == UpdateApplying {
		s.mu.Unlock()
		return
	}
	s.bgCancel()
	s.mu.Unlock()

	s.work.Wait()

	s.mu.Lock()
	staged := s.staged
	s.staged = nil
	s.mu.Unlock()
	if staged != nil {
		s.discard(*staged)
	}
}

// discard removes a staged executable. A failure is only logged: the stager
// removes a leftover file on the next attempt.
func (s *UpdateService) discard(staged StagedUpdate) {
	if err := s.cfg.Stager.Discard(staged); err != nil {
		s.cfg.Logf("update discard failed: attempt=%s cause=%q", staged.AttemptID, updateLogCause(err))
	}
}

// ConfirmStarted reports the success of an update to this launch's version
// that no trial reported healthy, for example after a power loss right after
// the swap. The journal counts it only now that the main window has started
// (FR-023). cmd calls it once from the started hook of a launch that is not
// a trial. It reads and writes files, so it must not run on the UI goroutine.
func (s *UpdateService) ConfirmStarted() {
	if s.cfg.Journal == nil || !s.cfg.Build.Official || s.cfg.TrialAttemptID != "" {
		return
	}
	outcome, ok, err := s.cfg.Journal.ConfirmStarted(s.cfg.Build.Version)
	if err != nil {
		s.cfg.Logf("update outcome journal error: cause=%q", updateLogCause(err))
	}
	if ok {
		s.CompleteTrial(outcome)
	}
}

// CompleteTrial records the outcome of the update that started this launch,
// once the trial side has finished it (R11). It sets LastOutcome only while
// it is empty, so a second call changes nothing.
func (s *UpdateService) CompleteTrial(outcome UpdateOutcome) {
	_ = s.transition(func(st *UpdateStatus) error {
		if st.LastOutcome != nil {
			return errUpdateOutcomeSet
		}
		st.LastOutcome = &outcome
		return nil
	})
}

// errUpdateOutcomeSet aborts a transition that would replace LastOutcome.
var errUpdateOutcomeSet = errors.New("update outcome already set")

// SetAutoCheck saves whether automatic checks run at startup (FR-002). A
// check that is running already finishes. When the save fails, nothing
// changes.
func (s *UpdateService) SetAutoCheck(ctx context.Context, on bool) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, defaultOperationTimeout)
	defer cancel()
	if err := s.cfg.Settings.SaveUpdateSettings(ctx, domain.UpdateSettings{AutoCheck: on}); err != nil {
		return err
	}
	return s.transition(func(st *UpdateStatus) error {
		st.AutoCheck = on
		return nil
	})
}

// transition applies change to a copy of the status and, when change
// succeeds, stores it under a new revision and notifies the listeners. When
// change returns an error, nothing changes and no listener runs. change must
// replace the Changelog and LastOutcome values, never modify them in place.
func (s *UpdateService) transition(change func(st *UpdateStatus) error) error {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()

	s.mu.Lock()
	next := s.status
	if err := change(&next); err != nil {
		s.mu.Unlock()
		return err
	}
	next.Revision = s.status.Revision + 1
	s.status = next
	listeners := slices.Clone(s.listeners)
	s.mu.Unlock()

	for _, l := range listeners {
		l.fn(next)
	}
	return nil
}

// attemptRunning reports whether state belongs to an accepted attempt.
func attemptRunning(state UpdateState) bool {
	switch state {
	case UpdatePreparing, UpdateDownloading, UpdateVerifying, UpdateReadyToRestart, UpdateApplying:
		return true
	default:
		return false
	}
}

// checkDecision reports ErrUpdateStaleDecision unless st is in one of states
// and attemptID is its current attempt.
func checkDecision(st *UpdateStatus, attemptID string, states ...UpdateState) error {
	if attemptID == "" || attemptID != st.AttemptID || !slices.Contains(states, st.State) {
		return ErrUpdateStaleDecision
	}
	return nil
}

// failStatus moves st to failed at step, with the fixed text that the
// failure table gives for step and err. err itself never reaches the status
// (FR-028).
func failStatus(st *UpdateStatus, step UpdateFailedStep, err error) {
	f := lookupUpdateFailure(step, err)
	st.State = UpdateFailed
	st.FailedStep = step
	st.Message = f.message
	st.NextStep = updateNextStepText[f.next]
	st.BytesDone, st.BytesTotal = 0, 0
}

// FailureText returns the fixed GM text of a failed outcome and its next
// step, from the table that failed statuses use (FR-028). The recorded next
// step wins over the table's. Both are empty for a successful outcome.
func (o UpdateOutcome) FailureText() (message, nextStep string) {
	if o.Succeeded {
		return "", ""
	}
	f := lookupUpdateFailure(o.FailedStep, nil)
	next, ok := updateNextStepText[o.NextStep]
	if !ok {
		next = updateNextStepText[f.next]
	}
	return f.message, next
}

// updateNextStepText is the GM text of each next-step code.
var updateNextStepText = map[string]string{
	UpdateNextRetryLater:     "Try again later.",
	UpdateNextManualDownload: "Download the new version manually from the releases page.",
	UpdateNextManualRestore:  "Restore the previous version by hand as described in docs/self-update.md.",
}

// updateFailure is a row of the failure table: the GM text and next-step
// code of a failure at step whose error wraps cause. A nil cause matches any
// error.
type updateFailure struct {
	step    UpdateFailedStep
	cause   error
	message string
	next    string
}

// updateFailures is the failure table (FR-028,
// contracts/update-apply-protocol.md §6). The first matching row wins, so
// every step ends with a row without a cause.
var updateFailures = []updateFailure{
	{UpdateStepCheck, ErrReleaseRateLimited, "The GitHub rate limit for update checks was reached.", UpdateNextRetryLater},
	{UpdateStepCheck, ErrReleaseUnavailable, "Could not reach the release service. The computer may be offline, or GitHub is unavailable.", UpdateNextRetryLater},
	{UpdateStepCheck, ErrReleaseMalformed, "The release service sent a release list the tracker could not read.", UpdateNextRetryLater},
	{UpdateStepCheck, nil, "Could not check for updates.", UpdateNextRetryLater},
	{UpdateStepPrepare, ErrInstallNotWritable, "The tracker folder is not writable, so the tracker cannot replace itself there.", UpdateNextManualDownload},
	{UpdateStepPrepare, ErrDataNotBackupable, "The tracker data is not a plain file, so it cannot be backed up before an update.", UpdateNextManualDownload},
	{UpdateStepPrepare, nil, "The update could not be prepared.", UpdateNextRetryLater},
	{UpdateStepDownload, nil, "The update could not be downloaded.", UpdateNextRetryLater},
	{UpdateStepVerify, nil, "The downloaded file did not match the release and was removed.", UpdateNextRetryLater},
	{UpdateStepApply, nil, "The update could not be installed. The previous version is still installed.", UpdateNextRetryLater},
	{UpdateStepStart, nil, "The new version did not start. The previous version and its data were restored.", UpdateNextRetryLater},
	{UpdateStepRecovery, nil, "The previous version could not be restored automatically.", UpdateNextManualRestore},
}

// lookupUpdateFailure returns the row of the failure table for a failure at
// step caused by err.
func lookupUpdateFailure(step UpdateFailedStep, err error) updateFailure {
	for _, f := range updateFailures {
		if f.step == step && (f.cause == nil || errors.Is(err, f.cause)) {
			return f
		}
	}
	return updateFailure{step: step, message: "The update failed.", next: UpdateNextRetryLater}
}

// updateLogCauses are the error classes that diagnostics name.
var updateLogCauses = []error{
	ErrReleaseRateLimited, ErrReleaseUnavailable, ErrReleaseMalformed,
	ErrInstallNotWritable, ErrDataNotBackupable, ErrAssetUnverified,
	context.DeadlineExceeded, context.Canceled, fs.ErrPermission, fs.ErrNotExist,
}

// updateLogCause names the classes of err for a diagnostic. Adapter errors
// can carry URLs, paths, and response text, so their own text is never logged
// (FR-028, SC-016).
func updateLogCause(err error) string {
	var names []string
	for _, c := range updateLogCauses {
		if errors.Is(err, c) {
			names = append(names, c.Error())
		}
	}
	if len(names) == 0 {
		return "unclassified"
	}
	return strings.Join(names, "; ")
}

// newUpdateAttemptID returns a random 128-bit hex ID.
func newUpdateAttemptID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails.
	return hex.EncodeToString(b[:])
}

// progressThrottle limits download progress events to one per
// updateProgressInterval or 1 % of the file, whichever comes later (R13).
type progressThrottle struct {
	now func() time.Time

	mu       sync.Mutex
	lastAt   time.Time
	lastDone int64
}

// due reports whether the event for done of total is published, and records
// it when it is. A final event is always due.
func (p *progressThrottle) due(done, total int64, final bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := p.now()
	if !final && (at.Sub(p.lastAt) < updateProgressInterval || (done-p.lastDone)*100 < total) {
		return false
	}
	p.lastAt, p.lastDone = at, done
	return true
}
