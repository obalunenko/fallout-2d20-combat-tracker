package selfupdate

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
)

// dbMarker stands for tracker data and the assistant secret, which must never
// reach the record.
const dbMarker = "campaign Vault 13, assistant secret fat-s3cret"

// applyEnv is one tracker install in a temp dir with a staged update.
type applyEnv struct {
	exe, db, report, journalPath string
	dbData, walData              []byte
	staged                       app.StagedUpdate
	opts                         ApplyOptions
}

// newApplyEnv installs oldFixture as <exe> and stages newFixture as
// <exe>.new. env adds fixture variables to every launch.
func newApplyEnv(t *testing.T, oldFixture, newFixture string, env ...string) *applyEnv {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"app", "data", "config", "work"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, sub), 0o700))
	}
	e := &applyEnv{
		exe:         filepath.Join(dir, "app", exeName("fallout-tracker")),
		db:          filepath.Join(dir, "data", "tracker.db"),
		report:      filepath.Join(dir, "report.json"),
		journalPath: filepath.Join(dir, "config", journalFileName),
		dbData:      []byte("SQLite format 3: " + dbMarker),
		walData:     []byte("write-ahead log"),
	}
	installFile(t, oldFixture, e.exe)
	installFile(t, newFixture, e.exe+newSuffix)
	require.NoError(t, os.WriteFile(e.db, e.dbData, 0o600))
	require.NoError(t, os.WriteFile(e.db+"-wal", e.walData, 0o600))

	e.staged = app.StagedUpdate{
		AttemptID:   testAttemptID,
		FromVersion: "v0.6.0",
		ToVersion:   "v0.7.0",
		NewPath:     e.exe + newSuffix,
	}
	journal := NewJournal(e.journalPath)
	journal.retryEvery = 5 * time.Millisecond
	e.opts = ApplyOptions{
		Executable:    e.exe,
		Database:      e.db,
		Journal:       journal,
		Args:          []string{"--campaign", "vault 13"},
		Dir:           filepath.Join(dir, "work"),
		HealthTimeout: 10 * time.Second,
		PollInterval:  20 * time.Millisecond,
		Logf:          t.Logf,
		env:           slices.Concat(os.Environ(), []string{fixtureReport + "=" + e.report, fixtureVersion + "=v0.7.0"}, env),
		killWait:      5 * time.Second,
	}
	return e
}

func (e *applyEnv) apply() error {
	return ApplyAndRelaunch(e.staged, e.opts)
}

func (e *applyEnv) stale(kind string) string {
	return e.exe + staleInfix + testAttemptID + "-" + kind
}

// assertRecord checks the record against the attempt in state.
func (e *applyEnv) assertRecord(t *testing.T, state RecordState, step app.UpdateFailedStep, next string) {
	t.Helper()
	got := readRecord(t, e.journalPath)
	assert.Equal(t, Record{
		Schema:        1,
		AttemptID:     testAttemptID,
		FromVersion:   "v0.6.0",
		ToVersion:     "v0.7.0",
		State:         state,
		FailedStep:    step,
		NextStep:      next,
		Executable:    e.exe,
		OldExecutable: e.exe + oldSuffix,
		Database:      e.db,
		DatabaseCopy:  e.db + dbCopySuffix,
		UpdatedAt:     got.UpdatedAt,
	}, got)
	assert.NotContains(t, string(readFile(t, e.journalPath)), dbMarker, "the record never holds tracker data")
}

// assertRelaunchedNormally checks that the previous version, the healthy
// fixture, was started again without the trial variables.
func (e *applyEnv) assertRelaunchedNormally(t *testing.T) {
	t.Helper()
	r := waitForReport(t, e.report)
	assert.Empty(t, r.Trial, "the restored version is not a trial")
	assert.Empty(t, r.State, "the restored version is not a trial")
	assert.Equal(t, e.opts.Args, r.Args)
	assertSameDir(t, e.opts.Dir, r.Dir)
}

func assertSameDir(t *testing.T, want, got string) {
	t.Helper()
	want, err := filepath.EvalSymlinks(want)
	require.NoError(t, err)
	got, err = filepath.EvalSymlinks(got)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// renameHook returns a rename hook that runs before for every rename and
// fails the renames that fail matches.
func renameHook(before func(oldpath, newpath string), fail func(oldpath, newpath string) bool) func(string, string) error {
	return func(oldpath, newpath string) error {
		if before != nil {
			before(oldpath, newpath)
		}
		if fail != nil && fail(oldpath, newpath) {
			return errInjected
		}
		return os.Rename(oldpath, newpath)
	}
}

// failJournalWrite makes every write of state to j fail.
func failJournalWrite(j *Journal, state RecordState) {
	j.retryFor = 100 * time.Millisecond
	j.rename = func(oldpath, newpath string) error {
		data, err := os.ReadFile(oldpath)
		if err == nil && bytes.Contains(data, []byte(`"state": "`+string(state)+`"`)) {
			return errInjected
		}
		return os.Rename(oldpath, newpath)
	}
}

func TestApplyAndRelaunchRequiresAStagedUpdate(t *testing.T) {
	t.Parallel()

	assert.Error(t, ApplyAndRelaunch(app.StagedUpdate{}, ApplyOptions{}))
}

func TestApplyAndRelaunchSuccess(t *testing.T) {
	t.Parallel()
	e := newApplyEnv(t, fixtures.sleeper, fixtures.healthy)
	// An earlier update left a copy that has a journal this database lacks.
	require.NoError(t, os.WriteFile(e.db+dbCopySuffix, []byte("earlier copy"), 0o600))
	require.NoError(t, os.WriteFile(e.db+dbCopySuffix+"-journal", []byte("earlier journal"), 0o600))

	require.NoError(t, e.apply())

	r := waitForReport(t, e.report)
	assert.Empty(t, r.MarkErr)
	assert.Equal(t, testAttemptID, r.Trial)
	assert.Equal(t, e.journalPath, r.State)
	assert.True(t, r.VarsCleared, "the trial removes its variables")
	assert.Equal(t, e.opts.Args, r.Args)
	assertSameDir(t, e.opts.Dir, r.Dir)

	assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe), "the new version is installed")
	assert.Equal(t, readFile(t, fixtures.sleeper), readFile(t, e.exe+oldSuffix), "the previous version stays until the child cleans up")
	assert.False(t, exists(t, e.exe+newSuffix))
	assert.Equal(t, e.dbData, readFile(t, e.db+dbCopySuffix), "the copy is byte-identical")
	assert.Equal(t, e.walData, readFile(t, e.db+dbCopySuffix+"-wal"), "the copy includes the siblings")
	assert.False(t, exists(t, e.db+dbCopySuffix+"-journal"), "a sibling of the earlier copy is deleted")
	assert.False(t, exists(t, e.db+dbCopySuffix+tmpSuffix))
	assert.Equal(t, e.dbData, readFile(t, e.db), "the tracker data is untouched")
	e.assertRecord(t, RecordApplied, "", "")
}

func TestApplyAndRelaunchChildFinishesAttempt(t *testing.T) {
	t.Parallel()
	e := newApplyEnv(t, fixtures.sleeper, fixtures.healthy, fixtureFinish+"=1")

	require.NoError(t, e.apply())

	r := waitForReport(t, e.report)
	assert.True(t, r.Finished, "the child sees applied")
	assert.Equal(t, "v0.6.0", r.From)
	assert.Equal(t, "v0.7.0", r.To)
	assert.False(t, exists(t, e.exe+oldSuffix), "the child deletes the previous version")
	assert.False(t, exists(t, e.journalPath), "the child clears the record")
	assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
}

// TestStartRetriesTextFileBusy checks that a launch outlasts a short
// "text file busy": another process keeps the new version open for writing
// until it calls exec (go.dev/issue/22315). Only Linux refuses such an exec.
func TestStartRetriesTextFileBusy(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("only Linux reports text file busy")
	}
	exe := filepath.Join(t.TempDir(), "fallout-tracker")
	installFile(t, fixtures.crash, exe)
	writer, err := os.OpenFile(exe, os.O_WRONLY, 0)
	require.NoError(t, err)
	time.AfterFunc(50*time.Millisecond, func() { _ = writer.Close() })

	cmd, err := start(func() *exec.Cmd { return exec.Command(exe) })

	require.NoError(t, err)
	_ = cmd.Wait()
}

func TestApplyAndRelaunchLateHealthMark(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		timeout time.Duration
		env     []string
	}{
		"marks healthy and exits at once": {timeout: 10 * time.Second},
		"marks healthy just before the timeout": {
			timeout: 2 * time.Second,
			env:     []string{fixtureHealthyDelay + "=500ms", fixtureLinger + "=2500ms"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newApplyEnv(t, fixtures.sleeper, fixtures.healthy, tc.env...)
			e.opts.HealthTimeout = tc.timeout
			// No poll runs before the child exits or the timeout passes, so
			// only the final read can see the mark.
			e.opts.PollInterval = time.Hour

			require.NoError(t, e.apply())

			e.assertRecord(t, RecordApplied, "", "")
			assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
			assert.False(t, exists(t, e.stale("new")), "no rollback")
			assert.Empty(t, waitForReport(t, e.report).MarkErr)
		})
	}
}

func TestApplyAndRelaunchRollsBack(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		newFixture string
		timeout    time.Duration
		// leaveJournal makes the new version leave a <db>-journal.
		leaveJournal bool
	}{
		"new version exits early":        {newFixture: fixtures.crash, timeout: 10 * time.Second, leaveJournal: true},
		"new version never gets healthy": {newFixture: fixtures.sleeper, timeout: 300 * time.Millisecond},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newApplyEnv(t, fixtures.healthy, tc.newFixture)
			if tc.leaveJournal {
				e.opts.env = append(e.opts.env, fixtureLeave+"="+e.db+"-journal")
			}
			e.opts.HealthTimeout = tc.timeout
			var stateAtFirstRollbackRename RecordState
			e.opts.rename = renameHook(func(oldpath, newpath string) {
				if oldpath == e.exe && newpath == e.stale("new") {
					stateAtFirstRollbackRename = readRecord(t, e.journalPath).State
				}
			}, nil)

			err := e.apply()

			require.Error(t, err)
			assert.Equal(t, RecordRollingBack, stateAtFirstRollbackRename, "the record says rolling-back before any file moves")
			e.assertRecord(t, RecordFailed, app.UpdateStepStart, app.UpdateNextRetryLater)
			assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe), "the previous executable is restored")
			assert.Equal(t, readFile(t, tc.newFixture), readFile(t, e.stale("new")), "the new file is moved aside, not deleted")
			assert.False(t, exists(t, e.exe+oldSuffix))
			assert.Equal(t, e.dbData, readFile(t, e.db), "the tracker data is restored")
			assert.Equal(t, e.walData, readFile(t, e.db+"-wal"))
			assert.False(t, exists(t, e.db+"-journal"), "the new version's journal is deleted before the restore")
			assert.False(t, exists(t, e.db+tmpSuffix))
			e.assertRelaunchedNormally(t)
		})
	}
}

func TestApplyAndRelaunchWhileExecutableRuns(t *testing.T) {
	t.Parallel()
	// A process running from <exe> stands in for the parent's own image and
	// for a running assistant bridge.
	t.Run("success", func(t *testing.T) {
		t.Parallel()
		e := newApplyEnv(t, fixtures.crash, fixtures.healthy)
		startHolder(t, e.exe, fixtureHold+"=1")

		require.NoError(t, e.apply())

		e.assertRecord(t, RecordApplied, "", "")
		assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
		assert.Equal(t, readFile(t, fixtures.crash), readFile(t, e.exe+oldSuffix))
		waitForReport(t, e.report)
	})

	t.Run("rollback", func(t *testing.T) {
		t.Parallel()
		e := newApplyEnv(t, fixtures.crash, fixtures.sleeper)
		e.opts.HealthTimeout = 300 * time.Millisecond
		startHolder(t, e.exe, fixtureHold+"=1")

		require.Error(t, e.apply())

		e.assertRecord(t, RecordFailed, app.UpdateStepStart, app.UpdateNextRetryLater)
		assert.Equal(t, readFile(t, fixtures.crash), readFile(t, e.exe))
		assert.Equal(t, readFile(t, fixtures.sleeper), readFile(t, e.stale("new")))
	})
}

func TestApplyAndRelaunchMovesAsideLeftoverOld(t *testing.T) {
	t.Parallel()
	e := newApplyEnv(t, fixtures.crash, fixtures.healthy)
	leftover := e.exe + oldSuffix
	installFile(t, fixtures.sleeper, leftover)
	// On Windows the running process blocks the delete for real.
	startHolder(t, leftover)
	e.opts.remove = func(name string) error {
		if runtime.GOOS != "windows" && name == leftover {
			return errInjected
		}
		return os.Remove(name)
	}

	require.NoError(t, e.apply())

	assert.Equal(t, readFile(t, fixtures.sleeper), readFile(t, e.stale("old")), "the leftover is moved aside")
	assert.Equal(t, readFile(t, fixtures.crash), readFile(t, leftover), "the previous version takes its place")
	assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
	e.assertRecord(t, RecordApplied, "", "")
	waitForReport(t, e.report)
}

func TestApplyAndRelaunchRollbackWithProcessOnNewFile(t *testing.T) {
	t.Parallel()
	e := newApplyEnv(t, fixtures.healthy, fixtures.crash)
	e.opts.rename = func(oldpath, newpath string) error {
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if oldpath == e.staged.NewPath && newpath == e.exe {
			// An assistant client restarts the bridge from the new file.
			startHolder(t, e.exe, fixtureHold+"=1")
		}
		return nil
	}

	require.Error(t, e.apply())

	e.assertRecord(t, RecordFailed, app.UpdateStepStart, app.UpdateNextRetryLater)
	assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
	assert.Equal(t, readFile(t, fixtures.crash), readFile(t, e.stale("new")))
	e.assertRelaunchedNormally(t)
}

func TestApplyAndRelaunchStartFailure(t *testing.T) {
	t.Parallel()
	e := newApplyEnv(t, fixtures.healthy, fixtures.healthy)
	notExecutable := []byte("not an executable")
	require.NoError(t, os.WriteFile(e.staged.NewPath, notExecutable, 0o755))

	require.Error(t, e.apply())

	e.assertRecord(t, RecordFailed, app.UpdateStepStart, app.UpdateNextRetryLater)
	assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
	assert.Equal(t, notExecutable, readFile(t, e.stale("new")))
	assert.Equal(t, e.dbData, readFile(t, e.db))
	e.assertRelaunchedNormally(t)
}

func TestApplyAndRelaunchSwapFailure(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		failRename     func(e *applyEnv, oldpath, newpath string) bool
		failJournalFor RecordState
	}{
		"data copy (step 1)": {failRename: func(e *applyEnv, oldpath, _ string) bool {
			return oldpath == e.db+dbCopySuffix+tmpSuffix
		}},
		"record applying (step 2)": {failJournalFor: RecordApplying},
		"move installed version (step 3)": {failRename: func(e *applyEnv, oldpath, newpath string) bool {
			return oldpath == e.exe && newpath == e.exe+oldSuffix
		}},
		"install new version (step 4)": {failRename: func(e *applyEnv, oldpath, newpath string) bool {
			return oldpath == e.staged.NewPath && newpath == e.exe
		}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newApplyEnv(t, fixtures.healthy, fixtures.crash)
			if tc.failRename != nil {
				e.opts.rename = renameHook(nil, func(oldpath, newpath string) bool { return tc.failRename(e, oldpath, newpath) })
			}
			if tc.failJournalFor != "" {
				failJournalWrite(e.opts.Journal, tc.failJournalFor)
			}

			require.Error(t, e.apply())

			e.assertRecord(t, RecordFailed, app.UpdateStepApply, app.UpdateNextRetryLater)
			assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe), "the installed version is in place")
			assert.False(t, exists(t, e.exe+oldSuffix))
			assert.False(t, exists(t, e.staged.NewPath), "the staged file is removed")
			assert.Equal(t, e.dbData, readFile(t, e.db), "the tracker data is untouched")
			entries, err := os.ReadDir(filepath.Dir(e.db))
			require.NoError(t, err)
			for _, entry := range entries {
				assert.False(t, strings.HasSuffix(entry.Name(), tmpSuffix), "tmp file %s remains", entry.Name())
			}
			e.assertRelaunchedNormally(t)
		})
	}
}

func TestApplyAndRelaunchRecoveryFailure(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		failRename func(e *applyEnv, oldpath, newpath string) bool
		// installed is the fixture left at <exe>.
		installed string
	}{
		"executable restore": {
			failRename: func(e *applyEnv, oldpath, newpath string) bool {
				return oldpath == e.exe && newpath == e.stale("new")
			},
			installed: fixtures.crash,
		},
		"data restore": {
			failRename: func(e *applyEnv, oldpath, newpath string) bool {
				return oldpath == e.db+tmpSuffix && newpath == e.db
			},
			installed: fixtures.healthy,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newApplyEnv(t, fixtures.healthy, fixtures.crash)
			e.opts.rename = renameHook(nil, func(oldpath, newpath string) bool { return tc.failRename(e, oldpath, newpath) })

			require.Error(t, e.apply())

			e.assertRecord(t, RecordFailed, app.UpdateStepRecovery, app.UpdateNextManualRestore)
			assert.Equal(t, readFile(t, tc.installed), readFile(t, e.exe))
			if tc.installed == fixtures.crash {
				assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe+oldSuffix), "the previous version stays for the manual restore")
			}
			assert.True(t, exists(t, e.db))
			assert.Equal(t, e.dbData, readFile(t, e.db+dbCopySuffix), "the copy stays for the manual restore")
			time.Sleep(500 * time.Millisecond) // A relaunch would report by now.
			assert.False(t, exists(t, e.report), "nothing is started")
		})
	}
}

// TestApplyAndRelaunchRollbackKeepsAnExecutable covers a rollback that cannot
// put the previous version back: the install path must still hold an
// executable, never nothing.
func TestApplyAndRelaunchRollbackKeepsAnExecutable(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		// hook returns the rename hook for e.
		hook func(e *applyEnv) func(string, string) error
		// keepsOld reports whether <exe>.old is still there afterwards.
		keepsOld bool
	}{
		"previous version removed meanwhile": {
			// Another launch of the new version deleted <exe>.old during the
			// trial (contracts/update-apply-protocol.md §5).
			hook: func(e *applyEnv) func(string, string) error {
				return renameHook(func(oldpath, newpath string) {
					if oldpath == e.exe+newSuffix && newpath == e.exe {
						_ = os.Remove(e.exe + oldSuffix)
					}
				}, nil)
			},
		},
		"previous version cannot be restored": {
			hook: func(e *applyEnv) func(string, string) error {
				return renameHook(nil, func(oldpath, newpath string) bool {
					return oldpath == e.exe+oldSuffix && newpath == e.exe
				})
			},
			keepsOld: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newApplyEnv(t, fixtures.healthy, fixtures.crash)
			e.opts.rename = tc.hook(e)

			require.Error(t, e.apply())

			e.assertRecord(t, RecordFailed, app.UpdateStepRecovery, app.UpdateNextManualRestore)
			assert.Equal(t, readFile(t, fixtures.crash), readFile(t, e.exe), "the new version stays at the install path")
			assert.False(t, exists(t, e.stale("new")))
			assert.Equal(t, tc.keepsOld, exists(t, e.exe+oldSuffix))
			assert.Equal(t, e.dbData, readFile(t, e.db+dbCopySuffix), "the copy stays for the manual restore")
			time.Sleep(500 * time.Millisecond) // A relaunch would report by now.
			assert.False(t, exists(t, e.report), "nothing is started")
		})
	}
}

func TestApplyAndRelaunchAppliedNotRecorded(t *testing.T) {
	t.Parallel()
	e := newApplyEnv(t, fixtures.sleeper, fixtures.healthy)
	failJournalWrite(e.opts.Journal, RecordApplied)

	require.NoError(t, e.apply(), "the new version is healthy, so there is no rollback")

	assert.Equal(t, readFile(t, fixtures.healthy), readFile(t, e.exe))
	assert.True(t, exists(t, e.exe+oldSuffix))
	assert.False(t, exists(t, e.stale("new")))
	e.assertRecord(t, RecordHealthy, "", "")
	waitForReport(t, e.report)
}
