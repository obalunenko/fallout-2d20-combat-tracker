package selfupdate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
)

var errInjected = errors.New("injected failure")

func newTestJournal(t *testing.T) *Journal {
	t.Helper()
	j := NewJournal(filepath.Join(t.TempDir(), "config", journalFileName))
	j.retryEvery = 5 * time.Millisecond
	return j
}

func fullRecord() Record {
	return Record{
		AttemptID:     "0f8c4b1e2d3a49f6a7b8c9d0e1f2a3b4",
		FromVersion:   "v0.6.0",
		ToVersion:     "v0.7.0",
		State:         RecordFailed,
		FailedStep:    app.UpdateStepRecovery,
		NextStep:      app.UpdateNextManualRestore,
		Executable:    "/opt/fallout/fallout-tracker",
		OldExecutable: "/opt/fallout/fallout-tracker.old",
		Database:      "/home/gm/.config/fallout-tracker/tracker.db",
		DatabaseCopy:  "/home/gm/.config/fallout-tracker/tracker.db.pre-update",
		Consumed:      true,
	}
}

func TestJournalRoundTrip(t *testing.T) {
	t.Parallel()
	j := newTestJournal(t)
	want := fullRecord()

	before := time.Now().UTC()
	require.NoError(t, j.Write(want))
	after := time.Now().UTC()
	got, found, err := j.Read()

	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1, got.Schema, "Write stamps schema 1")
	assert.False(t, got.UpdatedAt.Before(before) || got.UpdatedAt.After(after), "Write stamps the time of the change")
	want.Schema, want.UpdatedAt = got.Schema, got.UpdatedAt
	assert.Equal(t, want, got)
}

func TestJournalReadMissingRecord(t *testing.T) {
	t.Parallel()
	j := newTestJournal(t)
	j.retryFor = 5 * time.Second

	start := time.Now()
	_, found, err := j.Read()

	require.NoError(t, err)
	assert.False(t, found)
	assert.Less(t, time.Since(start), time.Second, "a missing record is not retried")
}

func TestJournalWritesEveryStateAtomically(t *testing.T) {
	t.Parallel()
	j := newTestJournal(t)
	var previous []byte
	j.rename = func(oldpath, newpath string) error {
		assert.Equal(t, j.path, newpath)
		assert.Equal(t, filepath.Dir(j.path), filepath.Dir(oldpath), "the temp file sits next to the record")
		current, err := os.ReadFile(newpath)
		if previous == nil {
			assert.ErrorIs(t, err, os.ErrNotExist)
		} else {
			assert.Equal(t, previous, current, "the record keeps its old content until the rename")
		}
		next, err := os.ReadFile(oldpath)
		require.NoError(t, err)
		var rec Record
		assert.NoError(t, json.Unmarshal(next, &rec), "the temp file is complete before the rename")
		return os.Rename(oldpath, newpath)
	}

	for _, state := range []RecordState{RecordApplying, RecordHealthy, RecordApplied, RecordRollingBack, RecordFailed} {
		rec := fullRecord()
		rec.State = state
		require.NoError(t, j.Write(rec))

		got, found, err := j.Read()
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, state, got.State)
		previous = readFile(t, j.path)
	}
	entries, err := os.ReadDir(filepath.Dir(j.path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp file remains")
}

func TestJournalRecordHoldsOnlySchemaFields(t *testing.T) {
	t.Parallel()
	j := newTestJournal(t)
	require.NoError(t, j.Write(fullRecord()))

	var fields map[string]any
	require.NoError(t, json.Unmarshal(readFile(t, j.path), &fields))

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{
		"schema", "attemptId", "fromVersion", "toVersion", "state", "failedStep", "nextStep",
		"executable", "oldExecutable", "database", "databaseCopy", "updatedAt", "consumed",
	}, keys, "the record holds versions and paths only, never tracker data or the assistant secret")
}

func TestJournalRetriesTransientFailures(t *testing.T) {
	t.Parallel()

	t.Run("read", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal(t)
		require.NoError(t, j.Write(fullRecord()))
		var calls atomic.Int32
		j.readFile = func(name string) ([]byte, error) {
			if calls.Add(1) <= 3 {
				return nil, errInjected
			}
			return os.ReadFile(name)
		}

		_, found, err := j.Read()

		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, int32(4), calls.Load())
	})

	t.Run("write", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal(t)
		var calls atomic.Int32
		j.rename = func(oldpath, newpath string) error {
			if calls.Add(1) <= 3 {
				return errInjected
			}
			return os.Rename(oldpath, newpath)
		}

		require.NoError(t, j.Write(fullRecord()))

		assert.Equal(t, int32(4), calls.Load())
		assert.Equal(t, RecordFailed, readRecord(t, j.path).State)
		entries, err := os.ReadDir(filepath.Dir(j.path))
		require.NoError(t, err)
		assert.Len(t, entries, 1, "failed attempts leave no temp file")
	})
}

func TestJournalGivesUpAfterRetryLimit(t *testing.T) {
	t.Parallel()
	const limit = 200 * time.Millisecond

	t.Run("read", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal(t)
		j.retryFor = limit
		j.readFile = func(string) ([]byte, error) { return nil, errInjected }

		start := time.Now()
		_, _, err := j.Read()

		assert.ErrorIs(t, err, errInjected)
		assert.GreaterOrEqual(t, time.Since(start), limit)
		assert.Less(t, time.Since(start), 5*limit)
	})

	t.Run("write", func(t *testing.T) {
		t.Parallel()
		j := newTestJournal(t)
		j.retryFor = limit
		j.rename = func(string, string) error { return errInjected }

		start := time.Now()
		err := j.Write(fullRecord())

		assert.ErrorIs(t, err, errInjected)
		assert.GreaterOrEqual(t, time.Since(start), limit)
		assert.Less(t, time.Since(start), 5*limit)
	})
}

func TestJournalSetsAsideUnknownRecord(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"newer schema": `{"schema": 2, "attemptId": "abc", "state": "applying"}`,
		"no schema":    `{"attemptId": "abc", "state": "applying"}`,
		"not JSON":     `update-state`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := newTestJournal(t)
			require.NoError(t, os.MkdirAll(filepath.Dir(j.path), 0o700))
			require.NoError(t, os.WriteFile(j.path, []byte(content), 0o600))

			_, found, err := j.Read()

			require.NoError(t, err)
			assert.False(t, found, "an unknown record is ignored")
			assert.False(t, exists(t, j.path))
			assert.Equal(t, content, string(readFile(t, j.path+".unknown")))
		})
	}
}

// outcomeEnv is an install after an update attempt, with every file the
// startup rules can touch (apply protocol §5): <exe>, <exe>.new, <exe>.old,
// <db>, and <db>.pre-update.
type outcomeEnv struct {
	j       *Journal
	exe, db string
}

// Versions of the attempt in outcomeRecord.
const (
	outcomeFrom  = "v0.6.0"
	outcomeTo    = "v0.7.0"
	outcomeOther = "v0.8.0"
)

func newOutcomeEnv(t *testing.T) *outcomeEnv {
	t.Helper()
	root := t.TempDir()
	e := &outcomeEnv{
		j:   newTestJournal(t),
		exe: filepath.Join(root, "install", exeName("fallout-tracker")),
		db:  filepath.Join(root, "data", "tracker.db"),
	}
	// Every record reads as left behind by an earlier launch, not as an
	// attempt in progress.
	e.j.liveFor = 0
	for _, path := range []string{e.exe, e.exe + newSuffix, e.exe + oldSuffix, e.db, e.db + dbCopySuffix} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(filepath.Base(path)), 0o600))
	}
	return e
}

// record returns the record of attempt-7 from outcomeFrom to outcomeTo in
// state, for e's files.
func (e *outcomeEnv) record(state RecordState) Record {
	return Record{
		AttemptID:     "attempt-7",
		FromVersion:   outcomeFrom,
		ToVersion:     outcomeTo,
		State:         state,
		Executable:    e.exe,
		OldExecutable: e.exe + oldSuffix,
		Database:      e.db,
		DatabaseCopy:  e.db + dbCopySuffix,
	}
}

// present returns which of e's files exist: "exe", "new", "old", "db", and
// "copy".
func (e *outcomeEnv) present(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, f := range []struct{ role, path string }{
		{"exe", e.exe}, {"new", e.exe + newSuffix}, {"old", e.exe + oldSuffix},
		{"db", e.db}, {"copy", e.db + dbCopySuffix},
	} {
		if exists(t, f.path) {
			out = append(out, f.role)
		}
	}
	return out
}

// failedOutcome is the outcome of a failed attempt-7.
func failedOutcome(step app.UpdateFailedStep, next string) *app.UpdateOutcome {
	return &app.UpdateOutcome{FromVersion: outcomeFrom, ToVersion: outcomeTo, FailedStep: step, NextStep: next}
}

var updatedOutcome = &app.UpdateOutcome{FromVersion: outcomeFrom, ToVersion: outcomeTo, Succeeded: true}

func TestJournalTakeOutcome(t *testing.T) {
	t.Parallel()
	all := []string{"exe", "new", "old", "db", "copy"}
	tests := []struct {
		name     string
		state    RecordState
		step     app.UpdateFailedStep
		next     string
		consumed bool
		running  string
		// noExe removes <exe> first.
		noExe bool

		want      *app.UpdateOutcome
		wantFiles []string
		// wantConsumed is false when the record must be cleared, true when
		// it must be kept and marked consumed.
		wantConsumed bool
		// wantUnchanged means the record must stay exactly as written.
		wantUnchanged bool
	}{
		// The new version never reported healthy: ConfirmStarted decides
		// once the window has started (FR-023).
		{name: "applying at the new version", state: RecordApplying, running: outcomeTo, wantFiles: all, wantUnchanged: true},
		// The rollback never began, so the data is untouched.
		{name: "applying at the old version", state: RecordApplying, running: outcomeFrom,
			want: failedOutcome(app.UpdateStepApply, app.UpdateNextRetryLater), wantFiles: []string{"exe", "db", "copy"}},
		{name: "applying at the old version without exe", state: RecordApplying, running: outcomeFrom, noExe: true,
			want: failedOutcome(app.UpdateStepApply, app.UpdateNextRetryLater), wantFiles: []string{"new", "old", "db", "copy"}},
		// The GM installed or restored another version by hand.
		{name: "applying at another version", state: RecordApplying, running: outcomeOther, wantFiles: []string{"exe", "db", "copy"}},
		{name: "healthy at the old version", state: RecordHealthy, running: outcomeFrom, wantFiles: []string{"exe", "db", "copy"}},
		{name: "applied at another version", state: RecordApplied, running: outcomeOther, wantFiles: []string{"exe", "db", "copy"}},
		{name: "healthy at another version without exe", state: RecordHealthy, running: outcomeOther, noExe: true, wantFiles: []string{"new", "old", "db", "copy"}},
		// The parent died before the record read applied.
		{name: "healthy at the new version", state: RecordHealthy, running: outcomeTo, want: updatedOutcome, wantFiles: []string{"exe", "new", "db", "copy"}},
		{name: "applied at the new version", state: RecordApplied, running: outcomeTo, want: updatedOutcome, wantFiles: []string{"exe", "new", "db", "copy"}},
		{name: "consumed applied at the new version", state: RecordApplied, consumed: true, running: outcomeTo, wantFiles: []string{"exe", "new", "db", "copy"}},
		// The parent died during the rollback: everything stays for the
		// manual restore.
		{name: "rolling back at the old version", state: RecordRollingBack, running: outcomeFrom,
			want: failedOutcome(app.UpdateStepRecovery, app.UpdateNextManualRestore), wantFiles: all, wantConsumed: true},
		{name: "rolling back at the new version", state: RecordRollingBack, running: outcomeTo,
			want: failedOutcome(app.UpdateStepRecovery, app.UpdateNextManualRestore), wantFiles: all, wantConsumed: true},
		{name: "rolling back at another version", state: RecordRollingBack, running: outcomeOther,
			want: failedOutcome(app.UpdateStepRecovery, app.UpdateNextManualRestore), wantFiles: all, wantConsumed: true},
		{name: "consumed rolling back", state: RecordRollingBack, consumed: true, running: outcomeFrom, wantFiles: all, wantConsumed: true},
		{name: "failed start", state: RecordFailed, step: app.UpdateStepStart, next: app.UpdateNextRetryLater, running: outcomeFrom,
			want: failedOutcome(app.UpdateStepStart, app.UpdateNextRetryLater), wantFiles: all, wantConsumed: true},
		{name: "failed recovery", state: RecordFailed, step: app.UpdateStepRecovery, next: app.UpdateNextManualRestore, running: outcomeTo,
			want: failedOutcome(app.UpdateStepRecovery, app.UpdateNextManualRestore), wantFiles: all, wantConsumed: true},
		{name: "consumed failure", state: RecordFailed, step: app.UpdateStepApply, next: app.UpdateNextRetryLater, consumed: true, running: outcomeFrom,
			wantFiles: all, wantConsumed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newOutcomeEnv(t)
			rec := e.record(tc.state)
			rec.FailedStep, rec.NextStep, rec.Consumed = tc.step, tc.next, tc.consumed
			require.NoError(t, e.j.Write(rec))
			if tc.noExe {
				require.NoError(t, os.Remove(e.exe))
			}
			written := readFile(t, e.j.path)

			got, ok, err := e.j.TakeOutcome(t.Context(), tc.running, "")

			require.NoError(t, err)
			if tc.want == nil {
				assert.False(t, ok, "no notice")
			} else {
				assert.True(t, ok)
				assert.Equal(t, *tc.want, got)
			}
			assert.Equal(t, tc.wantFiles, e.present(t), "<db> and <db>.pre-update always stay")
			kept, found, err := e.j.Read()
			require.NoError(t, err)
			switch {
			case tc.wantUnchanged:
				assert.Equal(t, written, readFile(t, e.j.path), "the record is unchanged")
			case tc.wantConsumed:
				require.True(t, found, "the record stays")
				assert.True(t, kept.Consumed)
				kept.Consumed, kept.Schema, kept.UpdatedAt = rec.Consumed, rec.Schema, rec.UpdatedAt
				assert.Equal(t, rec, kept, "only consumed changes")
			default:
				assert.False(t, found, "the record is cleared")
			}

			_, again, err := e.j.TakeOutcome(t.Context(), tc.running, "")
			require.NoError(t, err)
			assert.False(t, again, "a notice is reported once")
			assert.Equal(t, tc.wantFiles, e.present(t))
		})
	}
}

func TestJournalTakeOutcomeSkipsTheTrialsOwnRecord(t *testing.T) {
	t.Parallel()
	for _, state := range []RecordState{RecordApplying, RecordHealthy, RecordApplied, RecordRollingBack, RecordFailed} {
		for _, running := range []string{outcomeFrom, outcomeTo, outcomeOther} {
			t.Run(string(state)+" at "+running, func(t *testing.T) {
				t.Parallel()
				e := newOutcomeEnv(t)
				rec := e.record(state)
				if state == RecordFailed {
					rec.FailedStep, rec.NextStep = app.UpdateStepStart, app.UpdateNextRetryLater
				}
				require.NoError(t, e.j.Write(rec))
				before := readFile(t, e.j.path)

				_, ok, err := e.j.TakeOutcome(t.Context(), running, rec.AttemptID)

				require.NoError(t, err)
				assert.False(t, ok, "the trial side reports its own attempt")
				assert.Equal(t, before, readFile(t, e.j.path), "the record is unchanged")
				assert.Equal(t, []string{"exe", "new", "old", "db", "copy"}, e.present(t), "no cleanup before the parent wrote applied")
			})
		}
	}

	t.Run("another attempt", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)
		rec := e.record(RecordFailed)
		rec.FailedStep, rec.NextStep = app.UpdateStepStart, app.UpdateNextRetryLater
		require.NoError(t, e.j.Write(rec))

		got, ok, err := e.j.TakeOutcome(t.Context(), outcomeFrom, "attempt-8")

		require.NoError(t, err)
		require.True(t, ok, "the record of an earlier attempt follows the usual rules")
		assert.Equal(t, *failedOutcome(app.UpdateStepStart, app.UpdateNextRetryLater), got)
	})
}

func TestJournalTakeOutcomeRetriesALockedOldExecutable(t *testing.T) {
	t.Parallel()
	e := newOutcomeEnv(t)
	rec := e.record(RecordApplied)
	require.NoError(t, e.j.Write(rec))
	var locked atomic.Bool
	locked.Store(true)
	e.j.removeFile = func(name string) error {
		if name == e.exe+oldSuffix && locked.Load() {
			return &os.PathError{Op: "remove", Path: name, Err: errInjected}
		}
		return os.Remove(name)
	}

	got, ok, err := e.j.TakeOutcome(t.Context(), outcomeTo, "")

	require.NoError(t, err, "a locked <exe>.old is retried later, not reported")
	require.True(t, ok)
	assert.Equal(t, *updatedOutcome, got)
	assert.True(t, readRecord(t, e.j.path).Consumed, "the record stays, consumed")
	assert.Contains(t, e.present(t), "old")

	_, ok, err = e.j.TakeOutcome(t.Context(), outcomeTo, "")
	require.NoError(t, err)
	assert.False(t, ok, "the next launch retries the cleanup and reports nothing")
	assert.True(t, readRecord(t, e.j.path).Consumed)

	locked.Store(false)
	_, ok, err = e.j.TakeOutcome(t.Context(), outcomeTo, "")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.False(t, exists(t, e.j.path), "the record is cleared once <exe>.old is gone")
	assert.Equal(t, []string{"exe", "new", "db", "copy"}, e.present(t))
}

func TestJournalTakeOutcomeWithoutARecord(t *testing.T) {
	t.Parallel()

	t.Run("none", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)

		_, ok, err := e.j.TakeOutcome(t.Context(), outcomeTo, "")

		require.NoError(t, err)
		assert.False(t, ok)
		assert.Equal(t, []string{"exe", "new", "old", "db", "copy"}, e.present(t))
	})

	t.Run("unknown schema", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)
		const content = `{"schema": 2, "attemptId": "attempt-7", "state": "failed", "failedStep": "start"}`
		require.NoError(t, os.MkdirAll(filepath.Dir(e.j.path), 0o700))
		require.NoError(t, os.WriteFile(e.j.path, []byte(content), 0o600))

		_, ok, err := e.j.TakeOutcome(t.Context(), outcomeFrom, "")

		require.NoError(t, err)
		assert.False(t, ok, "an unknown record reports nothing")
		assert.False(t, exists(t, e.j.path))
		assert.Equal(t, content, string(readFile(t, e.j.path+".unknown")))
		assert.Equal(t, []string{"exe", "new", "old", "db", "copy"}, e.present(t))
	})

	t.Run("unreadable", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)
		require.NoError(t, e.j.Write(e.record(RecordFailed)))
		e.j.retryFor = 20 * time.Millisecond
		e.j.readFile = func(string) ([]byte, error) { return nil, errInjected }

		_, ok, err := e.j.TakeOutcome(t.Context(), outcomeFrom, "")

		require.ErrorIs(t, err, errInjected)
		assert.False(t, ok)
		assert.Equal(t, []string{"exe", "new", "old", "db", "copy"}, e.present(t))
	})
}

func TestJournalTakeOutcomeReportsANoticeItCannotConsume(t *testing.T) {
	t.Parallel()
	e := newOutcomeEnv(t)
	rec := e.record(RecordFailed)
	rec.FailedStep, rec.NextStep = app.UpdateStepStart, app.UpdateNextRetryLater
	require.NoError(t, e.j.Write(rec))
	e.j.retryFor = 20 * time.Millisecond
	e.j.rename = func(string, string) error { return errInjected }

	got, ok, err := e.j.TakeOutcome(t.Context(), outcomeFrom, "")

	require.ErrorIs(t, err, errInjected, "the failed write is reported for the log")
	require.True(t, ok, "the notice is shown anyway: repeated later rather than lost")
	assert.Equal(t, *failedOutcome(app.UpdateStepStart, app.UpdateNextRetryLater), got)
}

// TestJournalConfirmStarted covers FR-023 for an update that no trial
// reported healthy: it counts once a later launch of the new version has
// shown its main window.
func TestJournalConfirmStarted(t *testing.T) {
	t.Parallel()
	t.Run("applying at the new version", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)
		require.NoError(t, e.j.Write(e.record(RecordApplying)))

		got, ok, err := e.j.ConfirmStarted(outcomeTo)

		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, *updatedOutcome, got)
		assert.Equal(t, []string{"exe", "new", "db", "copy"}, e.present(t), "only <exe>.old is removed")
		assert.False(t, exists(t, e.j.path), "the record is cleared")

		_, again, err := e.j.ConfirmStarted(outcomeTo)
		require.NoError(t, err)
		assert.False(t, again, "a success is reported once")
	})

	for _, tc := range []struct {
		name    string
		state   RecordState
		running string
	}{
		{name: "applying at the old version", state: RecordApplying, running: outcomeFrom},
		{name: "applying at another version", state: RecordApplying, running: outcomeOther},
		{name: "healthy at the new version", state: RecordHealthy, running: outcomeTo},
		{name: "failed", state: RecordFailed, running: outcomeTo},
	} {
		t.Run(tc.name+" is left to TakeOutcome", func(t *testing.T) {
			t.Parallel()
			e := newOutcomeEnv(t)
			require.NoError(t, e.j.Write(e.record(tc.state)))
			before := readFile(t, e.j.path)

			_, ok, err := e.j.ConfirmStarted(tc.running)

			require.NoError(t, err)
			assert.False(t, ok)
			assert.Equal(t, before, readFile(t, e.j.path))
			assert.Equal(t, []string{"exe", "new", "old", "db", "copy"}, e.present(t))
		})
	}

	t.Run("no record", func(t *testing.T) {
		t.Parallel()
		_, ok, err := newOutcomeEnv(t).j.ConfirmStarted(outcomeTo)
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

// TestJournalLeavesAnAttemptInProgressAlone covers a second launch while an
// update runs: it must not finish, report, or clean up a record that the old
// version may still be writing, and only a failure is reported at once.
func TestJournalLeavesAnAttemptInProgressAlone(t *testing.T) {
	t.Parallel()
	for _, state := range []RecordState{RecordApplying, RecordHealthy, RecordApplied, RecordRollingBack} {
		for _, running := range []string{outcomeFrom, outcomeTo, outcomeOther} {
			t.Run(string(state)+" at "+running, func(t *testing.T) {
				t.Parallel()
				e := newOutcomeEnv(t)
				e.j.liveFor = liveAttemptWindow
				require.NoError(t, e.j.Write(e.record(state)))
				before := readFile(t, e.j.path)

				_, ok, err := e.j.TakeOutcome(t.Context(), running, "")
				require.NoError(t, err)
				assert.False(t, ok, "TakeOutcome reports nothing")
				_, ok, err = e.j.ConfirmStarted(running)
				require.NoError(t, err)
				assert.False(t, ok, "ConfirmStarted reports nothing")

				assert.Equal(t, before, readFile(t, e.j.path), "the record is unchanged")
				assert.Equal(t, []string{"exe", "new", "old", "db", "copy"}, e.present(t), "<exe>.old stays for a rollback")
			})
		}
	}

	t.Run("a failure is reported at once", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)
		e.j.liveFor = liveAttemptWindow
		rec := e.record(RecordFailed)
		rec.FailedStep, rec.NextStep = app.UpdateStepStart, app.UpdateNextRetryLater
		require.NoError(t, e.j.Write(rec))

		got, ok, err := e.j.TakeOutcome(t.Context(), outcomeFrom, "")

		require.NoError(t, err)
		require.True(t, ok, "the restored version shows the notice on its first start")
		assert.Equal(t, *failedOutcome(app.UpdateStepStart, app.UpdateNextRetryLater), got)
	})

	t.Run("a record from the future after a clock change is not live", func(t *testing.T) {
		t.Parallel()
		e := newOutcomeEnv(t)
		e.j.liveFor = liveAttemptWindow
		rec := e.record(RecordApplied)
		require.NoError(t, e.j.Write(rec))
		rec = readRecord(t, e.j.path)
		rec.UpdatedAt = time.Now().Add(2 * liveAttemptWindow)
		data, err := json.Marshal(rec)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(e.j.path, data, 0o600))

		_, ok, err := e.j.TakeOutcome(t.Context(), outcomeTo, "")

		require.NoError(t, err)
		assert.True(t, ok)
	})
}
