package selfupdate

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/obalunenko/fallout/internal/app"
)

// Waits of the parent side (apply protocol §2, §4).
const (
	healthTimeout = 60 * time.Second
	healthPoll    = 200 * time.Millisecond
	childKillWait = 5 * time.Second
)

// staleInfix names a file that apply moved aside because a process may still
// run from it: <exe>.stale-<attemptId>-old and <exe>.stale-<attemptId>-new.
// No record points to these files, so apply protocol v1 freezes the name
// (§7) for the startup cleanup of every later version.
const staleInfix = ".stale-"

// The pre-update data copy is <db>.pre-update plus the SQLite siblings that
// exist (R9).
const (
	dbCopySuffix = ".pre-update"
	tmpSuffix    = ".tmp"
)

var dbSiblingSuffixes = []string{"-journal", "-wal", "-shm"}

// ApplyOptions describes the launch that ApplyAndRelaunch replaces.
type ApplyOptions struct {
	// Executable is the installed executable, <exe>, resolved like the
	// stager's.
	Executable string
	// Database is the tracker database, <db>. It must be closed.
	Database string
	// Journal holds the recovery record.
	Journal *Journal
	// Args are the arguments of the original launch, without the program
	// name.
	Args []string
	// Dir is the working directory of the original launch.
	Dir string
	// HealthTimeout bounds the wait for the new version to report healthy.
	// Zero means 60 s.
	HealthTimeout time.Duration
	// PollInterval is how often the record is read during that wait. Zero
	// means 200 ms.
	PollInterval time.Duration
	// Logf receives diagnostics. Nil discards them.
	Logf func(format string, args ...any)

	// rename and remove are os.Rename and os.Remove, and env is
	// os.Environ(); tests replace them. killWait bounds the wait for a
	// killed child.
	rename   func(oldpath, newpath string) error
	remove   func(name string) error
	env      []string
	killWait time.Duration
}

func (o *ApplyOptions) setDefaults() {
	if o.HealthTimeout <= 0 {
		o.HealthTimeout = healthTimeout
	}
	if o.PollInterval <= 0 {
		o.PollInterval = healthPoll
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.rename == nil {
		o.rename = os.Rename
	}
	if o.remove == nil {
		o.remove = os.Remove
	}
	if o.env == nil {
		o.env = os.Environ()
	}
	if o.killWait <= 0 {
		o.killWait = childKillWait
	}
}

// ApplyAndRelaunch replaces the installed executable with staged and starts
// it as the trial of the update, then waits for it to report healthy (apply
// protocol §2). Call it only after the ordered shutdown: the window is
// closed, the assistant connection is stopped, and the database is closed.
//
// It copies the tracker data to <db>.pre-update before the swap. When the
// swap fails, it puts the installed version back. When the new version does
// not report healthy, it restores the previous executable and the data copy
// (§4). Either way it records the failure for the next launch and starts the
// previous version again, except after a failed restore, which it records
// for a manual restore and starts nothing. It returns nil only when the new
// version reported healthy and keeps running.
func ApplyAndRelaunch(staged app.StagedUpdate, opts ApplyOptions) error {
	if staged.AttemptID == "" || staged.NewPath == "" || opts.Executable == "" || opts.Database == "" || opts.Journal == nil {
		return errors.New("apply update: incomplete staged update or options")
	}
	exe, err := filepath.Abs(opts.Executable)
	if err != nil {
		return fmt.Errorf("apply update: %w", err)
	}
	db, err := filepath.Abs(opts.Database)
	if err != nil {
		return fmt.Errorf("apply update: %w", err)
	}
	opts.Executable, opts.Database = exe, db
	opts.setDefaults()

	a := &applier{
		opts:   opts,
		staged: staged,
		old:    exe + oldSuffix,
		dbCopy: db + dbCopySuffix,
	}
	a.rec = Record{
		AttemptID:     staged.AttemptID,
		FromVersion:   staged.FromVersion,
		ToVersion:     staged.ToVersion,
		Executable:    exe,
		OldExecutable: a.old,
		Database:      db,
		DatabaseCopy:  a.dbCopy,
	}
	return a.run()
}

// applier runs one attempt of the parent side.
type applier struct {
	opts   ApplyOptions
	staged app.StagedUpdate
	old    string
	dbCopy string
	// rec is the record as this side last wrote it.
	rec Record
}

func (a *applier) run() error {
	if err := a.swap(); err != nil {
		return err
	}
	child, err := a.startTrial()
	if err != nil {
		return a.rollback(nil, fmt.Errorf("start new version: %w", err))
	}
	healthy, err := a.awaitHealthy(child)
	if !healthy {
		cause := errors.New("new version did not report healthy")
		if err != nil {
			cause = fmt.Errorf("%w: %w", cause, err)
		}
		return a.rollback(child, cause)
	}
	// The new version is healthy, so a record that still says healthy only
	// delays its cleanup to the next launch (§2 step 7).
	if err := a.record(RecordApplied, "", ""); err != nil {
		a.opts.Logf("update applied but not recorded: attempt=%s err=%v", a.staged.AttemptID, err)
	}
	return nil
}

// swap runs parent steps 1–4. When it fails, the installed version is in
// place again and has been started, or the failure is recorded for a manual
// restore.
func (a *applier) swap() error {
	if err := a.prepare(); err != nil {
		return a.abort(err)
	}
	if err := a.opts.rename(a.staged.NewPath, a.opts.Executable); err != nil {
		if rerr := a.opts.rename(a.old, a.opts.Executable); rerr != nil {
			return a.recoveryFailed(fmt.Errorf("install new version: %w; put back installed version: %w", err, rerr))
		}
		return a.abort(fmt.Errorf("install new version: %w", err))
	}
	return nil
}

// prepare runs parent steps 1–3. Until it returns nil, the installed
// executable has not moved.
func (a *applier) prepare() error {
	if _, err := os.Stat(a.staged.NewPath); err != nil {
		return fmt.Errorf("staged update: %w", err)
	}
	if err := a.backupDatabase(); err != nil {
		return fmt.Errorf("copy tracker data: %w", err)
	}
	if err := a.record(RecordApplying, "", ""); err != nil {
		return err
	}
	if err := a.moveLeftoverOld(); err != nil {
		return fmt.Errorf("move aside leftover %s: %w", filepath.Base(a.old), err)
	}
	if err := a.opts.rename(a.opts.Executable, a.old); err != nil {
		return fmt.Errorf("move installed version aside: %w", err)
	}
	return nil
}

// backupDatabase copies <db> and its siblings to <db>.pre-update. The
// previous copy is replaced only once the new one is written, and then its
// siblings that the new set lacks are deleted (§2 step 1).
func (a *applier) backupDatabase() error {
	set, err := databaseSet(a.opts.Database)
	if err != nil {
		return err
	}
	if err := a.copySet(a.opts.Database, a.dbCopy, set); err != nil {
		return err
	}
	return a.removeSiblingsNotIn(a.dbCopy, set)
}

// restoreDatabase puts <db>.pre-update back. It first deletes the siblings of
// <db> that the copy lacks, so SQLite cannot replay a journal of the new
// version onto the restored data (§4 step 4).
func (a *applier) restoreDatabase() error {
	set, err := databaseSet(a.dbCopy)
	if err != nil {
		return err
	}
	if err := a.removeSiblingsNotIn(a.opts.Database, set); err != nil {
		return err
	}
	return a.copySet(a.dbCopy, a.opts.Database, set)
}

// databaseSet returns the suffixes of the database files at base that exist:
// "" for the database itself, then its siblings.
func databaseSet(base string) ([]string, error) {
	if _, err := os.Stat(base); err != nil {
		return nil, err
	}
	set := []string{""}
	for _, sfx := range dbSiblingSuffixes {
		_, err := os.Stat(base + sfx)
		switch {
		case err == nil:
			set = append(set, sfx)
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		}
	}
	return set, nil
}

// copySet copies the files of set from src to dst. It writes every file to a
// tmp file first and renames them into place only after all are written.
func (a *applier) copySet(src, dst string, set []string) error {
	for _, sfx := range set {
		if err := copyFileSync(src+sfx, dst+sfx+tmpSuffix); err != nil {
			a.removeTmps(dst, set)
			return err
		}
	}
	for _, sfx := range set {
		if err := a.opts.rename(dst+sfx+tmpSuffix, dst+sfx); err != nil {
			a.removeTmps(dst, set)
			return err
		}
	}
	return nil
}

func (a *applier) removeTmps(dst string, set []string) {
	for _, sfx := range set {
		if err := a.opts.remove(dst + sfx + tmpSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			a.opts.Logf("update tmp file not removed: attempt=%s err=%v", a.staged.AttemptID, err)
		}
	}
}

func (a *applier) removeSiblingsNotIn(base string, set []string) error {
	for _, sfx := range dbSiblingSuffixes {
		if slices.Contains(set, sfx) {
			continue
		}
		if err := a.opts.remove(base + sfx); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func copyFileSync(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// moveLeftoverOld deletes the <exe>.old of an earlier update. When a process
// still runs from it, which blocks the delete on Windows, it renames the file
// to <exe>.stale-<attemptId>-old instead (§2 step 3).
func (a *applier) moveLeftoverOld() error {
	err := a.opts.remove(a.old)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return a.opts.rename(a.old, a.stale("old"))
}

func (a *applier) stale(kind string) string {
	return a.opts.Executable + staleInfix + a.staged.AttemptID + "-" + kind
}

// abort ends an attempt that failed before the new version was installed:
// it records the failure and starts the installed version again.
func (a *applier) abort(cause error) error {
	if err := a.opts.remove(a.staged.NewPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		a.opts.Logf("update staged file not removed: attempt=%s err=%v", a.staged.AttemptID, err)
	}
	a.recordFailed(app.UpdateStepApply, app.UpdateNextRetryLater)
	a.relaunch()
	return fmt.Errorf("apply update: %w", cause)
}

// rollback restores the previous executable and the data copy after the new
// version failed to start, records the failure, and starts the previous
// version (§4).
func (a *applier) rollback(c *child, cause error) error {
	if c != nil {
		c.stop(a.opts.killWait)
	}
	// Restoring the files matters more than the record, so a failed write
	// does not stop the rollback.
	if err := a.record(RecordRollingBack, "", ""); err != nil {
		a.opts.Logf("update rollback not recorded: attempt=%s err=%v", a.staged.AttemptID, err)
	}
	if err := a.restore(); err != nil {
		return a.recoveryFailed(fmt.Errorf("%w; roll back: %w", cause, err))
	}
	a.recordFailed(app.UpdateStepStart, app.UpdateNextRetryLater)
	a.relaunch()
	return fmt.Errorf("apply update: %w; previous version restored", cause)
}

// restore runs rollback steps 3 and 4. The new executable is renamed, not
// deleted, because a process may run from it. The install path never ends up
// empty: without a previous version to restore, the new one stays.
func (a *applier) restore() error {
	if _, err := os.Stat(a.old); err != nil {
		// Another launch of the new version may have finished the attempt
		// and removed it (§5).
		return fmt.Errorf("find previous version: %w", err)
	}
	stale := a.stale("new")
	if err := a.opts.rename(a.opts.Executable, stale); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("move new version aside: %w", err)
	}
	if err := a.opts.rename(a.old, a.opts.Executable); err != nil {
		if perr := a.opts.rename(stale, a.opts.Executable); perr != nil {
			return fmt.Errorf("restore previous version: %w; put new version back: %w", err, perr)
		}
		return fmt.Errorf("restore previous version: %w", err)
	}
	if err := a.restoreDatabase(); err != nil {
		return fmt.Errorf("restore tracker data: %w", err)
	}
	return nil
}

// recoveryFailed records that the files need a manual restore. It leaves
// every file in place for it and starts nothing.
func (a *applier) recoveryFailed(cause error) error {
	a.recordFailed(app.UpdateStepRecovery, app.UpdateNextManualRestore)
	return fmt.Errorf("apply update: restore by hand: %w", cause)
}

func (a *applier) record(state RecordState, step app.UpdateFailedStep, next string) error {
	a.rec.State, a.rec.FailedStep, a.rec.NextStep = state, step, next
	return a.opts.Journal.Write(a.rec)
}

// recordFailed records the failure at step for the next launch. The attempt
// ends either way, so a failed write is only logged.
func (a *applier) recordFailed(step app.UpdateFailedStep, next string) {
	if err := a.record(RecordFailed, step, next); err != nil {
		a.opts.Logf("update failure not recorded: attempt=%s step=%s err=%v", a.staged.AttemptID, step, err)
	}
}

// awaitHealthy waits until the record reads healthy for this attempt, the
// child exits, or the timeout passes. A failed read while polling only means
// "not yet"; after an exit or the timeout one final read decides (§2 step 6).
func (a *applier) awaitHealthy(c *child) (bool, error) {
	timeout := time.NewTimer(a.opts.HealthTimeout)
	defer timeout.Stop()
	poll := time.NewTicker(a.opts.PollInterval)
	defer poll.Stop()
	for {
		select {
		case <-poll.C:
			if healthy, _ := a.healthy(); healthy {
				return true, nil
			}
		case <-c.exited:
			return a.healthy()
		case <-timeout.C:
			return a.healthy()
		}
	}
}

func (a *applier) healthy() (bool, error) {
	rec, found, err := a.opts.Journal.Read()
	if err != nil {
		return false, err
	}
	return found && rec.AttemptID == a.staged.AttemptID && rec.State == RecordHealthy, nil
}

// child is the trial launch of the new version.
type child struct {
	proc *os.Process
	// exited is closed once the process has exited and been reaped.
	exited chan struct{}
}

// stop kills the child unless it has exited and waits up to wait for it.
func (c *child) stop(wait time.Duration) {
	select {
	case <-c.exited:
		return
	default:
	}
	_ = c.proc.Kill() // It may have exited meanwhile.
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-c.exited:
	case <-timer.C:
	}
}

// startTrial starts the new version with the trial variables (§2 step 5).
// The child outlives this process when the update succeeds, so only the
// reaping goroutine waits for it.
func (a *applier) startTrial() (*child, error) {
	cmd, err := start(func() *exec.Cmd {
		cmd := a.command()
		cmd.Env = append(cmd.Env,
			trialAttemptEnv+"="+a.staged.AttemptID,
			trialStateEnv+"="+a.opts.Journal.path,
		)
		return cmd
	})
	if err != nil {
		return nil, err
	}
	c := &child{proc: cmd.Process, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(c.exited)
	}()
	return c, nil
}

// relaunch starts the executable normally, without trial variables, and
// lets it run on its own.
func (a *applier) relaunch() {
	cmd, err := start(a.command)
	if err != nil {
		a.opts.Logf("update relaunch failed: attempt=%s err=%v", a.staged.AttemptID, err)
		return
	}
	_ = cmd.Process.Release()
}

// start starts the command that newCmd builds. On "text file busy" it
// builds and starts it again, up to three tries in all: on Linux, a process
// forked while <exe> was still open for writing keeps that descriptor until
// it calls exec, which takes milliseconds (go.dev/issue/22315).
func start(newCmd func() *exec.Cmd) (*exec.Cmd, error) {
	for try := 0; ; try++ {
		cmd := newCmd()
		err := cmd.Start()
		if err == nil || !errors.Is(err, syscall.ETXTBSY) || try == 2 {
			return cmd, err
		}
		time.Sleep(100 * time.Millisecond << try)
	}
}

// command returns a detached launch of <exe> with the arguments, working
// directory, and environment of the original launch.
func (a *applier) command() *exec.Cmd {
	cmd := exec.Command(a.opts.Executable, a.opts.Args...)
	cmd.Dir = a.opts.Dir
	cmd.Env = withoutTrialVars(a.opts.env)
	detach(cmd)
	return cmd
}

// withoutTrialVars returns env without the trial variables, which only the
// trial launch may see.
func withoutTrialVars(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(key, trialAttemptEnv) || strings.EqualFold(key, trialStateEnv)
	})
}
