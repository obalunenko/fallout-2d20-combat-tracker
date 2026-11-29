# Implementation Plan: Application Self-Update

**Branch**: `005-self-update` | **Date**: 2026-11-28 | **Spec**: `specs/005-self-update/spec.md`

**Input**: Feature specification from `/specs/005-self-update/spec.md`

## Summary

The tracker learns to find, download, verify, and install its own updates from the project's
public GitHub Releases. The GM gives explicit consent twice: once to download and once to restart.
If the new version does not start, the tracker restores the previous version and its data.

### Discovery and policy (`internal/app`)

- `UpdateService` owns a launch-scoped, revisioned state machine (R13). It is shaped like the
  existing `AssistantConnection` port.
- At startup it runs one automatic check, unless the GM turned that off (Clarifications 2026-11-28).
  A manual check is always available.
- Pure policy functions decide the following:
  - SemVer precedence, using `golang.org/x/mod/semver` (R2);
  - channel eligibility;
  - the release contract v1 inventory, where required asset names must be present and extras are
    ignored (R4);
  - platform mapping, with one universal file on macOS;
  - the cumulative changelog across all pages (R14).
- Only builds stamped `main.distribution=github-release` by the tag release workflow update
  themselves (R3, FR-012).

### Download and replacement (`internal/selfupdate`, new outbound adapter)

- Release lookup uses the GitHub REST API with the standard library (R1, R15).
- Before downloading, the stager probes that the install folder is writable. It streams the file
  with a SHA-256 and a size cap, compares the result with GitHub's asset digest (R7; signing was
  rejected in Clarifications), and stages `<exe>.new`.
- After the GM approves the restart and the normal ordered shutdown has run, the **old process
  supervises the swap** (R8). It takes these steps:
  1. Copy the database to `<db>.pre-update` (R9).
  2. Write a recovery record (R10).
  3. Rename `<exe>` to `<exe>.old` and `<exe>.new` to `<exe>`.
  4. Start the new version with the trial protocol (R11).
  5. Wait up to 60 s for it to report healthy.
  6. On failure, roll back both the executable and the data, and start the old version again.

### Release process

- Tag builds embed the distribution marker and the update repository.
- Publish becomes draft, then a compatibility check, then undraft (R5).
- The compatibility check runs the **oldest supported updater's own binary** through a hidden
  `selfupdate-verify` subcommand (R6). This resolves constitution `TODO(RELEASE_COMPAT_CHECK)` as
  `make release-compat-check`.

### Storage and UI

- Migration `00045` adds the single-row `update_settings` table, with `auto_check` defaulting to
  on (R12).
- The Fyne header gains an `UPDATE` control and the update, offer, and restart dialogs
  (`contracts/desktop-ui.md`).

## Technical Context

**Language/Version**: Go 1.27.4

**Primary Dependencies**:

- Existing: Fyne v2.8.3, modernc.org/sqlite v1.63.0, Goose v3.30.2, sqlc (tools module), testify.
- **New direct dependency**: `golang.org/x/mod` (only `semver`; no transitive dependencies) (R2).
- No updater library and no GitHub client library (R1). HTTP, JSON, SHA-256, and filesystem work
  use the standard library.

**Storage**:

- SQLite `tracker.db`. Migration `00045_add_update_settings.sql` adds the table `update_settings`.
- Files outside the database:
  - `<db>.pre-update`, the pre-update data copy;
  - `os.UserConfigDir()/fallout-tracker/update-state.json`, the recovery record;
  - `<exe>.download`, `<exe>.new`, `<exe>.old`, and `<exe>.stale-*` next to the executable
    (data-model §1.3).

  See data-model §1.

**Testing**:

- `go test` with testify.
- `httptest` servers act as the fake GitHub API and downloads.
- Apply and rollback tests build fixture executables in `TestMain` and run real renames in
  `t.TempDir()`.
- Fyne tests use `fyne.io/fyne/v2/test`.
- `-race` runs for `internal/app` and `internal/selfupdate`.
- CI keeps the `ubuntu-latest` job and adds a `windows-latest` job that runs
  `go test ./internal/selfupdate/...` (T065, R18). Rename, probe, and rollback failures are
  injected through unexported options, so the same tests run on every system. The manual matrix in
  quickstart §3 covers the whole app on macOS, Linux, and Windows.

**Target Platform**: Native desktop on macOS (universal), Linux x64, and Windows x64. These are
the existing release targets (FR-033).

**Project Type**: A single local desktop application with layered internals. It gains a second
outbound adapter (`internal/selfupdate`) next to `internal/store/sqlite`.

**Performance Goals**:

- The check adds at most 1 s to startup (SC-002); in practice 0 s, because the check runs
  asynchronously after `OnStarted`.
- A manual check finishes within 15 s (SC-005).
- On a 10 Mbit/s link, the time from Accept to the new window is under 2 minutes for the roughly
  60 MB universal macOS file (SC-009).

**Constraints**:

- The tracker contacts only `api.github.com` for the release listing, and `github.com` plus hosts
  under `.githubusercontent.com` for downloads of the embedded repository's assets (release
  contract §1, §3). It uses no token and no telemetry (Principle VI exception, FR-030).
- With automatic checks off, it makes no requests at startup (SC-003).
- Nothing is downloaded before Accept, and nothing restarts before Restart (FR-013, FR-017).
- Update status changes never refresh tracker views.
- The assistant connection never reaches update operations (FR-029). `mcpserver` must not import
  `selfupdate`.
- Cross-version contracts (release contract v1, apply protocol v1) are frozen once the first
  self-updating release ships (Principle VIII).

**Scale/Scope**:

- One GM, one running copy.
- About 100 releases per API page, with a cap of 10 pages.
- 3 targets.
- 1 table, 2 durable files, and 4 kinds of transient files.
- 4 UI surfaces: the header control and the update, offer, and restart dialogs.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

The project is on constitution 1.3.0, amended 2026-11-28 for this spec.

| Principle | Status | Notes |
|---|---|---|
| I. Layer boundaries | Pass | Policy and the state machine live in `internal/app` (`update_policy.go`, `update_service.go`, `update_ports.go`). `internal/selfupdate` implements `ReleaseSource`, `UpdateStager`, and `UpdateJournal`, and owns `ApplyAndRelaunch`. It imports only `internal/app` and `internal/domain`. `fyneui` uses only `appsvc.Updater`. `cmd` wires everything and calls `ApplyAndRelaunch` after `fyneui.Run` returns. `mcpserver` gets nothing. |
| II. Domain rules before UI | Pass | No combat rules. `domain.UpdateSettings` is a value type, the same pattern as `AssistantConnectionSettings`. |
| III. Migrations | Pass | `00045` Up/Down, `schema.sql`/`query.sql` updates, dbgen and `docs/db` regeneration, and a `docs/db-normalization.md` note are all planned (P1). |
| IV. Tests | Pass | Tests are listed per layer in quickstart §1 and per phase below. |
| V. Generated code | Pass | `dbgen` is produced only by `make sqlc-generate`. |
| VI. Local desktop first | Pass (1.3.0 exception) | Update traffic only. Automatic checks are on by default and can be turned off. Failures never block startup. Replacement happens only after GM consent in the desktop UI. |
| VII. Audit side effects | Pass | No encounter-log writes. Update diagnostics are best-effort `log.Printf` lines without secrets. |
| VIII. Release contract | Pass | Contract v1 (`contracts/release-contract.md`) and apply protocol v1 (`contracts/update-apply-protocol.md`) are written down. The draft → check → undraft publish is planned. The compatibility check runs the oldest updater's binary. |
| Tooling rule (`tools/<tool>` modules) | Pass | No new tool modules. `golang.org/x/mod` is an application dependency. |
| Quality gates | Pass | Default and database gates, `make goreleaser-check`, and `make release-compat-check` (quickstart §1–§2). |

## Project Structure

### Documentation (this feature)

```text
specs/005-self-update/
├── spec.md
├── plan.md                         # this file
├── research.md                     # R1–R20
├── data-model.md                   # table, files, types, state machine, validation
├── quickstart.md                   # gates, contract check, e2e matrix, failure drills
├── contracts/
│   ├── release-contract.md         # Principle VIII contract v1 + selfupdate-verify CLI
│   ├── update-apply-protocol.md    # parent/child swap, trial protocol v1, rollback
│   └── desktop-ui.md               # UPDATE control and dialogs
├── checklists/requirements.md
└── tasks.md                        # /speckit-tasks (not created here)
```

### Source Code (repository root)

```text
cmd/fallout-tracker/
├── main.go                 # CHANGED: distribution/updateRepository ldflags vars; selfupdate-verify
│                           #   subcommand; trial env → OnStarted health mark; run() returns the
│                           #   pending apply so defers (db.Close) run before ApplyAndRelaunch
├── build_info.go           # NEW: InstalledBuild resolution (R3)
├── build_info_test.go      # NEW
├── verify_cmd.go           # NEW: runVerify, flags and exit codes of selfupdate-verify
└── verify_cmd_test.go      # NEW

internal/domain/
├── update_settings.go      # NEW: UpdateSettings, DefaultUpdateSettings
└── update_settings_test.go # NEW

internal/app/
├── update_ports.go         # NEW: ReleaseSource, UpdateStager, UpdateJournal, Updater, DTOs
├── update_policy.go        # NEW: version/channel/inventory/platform/changelog (pure)
├── update_policy_test.go   # NEW: table tests
├── update_service.go       # NEW: UpdateService state machine, PendingApply/DiscardPending
├── update_service_test.go  # NEW: fakes, -race
├── repository_contracts.go # CHANGED: UpdateSettingsRepository, a port of its own (data-model §2)
└── errors.go               # CHANGED: ErrUpdateBusy, ErrUpdateStaleDecision

internal/selfupdate/                 # NEW outbound adapter (constitution 1.3.0)
├── doc.go
├── github_source.go        # ReleaseSource over REST, pagination, rate limit (R1, R15)
├── github_source_test.go
├── stager.go               # probe, streamed download + SHA-256, <exe>.new (R7)
├── stager_test.go
├── journal.go              # update-state.json read/write/consume (R10)
├── journal_test.go
├── apply.go                # ApplyAndRelaunch, rollback (R8, R9)
├── apply_unix.go / apply_windows.go   # process start/kill
├── apply_test.go           # apply and rollback tests with real processes
├── main_test.go            # TestMain builds the fixture executables (healthy, crash, sleeper)
├── trial.go                # trial protocol v1 child side: TrialFromEnv, MarkHealthy, Finish
│                           #   (R11); Finish deletes <exe>.old, with the Windows retry
├── trial_test.go
├── verify.go               # selfupdate-verify implementation (R6)
├── verify_test.go
├── protocol_test.go        # golden test for the frozen apply-protocol v1 identifiers
├── boundary_test.go        # import-boundary guard (Principle I)
└── testdata/               # fixture executables (healthy, crash, sleeper) and release-v1.json

internal/store/sqlite/
├── migrations/00045_add_update_settings.sql   # NEW
├── sqlc/schema.sql, sqlc/query.sql            # CHANGED
├── dbgen/*                                    # REGENERATED
├── update_settings_repository.go              # NEW
├── update_settings_repository_test.go         # NEW
└── migration_test.go                          # CHANGED: add a 00045 up/down test (same pattern as 00044)

internal/ui/fyneui/
├── app.go                  # CHANGED: Options.Updates/OnStarted, SetOnStarted, wiring
├── main_screen.go          # CHANGED: UPDATE header button
├── update_dialog.go        # NEW: update, offer, restart dialogs, failure notices
└── update_dialog_test.go   # NEW

.goreleaser.yaml, .goreleaser.darwin.yaml   # CHANGED: -X main.distribution, -X main.updateRepository
.github/workflows/release.yml               # CHANGED: env on tag builds; draft → check → undraft
.github/workflows/ci.yml                    # CHANGED: windows-latest job for internal/selfupdate tests
Makefile                                    # CHANGED: SELFUPDATE_OLDEST_VERSION, VERIFY_BIN, release-compat-check
docs/self-update.md                         # NEW: how it works, setting, manual update/restore
docs/db/*, docs/db-normalization.md         # REGENERATED / CHANGED
README.md                                   # CHANGED: Self-update section, Release section
.specify/memory/constitution.md             # CHANGED: resolve TODO(RELEASE_COMPAT_CHECK), drop Sync Impact Report
```

**Structure Decision**: This keeps the existing single-module layered layout. The only new
package is `internal/selfupdate`, as constitution 1.3.0 names it. Update policy stays in
`internal/app`: it is application behavior, not Fallout rules. Only the settings value type is
in `internal/domain`, because `internal/store/sqlite` imports only `domain`.

## Data Model / Migration Plan

See `data-model.md` for the field definitions.

1. **`00045` Up**: create `update_settings` (single row, `auto_check` default 1). No seed row.
2. **`00045` Down**: drop `update_settings`.
3. **Queries**: `GetUpdateSettings`, `UpsertUpdateSettings`.
4. **Regenerate**:
   - `schema.sql`, `dbgen`, and `docs/db`;
   - a `docs/db-normalization.md` note on the single-row settings table;
   - add a `00045` up/down test to `migration_test.go`, using the same pattern as the `00044` test.

## Implementation Phases

**P0. Governance and build identity** (blocking).

- Resolve `TODO(RELEASE_COMPAT_CHECK)` in the constitution and remove the Sync Impact Report
  comment.
- Add the `main.distribution` and `main.updateRepository` variables, `build_info.go`, and tests.
- Add the ldflags in both GoReleaser configs. Run `make goreleaser-check`.
- Set `FALLOUT_TRACKER_DISTRIBUTION` and `FALLOUT_TRACKER_UPDATE_REPOSITORY` for tag builds in the
  build job of `.github/workflows/release.yml`, so that tag builds in a test fork are official for
  the end-to-end checks.
- Add the `golang.org/x/mod` dependency.

**P1. Settings persistence.**

- Add `domain.UpdateSettings` and `UpdateSettingsRepository`.
- Add migration `00045`, the queries, the regeneration, and the repository with its tests
  (default on missing row, upsert, up/down).

**P2. Policy (pure).**

- Write `update_policy.go`: normalize and validate versions, `IsNewer`, `ChannelAllows`,
  `ValidateInventory` (contract v1), `AssetFor(build)`, `SelectCandidate`, `BuildChangelog`, and
  `Bound`.
- Write table tests, including out-of-order input, duplicates, drafts, prereleases on both
  channels, empty notes, missing, duplicate, and invalid assets, extra assets, and unsupported
  platforms (SC-004, SC-007, SC-008, SC-014).

**P3. `UpdateService`.**

- Implement the state machine, attempt IDs, a service-owned background context, `OnStatusChange`,
  throttled progress,
  `StartAutomaticCheck` with `sync.Once` and a setting gate, `CheckNow`, decisions,
  `PendingApply`/`DiscardPending`, journal intake into `LastOutcome` (skipping the trial's own
  record), `CompleteTrial`, and the message sanitizer.
- Test with fake ports under `-race` (FR-011, FR-019, FR-027, FR-028; SC-003, SC-005, SC-016).

**P4. `internal/selfupdate` adapter.**

- `github_source` with an `httptest` server for pagination, the page cap, 403/429, malformed JSON,
  oversize bodies, and drafts.
- `stager` for the probe, HTTPS-only redirects, size and digest checks, partial download cleanup,
  and `Discard`.
- `journal` with atomic writes, a 1 s retry on every read and write, and the state table from
  apply protocol §5, which skips the trial's own record and covers an interrupted rollback and a
  version installed by hand.
- `trial` for the child side: the health mark, and `Finish`, which waits for `applied`, deletes
  `<exe>.old`, clears or consumes the record, and returns the success outcome.
- `apply` with the full parent protocol and rollback, including the final record re-read before a
  rollback, the `rolling-back` record, and the deletion of the new version's journal files before
  the data restore.
- A golden test that pins the frozen apply-protocol v1 identifiers (apply protocol §7).
- Fixture executables test success, early exit, timeout (shortened through an option), a swap
  while a process runs from `<exe>` or from a leftover `<exe>.old`, a rollback while a process
  runs from the new file, injected rename and rollback failures, a failed `applied` write that
  ends without rollback, and data restore with a leftover journal file (SC-010, SC-011, SC-012).
- `verify` for the `selfupdate-verify` logic and exit codes.

**P5. UI.**

- Add the `UPDATE` header button and the update, offer, and restart dialogs.
- Show failure notices.
- Wire `Options.Updates` and `OnStarted`. Run `StartAutomaticCheck` after `OnStarted`.
- Fyne tests cover labels, button enablement, Escape and dismiss as the safe choice, the offer
  opening once, the restart dialog opening once, and no tracker refresh.

**P6. Assembly (`cmd`).**

- Restructure `main` into `run() (pending StagedUpdate, ok bool, err error)` so `db.Close()` and
  the assistant stop finish before `ApplyAndRelaunch` (FR-020).
- Handle the trial environment and the health mark in `OnStarted`. Then run `Finish` in a
  goroutine and pass its outcome to `CompleteTrial`.
- Add the `selfupdate-verify` subcommand next to `mcp-bridge`.
- Call `DiscardPending` on a normal quit.

**P7. Release pipeline and docs.**

- `release.yml`:
  - publish as a draft;
  - fetch the draft's JSON, install the Fyne runtime libraries, and mark the downloaded binaries
    executable (`chmod +x`);
  - run `make release-compat-check VERIFY_BIN=release-assets/fallout-tracker-linux-amd64
    UPDATE_REPOSITORY=${{ github.repository }} …`, then undraft.
- `ci.yml`: a `windows-latest` job runs `go test ./internal/selfupdate/...` (R18).
- `Makefile`: `SELFUPDATE_OLDEST_VERSION ?=` (empty until the first self-updating release ships),
  `VERIFY_BIN`, `UPDATE_REPOSITORY`, and `release-compat-check`.
- Write `docs/self-update.md`, including manual update for v0.1.0–v0.5.0 and manual restore.
- Update the README.

**P8. Validation.**

- Run quickstart §1 and §2 locally.
- Run the fork-based end-to-end matrix (quickstart §3) and the failure drills (§4) on macOS,
  Linux, and Windows.
- Record evidence in the PR (SC-015).

## Design Artifacts

- `research.md`: decisions R1–R20, covering no updater library, x/mod semver, the build identity
  marker, contract v1, the draft publish, the compatibility-check binary, staging, the supervised
  relaunch, the data copy, the recovery record, the health signal, the settings table, the status
  model, the changelog, HTTP, the bridge, OS specifics, the constitution, and exclusions.
- `data-model.md`: `update_settings`, the files on disk, domain and app types, ports, the state
  machine, and validation rules.
- `contracts/release-contract.md`: contract v1, the publication sequence, change rules, and the
  `selfupdate-verify` CLI.
- `contracts/update-apply-protocol.md`: the parent steps, trial protocol v1, rollback, interrupted
  recovery, and the failure table.
- `contracts/desktop-ui.md`: the header control, the three dialogs, failure notices,
  non-modality, and the `fyneui.Options` wiring.
- `quickstart.md`: automated gates, the local contract check, the fork-based end-to-end matrix,
  failure drills, and release evidence.

## Post-Design Constitution Check

| Principle | Status | Evidence |
|---|---|---|
| I. Layer boundaries | Pass | The structure tree has `selfupdate → app, domain` only, and no `mcpserver → selfupdate` or `fyneui → selfupdate` import. `PendingApply` is not on the `Updater` port, so the UI cannot trigger an apply directly. Wiring is only in `cmd`. |
| II. Domain rules | Pass | `internal/domain` gains only the `UpdateSettings` value. |
| III. Migrations | Pass | `00045` Up/Down, queries, regeneration, docs, and the `00045` up/down migration test are named in P1. |
| IV. Tests | Pass | Each phase lists its tests. `-race` covers the concurrent packages. The apply logic is tested with real processes. |
| V. Generated code | Pass | Regeneration is in P1 and quickstart §1, with a `git diff --exit-code`. |
| VI. Local desktop | Pass (1.3.0) | The single repository is fixed at build time. No runtime override, no token, no telemetry. Automatic checks can be turned off (SC-003). Failures are non-blocking (FR-027). |
| VII. Audit side effects | Pass | No operation-log writes. |
| VIII. Release contract | Pass | Contract v1 ignores extra assets for forward compatibility. Apply protocol v1 is documented as frozen. Draft → check → undraft is planned. The oldest binary runs its own rules. |
| Quality gates | Pass | `go test ./...`, `go vet ./...`, `make lint`, `make build`, `make sqlc-generate`, `make db-doc-generate`, `make goreleaser-check`, and `make release-compat-check`. |

## Complexity Tracking

| Addition | Why Needed | Simpler Alternative Rejected Because |
|---|---|---|
| Parent-supervised relaunch, where the old process keeps running after the UI shuts down | FR-023 and FR-024 need detection of a new version that fails to start, plus rollback of both executable and data. | Replace-and-exit cannot detect a failed start. A copied helper executable (fallout-terminal) is unnecessary for a single file whose running image can be renamed on all three systems (R8). |
| Hidden `selfupdate-verify` subcommand | FR-034 needs the **oldest** updater's exact rules applied to each candidate. Only that version's binary carries them. | A test in the current repository proves only that current rules accept the release (R6). |
| Build-time `distribution` and `updateRepository` variables | FR-012 must exclude `make build` and `go install` copies that carry a version. US4 needs fork-based testing without a runtime redirect (FR-030). | Version-only detection treats local builds as official. A runtime environment override would let anything redirect an official binary. |
| Pre-update copy of the whole database file | FR-022 and FR-024 must make rollback safe after the new version's migrations. | Goose down migrations are not reliable and are unknown to the old binary. `VACUUM INTO` before shutdown misses the final writes (R9). |
