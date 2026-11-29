package app

import (
	"context"
	"errors"
)

// InstalledBuild identifies the running executable for self-update (R3).
type InstalledBuild struct {
	// Version is the canonical "vX.Y.Z[-pre]" form, or "" for a development
	// build.
	Version string
	// Official is true only for builds made by the tag release workflow:
	// distribution "github-release" and a valid SemVer version.
	Official bool
	// OS and Arch are runtime.GOOS and runtime.GOARCH.
	OS, Arch string
}

// Release is one published release as the ReleaseSource returns it.
type Release struct {
	// Tag is the raw tag, for example "v0.7.0".
	Tag   string
	Draft bool
	// Prerelease is the provider flag. Channel eligibility uses the SemVer
	// suffix instead (FR-006).
	Prerelease bool
	// Notes is the raw release body.
	Notes  string
	Assets []ReleaseAsset
}

// ReleaseAsset is one file of a release.
type ReleaseAsset struct {
	Name string
	Size int64
	// State must be "uploaded".
	State string
	// Digest must be "sha256:<64 lowercase hex>".
	Digest string
	// URL is the download URL,
	// https://github.com/{owner}/{repo}/releases/download/{tag}/{name}.
	URL string
}

// UpdateCandidate is the newest eligible release for this computer.
type UpdateCandidate struct {
	// Version is canonical.
	Version string
	// Asset is exactly the file for this computer.
	Asset ReleaseAsset
	// Changelog lists the releases in (installed, Version], newest first
	// (FR-009).
	Changelog []ChangelogEntry
}

// ChangelogEntry is the bounded, plain-text notes of one release (R14).
type ChangelogEntry struct {
	Version string
	Notes   string
}

// UpdateState is the state of the self-update state machine (data-model §4).
type UpdateState string

const (
	UpdateUnavailable    UpdateState = "unavailable"
	UpdateIdle           UpdateState = "idle"
	UpdateChecking       UpdateState = "checking"
	UpdateUpToDate       UpdateState = "up-to-date"
	UpdateAvailable      UpdateState = "available"
	UpdateDeferred       UpdateState = "deferred"
	UpdatePreparing      UpdateState = "preparing"
	UpdateDownloading    UpdateState = "downloading"
	UpdateVerifying      UpdateState = "verifying"
	UpdateReadyToRestart UpdateState = "ready-to-restart"
	UpdateApplying       UpdateState = "applying"
	UpdateFailed         UpdateState = "failed"
)

// UpdateFailedStep names the step an update failed at (FR-028).
type UpdateFailedStep string

const (
	UpdateStepCheck    UpdateFailedStep = "check"
	UpdateStepDownload UpdateFailedStep = "download"
	UpdateStepVerify   UpdateFailedStep = "verify"
	UpdateStepPrepare  UpdateFailedStep = "prepare"
	UpdateStepApply    UpdateFailedStep = "apply"
	UpdateStepStart    UpdateFailedStep = "start"
	UpdateStepRecovery UpdateFailedStep = "recovery"
)

// Next-step codes of an UpdateOutcome. They are apply protocol v1
// identifiers, so they never change.
const (
	UpdateNextRetryLater     = "retry-later"
	UpdateNextManualDownload = "manual-download"
	UpdateNextManualRestore  = "manual-restore"
)

// UpdateStatus is a snapshot of the self-update state for the desktop app
// (R13).
type UpdateStatus struct {
	// Revision increases on every visible transition.
	Revision uint64
	// AttemptID identifies the current check and the attempt that follows
	// it. Decisions must carry it.
	AttemptID  string
	State      UpdateState
	Installed  string
	Official   bool
	AutoCheck  bool
	Available  string
	Changelog  []ChangelogEntry
	BytesDone  int64
	BytesTotal int64
	FailedStep UpdateFailedStep
	// Message and NextStep are fixed GM-readable text. They never hold an
	// error message (FR-028).
	Message  string
	NextStep string
	// LastOutcome is the result of the previous update attempt. It is set at
	// most once per launch.
	LastOutcome *UpdateOutcome
}

// StagedUpdate is a verified executable next to the installed one. It
// carries only what the apply step needs.
type StagedUpdate struct {
	AttemptID   string
	FromVersion string
	ToVersion   string
	NewPath     string
}

// UpdateOutcome is the result of an earlier update attempt.
type UpdateOutcome struct {
	FromVersion, ToVersion string
	Succeeded              bool
	FailedStep             UpdateFailedStep
	// NextStep is one of the UpdateNext* codes, or "" on success.
	NextStep string
}

// ReleaseSource lists every published release, across all pages (R1, R15).
type ReleaseSource interface {
	ListReleases(ctx context.Context) ([]Release, error)
}

// UpdateStager prepares a verified executable next to the installed one
// (R7).
type UpdateStager interface {
	// CheckInstallable confirms that the executable can be replaced and that
	// the tracker data can be copied.
	CheckInstallable(ctx context.Context) error
	// Stage downloads and verifies asset. progress reports the bytes done
	// and the total.
	Stage(ctx context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error)
	// Discard removes a staged executable.
	Discard(staged StagedUpdate) error
}

// UpdateJournal reads and consumes the recovery record at startup (R10).
type UpdateJournal interface {
	// TakeOutcome applies apply protocol §5. running is the running version.
	// trialAttemptID is the attempt ID of a trial launch and is empty
	// otherwise; a record with that attempt ID is left untouched, because the
	// trial side finishes it (apply protocol §3). ok reports an outcome the
	// GM has not seen; it holds even with a non-nil error, which then means
	// the record could not be updated and the notice may repeat later.
	TakeOutcome(ctx context.Context, running, trialAttemptID string) (outcome UpdateOutcome, ok bool, err error)
	// ConfirmStarted reports the success of an update to running that no
	// trial reported healthy, once the main window of a launch that is not a
	// trial has started (FR-023, apply protocol §5). ok and err mean what
	// they mean for TakeOutcome.
	ConfirmStarted(running string) (outcome UpdateOutcome, ok bool, err error)
}

// Updater is the self-update port of the desktop app. *UpdateService
// implements it. It offers no way to apply an update directly.
type Updater interface {
	Status() UpdateStatus
	// OnStatusChange registers fn to run after every visible transition,
	// until unsubscribe is called.
	OnStatusChange(fn func(UpdateStatus)) (unsubscribe func())
	// StartAutomaticCheck runs at most once per launch. It does nothing when
	// automatic checks are off or updates are unavailable.
	StartAutomaticCheck(ctx context.Context)
	CheckNow(ctx context.Context) error
	Accept(attemptID string) error
	Defer(attemptID string) error
	// RequestRestart marks the attempt applying and then calls the quit hook.
	RequestRestart(attemptID string) error
	PostponeRestart(attemptID string) error
	SetAutoCheck(ctx context.Context, on bool) error
}

// Classification sentinels. Adapters wrap them so that UpdateService can tell
// failures apart without importing the adapter.
var (
	// ErrReleaseRateLimited reports that the release service refused the
	// request because of its rate limit.
	ErrReleaseRateLimited = errors.New("release service rate limit reached")
	// ErrReleaseUnavailable reports that the release service could not be
	// reached or answered with a server error.
	ErrReleaseUnavailable = errors.New("release service unavailable")
	// ErrReleaseMalformed reports a release listing that could not be read.
	ErrReleaseMalformed = errors.New("release listing malformed")
	// ErrInstallNotWritable reports that the executable's folder cannot be
	// written, so the tracker cannot replace itself there (FR-026).
	ErrInstallNotWritable = errors.New("install location not writable")
	// ErrDataNotBackupable reports a tracker data location that is not a
	// plain file, so it cannot be copied before an update.
	ErrDataNotBackupable = errors.New("tracker data cannot be backed up")
	// ErrAssetUnverified reports a downloaded file that does not match the
	// size or SHA-256 digest the release publishes. The stager has removed
	// it.
	ErrAssetUnverified = errors.New("downloaded file failed verification")
)
