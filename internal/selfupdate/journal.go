package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/obalunenko/fallout/internal/app"
)

// Locations of the recovery record and the update lock. Apply protocol v1
// freezes them (§7).
const (
	journalDirName  = "fallout-tracker"
	journalFileName = "update-state.json"
	lockFileName    = "update.lock"
)

// recordSchema is the only record schema apply protocol v1 reads and writes.
const recordSchema = 1

// Retry limits of every record read and write (apply protocol §3, R18).
const (
	journalRetryFor   = time.Second
	journalRetryEvery = 50 * time.Millisecond
)

// liveAttemptWindow is how long after its last write a record may still
// belong to an attempt in progress. The old version waits up to 60 s for the
// health mark and then rolls back (apply protocol §2, §4), so a record this
// young may still be written. Another launch, for example a second start by
// the GM during the update, leaves it alone (§5).
const liveAttemptWindow = 3 * time.Minute

// RecordState is the state of an update attempt in the recovery record. Its
// values are apply protocol v1 identifiers, so they never change.
type RecordState string

const (
	// RecordApplying means the old version is replacing itself.
	RecordApplying RecordState = "applying"
	// RecordHealthy means the new version has opened its main window.
	RecordHealthy RecordState = "healthy"
	// RecordApplied means the old version saw the health mark and stopped
	// writing.
	RecordApplied RecordState = "applied"
	// RecordRollingBack means the old version is restoring itself and the
	// data.
	RecordRollingBack RecordState = "rolling-back"
	// RecordFailed means the attempt failed at FailedStep.
	RecordFailed RecordState = "failed"
)

// Record is the recovery record, update-state.json schema 1 (data-model
// §1.4). It holds versions and file paths only, never tracker data or
// secrets. Its JSON field names are apply protocol v1 identifiers.
type Record struct {
	Schema      int         `json:"schema"`
	AttemptID   string      `json:"attemptId"`
	FromVersion string      `json:"fromVersion"`
	ToVersion   string      `json:"toVersion"`
	State       RecordState `json:"state"`
	// FailedStep is app.UpdateStepApply, app.UpdateStepStart,
	// app.UpdateStepRecovery, or "".
	FailedStep app.UpdateFailedStep `json:"failedStep"`
	// NextStep is one of the app.UpdateNext* codes, or "".
	NextStep      string    `json:"nextStep"`
	Executable    string    `json:"executable"`
	OldExecutable string    `json:"oldExecutable"`
	Database      string    `json:"database"`
	DatabaseCopy  string    `json:"databaseCopy"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// Consumed marks a record whose notice has been shown.
	Consumed bool `json:"consumed"`
}

// Journal reads and writes the recovery record at one path. The old and the
// new version both use it, one writer at a time (apply protocol §3).
type Journal struct {
	path string

	retryFor, retryEvery time.Duration
	// liveFor is liveAttemptWindow; tests set it to 0 to read every record
	// as left behind.
	liveFor time.Duration
	// readFile, rename, and removeFile are os.ReadFile, os.Rename, and
	// os.Remove. Tests replace them to inject the transient failures that
	// Windows produces.
	readFile   func(name string) ([]byte, error)
	rename     func(oldpath, newpath string) error
	removeFile func(name string) error
}

var _ app.UpdateJournal = (*Journal)(nil)

// NewJournal returns the journal of the record at path, which must be
// absolute: the new version receives it in its environment.
func NewJournal(path string) *Journal {
	return &Journal{
		path:       path,
		retryFor:   journalRetryFor,
		retryEvery: journalRetryEvery,
		liveFor:    liveAttemptWindow,
		readFile:   os.ReadFile,
		rename:     os.Rename,
		removeFile: os.Remove,
	}
}

// DefaultJournalPath returns the record location of apply protocol v1,
// os.UserConfigDir()/fallout-tracker/update-state.json.
func DefaultJournalPath() (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(configDir, journalDirName, journalFileName), nil
}

// DefaultLockPath returns the update lock next to the recovery record,
// os.UserConfigDir()/fallout-tracker/update.lock (apply protocol §5).
func DefaultLockPath() (string, error) {
	journal, err := DefaultJournalPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(journal), lockFileName), nil
}

// Read returns the record. found is false when there is none. A record with
// an unknown schema, or one that cannot be decoded, is renamed to
// update-state.json.unknown for diagnosis and reads as none (data-model
// §1.4).
func (j *Journal) Read() (rec Record, found bool, err error) {
	var data []byte
	err = j.retry(func() error {
		var rerr error
		data, rerr = j.readFile(j.path)
		return rerr
	})
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("read update record: %w", err)
	}

	if err := json.Unmarshal(data, &rec); err != nil || rec.Schema != recordSchema {
		unknown := j.path + ".unknown"
		if err := j.retry(func() error { return j.rename(j.path, unknown) }); err != nil {
			return Record{}, false, fmt.Errorf("set aside unknown update record: %w", err)
		}
		return Record{}, false, nil
	}
	return rec, true, nil
}

// Write replaces the record atomically: temp file, fsync, rename. It stamps
// rec with schema 1 and the current time.
func (j *Journal) Write(rec Record) error {
	rec.Schema = recordSchema
	rec.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encode update record: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return fmt.Errorf("write update record: %w", err)
	}
	if err := j.retry(func() error { return j.writeOnce(data) }); err != nil {
		return fmt.Errorf("write update record: %w", err)
	}
	return nil
}

func (j *Journal) writeOnce(data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(j.path), filepath.Base(j.path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return j.rename(tmp, j.path)
}

// TakeOutcome applies the startup rules of apply protocol §5 to the record
// and returns the outcome of the earlier attempt when the GM has not seen it
// yet. It implements app.UpdateJournal; call it only from a launch that opens
// the desktop window (§3). running is the running version. A record whose
// attempt ID is trialAttemptID belongs to the trial in progress and is left
// untouched, because the trial side finishes it.
//
// It deletes <exe>.new and <exe>.old only where §5 allows it, and never
// <exe>, <db>, or <db>.pre-update. An outcome reported together with an
// error is valid, but the record could not be updated: the notice may repeat
// on a later launch, but it is never lost.
func (j *Journal) TakeOutcome(ctx context.Context, running, trialAttemptID string) (app.UpdateOutcome, bool, error) {
	if err := ctx.Err(); err != nil {
		return app.UpdateOutcome{}, false, err
	}
	rec, found, err := j.Read()
	if err != nil || !found || (trialAttemptID != "" && rec.AttemptID == trialAttemptID) || j.live(rec) {
		return app.UpdateOutcome{}, false, err
	}

	switch rec.State {
	case RecordFailed, RecordRollingBack:
		return j.consumeFailure(rec)
	case RecordApplying, RecordHealthy, RecordApplied:
		switch {
		case running == rec.ToVersion && rec.State == RecordApplying:
			// The new version never reported healthy, so it has not yet shown
			// its main window. ConfirmStarted decides once this launch has
			// (FR-023).
			return app.UpdateOutcome{}, false, nil
		case running == rec.ToVersion:
			// The parent died before it saw the health mark.
			return j.finishSuccess(rec)
		case rec.State == RecordApplying && running == rec.FromVersion:
			// The rollback never began, so the data is untouched.
			return rec.failed(app.UpdateStepApply, app.UpdateNextRetryLater), true, errors.Join(j.removeLeftovers(rec), j.remove())
		default:
			// The GM installed or restored another version by hand.
			return app.UpdateOutcome{}, false, errors.Join(j.removeLeftovers(rec), j.remove())
		}
	default:
		// Schema 1 defines no other state. The record is left for diagnosis;
		// the next attempt replaces it.
		return app.UpdateOutcome{}, false, nil
	}
}

// ConfirmStarted finishes an update whose new version is running but never
// reported healthy, for example after a power loss right after the swap. It
// implements app.UpdateJournal. Call it once the main window of a desktop
// launch that is not a trial has started: only then does the update count as
// successful (FR-023, apply protocol §5). A record of an attempt that may
// still be in progress is left alone.
func (j *Journal) ConfirmStarted(running string) (app.UpdateOutcome, bool, error) {
	rec, found, err := j.Read()
	if err != nil || !found || rec.State != RecordApplying || rec.ToVersion != running || j.live(rec) {
		return app.UpdateOutcome{}, false, err
	}
	return j.finishSuccess(rec)
}

// live reports whether rec may belong to an attempt in progress: it is not
// failed, and it was written less than liveFor ago. A record stamped far in
// the future, after a clock change, does not count as live.
func (j *Journal) live(rec Record) bool {
	if rec.State == RecordFailed {
		return false
	}
	age := time.Since(rec.UpdatedAt)
	return age < j.liveFor && age > -j.liveFor
}

// consumeFailure reports a failed attempt or an interrupted rollback once and
// marks the record consumed. It keeps every file: after an interrupted rollback, <exe>,
// <exe>.old, <db>, and <db>.pre-update are what the manual restore needs.
func (j *Journal) consumeFailure(rec Record) (app.UpdateOutcome, bool, error) {
	if rec.Consumed {
		return app.UpdateOutcome{}, false, nil
	}
	step, next := rec.FailedStep, rec.NextStep
	if rec.State == RecordRollingBack {
		step, next = app.UpdateStepRecovery, app.UpdateNextManualRestore
	}
	rec.Consumed = true
	return rec.failed(step, next), true, j.Write(rec)
}

// finishSuccess deletes <exe>.old of a successful update and clears the
// record. While <exe>.old cannot be deleted, for example on Windows while the
// assistant bridge runs from it, the record stays, marked consumed, so a later
// launch retries without reporting the update again.
func (j *Journal) finishSuccess(rec Record) (app.UpdateOutcome, bool, error) {
	seen := rec.Consumed
	var err error
	if j.removeIfPresent(rec.OldExecutable) == nil {
		err = j.remove()
	} else if !seen {
		rec.Consumed = true
		err = j.Write(rec)
	}
	if seen {
		return app.UpdateOutcome{}, false, err
	}
	return rec.succeeded(), true, err
}

// removeLeftovers deletes the <exe>.new and <exe>.old of rec, but only while
// the recorded <exe> exists, so the only copy of the tracker is never lost.
func (j *Journal) removeLeftovers(rec Record) error {
	if rec.Executable == "" {
		return nil
	}
	if _, err := os.Stat(rec.Executable); err != nil {
		return nil
	}
	return errors.Join(j.removeIfPresent(rec.Executable+newSuffix), j.removeIfPresent(rec.OldExecutable))
}

// removeIfPresent deletes path. No path or a missing file is not an error.
func (j *Journal) removeIfPresent(path string) error {
	if path == "" {
		return nil
	}
	if err := j.removeFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// succeeded returns the outcome of rec's attempt as a success.
func (rec Record) succeeded() app.UpdateOutcome {
	return app.UpdateOutcome{FromVersion: rec.FromVersion, ToVersion: rec.ToVersion, Succeeded: true}
}

// failed returns the outcome of rec's attempt as a failure at step, with next
// as the GM's next step.
func (rec Record) failed(step app.UpdateFailedStep, next string) app.UpdateOutcome {
	return app.UpdateOutcome{FromVersion: rec.FromVersion, ToVersion: rec.ToVersion, FailedStep: step, NextStep: next}
}

// remove deletes the record. A missing record is not an error.
func (j *Journal) remove() error {
	err := j.retry(func() error { return j.removeFile(j.path) })
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("clear update record: %w", err)
	}
	return nil
}

// retry runs op until it succeeds, reports a missing file, or retryFor has
// passed. On Windows an open or a replace fails while the other process has
// the record open, so a failure only counts once it persists.
func (j *Journal) retry(op func() error) error {
	deadline := time.Now().Add(j.retryFor)
	for {
		err := op()
		if err == nil || errors.Is(err, fs.ErrNotExist) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(j.retryEvery)
	}
}
