package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"fyne.io/fyne/v2"

	"github.com/obalunenko/fallout/internal/app"
	"github.com/obalunenko/fallout/internal/mcpserver"
	"github.com/obalunenko/fallout/internal/selfupdate"
	"github.com/obalunenko/fallout/internal/store/sqlite"
	"github.com/obalunenko/fallout/internal/ui/fyneui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// The stdio bridge for Claude Desktop runs alone: no database, no UI, and
	// no update record (contracts/update-apply-protocol.md §3).
	if len(os.Args) > 1 && os.Args[1] == "mcp-bridge" {
		os.Exit(mcpserver.RunBridge(context.Background(), os.Stdin, os.Stdout, os.Stderr, os.Getenv))
	}
	// The release compatibility check also runs alone: no database and no UI
	// (release contract §7).
	if len(os.Args) > 1 && os.Args[1] == verifyCommand {
		os.Exit(runVerify(os.Args[2:], os.Stdout, os.Stderr))
	}

	pending, ok, err := run()
	if err != nil {
		log.Fatalf("application failed: %v", err)
	}
	if !ok {
		return
	}
	// run has returned, so the database is closed and the assistant
	// connection is stopped (FR-020).
	if err := selfupdate.ApplyAndRelaunch(pending.staged, pending.opts); err != nil {
		log.Fatalf("update failed: %v", err)
	}
}

// pendingUpdate is an update the GM approved. main applies it after run has
// shut the tracker down.
type pendingUpdate struct {
	staged app.StagedUpdate
	opts   selfupdate.ApplyOptions
}

// run starts the tracker and blocks until it quits. It reports ok when the GM
// approved a restart into a staged update.
func run() (pendingUpdate, bool, error) {
	// Read the trial variables before anything else starts, so that no
	// subprocess ever sees them (contracts/update-apply-protocol.md §3).
	trial, isTrial := selfupdate.TrialFromEnv()

	lifecycleCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dbPath, err := sqlite.ResolveDBPath()
	if err != nil {
		return pendingUpdate{}, false, fmt.Errorf("resolve db path: %w", err)
	}

	db, err := sqlite.OpenAndMigrate(dbPath)
	if err != nil {
		return pendingUpdate{}, false, fmt.Errorf("init sqlite storage: %w", err)
	}
	defer func() {
		if cerr := db.Close(); cerr != nil {
			log.Printf("failed to close sqlite db: %v", cerr)
		}
	}()

	repo := sqlite.NewEncounterStore(db)
	svc := app.NewService(repo)
	router := app.NewConfirmationRouter()
	conn := mcpserver.NewConnection(svc, router, mcpserver.Options{Version: resolveVersion(), Logf: log.Printf})

	build := installedBuild()
	var trialAttemptID string
	if isTrial {
		trialAttemptID = trial.AttemptID()
	}
	updates, applyOpts, err := newUpdateService(lifecycleCtx, build, dbPath, repo, trialAttemptID)
	if err != nil {
		// Self-update is optional: without it the UPDATE control shows as
		// unavailable and every tracker feature keeps working (FR-027).
		log.Printf("self-update disabled: %v", err)
		updates = app.NewUpdateService(app.UpdateServiceConfig{Build: build, Settings: repo, Disabled: true})
	}

	opts := fyneui.Options{Assistant: conn, Confirmations: router, Updates: updates}
	// The health mark depends only on the window starting, never on the
	// update service, so a trial is not rolled back for an unrelated error.
	// Both run off the UI goroutine: the record's reads and writes retry for
	// up to a second each.
	opts.OnStarted = func() {
		if isTrial {
			go finishTrial(lifecycleCtx, trial, build.Version, updates)
		} else {
			go updates.ConfirmStarted()
		}
	}

	if err := fyneui.Run(lifecycleCtx, svc, cancel, opts); err != nil {
		return pendingUpdate{}, false, err
	}

	// Quitting without approving the restart removes the staged update
	// (FR-017).
	if staged, ok := updates.Shutdown(); ok {
		return pendingUpdate{staged: staged, opts: applyOpts}, true, nil
	}
	return pendingUpdate{}, false, nil
}

// newUpdateService builds the self-update service and the options its
// approved update is applied with.
func newUpdateService(ctx context.Context, build app.InstalledBuild, dbPath string, settings app.UpdateSettingsRepository, trialAttemptID string) (*app.UpdateService, selfupdate.ApplyOptions, error) {
	exePath, err := os.Executable()
	if err != nil {
		return nil, selfupdate.ApplyOptions{}, fmt.Errorf("resolve executable: %w", err)
	}
	// The update replaces and restores the files themselves, never a link to
	// them, so a linked executable or database keeps its link (FR-021).
	if exePath, err = filepath.EvalSymlinks(exePath); err != nil {
		return nil, selfupdate.ApplyOptions{}, fmt.Errorf("resolve executable: %w", err)
	}
	// A file: or :memory: database does not resolve. It stays as given, so
	// that Accept stops at prepare because it is not a plain file
	// (data-model §1.2).
	if resolved, err := filepath.EvalSymlinks(dbPath); err == nil {
		dbPath = resolved
	}
	journalPath, err := selfupdate.DefaultJournalPath()
	if err != nil {
		return nil, selfupdate.ApplyOptions{}, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, selfupdate.ApplyOptions{}, fmt.Errorf("resolve working directory: %w", err)
	}
	lockPath, err := selfupdate.DefaultLockPath()
	if err != nil {
		return nil, selfupdate.ApplyOptions{}, err
	}
	journal := selfupdate.NewJournal(journalPath)
	stager := selfupdate.NewStager(exePath, dbPath, lockPath, nil)
	// Files left by an interrupted earlier attempt are never treated as
	// ready; failing to remove one only delays it to a later launch (FR-027).
	if err := stager.CleanupStale(); err != nil {
		log.Printf("self-update: stale files kept for a later launch: %v", err)
	}

	updates := app.NewUpdateService(app.UpdateServiceConfig{
		Build:          build,
		Source:         selfupdate.NewGitHubSource(updateRepo(), resolveVersion(), nil),
		Stager:         stager,
		Journal:        journal,
		Settings:       settings,
		Quit:           func() { fyne.CurrentApp().Quit() },
		TrialAttemptID: trialAttemptID,
		Logf:           log.Printf,
	})
	// Load reports the previous attempt's outcome and logs journal errors
	// itself; only a settings error comes back, and startup goes on.
	if err := updates.Load(ctx); err != nil {
		log.Printf("self-update: automatic check off for this launch: %v", err)
	}

	return updates, selfupdate.ApplyOptions{
		Executable: exePath,
		Database:   dbPath,
		Journal:    journal,
		Args:       os.Args[1:],
		Dir:        dir,
		Logf:       log.Printf,
	}, nil
}

// finishTrial completes a trial launch once the main window has started: it
// reports the new version healthy, then waits up to 10 s for the old version
// to accept it and shows the outcome (R11,
// contracts/update-apply-protocol.md §3).
func finishTrial(ctx context.Context, trial *selfupdate.Trial, running string, updates *app.UpdateService) {
	if err := trial.MarkHealthy(running); err != nil {
		log.Printf("self-update: trial not marked healthy: %v", err)
		return
	}
	if outcome, ok := trial.Finish(ctx); ok {
		updates.CompleteTrial(outcome)
	}
}

// resolveVersion returns the ldflags version, or the module version when the
// binary was built with go install, or "dev".
func resolveVersion() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}
