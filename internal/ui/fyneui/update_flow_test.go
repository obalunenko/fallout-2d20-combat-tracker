package fyneui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appsvc "github.com/obalunenko/fallout/internal/app"
	"github.com/obalunenko/fallout/internal/domain"
)

// These tests drive the real UpdateService through the real update dialogs.
// Only the ports to GitHub, the file system, and the database are fakes.

type flowSource struct{ releases []appsvc.Release }

func (s flowSource) ListReleases(context.Context) ([]appsvc.Release, error) { return s.releases, nil }

type flowStager struct {
	mu       sync.Mutex
	stages   int
	discards int
}

func (s *flowStager) CheckInstallable(context.Context) error { return nil }

func (s *flowStager) Stage(_ context.Context, asset appsvc.ReleaseAsset, progress func(done, total int64)) (appsvc.StagedUpdate, error) {
	s.mu.Lock()
	s.stages++
	s.mu.Unlock()
	progress(asset.Size, asset.Size)
	return appsvc.StagedUpdate{NewPath: "/opt/fallout-tracker.new"}, nil
}

func (s *flowStager) Discard(appsvc.StagedUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discards++
	return nil
}

func (s *flowStager) counts() (stages, discards int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stages, s.discards
}

type flowSettings struct{}

func (flowSettings) GetUpdateSettings(context.Context) (domain.UpdateSettings, bool, error) {
	return domain.UpdateSettings{}, false, nil
}

func (flowSettings) SaveUpdateSettings(context.Context, domain.UpdateSettings) error { return nil }

// flowRelease is a release that satisfies release contract v1.
func flowRelease(tag, notes string) appsvc.Release {
	r := appsvc.Release{Tag: tag, Notes: notes}
	for _, target := range appsvc.ReleaseTargets() {
		if len(r.Assets) > 0 && r.Assets[len(r.Assets)-1].Name == target.Asset {
			continue
		}
		r.Assets = append(r.Assets, appsvc.ReleaseAsset{
			Name:   target.Asset,
			Size:   1024,
			State:  "uploaded",
			Digest: "sha256:" + strings.Repeat("ab", 32),
			URL:    "https://github.com/obalunenko/fallout-2d20-combat-tracker/releases/download/" + tag + "/" + target.Asset,
		})
	}
	return r
}

type updateFlow struct {
	*updateHarness
	svc    *appsvc.UpdateService
	stager *flowStager
	quits  func() int
	// states receives every state the service publishes, after the UI.
	states chan appsvc.UpdateState
}

func newUpdateFlow(t *testing.T) *updateFlow {
	t.Helper()
	stager := &flowStager{}
	var mu sync.Mutex
	quits := 0
	svc := appsvc.NewUpdateService(appsvc.UpdateServiceConfig{
		Build:  appsvc.InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "amd64"},
		Source: flowSource{releases: []appsvc.Release{flowRelease("v0.6.1", "Bug fixes."), flowRelease("v0.7.0", "Faster turns.")}},
		Stager: stager,
		Quit: func() {
			mu.Lock()
			defer mu.Unlock()
			quits++
		},
		Settings: flowSettings{},
		Logf:     t.Logf,
	})
	require.NoError(t, svc.Load(t.Context()))
	f := &updateFlow{
		updateHarness: newUpdateHarness(t, svc),
		svc:           svc,
		stager:        stager,
		quits: func() int {
			mu.Lock()
			defer mu.Unlock()
			return quits
		},
		states: make(chan appsvc.UpdateState, 64),
	}
	svc.OnStatusChange(func(st appsvc.UpdateStatus) { f.states <- st.State })
	return f
}

// changelog returns the text of the open offer's changelog.
func (f *updateFlow) changelog(t *testing.T) string {
	t.Helper()
	for _, o := range f.overlay() {
		if e, ok := o.(*widget.Entry); ok {
			return e.Text
		}
	}
	require.Fail(t, "no changelog in the open dialog")
	return ""
}

// waitFor waits until the service publishes state. The flow's own listener
// runs after the UI's, on the same goroutine, so by the time it reports, the
// UI has finished redrawing for that state.
func (f *updateFlow) waitFor(t *testing.T, state appsvc.UpdateState) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case got := <-f.states:
			if got == state {
				return
			}
		case <-timeout:
			require.Failf(t, "timeout", "state %s not reached, have %s", state, f.svc.Status().State)
		}
	}
}

// TestUpdateFlowFromCheckToRestart covers FR-001, FR-008, FR-009, FR-013,
// FR-017 and FR-018 on the real service and screen.
func TestUpdateFlowFromCheckToRestart(t *testing.T) {
	f := newUpdateFlow(t)

	f.svc.StartAutomaticCheck(t.Context())
	f.waitFor(t, appsvc.UpdateAvailable)

	require.Equal(t, 1, f.dialogs(), "the automatic check opens the offer by itself")
	assert.Contains(t, f.labels(), "Installed: v0.6.0")
	assert.Contains(t, f.labels(), "Available: v0.7.0")
	assert.Equal(t, "## v0.7.0\nFaster turns.\n\n## v0.6.1\nBug fixes.", f.changelog(t),
		"the offer lists every newer release, newest first (FR-009)")
	stages, _ := f.stager.counts()
	assert.Zero(t, stages, "nothing is downloaded before Update now (FR-013)")
	label, _ := updateButtonLabel(f.svc.Status())
	assert.Equal(t, "UPDATE: v0.7.0", label)

	test.Tap(f.button(t, "Update now"))
	f.waitFor(t, appsvc.UpdateReadyToRestart)

	require.Equal(t, 1, f.dialogs(), "the restart prompt replaces the offer")
	f.labelContaining(t, "Unsaved input in open dialogs will be lost")
	stages, _ = f.stager.counts()
	assert.Equal(t, 1, stages)
	assert.Zero(t, f.quits(), "nothing is applied before Restart now")
	assert.Equal(t, appsvc.UpdateReadyToRestart, f.svc.Status().State)

	test.Tap(f.button(t, "Restart now"))

	assert.Equal(t, 1, f.quits(), "Restart now quits the app once")
	staged, ok := f.svc.Shutdown()
	require.True(t, ok, "cmd applies the approved update after the shutdown")
	assert.Equal(t, appsvc.StagedUpdate{
		AttemptID:   f.svc.Status().AttemptID,
		FromVersion: "v0.6.0",
		ToVersion:   "v0.7.0",
		NewPath:     "/opt/fallout-tracker.new",
	}, staged)
	assert.Zero(t, f.refreshes, "update events never refresh the tracker views")
}

// TestUpdateFlowLaterThenQuitDiscards covers FR-017 on the real service and
// screen: Later keeps the staged file for the run, and quitting without a
// restart removes it.
func TestUpdateFlowLaterThenQuitDiscards(t *testing.T) {
	f := newUpdateFlow(t)
	f.svc.StartAutomaticCheck(t.Context())
	f.waitFor(t, appsvc.UpdateAvailable)
	test.Tap(f.button(t, "Update now"))
	f.waitFor(t, appsvc.UpdateReadyToRestart)

	test.Tap(f.button(t, "Later"))

	assert.Zero(t, f.dialogs())
	assert.Equal(t, appsvc.UpdateReadyToRestart, f.svc.Status().State, "the staged update is kept for the run")
	assert.Zero(t, f.quits())

	_, apply := f.svc.Shutdown()

	assert.False(t, apply, "quitting without a restart applies nothing")
	_, discards := f.stager.counts()
	assert.Equal(t, 1, discards, "quitting without a restart removes the staged file")
}
