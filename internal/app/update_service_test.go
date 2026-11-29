package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/domain"
)

// officialLinuxBuild is an official build on a supported platform.
var officialLinuxBuild = InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "amd64"}

// fakeUpdateSettings is an in-memory UpdateSettingsRepository.
type fakeUpdateSettings struct {
	mu       sync.Mutex
	settings domain.UpdateSettings
	found    bool
	getErr   error
	saveErr  error
	saves    int
}

func (f *fakeUpdateSettings) GetUpdateSettings(context.Context) (domain.UpdateSettings, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings, f.found, f.getErr
}

func (f *fakeUpdateSettings) SaveUpdateSettings(_ context.Context, s domain.UpdateSettings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves++
	if f.saveErr != nil {
		return f.saveErr
	}
	f.settings, f.found = s, true
	return nil
}

// statusRecorder collects every snapshot an UpdateService publishes.
type statusRecorder struct {
	mu   sync.Mutex
	seen []UpdateStatus
}

func (r *statusRecorder) record(st UpdateStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, st)
}

func (r *statusRecorder) snapshots() []UpdateStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// newTestUpdateService builds a service for officialLinuxBuild with fake
// ports. configure may change the config before construction.
func newTestUpdateService(t *testing.T, configure func(cfg *UpdateServiceConfig)) (*UpdateService, *statusRecorder) {
	t.Helper()
	cfg := UpdateServiceConfig{
		Build:        officialLinuxBuild,
		Settings:     &fakeUpdateSettings{},
		NewAttemptID: sequentialAttemptIDs(),
		Logf:         t.Logf,
	}
	if configure != nil {
		configure(&cfg)
	}
	s := NewUpdateService(cfg)
	rec := &statusRecorder{}
	s.OnStatusChange(rec.record)
	return s, rec
}

// sequentialAttemptIDs returns an ID generator yielding attempt-1, attempt-2, ...
func sequentialAttemptIDs() func() string {
	var mu sync.Mutex
	n := 0
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		n++
		return fmt.Sprintf("attempt-%d", n)
	}
}

func TestNewUpdateServiceInitialState(t *testing.T) {
	for _, tc := range []struct {
		name        string
		build       InstalledBuild
		disabled    bool
		wantState   UpdateState
		wantMessage string
	}{
		{name: "official supported build", build: officialLinuxBuild, wantState: UpdateIdle},
		{
			name:        "official build without its adapters",
			build:       officialLinuxBuild,
			disabled:    true,
			wantState:   UpdateUnavailable,
			wantMessage: "Updates are unavailable in this launch.",
		},
		{
			name:        "unofficial build",
			build:       InstalledBuild{Version: "v0.6.0", OS: "linux", Arch: "amd64"},
			wantState:   UpdateUnavailable,
			wantMessage: "Updates are available only for official release builds.",
		},
		{
			name:        "development build",
			build:       InstalledBuild{OS: "linux", Arch: "amd64"},
			wantState:   UpdateUnavailable,
			wantMessage: "Updates are available only for official release builds.",
		},
		{
			name:        "unsupported platform",
			build:       InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "arm64"},
			wantState:   UpdateUnavailable,
			wantMessage: "No update path for this system",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) { cfg.Build, cfg.Disabled = tc.build, tc.disabled })

			st := s.Status()
			assert.Equal(t, tc.wantState, st.State)
			assert.Equal(t, tc.wantMessage, st.Message)
			assert.Equal(t, tc.build.Version, st.Installed)
			assert.Equal(t, tc.build.Official, st.Official)
			assert.True(t, st.AutoCheck, "automatic checks default to on")
			assert.Empty(t, rec.snapshots(), "construction notifies nobody")
		})
	}
}

func TestUpdateServiceLoadReadsTheSetting(t *testing.T) {
	for _, tc := range []struct {
		name      string
		repo      *fakeUpdateSettings
		wantAuto  bool
		wantError bool
	}{
		{name: "missing row defaults to on", repo: &fakeUpdateSettings{}, wantAuto: true},
		{name: "stored off", repo: &fakeUpdateSettings{found: true, settings: domain.UpdateSettings{AutoCheck: false}}, wantAuto: false},
		{name: "stored on", repo: &fakeUpdateSettings{found: true, settings: domain.UpdateSettings{AutoCheck: true}}, wantAuto: true},
		{name: "read failure keeps checks off for the launch", repo: &fakeUpdateSettings{getErr: errors.New("disk I/O error")}, wantAuto: false, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) { cfg.Settings = tc.repo })

			err := s.Load(t.Context())
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantAuto, s.Status().AutoCheck)
			require.Len(t, rec.snapshots(), 1)
			assert.Equal(t, s.Status(), rec.snapshots()[0], "the listener receives the new snapshot")
		})
	}
}

func TestUpdateServiceTransitionsRaiseTheRevision(t *testing.T) {
	s, rec := newTestUpdateService(t, nil)
	start := s.Status().Revision

	for _, state := range []UpdateState{UpdateChecking, UpdateUpToDate, UpdateChecking} {
		require.NoError(t, s.transition(func(st *UpdateStatus) error {
			st.State = state
			return nil
		}))
	}

	seen := rec.snapshots()
	require.Len(t, seen, 3)
	for i, st := range seen {
		assert.Equal(t, start+uint64(i)+1, st.Revision, "snapshot %d", i)
	}
	assert.Equal(t, []UpdateState{UpdateChecking, UpdateUpToDate, UpdateChecking},
		[]UpdateState{seen[0].State, seen[1].State, seen[2].State})
	assert.Equal(t, seen[2], s.Status())
}

func TestUpdateServiceFailedTransitionChangesNothing(t *testing.T) {
	s, rec := newTestUpdateService(t, nil)
	before := s.Status()

	err := s.transition(func(st *UpdateStatus) error {
		st.State = UpdateChecking
		return ErrUpdateBusy
	})

	require.ErrorIs(t, err, ErrUpdateBusy)
	assert.Equal(t, before, s.Status())
	assert.Empty(t, rec.snapshots())
}

func TestUpdateServiceListenersSeeRevisionsInOrder(t *testing.T) {
	s, rec := newTestUpdateService(t, nil)

	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			_ = s.transition(func(st *UpdateStatus) error {
				st.BytesDone++
				return nil
			})
		})
	}
	wg.Wait()

	seen := rec.snapshots()
	require.Len(t, seen, 50)
	for i := 1; i < len(seen); i++ {
		assert.Equal(t, seen[i-1].Revision+1, seen[i].Revision)
	}
	assert.Equal(t, int64(50), s.Status().BytesDone)
}

func TestCheckDecision(t *testing.T) {
	st := &UpdateStatus{State: UpdateAvailable, AttemptID: "attempt-1"}

	require.NoError(t, checkDecision(st, "attempt-1", UpdateAvailable))
	require.ErrorIs(t, checkDecision(st, "attempt-0", UpdateAvailable), ErrUpdateStaleDecision)
	require.ErrorIs(t, checkDecision(st, "", UpdateAvailable), ErrUpdateStaleDecision)
	require.ErrorIs(t, checkDecision(st, "attempt-1", UpdateReadyToRestart), ErrUpdateStaleDecision)
}

func TestFailStatusNeverShowsTheError(t *testing.T) {
	const secret = "access-secret-c0ffee"
	for _, step := range []UpdateFailedStep{
		UpdateStepCheck, UpdateStepPrepare, UpdateStepDownload, UpdateStepVerify,
		UpdateStepApply, UpdateStepStart, UpdateStepRecovery,
	} {
		t.Run(string(step), func(t *testing.T) {
			st := &UpdateStatus{State: UpdateDownloading, BytesDone: 10, BytesTotal: 20}
			failStatus(st, step, fmt.Errorf("GET https://example.invalid/?token=%s: boom", secret))

			assert.Equal(t, UpdateFailed, st.State)
			assert.Equal(t, step, st.FailedStep)
			assert.NotEmpty(t, st.Message)
			assert.NotEmpty(t, st.NextStep)
			assert.NotContains(t, st.Message+st.NextStep, secret)
			assert.NotContains(t, st.Message+st.NextStep, "example.invalid")
			assert.Zero(t, st.BytesDone)
			assert.Zero(t, st.BytesTotal)
		})
	}
}

func TestNewUpdateAttemptIDIsRandomHex(t *testing.T) {
	a, b := newUpdateAttemptID(), newUpdateAttemptID()
	assert.Regexp(t, `^[0-9a-f]{32}$`, a)
	assert.NotEqual(t, a, b)
}

// fakeReleaseSource is a ReleaseSource that returns fixed releases.
type fakeReleaseSource struct {
	mu        sync.Mutex
	releases  []Release
	err       error
	calls     int
	deadlines []time.Time
	// block, when not nil, holds ListReleases until it is closed.
	block chan struct{}
	// entered receives one value per ListReleases call, when not nil.
	entered chan struct{}
}

func (f *fakeReleaseSource) ListReleases(ctx context.Context) ([]Release, error) {
	f.mu.Lock()
	f.calls++
	if dl, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, dl)
	}
	block, entered, releases, err := f.block, f.entered, f.releases, f.err
	f.mu.Unlock()

	if entered != nil {
		entered <- struct{}{}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return releases, err
}

func (f *fakeReleaseSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// newDiscoveryService builds a service for officialLinuxBuild whose source
// offers v0.7.0, the release after the installed v0.6.0.
func newDiscoveryService(t *testing.T, configure func(cfg *UpdateServiceConfig)) (*UpdateService, *fakeReleaseSource, *statusRecorder) {
	t.Helper()
	src := &fakeReleaseSource{releases: []Release{testRelease("v0.7.0", "Faster turns."), testRelease("v0.6.0", "")}}
	s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
		cfg.Source = src
		if configure != nil {
			configure(cfg)
		}
	})
	return s, src, rec
}

func waitForState(t *testing.T, s *UpdateService, want UpdateState) UpdateStatus {
	t.Helper()
	require.Eventually(t, func() bool { return s.Status().State == want }, 5*time.Second, time.Millisecond,
		"want state %s, have %s", want, s.Status().State)
	return s.Status()
}

func TestStartAutomaticCheckRunsOncePerLaunch(t *testing.T) {
	s, src, _ := newDiscoveryService(t, nil)

	s.StartAutomaticCheck(t.Context())
	s.StartAutomaticCheck(t.Context())

	st := waitForState(t, s, UpdateAvailable)
	assert.Equal(t, "v0.7.0", st.Available)
	assert.Never(t, func() bool { return src.callCount() > 1 }, 100*time.Millisecond, 5*time.Millisecond,
		"a second call starts no check")
	assert.Equal(t, 1, src.callCount())
}

func TestStartAutomaticCheckMakesNoRequest(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(cfg *UpdateServiceConfig)
	}{
		{
			name: "automatic checks off",
			configure: func(cfg *UpdateServiceConfig) {
				cfg.Settings = &fakeUpdateSettings{found: true, settings: domain.UpdateSettings{AutoCheck: false}}
			},
		},
		{
			name: "unofficial build",
			configure: func(cfg *UpdateServiceConfig) {
				cfg.Build = InstalledBuild{Version: "v0.6.0", OS: "linux", Arch: "amd64"}
			},
		},
		{
			name:      "development build",
			configure: func(cfg *UpdateServiceConfig) { cfg.Build = InstalledBuild{OS: "linux", Arch: "amd64"} },
		},
		{
			name: "unsupported platform",
			configure: func(cfg *UpdateServiceConfig) {
				cfg.Build = InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "arm64"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src, _ := newDiscoveryService(t, tc.configure)
			require.NoError(t, s.Load(t.Context()))
			before := s.Status().State

			s.StartAutomaticCheck(t.Context())

			assert.Never(t, func() bool { return src.callCount() > 0 }, 100*time.Millisecond, 5*time.Millisecond)
			assert.Equal(t, before, s.Status().State)
		})
	}
}

func TestCheckNowReportsOneResult(t *testing.T) {
	for _, tc := range []struct {
		name      string
		releases  []Release
		err       error
		wantState UpdateState
	}{
		{name: "update available", releases: []Release{testRelease("v0.7.0", "")}, wantState: UpdateAvailable},
		{name: "up to date", releases: []Release{testRelease("v0.6.0", ""), testRelease("v0.5.0", "")}, wantState: UpdateUpToDate},
		{name: "no releases", wantState: UpdateUpToDate},
		{name: "failure", err: fmt.Errorf("list releases: %w", ErrReleaseUnavailable), wantState: UpdateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &fakeReleaseSource{releases: tc.releases, err: tc.err}
			s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
				cfg.Source = src
				cfg.Settings = &fakeUpdateSettings{found: true, settings: domain.UpdateSettings{AutoCheck: false}}
			})
			require.NoError(t, s.Load(t.Context()))

			require.NoError(t, s.CheckNow(t.Context()), "manual checks work with automatic checks off")

			assert.Equal(t, 1, src.callCount())
			seen := rec.snapshots()
			require.Len(t, seen, 3, "load, checking, result")
			assert.Equal(t, UpdateChecking, seen[1].State)
			assert.Equal(t, "attempt-1", seen[1].AttemptID)
			assert.Equal(t, tc.wantState, seen[2].State, "exactly one result")
			assert.Equal(t, "attempt-1", seen[2].AttemptID)
			assert.Equal(t, seen[2], s.Status())
		})
	}
}

func TestCheckNowOffersTheCandidate(t *testing.T) {
	s, _, _ := newDiscoveryService(t, nil)

	require.NoError(t, s.CheckNow(t.Context()))

	st := s.Status()
	assert.Equal(t, UpdateAvailable, st.State)
	assert.Equal(t, "v0.6.0", st.Installed)
	assert.Equal(t, "v0.7.0", st.Available)
	assert.Equal(t, []ChangelogEntry{{Version: "v0.7.0", Notes: "Faster turns."}}, st.Changelog)
	assert.Empty(t, st.Message)
}

func TestCheckNowFailureUsesFixedText(t *testing.T) {
	const secret = "token-5ecret"
	var logs logRecorder
	src := &fakeReleaseSource{err: fmt.Errorf("GET https://api.github.com/?t=%s: %w", secret, ErrReleaseUnavailable)}
	s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
		cfg.Source = src
		cfg.Logf = logs.logf
	})

	require.NoError(t, s.CheckNow(t.Context()), "the result is reported in the status")

	st := s.Status()
	assert.Equal(t, UpdateFailed, st.State)
	assert.Equal(t, UpdateStepCheck, st.FailedStep)
	assert.NotEmpty(t, st.Message)
	assert.NotEmpty(t, st.NextStep)
	assert.NotContains(t, st.Message+st.NextStep, secret)
	assert.Contains(t, logs.text(), "update check failed")

	src.mu.Lock()
	src.err, src.releases = nil, []Release{testRelease("v0.7.0", "")}
	src.mu.Unlock()
	require.NoError(t, s.CheckNow(t.Context()), "a failed check can be retried")
	st = s.Status()
	assert.Equal(t, UpdateAvailable, st.State)
	assert.Empty(t, st.FailedStep)
	assert.Empty(t, st.Message)
	assert.Empty(t, st.NextStep)
}

func TestCheckNowHasADeadline(t *testing.T) {
	s, src, _ := newDiscoveryService(t, nil)
	start := time.Now()

	require.NoError(t, s.CheckNow(t.Context()))

	require.Len(t, src.deadlines, 1)
	assert.WithinRange(t, src.deadlines[0], start, start.Add(15*time.Second+time.Second))
	assert.True(t, src.deadlines[0].After(start.Add(14*time.Second)), "the check may take up to 15 s")
}

func TestCheckNowWhileCheckingIsBusy(t *testing.T) {
	s, src, _ := newDiscoveryService(t, nil)
	src.block = make(chan struct{})
	src.entered = make(chan struct{}, 1)

	done := make(chan error, 1)
	go func() { done <- s.CheckNow(t.Context()) }()
	<-src.entered
	require.Equal(t, UpdateChecking, s.Status().State)

	require.ErrorIs(t, s.CheckNow(t.Context()), ErrUpdateBusy)

	close(src.block)
	require.NoError(t, <-done)
	assert.Equal(t, UpdateAvailable, s.Status().State)
	assert.Equal(t, 1, src.callCount(), "no second request")
}

func TestCheckNowIsRefusedWhenUnavailable(t *testing.T) {
	s, src, rec := newDiscoveryService(t, func(cfg *UpdateServiceConfig) {
		cfg.Build = InstalledBuild{Version: "v0.6.0", OS: "linux", Arch: "amd64"}
	})

	require.ErrorIs(t, s.CheckNow(t.Context()), ErrUpdateBusy)
	assert.Zero(t, src.callCount(), "unofficial builds never check (FR-012)")
	assert.Equal(t, UpdateUnavailable, s.Status().State)
	assert.Empty(t, rec.snapshots())
}

func TestCheckNowLogsSkippedReleases(t *testing.T) {
	var logs logRecorder
	src := &fakeReleaseSource{releases: []Release{
		withoutAsset(testRelease("v0.8.0", ""), "fallout-tracker-darwin-universal"),
		testRelease("v0.7.0", ""),
	}}
	s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
		cfg.Source = src
		cfg.Logf = logs.logf
	})

	require.NoError(t, s.CheckNow(t.Context()))

	assert.Equal(t, "v0.7.0", s.Status().Available, "the incomplete release is not offered")
	assert.Contains(t, logs.text(), "v0.8.0")
	assert.Contains(t, logs.text(), "fallout-tracker-darwin-universal: missing")
}

func TestDeferKeepsTheReleaseForAManualCheck(t *testing.T) {
	s, _, _ := newDiscoveryService(t, nil)
	require.NoError(t, s.CheckNow(t.Context()))
	offered := s.Status()
	require.Equal(t, UpdateAvailable, offered.State)

	require.NoError(t, s.Defer(offered.AttemptID))

	st := s.Status()
	assert.Equal(t, UpdateDeferred, st.State)
	assert.Equal(t, "v0.7.0", st.Available, "deferred remembers the version for the run")

	require.NoError(t, s.CheckNow(t.Context()))
	again := s.Status()
	assert.Equal(t, UpdateAvailable, again.State, "a manual check offers it again (FR-011)")
	assert.Equal(t, "v0.7.0", again.Available)
	assert.Equal(t, "attempt-2", again.AttemptID, "each check is a new attempt")
}

func TestDeferRejectsStaleDecisions(t *testing.T) {
	s, _, rec := newDiscoveryService(t, nil)
	require.ErrorIs(t, s.Defer(""), ErrUpdateStaleDecision, "nothing to defer before a check")

	require.NoError(t, s.CheckNow(t.Context()))
	require.NoError(t, s.CheckNow(t.Context()))
	before := s.Status()
	require.Equal(t, "attempt-2", before.AttemptID)
	notified := len(rec.snapshots())

	require.ErrorIs(t, s.Defer("attempt-1"), ErrUpdateStaleDecision)
	assert.Equal(t, before, s.Status())
	assert.Len(t, rec.snapshots(), notified)

	require.NoError(t, s.Defer("attempt-2"))
	require.ErrorIs(t, s.Defer("attempt-2"), ErrUpdateStaleDecision, "already deferred")
}

func TestSetAutoCheckPersists(t *testing.T) {
	repo := &fakeUpdateSettings{}
	s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) { cfg.Settings = repo })
	require.NoError(t, s.Load(t.Context()))
	require.True(t, s.Status().AutoCheck)

	require.NoError(t, s.SetAutoCheck(t.Context(), false))

	assert.Equal(t, 1, repo.saves)
	assert.Equal(t, domain.UpdateSettings{AutoCheck: false}, repo.settings)
	assert.False(t, s.Status().AutoCheck)
	seen := rec.snapshots()
	assert.False(t, seen[len(seen)-1].AutoCheck, "listeners see the new setting")

	require.NoError(t, s.SetAutoCheck(t.Context(), true))
	assert.Equal(t, domain.UpdateSettings{AutoCheck: true}, repo.settings)
	assert.True(t, s.Status().AutoCheck)
}

func TestSetAutoCheckFailedSaveChangesNothing(t *testing.T) {
	saveErr := errors.New("database is locked")
	repo := &fakeUpdateSettings{saveErr: saveErr}
	s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) { cfg.Settings = repo })
	before := s.Status()

	err := s.SetAutoCheck(t.Context(), false)

	require.ErrorIs(t, err, saveErr)
	assert.Equal(t, before, s.Status())
	assert.True(t, s.Status().AutoCheck)
	assert.Empty(t, rec.snapshots())
}

func TestTurningAutoCheckOffLetsTheRunningCheckFinish(t *testing.T) {
	s, src, _ := newDiscoveryService(t, nil)
	src.block = make(chan struct{})
	src.entered = make(chan struct{}, 1)

	s.StartAutomaticCheck(t.Context())
	<-src.entered
	require.NoError(t, s.SetAutoCheck(t.Context(), false))
	require.Equal(t, UpdateChecking, s.Status().State)
	close(src.block)

	st := waitForState(t, s, UpdateAvailable)
	assert.False(t, st.AutoCheck)
	assert.Equal(t, "v0.7.0", st.Available)
}

// logRecorder collects formatted diagnostics.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (l *logRecorder) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logRecorder) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

var _ Updater = (*UpdateService)(nil)

// testStagedPath is where fakeStager pretends to stage the new executable.
const testStagedPath = "/opt/fallout-tracker/fallout-tracker.new"

// fakeStager is an UpdateStager without files. By default Stage reports the
// whole file and succeeds.
type fakeStager struct {
	mu       sync.Mutex
	calls    []string
	assets   []ReleaseAsset
	discards []StagedUpdate
	checkErr error
	// stage, when not nil, replaces the default Stage.
	stage func(ctx context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error)
}

func (f *fakeStager) CheckInstallable(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "check")
	return f.checkErr
}

func (f *fakeStager) Stage(ctx context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "stage")
	f.assets = append(f.assets, asset)
	stage := f.stage
	f.mu.Unlock()
	if stage != nil {
		return stage(ctx, asset, progress)
	}
	progress(asset.Size, asset.Size)
	return StagedUpdate{NewPath: testStagedPath}, nil
}

func (f *fakeStager) Discard(staged StagedUpdate) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "discard")
	f.discards = append(f.discards, staged)
	return nil
}

func (f *fakeStager) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeStager) discarded() []StagedUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.discards)
}

// stageGate is a Stage that reports half the file and then waits until
// release is closed or its context is cancelled.
type stageGate struct {
	entered chan struct{}
	release chan struct{}
	// sawCancel is set once the stage has cleaned up after a cancel.
	sawCancel atomic.Bool
}

func newStageGate() *stageGate {
	return &stageGate{entered: make(chan struct{}, 1), release: make(chan struct{})}
}

func (g *stageGate) stage(ctx context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error) {
	progress(asset.Size/2, asset.Size)
	g.entered <- struct{}{}
	select {
	case <-g.release:
		progress(asset.Size, asset.Size)
		return StagedUpdate{NewPath: testStagedPath}, nil
	case <-ctx.Done():
		// The cleanup takes a moment, so a caller that does not wait for it
		// returns before sawCancel is set.
		time.Sleep(20 * time.Millisecond)
		g.sawCancel.Store(true)
		return StagedUpdate{}, ctx.Err()
	}
}

// fakeClock is a manual clock for the progress throttle.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// quitCounter counts the calls of the quit hook.
type quitCounter struct{ n atomic.Int32 }

func (q *quitCounter) quit()      { q.n.Add(1) }
func (q *quitCounter) calls() int { return int(q.n.Load()) }

// newOfferedService builds a service whose manual check offered v0.7.0 as
// attempt-1, with stager as its stager.
func newOfferedService(t *testing.T, stager *fakeStager, configure func(cfg *UpdateServiceConfig)) (*UpdateService, *statusRecorder) {
	t.Helper()
	s, _, rec := newDiscoveryService(t, func(cfg *UpdateServiceConfig) {
		cfg.Stager = stager
		if configure != nil {
			configure(cfg)
		}
	})
	require.NoError(t, s.CheckNow(t.Context()))
	require.Equal(t, UpdateAvailable, s.Status().State)
	require.Equal(t, "attempt-1", s.Status().AttemptID)
	return s, rec
}

// newReadyService builds a service whose attempt-1 is ready to restart.
func newReadyService(t *testing.T, stager *fakeStager, configure func(cfg *UpdateServiceConfig)) (*UpdateService, *statusRecorder) {
	t.Helper()
	s, rec := newOfferedService(t, stager, configure)
	require.NoError(t, s.Accept("attempt-1"))
	waitForState(t, s, UpdateReadyToRestart)
	return s, rec
}

// statesSince returns the states rec saw from snapshot from on, with
// repeats collapsed.
func statesSince(rec *statusRecorder, from int) []UpdateState {
	var states []UpdateState
	for _, st := range rec.snapshots()[from:] {
		states = append(states, st.State)
	}
	return slices.Compact(states)
}

func TestAcceptStagesTheUpdate(t *testing.T) {
	stager := &fakeStager{}
	s, rec := newOfferedService(t, stager, nil)
	require.NoError(t, s.Defer("attempt-1"))
	require.NoError(t, s.CheckNow(t.Context()))
	assert.Empty(t, stager.callLog(), "no preparation or download before Accept (FR-013)")
	offered := len(rec.snapshots())

	require.NoError(t, s.Accept("attempt-2"))

	st := waitForState(t, s, UpdateReadyToRestart)
	assert.Equal(t, []UpdateState{UpdatePreparing, UpdateDownloading, UpdateVerifying, UpdateReadyToRestart},
		statesSince(rec, offered))
	assert.Equal(t, []string{"check", "stage"}, stager.callLog(), "the probe runs before the download")
	require.Len(t, stager.assets, 1)
	assert.Equal(t, "fallout-tracker-linux-amd64", stager.assets[0].Name, "only this computer's file (FR-014)")
	assert.Equal(t, "attempt-2", st.AttemptID)
	assert.Equal(t, "v0.7.0", st.Available)
	assert.Empty(t, st.FailedStep)
	_, pending := s.pendingApply()
	assert.False(t, pending, "nothing is applied before the GM approves the restart (FR-017)")
}

func TestAcceptThrottlesProgress(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	stager := &fakeStager{}
	s, rec := newOfferedService(t, stager, nil)
	s.now = clock.now
	// The file is 4096 bytes, so 1 % is 40.96 bytes.
	stager.stage = func(_ context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error) {
		for _, ev := range []struct {
			after time.Duration
			done  int64
		}{
			{after: 10 * time.Millisecond, done: 20},   // too soon, too little
			{after: 200 * time.Millisecond, done: 40},  // less than 1 %
			{after: 0, done: 41},                       // 210 ms and 1 %: published
			{after: 50 * time.Millisecond, done: 2000}, // too soon
			{after: 60 * time.Millisecond, done: 2048}, // 110 ms and 49 %: published
			{after: time.Millisecond, done: 2100},      // too soon
			{after: time.Millisecond, done: 4096},      // too soon, but final: published
		} {
			clock.advance(ev.after)
			progress(ev.done, asset.Size)
		}
		return StagedUpdate{NewPath: testStagedPath}, nil
	}
	offered := len(rec.snapshots())

	require.NoError(t, s.Accept("attempt-1"))

	waitForState(t, s, UpdateReadyToRestart)
	var done []int64
	for _, st := range rec.snapshots()[offered:] {
		if st.State == UpdateDownloading {
			done = append(done, st.BytesDone)
			assert.Equal(t, int64(4096), st.BytesTotal)
		}
	}
	assert.Equal(t, []int64{0, 41, 2048, 4096}, done)
	assert.Equal(t, []UpdateState{UpdatePreparing, UpdateDownloading, UpdateVerifying, UpdateReadyToRestart},
		statesSince(rec, offered), "verifying starts once the whole file is in")
}

func TestAcceptFailures(t *testing.T) {
	const secret = "token-5ecret"
	for _, tc := range []struct {
		name      string
		checkErr  error
		stageErr  error
		wantStep  UpdateFailedStep
		wantCalls []string
	}{
		{
			name:      "install location not writable",
			checkErr:  fmt.Errorf("probe /opt/%s: %w", secret, ErrInstallNotWritable),
			wantStep:  UpdateStepPrepare,
			wantCalls: []string{"check"},
		},
		{
			name:      "download error",
			stageErr:  fmt.Errorf("GET https://github.com/?t=%s: unexpected EOF", secret),
			wantStep:  UpdateStepDownload,
			wantCalls: []string{"check", "stage"},
		},
		{
			name:      "digest mismatch",
			stageErr:  fmt.Errorf("sha256 %s: %w", secret, ErrAssetUnverified),
			wantStep:  UpdateStepVerify,
			wantCalls: []string{"check", "stage"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs logRecorder
			stager := &fakeStager{checkErr: tc.checkErr}
			if tc.stageErr != nil {
				stager.stage = func(_ context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error) {
					progress(asset.Size, asset.Size)
					return StagedUpdate{}, tc.stageErr
				}
			}
			s, _ := newOfferedService(t, stager, func(cfg *UpdateServiceConfig) { cfg.Logf = logs.logf })

			require.NoError(t, s.Accept("attempt-1"))

			st := waitForState(t, s, UpdateFailed)
			assert.Equal(t, tc.wantStep, st.FailedStep)
			assert.NotEmpty(t, st.Message)
			assert.NotEmpty(t, st.NextStep)
			assert.NotContains(t, st.Message+st.NextStep, secret, "fixed text only (FR-028)")
			assert.Equal(t, tc.wantCalls, stager.callLog(), "the stager removed its own files")
			assert.Contains(t, logs.text(), string(tc.wantStep))
			_, pending := s.pendingApply()
			assert.False(t, pending)

			require.NoError(t, s.CheckNow(t.Context()), "a failed attempt can be retried")
			assert.Equal(t, UpdateAvailable, s.Status().State)
		})
	}
}

func TestAcceptDuringTheAttemptIsBusy(t *testing.T) {
	gate := newStageGate()
	stager := &fakeStager{stage: gate.stage}
	s, rec := newOfferedService(t, stager, nil)

	require.NoError(t, s.Accept("attempt-1"))
	<-gate.entered
	require.Equal(t, UpdateDownloading, s.Status().State)
	notified := len(rec.snapshots())

	require.ErrorIs(t, s.Accept("attempt-1"), ErrUpdateBusy)
	require.ErrorIs(t, s.CheckNow(t.Context()), ErrUpdateBusy)
	assert.Len(t, rec.snapshots(), notified, "a refused request changes nothing")

	close(gate.release)
	waitForState(t, s, UpdateReadyToRestart)
	require.ErrorIs(t, s.Accept("attempt-1"), ErrUpdateBusy)
	require.ErrorIs(t, s.CheckNow(t.Context()), ErrUpdateBusy)
	assert.Equal(t, []string{"check", "stage"}, stager.callLog(), "exactly one preparation and download (FR-019)")
}

func TestApplyDecisionsRejectStaleAttempts(t *testing.T) {
	stager := &fakeStager{}
	s, _, rec := newDiscoveryService(t, func(cfg *UpdateServiceConfig) { cfg.Stager = stager })
	require.ErrorIs(t, s.Accept(""), ErrUpdateStaleDecision, "nothing to accept before a check")

	require.NoError(t, s.CheckNow(t.Context()))
	require.NoError(t, s.CheckNow(t.Context()))
	require.Equal(t, "attempt-2", s.Status().AttemptID)
	before := s.Status()
	notified := len(rec.snapshots())

	require.ErrorIs(t, s.Accept("attempt-1"), ErrUpdateStaleDecision)
	require.ErrorIs(t, s.RequestRestart("attempt-2"), ErrUpdateStaleDecision, "nothing is ready yet")
	require.ErrorIs(t, s.PostponeRestart("attempt-2"), ErrUpdateStaleDecision, "nothing is ready yet")
	assert.Equal(t, before, s.Status())
	assert.Len(t, rec.snapshots(), notified)
	assert.Empty(t, stager.callLog())

	require.NoError(t, s.Accept("attempt-2"))
	waitForState(t, s, UpdateReadyToRestart)
	before = s.Status()
	notified = len(rec.snapshots())

	require.ErrorIs(t, s.RequestRestart("attempt-1"), ErrUpdateStaleDecision)
	require.ErrorIs(t, s.PostponeRestart("attempt-1"), ErrUpdateStaleDecision)
	require.ErrorIs(t, s.RequestRestart(""), ErrUpdateStaleDecision)
	assert.Equal(t, before, s.Status())
	assert.Len(t, rec.snapshots(), notified)
}

func TestPostponeRestartKeepsTheStagedUpdate(t *testing.T) {
	stager := &fakeStager{}
	var quits quitCounter
	s, _ := newReadyService(t, stager, func(cfg *UpdateServiceConfig) { cfg.Quit = quits.quit })
	before := s.Status()

	require.NoError(t, s.PostponeRestart("attempt-1"))
	require.NoError(t, s.PostponeRestart("attempt-1"), "the GM can postpone again later")

	assert.Equal(t, before, s.Status(), "still ready to restart")
	assert.Zero(t, quits.calls())

	require.NoError(t, s.RequestRestart("attempt-1"), "the GM can restart later in the same run")
	assert.Equal(t, []string{"check", "stage"}, stager.callLog(), "no second download (FR-017)")
}

func TestRequestRestartHandsTheUpdateToTheApplyStep(t *testing.T) {
	stager := &fakeStager{}
	var quits quitCounter
	var stateAtQuit UpdateState
	var s *UpdateService
	s, _ = newReadyService(t, stager, func(cfg *UpdateServiceConfig) {
		cfg.Quit = func() {
			stateAtQuit = s.Status().State
			quits.quit()
		}
	})

	require.NoError(t, s.RequestRestart("attempt-1"))

	assert.Equal(t, UpdateApplying, s.Status().State)
	assert.Equal(t, UpdateApplying, stateAtQuit, "the state is applying before the app quits")
	assert.Equal(t, 1, quits.calls())
	staged, ok := s.pendingApply()
	require.True(t, ok)
	assert.Equal(t, StagedUpdate{AttemptID: "attempt-1", FromVersion: "v0.6.0", ToVersion: "v0.7.0", NewPath: testStagedPath}, staged)

	require.Error(t, s.RequestRestart("attempt-1"), "a second restart request is refused")
	assert.Equal(t, 1, quits.calls(), "the quit hook runs once")
	assert.Empty(t, stager.discarded())
}

func TestShutdownDiscardsAStagedUpdate(t *testing.T) {
	stager := &fakeStager{}
	var quits quitCounter
	s, rec := newReadyService(t, stager, func(cfg *UpdateServiceConfig) { cfg.Quit = quits.quit })
	notified := len(rec.snapshots())

	_, apply := s.Shutdown()

	assert.False(t, apply, "nothing to apply without the GM's approval")
	require.Len(t, stager.discarded(), 1, "quitting without a restart removes the staged file (FR-017)")
	assert.Equal(t, testStagedPath, stager.discarded()[0].NewPath)
	_, pending := s.pendingApply()
	assert.False(t, pending)
	require.ErrorIs(t, s.RequestRestart("attempt-1"), ErrUpdateStaleDecision, "a discarded update cannot be applied")
	assert.Zero(t, quits.calls())
	assert.Len(t, rec.snapshots(), notified, "discarding publishes nothing")

	s.Shutdown()
	assert.Len(t, stager.discarded(), 1, "a second call does nothing")
}

func TestShutdownReturnsTheApprovedUpdate(t *testing.T) {
	stager := &fakeStager{}
	s, _ := newReadyService(t, stager, nil)
	require.NoError(t, s.RequestRestart("attempt-1"))

	staged, ok := s.Shutdown()

	require.True(t, ok, "cmd applies the approved update")
	assert.Empty(t, stager.discarded())
	assert.Equal(t, testStagedPath, staged.NewPath)
}

func TestShutdownWithoutAnAttemptDoesNothing(t *testing.T) {
	stager := &fakeStager{}
	s, rec := newOfferedService(t, stager, nil)
	notified := len(rec.snapshots())

	_, apply := s.Shutdown()

	assert.False(t, apply)
	assert.Empty(t, stager.callLog())
	assert.Len(t, rec.snapshots(), notified)
}

func TestShutdownCancelsTheDownload(t *testing.T) {
	gate := newStageGate()
	stager := &fakeStager{stage: gate.stage}
	s, rec := newOfferedService(t, stager, nil)
	require.NoError(t, s.Accept("attempt-1"))
	<-gate.entered
	notified := len(rec.snapshots())

	_, apply := s.Shutdown()

	assert.False(t, apply)
	assert.True(t, gate.sawCancel.Load(), "Shutdown waits until the stager has cleaned up (FR-017)")
	assert.Equal(t, []string{"check", "stage"}, stager.callLog(), "nothing was staged, so nothing to discard")
	assert.Len(t, rec.snapshots(), notified, "a discarded download is not reported as a failure")
	_, pending := s.pendingApply()
	assert.False(t, pending)
}

func TestCompleteTrialSetsTheOutcomeOnce(t *testing.T) {
	s, rec := newTestUpdateService(t, nil)
	before := s.Status()
	outcome := UpdateOutcome{FromVersion: "v0.5.0", ToVersion: "v0.6.0", Succeeded: true}

	s.CompleteTrial(outcome)

	st := s.Status()
	require.NotNil(t, st.LastOutcome)
	assert.Equal(t, outcome, *st.LastOutcome)
	assert.Equal(t, before.Revision+1, st.Revision)
	require.Len(t, rec.snapshots(), 1, "the listeners see the outcome")
	assert.Equal(t, st, rec.snapshots()[0])

	s.CompleteTrial(UpdateOutcome{FromVersion: "v0.6.0", ToVersion: "v0.7.0", Succeeded: true})

	assert.Equal(t, st, s.Status(), "a second call changes nothing")
	assert.Len(t, rec.snapshots(), 1)
}

// Next-step texts of the failure table (FR-028).
const (
	wantRetryLater     = "Try again later."
	wantManualDownload = "Download the new version manually from the releases page."
)

func TestUpdateFailuresUseTheFailureTable(t *testing.T) {
	// secret stands for anything an adapter error may carry that the GM and
	// the log must never see (FR-028, SC-016).
	const secret = "access-secret-c0ffee"
	for _, tc := range []struct {
		name       string
		checkErr   error
		installErr error
		stageErr   error

		wantStep    UpdateFailedStep
		wantMessage string
		wantNext    string
	}{
		{
			name:        "offline",
			checkErr:    fmt.Errorf("%w: Get \"https://api.github.com/?t=%s\": dial tcp: connection refused", ErrReleaseUnavailable, secret),
			wantStep:    UpdateStepCheck,
			wantMessage: "Could not reach the release service. The computer may be offline, or GitHub is unavailable.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "timeout",
			checkErr:    fmt.Errorf("%w: %s: %w", ErrReleaseUnavailable, secret, context.DeadlineExceeded),
			wantStep:    UpdateStepCheck,
			wantMessage: "Could not reach the release service. The computer may be offline, or GitHub is unavailable.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "rate limit",
			checkErr:    fmt.Errorf("status 403 %s: %w", secret, ErrReleaseRateLimited),
			wantStep:    UpdateStepCheck,
			wantMessage: "The GitHub rate limit for update checks was reached.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "malformed listing",
			checkErr:    fmt.Errorf("%w: invalid character %q", ErrReleaseMalformed, secret),
			wantStep:    UpdateStepCheck,
			wantMessage: "The release service sent a release list the tracker could not read.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "unclassified check error",
			checkErr:    errors.New(secret),
			wantStep:    UpdateStepCheck,
			wantMessage: "Could not check for updates.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "install location not writable",
			installErr:  fmt.Errorf("install location %q: %w: permission denied", "/opt/"+secret, ErrInstallNotWritable),
			wantStep:    UpdateStepPrepare,
			wantMessage: "The tracker folder is not writable, so the tracker cannot replace itself there.",
			wantNext:    wantManualDownload,
		},
		{
			name:        "tracker data not backupable",
			installErr:  fmt.Errorf("tracker data %q: %w: not a file path", "file:"+secret, ErrDataNotBackupable),
			wantStep:    UpdateStepPrepare,
			wantMessage: "The tracker data is not a plain file, so it cannot be backed up before an update.",
			wantNext:    wantManualDownload,
		},
		{
			name:        "download interrupted",
			stageErr:    fmt.Errorf("stage: download: GET https://github.com/?t=%s: unexpected EOF", secret),
			wantStep:    UpdateStepDownload,
			wantMessage: "The update could not be downloaded.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "digest mismatch",
			stageErr:    fmt.Errorf("stage: sha256 %s: %w", secret, ErrAssetUnverified),
			wantStep:    UpdateStepVerify,
			wantMessage: "The downloaded file did not match the release and was removed.",
			wantNext:    wantRetryLater,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs logRecorder
			src := &fakeReleaseSource{releases: []Release{testRelease("v0.7.0", "")}, err: tc.checkErr}
			stager := &fakeStager{checkErr: tc.installErr}
			if tc.stageErr != nil {
				stager.stage = func(context.Context, ReleaseAsset, func(done, total int64)) (StagedUpdate, error) {
					return StagedUpdate{}, tc.stageErr
				}
			}
			s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
				cfg.Source, cfg.Stager, cfg.Logf = src, stager, logs.logf
			})

			require.NoError(t, s.CheckNow(t.Context()))
			if tc.checkErr == nil {
				require.NoError(t, s.Accept(s.Status().AttemptID))
			}

			st := waitForState(t, s, UpdateFailed)
			assert.Equal(t, tc.wantStep, st.FailedStep)
			assert.Equal(t, tc.wantMessage, st.Message)
			assert.Equal(t, tc.wantNext, st.NextStep)
			assert.NotContains(t, st.Message+st.NextStep, secret, "fixed text only (FR-028)")
			assert.NotContains(t, logs.text(), secret, "diagnostics leak nothing (SC-016)")
			assert.Contains(t, logs.text(), "step="+string(tc.wantStep), "the log names the step")

			// The GM can try again later without reinstalling (US3 scenario 6).
			src.mu.Lock()
			src.err = nil
			src.mu.Unlock()
			require.NoError(t, s.CheckNow(t.Context()))
			again := s.Status()
			assert.Equal(t, UpdateAvailable, again.State, "the release is offered again")
			assert.Equal(t, "v0.7.0", again.Available)
			assert.Empty(t, again.FailedStep)
		})
	}
}

func TestUpdateFailureLogNamesTheCause(t *testing.T) {
	var logs logRecorder
	src := &fakeReleaseSource{err: fmt.Errorf("%w: %w", ErrReleaseUnavailable, context.DeadlineExceeded)}
	s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
		cfg.Source, cfg.Logf = src, logs.logf
	})

	require.NoError(t, s.CheckNow(t.Context()))

	assert.Contains(t, logs.text(), ErrReleaseUnavailable.Error(), "the sentinel classes are fixed text")
	assert.Contains(t, logs.text(), context.DeadlineExceeded.Error())
}

func TestAcceptRetriesAfterAFailedDownload(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	stager := &fakeStager{}
	stager.stage = func(_ context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error) {
		if failing.Load() {
			return StagedUpdate{}, errors.New("connection reset")
		}
		progress(asset.Size, asset.Size)
		return StagedUpdate{NewPath: testStagedPath}, nil
	}
	s, _ := newOfferedService(t, stager, nil)
	require.NoError(t, s.Accept("attempt-1"))
	require.Equal(t, UpdateStepDownload, waitForState(t, s, UpdateFailed).FailedStep)
	failing.Store(false)

	require.NoError(t, s.CheckNow(t.Context()))
	offered := s.Status()
	require.Equal(t, UpdateAvailable, offered.State, "the release is offered again (US3 scenario 6)")
	require.NoError(t, s.Accept(offered.AttemptID))

	st := waitForState(t, s, UpdateReadyToRestart)
	assert.Equal(t, "attempt-2", st.AttemptID)
	assert.Equal(t, []string{"check", "stage", "check", "stage"}, stager.callLog())
}

// fakeJournal is an UpdateJournal with a fixed result.
type fakeJournal struct {
	mu      sync.Mutex
	outcome UpdateOutcome
	found   bool
	err     error
	// calls holds the running version and trial attempt ID of each
	// TakeOutcome call.
	calls [][2]string
	// started is the result of ConfirmStarted, and confirmed holds the
	// running version of each call.
	started   *UpdateOutcome
	confirmed []string
}

func (f *fakeJournal) ConfirmStarted(running string) (UpdateOutcome, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmed = append(f.confirmed, running)
	if f.started == nil {
		return UpdateOutcome{}, false, nil
	}
	return *f.started, true, nil
}

func (f *fakeJournal) confirmLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.confirmed)
}

func (f *fakeJournal) TakeOutcome(_ context.Context, running, trialAttemptID string) (UpdateOutcome, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, [2]string{running, trialAttemptID})
	return f.outcome, f.found, f.err
}

func (f *fakeJournal) callLog() [][2]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// failedStartOutcome is a rolled-back update from v0.6.0 to v0.7.0.
var failedStartOutcome = UpdateOutcome{
	FromVersion: "v0.6.0", ToVersion: "v0.7.0",
	FailedStep: UpdateStepStart, NextStep: UpdateNextRetryLater,
}

func TestUpdateServiceLoadTakesTheOutcome(t *testing.T) {
	for _, tc := range []struct {
		name    string
		journal *fakeJournal
		trialID string
		want    *UpdateOutcome
	}{
		{name: "failed update", journal: &fakeJournal{outcome: failedStartOutcome, found: true}, want: &failedStartOutcome},
		{
			name:    "successful update",
			journal: &fakeJournal{outcome: UpdateOutcome{FromVersion: "v0.5.0", ToVersion: "v0.6.0", Succeeded: true}, found: true},
			want:    &UpdateOutcome{FromVersion: "v0.5.0", ToVersion: "v0.6.0", Succeeded: true},
		},
		{name: "nothing to report", journal: &fakeJournal{}},
		{name: "trial launch", journal: &fakeJournal{}, trialID: "attempt-9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
				cfg.Journal, cfg.TrialAttemptID = tc.journal, tc.trialID
			})

			require.NoError(t, s.Load(t.Context()))

			assert.Equal(t, [][2]string{{"v0.6.0", tc.trialID}}, tc.journal.callLog(),
				"the running version and the trial attempt ID")
			st := s.Status()
			assert.Equal(t, tc.want, st.LastOutcome)
			assert.True(t, st.AutoCheck)
			require.Len(t, rec.snapshots(), 1, "one transition")
			assert.Equal(t, st, rec.snapshots()[0])
		})
	}
}

// TestUpdateServiceConfirmStarted covers FR-023: an update that no trial
// reported healthy counts only once this launch's window has started.
func TestUpdateServiceConfirmStarted(t *testing.T) {
	succeeded := UpdateOutcome{FromVersion: "v0.5.0", ToVersion: "v0.6.0", Succeeded: true}

	t.Run("reports the success", func(t *testing.T) {
		journal := &fakeJournal{started: &succeeded}
		s, rec := newTestUpdateService(t, func(cfg *UpdateServiceConfig) { cfg.Journal = journal })

		s.ConfirmStarted()

		assert.Equal(t, []string{"v0.6.0"}, journal.confirmLog(), "asked for the running version")
		assert.Equal(t, &succeeded, s.Status().LastOutcome)
		require.Len(t, rec.snapshots(), 1)
	})

	for name, configure := range map[string]func(cfg *UpdateServiceConfig){
		"trial launch":     func(cfg *UpdateServiceConfig) { cfg.TrialAttemptID = "attempt-9" },
		"unofficial build": func(cfg *UpdateServiceConfig) { cfg.Build.Official = false },
	} {
		t.Run(name+" leaves the journal alone", func(t *testing.T) {
			journal := &fakeJournal{started: &succeeded}
			s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
				cfg.Journal = journal
				configure(cfg)
			})

			s.ConfirmStarted()

			assert.Empty(t, journal.confirmLog())
			assert.Nil(t, s.Status().LastOutcome)
		})
	}
}

func TestUpdateServiceLoadLogsAJournalError(t *testing.T) {
	const secret = "access-secret-c0ffee"
	for _, tc := range []struct {
		name    string
		journal *fakeJournal
		want    *UpdateOutcome
	}{
		{name: "unreadable record", journal: &fakeJournal{err: fmt.Errorf("read /home/%s/update-state.json: permission denied", secret)}},
		{
			name:    "notice not consumed",
			journal: &fakeJournal{outcome: failedStartOutcome, found: true, err: fmt.Errorf("write %s: disk full", secret)},
			want:    &failedStartOutcome,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs logRecorder
			s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
				cfg.Journal, cfg.Logf = tc.journal, logs.logf
			})

			require.NoError(t, s.Load(t.Context()), "a journal error does not block Load")

			st := s.Status()
			assert.True(t, st.AutoCheck, "the setting still loads")
			assert.Equal(t, tc.want, st.LastOutcome, "an outcome is shown even when it could not be consumed")
			assert.Contains(t, logs.text(), "update outcome")
			assert.NotContains(t, logs.text(), secret)
		})
	}
}

func TestUpdateServiceLoadWithoutAJournal(t *testing.T) {
	s, _ := newTestUpdateService(t, nil)

	require.NoError(t, s.Load(t.Context()))

	assert.Nil(t, s.Status().LastOutcome)
}

func TestUpdateServiceLoadLeavesTheJournalToOfficialBuilds(t *testing.T) {
	for name, build := range map[string]InstalledBuild{
		"unofficial build":  {Version: "v0.6.0", OS: "linux", Arch: "amd64"},
		"development build": {OS: "linux", Arch: "amd64"},
	} {
		t.Run(name, func(t *testing.T) {
			journal := &fakeJournal{outcome: failedStartOutcome, found: true}
			s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
				cfg.Build, cfg.Journal = build, journal
			})

			require.NoError(t, s.Load(t.Context()))

			assert.Empty(t, journal.callLog(), "the record belongs to the installed official build")
			assert.Nil(t, s.Status().LastOutcome)
		})
	}
}

func TestCompleteTrialKeepsTheOutcomeFromLoad(t *testing.T) {
	journal := &fakeJournal{outcome: failedStartOutcome, found: true}
	s, _ := newTestUpdateService(t, func(cfg *UpdateServiceConfig) {
		cfg.Journal, cfg.TrialAttemptID = journal, "attempt-9"
	})
	require.NoError(t, s.Load(t.Context()))
	loaded := s.Status()

	s.CompleteTrial(UpdateOutcome{FromVersion: "v0.6.0", ToVersion: "v0.7.0", Succeeded: true})

	assert.Equal(t, loaded, s.Status(), "LastOutcome is set once per launch")
}

func TestUpdateOutcomeFailureText(t *testing.T) {
	for _, tc := range []struct {
		name        string
		outcome     UpdateOutcome
		wantMessage string
		wantNext    string
	}{
		{
			name:        "success",
			outcome:     UpdateOutcome{FromVersion: "v0.6.0", ToVersion: "v0.7.0", Succeeded: true},
			wantMessage: "",
			wantNext:    "",
		},
		{
			name:        "apply",
			outcome:     UpdateOutcome{FailedStep: UpdateStepApply, NextStep: UpdateNextRetryLater},
			wantMessage: "The update could not be installed. The previous version is still installed.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "start",
			outcome:     failedStartOutcome,
			wantMessage: "The new version did not start. The previous version and its data were restored.",
			wantNext:    wantRetryLater,
		},
		{
			name:        "recovery",
			outcome:     UpdateOutcome{FailedStep: UpdateStepRecovery, NextStep: UpdateNextManualRestore},
			wantMessage: "The previous version could not be restored automatically.",
			wantNext:    "Restore the previous version by hand as described in docs/self-update.md.",
		},
		{
			name:        "recorded next step wins",
			outcome:     UpdateOutcome{FailedStep: UpdateStepStart, NextStep: UpdateNextManualDownload},
			wantMessage: "The new version did not start. The previous version and its data were restored.",
			wantNext:    wantManualDownload,
		},
		{
			name:        "unknown codes fall back to the table",
			outcome:     UpdateOutcome{FailedStep: UpdateStepRecovery, NextStep: "call-a-friend"},
			wantMessage: "The previous version could not be restored automatically.",
			wantNext:    "Restore the previous version by hand as described in docs/self-update.md.",
		},
		{
			name:        "unknown step",
			outcome:     UpdateOutcome{FailedStep: "teleport"},
			wantMessage: "The update failed.",
			wantNext:    wantRetryLater,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message, next := tc.outcome.FailureText()

			assert.Equal(t, tc.wantMessage, message)
			assert.Equal(t, tc.wantNext, next)
		})
	}
}

func TestUpdateServiceUnsubscribeStopsTheListener(t *testing.T) {
	s, rec := newTestUpdateService(t, nil)
	var calls atomic.Int32
	unsubscribe := s.OnStatusChange(func(UpdateStatus) { calls.Add(1) })
	require.NoError(t, s.SetAutoCheck(t.Context(), false))
	require.EqualValues(t, 1, calls.Load())

	unsubscribe()
	require.NoError(t, s.SetAutoCheck(t.Context(), true))

	assert.EqualValues(t, 1, calls.Load(), "no call after unsubscribe")
	assert.Len(t, rec.snapshots(), 2, "other listeners still run")
	unsubscribe()
}
