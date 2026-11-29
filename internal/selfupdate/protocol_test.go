package selfupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
)

// frozen explains a failure of this file's tests.
const frozen = "apply protocol v1 identifiers are a contract with every installed updater and never change " +
	"(constitution Principle VIII, contracts/update-apply-protocol.md §7); add a new protocol version instead"

func TestProtocolV1TrialVariables(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "FALLOUT_TRACKER_UPDATE_TRIAL", trialAttemptEnv, frozen)
	assert.Equal(t, "FALLOUT_TRACKER_UPDATE_STATE", trialStateEnv, frozen)
}

func TestProtocolV1RecordLocation(t *testing.T) {
	t.Parallel()
	configDir, err := os.UserConfigDir()
	require.NoError(t, err)

	path, err := DefaultJournalPath()

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(configDir, "fallout-tracker", "update-state.json"), path, frozen)
}

func TestProtocolV1LockLocation(t *testing.T) {
	t.Parallel()
	configDir, err := os.UserConfigDir()
	require.NoError(t, err)

	path, err := DefaultLockPath()

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(configDir, "fallout-tracker", "update.lock"), path, frozen)
}

func TestProtocolV1StaleSiblingPrefix(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ".stale-", staleInfix, frozen)
}

func TestProtocolV1Values(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"applying", "healthy", "applied", "rolling-back", "failed"}, []string{
		string(RecordApplying), string(RecordHealthy), string(RecordApplied), string(RecordRollingBack), string(RecordFailed),
	}, "state: "+frozen)
	assert.Equal(t, []string{"apply", "start", "recovery"}, []string{
		string(app.UpdateStepApply), string(app.UpdateStepStart), string(app.UpdateStepRecovery),
	}, "failedStep: "+frozen)
	assert.Equal(t, []string{"retry-later", "manual-download", "manual-restore"}, []string{
		app.UpdateNextRetryLater, app.UpdateNextManualDownload, app.UpdateNextManualRestore,
	}, "nextStep: "+frozen)
	assert.Equal(t, 1, recordSchema, "schema: "+frozen)
}

// recordV1 is a schema-1 record as any v1 parent writes it.
const recordV1 = `{
  "schema": 1,
  "attemptId": "0f8c4b1e2d3a49f6a7b8c9d0e1f2a3b4",
  "fromVersion": "v0.6.0",
  "toVersion": "v0.7.0",
  "state": "failed",
  "failedStep": "recovery",
  "nextStep": "manual-restore",
  "executable": "/abs/path/fallout-tracker",
  "oldExecutable": "/abs/path/fallout-tracker.old",
  "database": "/abs/path/tracker.db",
  "databaseCopy": "/abs/path/tracker.db.pre-update",
  "updatedAt": "2026-11-28T12:00:00Z",
  "consumed": true
}`

func recordV1Value() Record {
	return Record{
		Schema:        1,
		AttemptID:     "0f8c4b1e2d3a49f6a7b8c9d0e1f2a3b4",
		FromVersion:   "v0.6.0",
		ToVersion:     "v0.7.0",
		State:         RecordFailed,
		FailedStep:    app.UpdateStepRecovery,
		NextStep:      app.UpdateNextManualRestore,
		Executable:    "/abs/path/fallout-tracker",
		OldExecutable: "/abs/path/fallout-tracker.old",
		Database:      "/abs/path/tracker.db",
		DatabaseCopy:  "/abs/path/tracker.db.pre-update",
		UpdatedAt:     time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC),
		Consumed:      true,
	}
}

func TestProtocolV1RecordFields(t *testing.T) {
	t.Parallel()

	t.Run("written", func(t *testing.T) {
		t.Parallel()
		data, err := json.Marshal(recordV1Value())
		require.NoError(t, err)

		var got, want map[string]any
		require.NoError(t, json.Unmarshal(data, &got))
		require.NoError(t, json.Unmarshal([]byte(recordV1), &want))
		assert.Equal(t, want, got, frozen)
	})

	t.Run("read", func(t *testing.T) {
		t.Parallel()
		var got Record
		require.NoError(t, json.Unmarshal([]byte(recordV1), &got))

		assert.Equal(t, recordV1Value(), got, frozen)
	})

	t.Run("read with a field added by a later version", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal(t)
		require.NoError(t, os.MkdirAll(filepath.Dir(j.path), 0o700))
		later := recordV1[:len(recordV1)-1] + `,"addedLater": true}`
		require.NoError(t, os.WriteFile(j.path, []byte(later), 0o600))

		got, found, err := j.Read()

		require.NoError(t, err)
		require.True(t, found, "optional fields of a later version keep the record readable: "+frozen)
		assert.Equal(t, recordV1Value(), got)
	})
}
