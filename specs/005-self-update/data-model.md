# Data Model: Application Self-Update

This document covers the durable data (one table and two files), the in-memory types, the state
machine, and the validation rules. Research decisions are cited as R*n*.

## 1. Durable data

### 1.1 Table `update_settings` (migration `00045_add_update_settings.sql`)

| Column | Type | Constraint | Meaning |
|---|---|---|---|
| `id` | INTEGER | `PRIMARY KEY CHECK (id = 1)` | Single row. |
| `auto_check` | INTEGER | `NOT NULL DEFAULT 1 CHECK (auto_check IN (0, 1))` | Automatic check at startup (FR-001, FR-002). |
| `created_at` | DATETIME | `NOT NULL DEFAULT (STRFTIME('%Y-%m-%d %H:%M:%f','now'))` | |
| `updated_at` | DATETIME | `NOT NULL DEFAULT (STRFTIME('%Y-%m-%d %H:%M:%f','now'))` | |

- **Up** creates the table and seeds no row. A missing row reads as `auto_check = 1`.
- **Down** drops the table.
- sqlc queries:
  - `GetUpdateSettings :one`
  - `UpsertUpdateSettings :exec` (`INSERT … ON CONFLICT(id) DO UPDATE SET auto_check = excluded.auto_check, updated_at = …`)
- Regeneration: `internal/store/sqlite/sqlc/schema.sql`, `dbgen`, and `docs/db`. Add a
  `docs/db-normalization.md` note: a single-row settings table, the same pattern as
  `assistant_connection_settings`.

### 1.2 Pre-update data copy (R9)

| File | When written | When removed |
|---|---|---|
| `<db>.pre-update` (+ `-wal`, `-shm`, `-journal` if the source has them) | By the old process after `db.Close()`, before the swap. Written to `*.tmp`, then renamed. | Replaced only by the next update's complete copy, which also deletes the earlier siblings that the new set lacks. Never deleted automatically otherwise. |

`<db>` is the resolved tracker database path, which may be the `FALLOUT_TRACKER_DB_PATH` override.
Paths that are not plain files (`file:` URIs, `:memory:`) block Accept at `prepare`.

A restore first deletes every `-journal`, `-wal`, or `-shm` file next to `<db>` that the copy set
lacks, so that SQLite cannot replay the new version's journal onto the restored data (apply
protocol §4).

### 1.3 Executable siblings (R7, R8)

| File | Owner | Lifetime |
|---|---|---|
| `<exe>.download` | Stager | Exists only during the download. Removed on any failure. |
| `<exe>.new` | Stager | From verification until apply or discard. Removed on quit without restart. |
| `<exe>.old` | Apply | From the swap until the record reads `applied`. The new version then removes it (it waits up to 10 s; Windows retries after 5 s), otherwise it is removed on the next launch. |
| `<exe>.stale-<attemptId>-old`, `<exe>.stale-<attemptId>-new` | Apply | A file that apply had to move aside because a process still ran from it: a leftover `<exe>.old` before the swap, or the new file during a rollback. `CleanupStale` deletes it on a later launch once nothing runs from it. |

`<exe>` is `filepath.EvalSymlinks(os.Executable())`. On Windows the names keep `.exe`, for example
`fallout-tracker.exe.new`.

`CleanupStale` removes `<exe>.download` and `<exe>.new` only while this process holds the update
lock, `update.lock` next to the recovery record. The Stager takes it at the startup cleanup or the
first download and keeps it until the process exits, so the startup of a second copy never
removes the files of the first (apply protocol §5). Two copies that both download an update at
the same time are not protected from each other.

### 1.4 Recovery record `update-state.json` (R10)

Location: `os.UserConfigDir()/fallout-tracker/update-state.json`. Writes are atomic: temp file,
`fsync`, rename. The record is JSON, version 1:

```json
{
  "schema": 1,
  "attemptId": "0f8c…",
  "fromVersion": "v0.6.0",
  "toVersion": "v0.7.0",
  "state": "applying | healthy | applied | rolling-back | failed",
  "failedStep": "apply | start | recovery | ''",
  "nextStep": "retry-later | manual-download | manual-restore | ''",
  "executable": "/abs/path/fallout-tracker",
  "oldExecutable": "/abs/path/fallout-tracker.old",
  "database": "/abs/path/tracker.db",
  "databaseCopy": "/abs/path/tracker.db.pre-update",
  "updatedAt": "2026-11-28T12:00:00Z",
  "consumed": false
}
```

- The record never holds tracker data, the assistant access secret, or any HTTP response.
- `consumed` marks a record whose notice has been shown: a `failed` or `rolling-back` record, or a
  successful one whose `<exe>.old` could not be deleted yet.
- One process writes the record at a time, and every read and write is retried every 50 ms for up
  to 1 s (`contracts/update-apply-protocol.md` §3).
- Unknown `schema` values are ignored, and the file is renamed to `update-state.json.unknown` for
  diagnosis.

## 2. Domain type (`internal/domain`)

```go
// UpdateSettings is the GM's update preference (FR-001, FR-002).
type UpdateSettings struct {
    AutoCheck bool
}

func DefaultUpdateSettings() UpdateSettings { return UpdateSettings{AutoCheck: true} }
```

The repository contract in `internal/app/repository_contracts.go`:

```go
type UpdateSettingsRepository interface {
    // GetUpdateSettings reports found=false when no row exists.
    GetUpdateSettings(ctx context.Context) (settings domain.UpdateSettings, found bool, err error)
    SaveUpdateSettings(ctx context.Context, settings domain.UpdateSettings) error
}
```

It is a port of its own. `EncounterRepository` does not embed it, so `app.Service` cannot reach the
update setting (FR-029). The SQLite store implements both, and `cmd` passes the store to
`newUpdateService` as the `UpdateSettingsRepository`.

## 3. Application types (`internal/app`)

### 3.1 Installed build

```go
type InstalledBuild struct {
    Version  string // canonical "vX.Y.Z[-pre]"; "" for dev builds
    Official bool   // distribution == "github-release" && semver.IsValid(Version)  (R3)
    OS, Arch string // runtime.GOOS, runtime.GOARCH
}
```

`Channel()` returns `prerelease` when `semver.Prerelease(Version) != ""`, otherwise `stable`.
`AssetName()` maps the platform to the contract v1 file name and returns `""` for an unsupported
platform (R4).

### 3.2 Release data, as the `ReleaseSource` port returns it

```go
type Release struct {
    Tag        string // raw tag, e.g. "v0.7.0"
    Draft      bool
    Prerelease bool   // the provider flag; channel eligibility uses the SemVer suffix (FR-006)
    Notes      string // raw body
    Assets     []ReleaseAsset
}

type ReleaseAsset struct {
    Name     string
    Size     int64
    State    string // "uploaded" required
    Digest   string // "sha256:<64 hex>" required
    URL      string // https://github.com/{owner}/{repo}/releases/download/{tag}/{name} (contract §3)
}
```

### 3.3 Candidate and changelog

```go
type UpdateCandidate struct {
    Version   string          // canonical
    Asset     ReleaseAsset    // exactly the file for this computer
    Changelog []ChangelogEntry // newest first (FR-009)
}

type ChangelogEntry struct {
    Version string
    Notes   string // bounded, plain text (R14)
}
```

### 3.4 Status snapshot (R13)

```go
type UpdateState string // see §4

type UpdateFailedStep string // "check" | "download" | "verify" | "prepare" | "apply" | "start" | "recovery"

type UpdateStatus struct {
    Revision       uint64
    AttemptID      string
    State          UpdateState
    Installed      string
    Official       bool
    AutoCheck      bool
    Available      string
    Changelog      []ChangelogEntry
    BytesDone      int64
    BytesTotal     int64
    FailedStep     UpdateFailedStep
    Message        string // sanitized, GM-readable (FR-028)
    NextStep       string // sanitized, GM-readable
    LastOutcome    *UpdateOutcome // set once per launch: by Load from the journal, or by CompleteTrial (§3.5)
}
```

### 3.5 Ports (`internal/app/update_ports.go`)

```go
// ReleaseSource lists every published release (all pages) (R1, R15).
type ReleaseSource interface {
    ListReleases(ctx context.Context) ([]Release, error)
}

// UpdateStager prepares a verified executable next to the installed one (R7).
type UpdateStager interface {
    CheckInstallable(ctx context.Context) error
    Stage(ctx context.Context, asset ReleaseAsset, progress func(done, total int64)) (StagedUpdate, error)
    Discard(staged StagedUpdate) error
}

// StagedUpdate is opaque to the UI. It carries only what ApplyAndRelaunch needs.
type StagedUpdate struct {
    AttemptID   string
    FromVersion string
    ToVersion   string
    NewPath     string
}

// UpdateJournal reads and consumes the recovery record at startup (R10).
type UpdateJournal interface {
    // TakeOutcome applies apply protocol §5. trialAttemptID is the attempt ID of a
    // trial launch and is empty otherwise; a record with that attempt ID is left
    // untouched, because the trial side finishes it (apply protocol §3).
    TakeOutcome(ctx context.Context, running, trialAttemptID string) (UpdateOutcome, bool, error)
    // ConfirmStarted applies the `applying` row of apply protocol §5 once the main window of
    // a launch that is not a trial has started (FR-023).
    ConfirmStarted(running string) (UpdateOutcome, bool, error)
}

type UpdateOutcome struct {
    FromVersion, ToVersion string
    Succeeded              bool
    FailedStep             UpdateFailedStep
    NextStep               string
}

// Updater is the UI-facing port. *UpdateService implements it.
type Updater interface {
    Status() UpdateStatus
    OnStatusChange(fn func(UpdateStatus)) (unsubscribe func())
    StartAutomaticCheck(ctx context.Context) // once per launch; no-op when off or unofficial
    CheckNow(ctx context.Context) error
    Accept(attemptID string) error
    Defer(attemptID string) error
    RequestRestart(attemptID string) error // marks applying, then calls the quit hook
    PostponeRestart(attemptID string) error
    SetAutoCheck(ctx context.Context, on bool) error
}
```

`UpdateService` also exposes `Load`, `ConfirmStarted()`, `CompleteTrial(UpdateOutcome)`, and
`Shutdown() (StagedUpdate, bool)` to `cmd/fallout-tracker`. None of them is part of `Updater`, so the
UI cannot reach them. `internal/mcpserver` gets no reference to `UpdateService` (FR-029).

`UpdateServiceConfig.TrialAttemptID` holds the attempt ID of a trial launch, and `Load` passes it
to `TakeOutcome`. A launch that is not a trial calls `ConfirmStarted` once its main window has
started. `UpdateServiceConfig.Disabled` keeps updates unavailable with the message "Updates are
unavailable in this launch." when `cmd` cannot build the adapters, for example because the
executable path cannot be resolved. When the trial side has finished the attempt, `cmd` calls `CompleteTrial` with
its success outcome. `CompleteTrial` sets `LastOutcome` only when it is still empty, raises the
revision, and notifies the listeners, so an open Updates dialog shows the result.

`UpdateService` owns a cancellable background context created by `NewUpdateService`. The
preparation, download, and verification that `Accept` starts derive from it. When the GM has not
approved a restart, `Shutdown()` cancels any of them still running, waits for the stager to remove
its files, and removes `<exe>.new` (FR-017).

## 4. State machine

```text
            ┌────────── (unofficial build) ──────────► unavailable (terminal for the run)
            │
 idle ──check──► checking ──none──► up-to-date ──check──► checking …
            │         │
            │         ├──failure──► failed{check} ──check──► checking …
            │         └──found────► available ──Defer──► deferred ──check──► checking …
            │                          │
            │                          └──Accept──► preparing{probe}
            │                                         ├─fail──► failed{prepare}
            │                                         └─ok───► downloading ─fail─► failed{download}
            │                                                     └─done──► verifying ─fail─► failed{verify}
            │                                                                  └─ok──► ready-to-restart
            │                                                                           ├─PostponeRestart─► ready-to-restart
            │                                                                           └─RequestRestart──► applying (UI quits)
```

**States**: `unavailable`, `idle`, `checking`, `up-to-date`, `available`, `deferred`, `preparing`,
`downloading`, `verifying`, `ready-to-restart`, `applying`, `failed`.

**Rules**:

- `StartAutomaticCheck` runs at most once per launch (`sync.Once`). It does nothing when
  `AutoCheck` is false, so no network request is made (SC-003). It also does nothing in
  `unavailable`.
- `CheckNow` is allowed from `idle`, `up-to-date`, `deferred`, `available`, and `failed`. From any
  other state it returns `ErrUpdateBusy` and starts nothing (FR-019).
- `deferred` remembers the candidate version for the run. A later *automatic* check is impossible,
  since there is one per launch. A *manual* check re-offers the release (FR-011).
- `Accept` and `Defer` require `available` and the current `AttemptID`. `RequestRestart` and
  `PostponeRestart` require `ready-to-restart` and the current `AttemptID`. Any other case returns
  `ErrUpdateStaleDecision`.
- Each new check creates a new `AttemptID` (random 128-bit hex).
- `failed` keeps the step, message, and next step until the next check.
- An `applying` status is never visible after a restart. The new version gets its outcome when
  the trial finishes (`CompleteTrial`); any other launch gets it from the journal. Either way it
  shows `LastOutcome`.
- When the app quits, `cmd` calls `Shutdown()`. In `applying` it returns the staged update for
  `cmd` to apply; in any other state it removes `<exe>.new` (FR-017).

**Apply protocol states** in the recovery record (`contracts/update-apply-protocol.md`):

```text
applying ──child marks──► healthy ──parent sees──► applied ──child deletes .old──► cleared
   │                                                     (.old locked: consumed, retried next launch)
   ├─steps 1–4 fail──► failed{apply}
   └─start fail / child exit / 60 s timeout──► rolling-back ──restored──► failed{start}
                                                     └─restore fail or interrupted──► failed{recovery}
```

## 5. Validation rules

| Rule | Source | Where |
|---|---|---|
| Version must be valid SemVer and have no build metadata. Tags are normalized to the `v` form. | FR-005, R2 | `app` policy |
| Strictly newer: `semver.Compare(candidate, installed) > 0` | FR-006 | `app` policy |
| Channel: a stable install accepts only versions without a prerelease suffix. A prerelease install accepts any newer version. | FR-006 | `app` policy |
| Inventory: each required contract v1 asset exactly once, `uploaded`, `size > 0`, digest `^sha256:[0-9a-f]{64}$`. Download URL on `github.com` under `/releases/download/`. Extra names are ignored. | FR-007, R4 | `app` policy (also run by `selfupdate-verify`) |
| Platform: exactly one required asset maps to the running OS and architecture. An unsupported platform puts the run in `unavailable` with a "no update path for this system" message. | FR-007, FR-014 | `app` policy |
| Changelog: range (installed, offered]; eligible only; descending; de-duplicated; headings kept; 8 KiB and 64 KiB caps | FR-009, FR-010, R14 | `app` policy |
| Download: starts at the asset's `github.com` URL; redirects only to `github.com` or hosts under `.githubusercontent.com`; byte count equals `Size`; SHA-256 equals the digest | FR-014, FR-015, FR-030, R7 | `selfupdate` stager |
| Install location: probe-writable before download | FR-026, R7 | `selfupdate` stager |
| Data location must be a plain file | R9 | `selfupdate` apply pre-check (run at Accept) |
| Messages hold no secret, token, tracker content, or raw HTTP body | FR-028 | `app` sanitizer + tests |

## 6. Relationships

- `InstalledBuild` and `Release[]` produce at most one `UpdateCandidate` (the newest eligible
  release), which drives the `UpdateStatus` state `available`.
- `UpdateCandidate.Asset` produces a `StagedUpdate` through `UpdateStager`, which drives
  `ready-to-restart`.
- `Shutdown` returns the `StagedUpdate`, then `selfupdate.ApplyAndRelaunch` runs, which writes the
  recovery record and the pre-update copy.
- The recovery record becomes an `UpdateOutcome`, which sets `UpdateStatus.LastOutcome`: through
  the trial side and `CompleteTrial` in the new version's first session, or through
  `UpdateJournal` on a later launch.
