package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/obalunenko/fallout/internal/app"
)

// Trial protocol v1 variables (apply protocol §3, §7). They never change.
const (
	// trialAttemptEnv holds the attempt ID of the update being tried.
	trialAttemptEnv = "FALLOUT_TRACKER_UPDATE_TRIAL"
	// trialStateEnv holds the absolute path of the recovery record.
	trialStateEnv = "FALLOUT_TRACKER_UPDATE_STATE"
)

// Waits of the trial side (apply protocol §3).
const (
	appliedWait        = 10 * time.Second
	appliedPoll        = 200 * time.Millisecond
	oldRemoveRetryWait = 5 * time.Second
)

// Trial is the new version's side of an update attempt: the launch that the
// old version started to try it (apply protocol §3).
type Trial struct {
	attemptID string
	journal   *Journal

	appliedWait, appliedPoll time.Duration
	oldRemoveRetryWait       time.Duration
	// remove is os.Remove; tests replace it to make <exe>.old undeletable.
	remove func(name string) error
}

// TrialFromEnv reports whether this launch is the trial of an update and
// removes the trial variables from the environment either way, so that no
// subprocess sees them. Call it before starting any subprocess.
func TrialFromEnv() (*Trial, bool) {
	attemptID, statePath := os.Getenv(trialAttemptEnv), os.Getenv(trialStateEnv)
	_ = os.Unsetenv(trialAttemptEnv)
	_ = os.Unsetenv(trialStateEnv)
	if attemptID == "" || statePath == "" {
		return nil, false
	}
	return &Trial{
		attemptID:          attemptID,
		journal:            NewJournal(statePath),
		appliedWait:        appliedWait,
		appliedPoll:        appliedPoll,
		oldRemoveRetryWait: oldRemoveRetryWait,
		remove:             os.Remove,
	}, true
}

// AttemptID returns the attempt ID of the update being tried.
func (t *Trial) AttemptID() string {
	return t.attemptID
}

// MarkHealthy reports to the old version that running, the version of this
// launch, has opened its main window. It rewrites the record only while the
// record is this attempt's, applying, and to running; otherwise it leaves the
// record unchanged and returns an error.
func (t *Trial) MarkHealthy(running string) error {
	rec, found, err := t.journal.Read()
	if err != nil {
		return fmt.Errorf("mark update healthy: %w", err)
	}
	if !found || rec.AttemptID != t.attemptID || rec.ToVersion != running || rec.State != RecordApplying {
		return fmt.Errorf("mark update healthy: record does not match attempt %s to %s", t.attemptID, running)
	}
	rec.State = RecordHealthy
	if err := t.journal.Write(rec); err != nil {
		return fmt.Errorf("mark update healthy: %w", err)
	}
	return nil
}

// Finish completes the attempt after MarkHealthy. It waits up to 10 s for the
// old version to record applied and changes nothing before that. It then
// deletes <exe>.old and clears the record; when <exe>.old remains, it marks
// the record consumed instead, so a later launch retries the cleanup without
// a second notice. It returns the success outcome, or false when applied did
// not appear and the next launch must finish the attempt (apply protocol §3,
// §5).
func (t *Trial) Finish(ctx context.Context) (app.UpdateOutcome, bool) {
	rec, ok := t.awaitApplied(ctx)
	if !ok {
		return app.UpdateOutcome{}, false
	}
	// A failed record update is retried by a later launch (§5), and the GM
	// has nothing to act on, so it is not reported.
	if t.removeOld(ctx, rec.OldExecutable) {
		_ = t.journal.remove()
	} else {
		rec.Consumed = true
		_ = t.journal.Write(rec)
	}
	return rec.succeeded(), true
}

// awaitApplied polls the record until it reads applied for this attempt, the
// wait ends, or ctx is done. A failed read counts as "not yet".
func (t *Trial) awaitApplied(ctx context.Context) (Record, bool) {
	ctx, cancel := context.WithTimeout(ctx, t.appliedWait)
	defer cancel()
	poll := time.NewTicker(t.appliedPoll)
	defer poll.Stop()
	for {
		rec, found, err := t.journal.Read()
		if err == nil && found && rec.AttemptID == t.attemptID && rec.State == RecordApplied {
			return rec, true
		}
		select {
		case <-ctx.Done():
			return Record{}, false
		case <-poll.C:
		}
	}
}

// removeOld deletes the previous executable and reports whether it is gone.
// On Windows the old version's image can stay locked for a moment after it
// exits, so a failed delete is retried once.
func (t *Trial) removeOld(ctx context.Context, path string) bool {
	if path == "" || t.removed(path) {
		return true
	}
	retry := time.NewTimer(t.oldRemoveRetryWait)
	defer retry.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-retry.C:
		return t.removed(path)
	}
}

func (t *Trial) removed(path string) bool {
	err := t.remove(path)
	return err == nil || errors.Is(err, fs.ErrNotExist)
}
