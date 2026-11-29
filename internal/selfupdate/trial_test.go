package selfupdate

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
)

const testAttemptID = "0f8c4b1e2d3a49f6a7b8c9d0e1f2a3b4"

// newTestTrial returns the trial that TrialFromEnv finds for the record at
// statePath, with its waits shortened.
func newTestTrial(t *testing.T, statePath string) *Trial {
	t.Helper()
	t.Setenv(trialAttemptEnv, testAttemptID)
	t.Setenv(trialStateEnv, statePath)
	trial, ok := TrialFromEnv()
	require.True(t, ok)
	trial.journal.retryEvery = 5 * time.Millisecond
	trial.appliedWait = 2 * time.Second
	trial.appliedPoll = 10 * time.Millisecond
	trial.oldRemoveRetryWait = 50 * time.Millisecond
	return trial
}

// trialRecord returns the record of the attempt under test in state, with
// its old executable in dir.
func trialRecord(dir string, state RecordState) Record {
	exe := filepath.Join(dir, exeName("fallout-tracker"))
	return Record{
		AttemptID:     testAttemptID,
		FromVersion:   "v0.6.0",
		ToVersion:     "v0.7.0",
		State:         state,
		Executable:    exe,
		OldExecutable: exe + oldSuffix,
		Database:      filepath.Join(dir, "tracker.db"),
		DatabaseCopy:  filepath.Join(dir, "tracker.db"+dbCopySuffix),
	}
}

func TestTrialFromEnv(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), journalFileName)

	t.Run("trial launch", func(t *testing.T) {
		t.Setenv(trialAttemptEnv, testAttemptID)
		t.Setenv(trialStateEnv, statePath)

		trial, ok := TrialFromEnv()

		require.True(t, ok)
		assert.Equal(t, testAttemptID, trial.AttemptID())
		assert.Equal(t, statePath, trial.journal.path)
		assertTrialVarsUnset(t)
	})

	t.Run("normal launch", func(t *testing.T) {
		t.Setenv(trialStateEnv, statePath)

		_, ok := TrialFromEnv()

		assert.False(t, ok, "an attempt ID and a record path are both required")
		assertTrialVarsUnset(t)
	})
}

func assertTrialVarsUnset(t *testing.T) {
	t.Helper()
	for _, key := range []string{trialAttemptEnv, trialStateEnv} {
		_, set := os.LookupEnv(key)
		assert.False(t, set, "%s must be removed from the environment", key)
	}
}

func TestTrialMarkHealthy(t *testing.T) {
	tests := map[string]struct {
		mutate  func(*Record)
		running string
		healthy bool
	}{
		"matching attempt": {running: "v0.7.0", healthy: true},
		"other attempt":    {mutate: func(r *Record) { r.AttemptID = "1a2b3c" }, running: "v0.7.0"},
		"other version":    {running: "v0.6.0"},
		"not applying":     {mutate: func(r *Record) { r.State = RecordFailed }, running: "v0.7.0"},
		"already applied":  {mutate: func(r *Record) { r.State = RecordApplied }, running: "v0.7.0"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			statePath := filepath.Join(dir, journalFileName)
			rec := trialRecord(dir, RecordApplying)
			if tc.mutate != nil {
				tc.mutate(&rec)
			}
			writeRecord(t, statePath, rec)
			before := readFile(t, statePath)

			err := newTestTrial(t, statePath).MarkHealthy(tc.running)

			if tc.healthy {
				require.NoError(t, err)
				got := readRecord(t, statePath)
				assert.Equal(t, RecordHealthy, got.State)
				rec.State, rec.Schema, rec.UpdatedAt = RecordHealthy, got.Schema, got.UpdatedAt
				assert.Equal(t, rec, got, "only the state changes")
				return
			}
			assert.Error(t, err)
			assert.Equal(t, before, readFile(t, statePath), "a mismatch leaves the record unchanged")
		})
	}

	t.Run("no record", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), journalFileName)

		err := newTestTrial(t, statePath).MarkHealthy("v0.7.0")

		assert.Error(t, err)
		assert.False(t, exists(t, statePath))
	})
}

func TestTrialFinishWaitsForApplied(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, journalFileName)
	rec := trialRecord(dir, RecordHealthy)
	writeRecord(t, statePath, rec)
	require.NoError(t, os.WriteFile(rec.OldExecutable, []byte("previous version"), 0o755))
	trial := newTestTrial(t, statePath)

	type result struct {
		outcome app.UpdateOutcome
		ok      bool
	}
	done := make(chan result, 1)
	go func() {
		outcome, ok := trial.Finish(t.Context())
		done <- result{outcome, ok}
	}()

	healthy := readFile(t, statePath)
	time.Sleep(100 * time.Millisecond) // Several polls see healthy.
	assert.True(t, exists(t, rec.OldExecutable), "nothing changes before applied")
	assert.Equal(t, healthy, readFile(t, statePath), "nothing changes before applied")

	rec.State = RecordApplied
	writeRecord(t, statePath, rec)
	got := <-done

	require.True(t, got.ok)
	assert.Equal(t, app.UpdateOutcome{FromVersion: "v0.6.0", ToVersion: "v0.7.0", Succeeded: true}, got.outcome)
	assert.False(t, exists(t, rec.OldExecutable), "the previous executable is deleted")
	assert.False(t, exists(t, statePath), "the record is cleared")
}

func TestTrialFinishKeepsRecordWhileOldExecutableStays(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, journalFileName)
	rec := trialRecord(dir, RecordApplied)
	writeRecord(t, statePath, rec)
	installFile(t, fixtures.sleeper, rec.OldExecutable)
	trial := newTestTrial(t, statePath)
	var removes atomic.Int32
	trial.remove = func(name string) error {
		removes.Add(1)
		if runtime.GOOS != "windows" {
			return errInjected // Unix deletes a running file, so inject the lock.
		}
		return os.Remove(name)
	}
	// On Windows a process running from <exe>.old blocks its delete for real.
	startHolder(t, rec.OldExecutable)

	outcome, ok := trial.Finish(t.Context())

	require.True(t, ok, "the update succeeded even though the cleanup did not")
	assert.Equal(t, app.UpdateOutcome{FromVersion: "v0.6.0", ToVersion: "v0.7.0", Succeeded: true}, outcome)
	assert.Equal(t, int32(2), removes.Load(), "the delete is retried once")
	assert.True(t, exists(t, rec.OldExecutable))
	got := readRecord(t, statePath)
	assert.True(t, got.Consumed, "a later launch retries the cleanup without a second notice")
	assert.Equal(t, RecordApplied, got.State)
}

func TestTrialFinishWithoutApplied(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, journalFileName)
	rec := trialRecord(dir, RecordHealthy)
	writeRecord(t, statePath, rec)
	require.NoError(t, os.WriteFile(rec.OldExecutable, []byte("previous version"), 0o755))
	before := readFile(t, statePath)

	t.Run("wait ends", func(t *testing.T) {
		trial := newTestTrial(t, statePath)
		trial.appliedWait = 200 * time.Millisecond

		_, ok := trial.Finish(t.Context())

		assert.False(t, ok)
	})

	t.Run("context ends", func(t *testing.T) {
		trial := newTestTrial(t, statePath)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		t.Cleanup(cancel)

		_, ok := trial.Finish(ctx)

		assert.False(t, ok)
	})

	assert.True(t, exists(t, rec.OldExecutable), "the next launch handles the previous executable")
	assert.Equal(t, before, readFile(t, statePath), "the next launch handles the record")
}
