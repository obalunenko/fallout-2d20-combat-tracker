---

description: "Task list for 005-self-update: application self-update from GitHub Releases"
---

# Tasks: Application Self-Update

**Input**: Design documents from `/specs/005-self-update/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/ (release-contract.md, update-apply-protocol.md, desktop-ui.md), quickstart.md

**Tests**: Required. Constitution Principle IV says "Tests Guard Every Behavioral Change", and the spec's Constitution Check lists the test impact. Each story writes its tests first and checks that they fail before implementing.

**Organization**: Tasks are grouped by user story in spec priority order: US1 and US2 (P1), then US3 and US4 (P2).

- US1 and US2 together form the MVP. `*UpdateService` gains its last `appsvc.Updater` methods in US2, so the real wiring in `cmd/fallout-tracker` lands at the end of US2 (T043).
- The US1 checkpoint is therefore verified by automated tests with fake ports and a fake `Updater`. The spec's US1 manual test runs after T043.
- The release build flags (T015, T016) are in Phase 2, so tag builds in a test fork are official in time for the MVP checkpoint.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies on incomplete tasks)
- **[Story]**: User story label (US1–US4), used only in story phases
- Paths are repository-relative. See the `plan.md` structure tree. Go tests sit next to the code as `*_test.go`.

---

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: Close the constitution follow-up and create the new adapter package.

- [x] T001 Replace `TODO(RELEASE_COMPAT_CHECK)` in the Quality Gates section of `.specify/memory/constitution.md` with the command `make release-compat-check` (research R6, R19), and delete the Sync Impact Report HTML comment at the top of the file.
- [x] T002 [P] Create `internal/selfupdate/doc.go` with the package comment. It names the package as the outbound self-update adapter (GitHub Releases lookup, download, SHA-256 verification, executable replacement, recovery) that implements ports declared in `internal/app`. Among internal packages it may import only `internal/app` and `internal/domain` (constitution 1.3.0, Principle I).

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: The shared update types and ports, the persisted check setting, build identity including the release build flags, and the `UpdateService` core that every story extends.

**⚠️ CRITICAL**: No user story work can begin until this phase is complete.

### Application types and errors

- [x] T003 [P] Add the sentinel errors `ErrUpdateBusy` and `ErrUpdateStaleDecision` (data-model §4 Rules) to `internal/app/errors.go`, and cover them in `internal/app/errors_test.go` the same way as the existing sentinels.
- [x] T004 Create `internal/app/update_ports.go` with the DTOs, ports, and doc comments from data-model §3. Types and sentinels only, no behavior.
  - **Build and release data**:
    - `InstalledBuild` (data-model.md `InstalledBuild.Version`, `InstalledBuild.Official`, `InstalledBuild.OS`, `InstalledBuild.Arch`);
    - `Release` (`Release.Tag`, `Release.Draft`, `Release.Prerelease`, `Release.Notes`, `Release.Assets`);
    - `ReleaseAsset` (`ReleaseAsset.Name`, `ReleaseAsset.Size`, `ReleaseAsset.State`, `ReleaseAsset.Digest`, `ReleaseAsset.URL`).
  - **Offer and status**:
    - `UpdateCandidate` and `ChangelogEntry`;
    - the `UpdateState` constants for the twelve states of data-model §4 (data-model.md `UpdateStatus.State`);
    - the `UpdateFailedStep` constants (data-model.md `UpdateStatus.FailedStep`);
    - `UpdateStatus`, `StagedUpdate`, and `UpdateOutcome`.
  - **Ports**: `ReleaseSource`, `UpdateStager`, `UpdateJournal`, and `Updater`.
  - **Classification sentinels**, which adapters wrap so the app layer can tell failures apart without importing `internal/selfupdate`: `ErrReleaseRateLimited`, `ErrReleaseUnavailable`, `ErrReleaseMalformed`, `ErrInstallNotWritable`, and `ErrDataNotBackupable`.

### Settings persistence (migration 00045)

- [x] T005 [P] Create `internal/domain/update_settings.go` with `UpdateSettings` and `DefaultUpdateSettings()` (data-model.md `UpdateSettings.AutoCheck`). Assert the default in `internal/domain/update_settings_test.go`.
- [x] T006 Add `UpdateSettingsRepository` (data-model §2) to `internal/app/repository_contracts.go` and embed it in `EncounterRepository` next to `AssistantSettingsRepository`. Then update every test fake that implements or embeds `EncounterRepository` (`grep -rn "EncounterRepository" internal`) so that `go test ./internal/app/...` compiles. Depends on T005. T072 later made it a port of its own that `EncounterRepository` does not embed (data-model §2).
- [x] T007 Write `internal/store/sqlite/migrations/00045_add_update_settings.sql`. Up creates `update_settings` with no seed row; Down drops it (data-model.md `update_settings.id`, `update_settings.auto_check`, `update_settings.created_at`, `update_settings.updated_at`).
- [x] T008 Add the queries `GetUpdateSettings :one` and `UpsertUpdateSettings :exec` (data-model §1.1) to `internal/store/sqlite/sqlc/query.sql`. Then run `make sqlc-generate` to regenerate `internal/store/sqlite/sqlc/schema.sql` and `internal/store/sqlite/dbgen/`. Never edit `dbgen` by hand. Depends on T007.
- [x] T009 [P] Write failing tests in `internal/store/sqlite/update_settings_repository_test.go` (data-model.md `update_settings.id`, `update_settings.auto_check`):
  - a missing row returns `found=false`;
  - after saving off, the read returns off;
  - saving on after off returns on;
  - upserts keep exactly one row;
  - a raw insert with `auto_check = 2`, or with `id = 2`, fails the CHECK constraint.
- [x] T010 [P] Add a migration `00045` up/down/up test to `internal/store/sqlite/migration_test.go`, following `TestMigration44UpDownUpPreservesEncounterLogs`. Up creates `update_settings`, Down drops it, Up runs again, and the existing tables keep their rows.
- [x] T011 Implement `GetUpdateSettings` and `SaveUpdateSettings` on `*EncounterStore` in `internal/store/sqlite/update_settings_repository.go`, shaped like `internal/store/sqlite/assistant_repository.go` (data-model.md `UpdateSettings.AutoCheck`). This makes T009 pass. Depends on T006 and T008.
- [x] T012 Run `make db-doc-generate` to regenerate `docs/db/`. Add an `update_settings` note to `docs/db-normalization.md`: a single-row settings table, the same pattern as `assistant_connection_settings` (data-model §1.1).

### Build identity

- [x] T013 Create `internal/app/update_policy.go` with the version and build helpers, and add `golang.org/x/mod` to `go.mod` and `go.sum` (`go get golang.org/x/mod`, then `go mod tidy` once the import exists) (R2, R3).
  - **Helpers**:
    - `NormalizeVersion(tag string) (string, bool)` (data-model.md `Release.Tag`, `InstalledBuild.Version`);
    - `NewInstalledBuild(version, distribution, goos, goarch string) InstalledBuild` (data-model.md `InstalledBuild.Official`);
    - the methods `InstalledBuild.Channel()` and `InstalledBuild.AssetName()`, using the platform map of `contracts/release-contract.md` §3.
  - **Table tests** in `internal/app/update_policy_test.go`:
    - `0.6.0` normalizes to `v0.6.0`;
    - `v1.0.0-rc.1` is valid and on the prerelease channel;
    - `v1.0.0+meta` is rejected;
    - `v0.5.0-12-gabc-dirty` with an empty distribution is unofficial;
    - `dev` is unofficial;
    - `github-release` with `v0.6.0` is official;
    - darwin amd64 and darwin arm64 both map to `fallout-tracker-darwin-universal`;
    - `linux/arm64` maps to `""`.
- [x] T014 Create `cmd/fallout-tracker/build_info.go` with the linker variables `distribution` and `updateRepository`, plus the default repository constant `obalunenko/fallout-2d20-combat-tracker` (R3).
  - `installedBuild()` builds the `InstalledBuild` from `resolveVersion()`, `distribution`, `runtime.GOOS`, and `runtime.GOARCH`.
  - `updateRepo()` returns the default when the variable is empty.
  - Tests go in `cmd/fallout-tracker/build_info_test.go`. They set the package variables and restore them with `t.Cleanup`.
  - Depends on T013.
- [x] T015 [P] Add `-X main.distribution={{ index .Env "FALLOUT_TRACKER_DISTRIBUTION" }}` and `-X main.updateRepository={{ index .Env "FALLOUT_TRACKER_UPDATE_REPOSITORY" }}` to the ldflags in `.goreleaser.yaml` and `.goreleaser.darwin.yaml`, then run `make goreleaser-check` (R3, FR-031). Unset variables leave snapshot and local builds unofficial.
- [x] T016 [P] In the build job of `.github/workflows/release.yml`, set `FALLOUT_TRACKER_DISTRIBUTION=github-release` and `FALLOUT_TRACKER_UPDATE_REPOSITORY=${{ github.repository }}` for tag builds only (R3). A fork's tag builds then update from the fork, which the MVP checkpoint needs (quickstart §3).

### UpdateService core

- [x] T017 Create the `UpdateService` core in `internal/app/update_service.go`, with tests using fake ports in `internal/app/update_service_test.go` (R13). Depends on T003, T004, T006, and T013.
  - **Construction**:
    - `UpdateServiceConfig` holds `Build`, `Source`, `Stager`, `Journal`, the `UpdateSettingsRepository`, a `Quit` hook, an attempt-ID generator (random 128-bit hex), `TrialAttemptID` (empty unless this is a trial launch; data-model §3.5), and `Logf`.
    - `NewUpdateService` has no side effects.
    - The service owns a cancellable background context created in `NewUpdateService`. Background work that `Accept` starts derives from it, and `DiscardPending` cancels it (data-model §3.5).
    - `Load(ctx)` reads the setting into `UpdateStatus.AutoCheck`. A missing row means `domain.DefaultUpdateSettings()`.
  - **Status and listeners**:
    - A mutex-guarded snapshot whose revision increases on every visible transition (data-model.md `UpdateStatus.Revision`).
    - `Status()`, and `OnStatusChange` listeners called outside the lock.
  - **Initial state**: `unavailable` when the build is unofficial ("Updates are available only for official release builds.") or when `AssetName()` is `""` ("No update path for this system"); `idle` otherwise.
  - **Shared helpers**:
    - A decision guard that checks the state and `UpdateStatus.AttemptID` and returns `ErrUpdateStaleDecision`.
    - `failStatus(step, err)`, which stores only fixed GM-readable text in `UpdateStatus.Message` and `UpdateStatus.NextStep`, never `err.Error()` (FR-028).
  - **Tests**:
    - the revision increases on each transition;
    - listeners receive snapshots;
    - an unofficial build and an unsupported platform each start in `unavailable` with their message;
    - `Load` defaults to automatic checks on.

**Checkpoint**: Foundation ready. `go test ./internal/app/... ./internal/domain/... ./internal/store/sqlite/... ./cmd/...` passes, and user story work can begin.

---

## Phase 3: User Story 1 - Discover An Update (Priority: P1) 🎯 MVP

**Goal**: The tracker does one background check at startup (unless the GM turned it off) or a manual check, and finds the newest eligible release for this computer. It offers that release with the installed and available versions and the cumulative changelog. The GM can choose Later.

**Independent Test**:

- **Automated at this checkpoint**:
  - policy table tests;
  - `UpdateService` discovery tests with fake ports under `-race`;
  - `GitHubSource` tests against `httptest`;
  - Fyne tests with a fake `appsvc.Updater`.
- **Manual after T043**: the spec's US1 test, by launching an older official build from a test fork (quickstart §3 steps 1–4).

### Tests for User Story 1

> Write these tests first and confirm that they fail before implementing.

- [x] T018 [P] [US1] Add failing policy table tests to `internal/app/update_policy_test.go` (SC-004, SC-007, SC-008, SC-014). They cover `IsNewer`, `ChannelAllows`, `ValidateInventory`, `AssetFor`, `SelectCandidate`, and `BuildChangelog` for every `app` policy row of data-model §5.
  - **Release lists**:
    - releases out of order and split across pages;
    - duplicate versions;
    - drafts;
    - prereleases on both a stable and a prerelease install;
    - an installed version newer than every release (no downgrade).
  - **Assets**:
    - each asset defect from contract §3;
    - extra unknown assets are ignored;
    - darwin amd64 and darwin arm64 both get the universal file.
  - **Changelog**:
    - empty notes keep their `## vX.Y.Z` heading;
    - the 8 KiB entry cap and the 64 KiB total cap.
- [x] T019 [P] [US1] Add failing discovery tests to `internal/app/update_service_test.go`. Run them with `-race`.
  - **Automatic check**:
    - `StartAutomaticCheck` runs once per launch, and a second call does nothing.
    - It makes zero `ListReleases` calls when automatic checks are off or the build is unofficial (SC-003).
  - **Manual check**:
    - `CheckNow` works with automatic checks off and reports exactly one of `up-to-date`, `available`, or `failed` (SC-005).
    - `CheckNow` while a check is in `checking` returns `ErrUpdateBusy` and makes no second call (FR-019).
  - **Later**:
    - `Defer` moves to `deferred`, and a following manual check offers the same version again (FR-011).
    - `Defer` with a stale attempt ID returns `ErrUpdateStaleDecision`.
  - **Setting**:
    - `SetAutoCheck` persists through the fake repository.
    - A failed save leaves `AutoCheck` unchanged.
    - Turning automatic checks off during a running check lets that check finish.
- [x] T020 [P] [US1] Write failing tests in `internal/selfupdate/github_source_test.go` against an `httptest.Server` (R1, R15; `contracts/release-contract.md` §1).
  - **Request shape**:
    - path `/repos/{repo}/releases?per_page=100`;
    - `User-Agent: fallout-tracker/<version>`;
    - `Accept: application/vnd.github+json`;
    - no `Authorization` header.
  - **Pagination**:
    - `Link: rel="next"` is followed across 3 pages;
    - an 11th page stops the check with an error.
  - **Mapping** into `app.Release`: `tag_name`, `draft`, `prerelease`, `body`, and the asset fields `name`, `size`, `state`, `digest`, and `browser_download_url`.
  - **Limits**: a JSON page over 4 MiB is rejected.
- [x] T021 [P] [US1] Write failing Fyne tests in `internal/ui/fyneui/update_dialog_test.go` with a fake `appsvc.Updater`.
  - **Header**: the `UPDATE` label and attention role for every row of the `contracts/desktop-ui.md` §1 table.
  - **Updates dialog in `unavailable`**: it shows `development build` and the official-only text, and hides Check and the checkbox.
  - **Updates dialog controls**:
    - Check is disabled while busy.
    - The checkbox calls `SetAutoCheck` and reverts on an error.
  - **Offer dialog**:
    - It opens once per run after automatic discovery.
    - It shows Installed and Available, and the changelog as plain text in a read-only `widget.Entry`.
    - `Later` and Escape call `Defer`.
  - **Refresh**: an update status change never calls `controller.refresh`.

### Implementation for User Story 1

- [x] T022 [US1] Implement `IsNewer`, `ChannelAllows`, `ValidateInventory`, `AssetFor`, `SelectCandidate`, and `BuildChangelog` in `internal/app/update_policy.go`, following `contracts/release-contract.md` §2–§4 and R14. This makes T018 pass.
  - Fields: data-model.md `Release.Draft`, `Release.Prerelease`, `ReleaseAsset.State`, `ReleaseAsset.Size`, `ReleaseAsset.Digest`, `ReleaseAsset.URL`, `UpdateCandidate.Version`, `UpdateCandidate.Asset`, `UpdateCandidate.Changelog`, `ChangelogEntry.Version`, `ChangelogEntry.Notes`.
  - `ValidateInventory` returns every violation, not only the first, so that `selfupdate-verify` (T057) can print them all.
- [x] T023 [US1] Implement discovery in `internal/app/update_service.go`. This makes T019 pass. Depends on T022.
  - `StartAutomaticCheck` uses `sync.Once`, is gated by `UpdateStatus.AutoCheck` and the official build, and runs in a goroutine.
  - `CheckNow` drives `checking` to `up-to-date`, `available`, or `failed{check}` (data-model.md `UpdateStatus.State`). Each check gets a new `UpdateStatus.AttemptID` and a 15 s deadline (R15).
  - `Defer` and `SetAutoCheck` follow the data-model §4 rules.
  - The inventory violations of skipped releases go to `Logf` as diagnostics (FR-007).
- [x] T024 [P] [US1] Implement `GitHubSource` in `internal/selfupdate/github_source.go`. This makes T020 pass.
  - `NewGitHubSource(repo, version string, client *http.Client)`.
  - `ListReleases` follows the pagination with a 10-page cap and a 4 MiB page cap, uses the fixed base `https://api.github.com` (tests replace it through an unexported option), and sends no token.
  - The default client uses `http.ProxyFromEnvironment` and 10 s dial and TLS timeouts (R1, R15).
- [x] T025 [US1] Add the `UPDATE` header button to `internal/ui/fyneui/main_screen.go`, immediately before the ASSISTANT button, with `newRoleButton(…, uiActionSubtle, …)`. Add an `updateButtonLabel(appsvc.UpdateStatus)` helper that switches to the high-importance role for attention states (`contracts/desktop-ui.md` §1).
- [x] T026 [US1] Create `internal/ui/fyneui/update_dialog.go` with the Updates dialog (`contracts/desktop-ui.md` §2) and the offer dialog (§3). Buttons are disabled while their call runs. Notes are never rendered as Markdown or hyperlinks (FR-010). This makes T021 pass. Depends on T025.
- [x] T027 [US1] Add `Updates appsvc.Updater` to `Options` in `internal/ui/fyneui/app.go` (`contracts/desktop-ui.md` §6–§7).
  - Subscribe through `OnStatusChange`. Redraw only the header label and the open Updates dialog, through `fyne.Do`.
  - Call `Updates.StartAutomaticCheck(ctx)` from `a.Lifecycle().SetOnStarted`.
  - A nil `Updates` renders the control as `unavailable`.

**Checkpoint**: The US1 automated tests pass. Discovery, the offer, Later, the setting, and the manual check work against fakes.

---

## Phase 4: User Story 2 - Apply A Trusted Update (Priority: P1)

**Goal**: After Accept, the tracker downloads and verifies only this computer's file without blocking the tracker. After Restart now, it shuts down in order, swaps the executable with a pre-update data copy, and starts the new version. It rolls back the executable and the data if the new version does not report healthy within 60 s.

**Independent Test**: In a test fork, accept a valid update, approve the restart, and confirm the new version runs from the same path with all data intact (quickstart §3 steps 5–7, on at least one system). The automated apply tests use real processes and renames.

### Tests for User Story 2

- [x] T028 [P] [US2] Add failing apply-flow tests to `internal/app/update_service_test.go`, and add `var _ Updater = (*UpdateService)(nil)`.
  - **Download**:
    - `Accept` from `available` runs `preparing` (`CheckInstallable`), then `downloading`, then `verifying`, then `ready-to-restart`.
    - Progress events are throttled to one per 100 ms or 1 % of the file, whichever comes later, and the final event is never dropped.
  - **Guards**:
    - A second `Accept` or a `CheckNow` during the attempt returns `ErrUpdateBusy`, and the fake stager sees exactly one `Stage` call (FR-019).
    - No `Stage` call happens before `Accept` (FR-013).
    - Stale attempt IDs return `ErrUpdateStaleDecision`.
  - **Restart**:
    - `PostponeRestart` keeps `ready-to-restart` without downloading again (FR-017).
    - `RequestRestart` sets `applying`, calls the `Quit` hook once, and `PendingApply()` returns the staged update (data-model.md `StagedUpdate.AttemptID`, `StagedUpdate.FromVersion`, `StagedUpdate.ToVersion`, `StagedUpdate.NewPath`).
    - `DiscardPending()` calls `Stager.Discard` when the state is not `applying`.
    - `DiscardPending()` during `downloading` cancels the running `Stage` and returns only after the fake stager has seen the cancellation (FR-017).
  - **Trial outcome**: `CompleteTrial` sets `UpdateStatus.LastOutcome` once, raises the revision, and notifies the listeners. A second call changes nothing (data-model §3.5).
- [x] T029 [P] [US2] Write failing stager tests in `internal/selfupdate/stager_test.go`, with an `httptest` TLS server and a temp directory as the install folder (SC-007, SC-008; data-model.md `ReleaseAsset.Digest`, `ReleaseAsset.Size`, `ReleaseAsset.URL`; data-model §1.3).
  - **Test seam**: the tests replace the host check through an unexported option, so the `httptest` server can stand in for GitHub.
  - **Success**:
    - The probe succeeds.
    - A digest match produces `<exe>.new` with mode 0755 on Unix and removes `<exe>.download`.
    - Only the requested asset URL is fetched.
  - **Failures**: each of these fails with step `verify` or `download` and leaves no `.download` or `.new` file:
    - a digest mismatch;
    - a short body;
    - a body longer than `Size`;
    - a redirect to `http://`;
    - a redirect to a host other than `github.com` or a host under `.githubusercontent.com`;
    - an asset URL whose host is not `github.com`, refused before any request.
  - **Cleanup**:
    - A context cancel in the middle of the download cleans up.
    - `Discard` removes `.new`.
- [x] T030 [P] [US2] Write failing journal write-side tests in `internal/selfupdate/journal_test.go`.
  - Every state is written atomically (temp file, `fsync`, rename).
  - Every field survives a round trip: data-model.md `update-state.json.schema`, `update-state.json.attemptId`, `update-state.json.fromVersion`, `update-state.json.toVersion`, `update-state.json.state`, `update-state.json.failedStep`, `update-state.json.nextStep`, `update-state.json.consumed`.
  - The record never contains database contents or the assistant access secret.
  - **Retries**: with an injected open or rename that fails the first few times, `Read` and `Write` succeed. One that keeps failing returns the error after 1 s (the limit is shortened through an option) (`contracts/update-apply-protocol.md` §3).
- [x] T031 [P] [US2] Write failing trial tests in `internal/selfupdate/trial_test.go` (`contracts/update-apply-protocol.md` §3).
  - `TrialFromEnv` reads `FALLOUT_TRACKER_UPDATE_TRIAL` and `FALLOUT_TRACKER_UPDATE_STATE` and unsets both.
  - `MarkHealthy` writes `healthy` only when the record's `attemptId` and `toVersion` match.
  - A mismatch leaves the record unchanged.
  - `Finish` changes nothing until the record reads `applied`. Then it deletes `<exe>.old`, clears the record, and returns the success outcome.
  - When `<exe>.old` cannot be deleted, `Finish` sets `consumed` and keeps the record, and still returns the outcome. On Windows the sleeper fixture (built by `TestMain` in `internal/selfupdate/main_test.go`, T032) runs from `<exe>.old`, so the delete fails for real. On Unix, where a running file can be deleted, the failure is injected. The 5 s retry delay is shortened through an option.
  - When `applied` does not appear within the wait (shortened through an option), `Finish` returns no outcome and leaves `<exe>.old` and the record for the next launch.
- [x] T032 [P] [US2] Write failing apply tests in `internal/selfupdate/apply_test.go` with real renames in `t.TempDir()` (SC-010, SC-011, SC-012; `contracts/update-apply-protocol.md` §2, §4, §6).
  - **Fixtures**: `TestMain` in `internal/selfupdate/main_test.go` builds three fixture executables, which `trial_test.go` (T031) uses too, from `internal/selfupdate/testdata/fixture/healthy/main.go`, `internal/selfupdate/testdata/fixture/crash/main.go`, and `internal/selfupdate/testdata/fixture/sleeper/main.go`.
    - The healthy one marks the record healthy through the trial protocol and then exits; it reads its delays from fixture-only environment variables.
    - The crash one exits at once. A fixture-only variable makes it leave a `<db>-journal` behind first.
    - The sleeper runs until it is killed.
  - **Success**:
    - `<exe>` is the new file and `<exe>.old` exists until the child cleans it up.
    - `<db>.pre-update` is byte-identical to the pre-update database, and a `<db>.pre-update-journal` planted as if from an earlier copy is deleted (§2 step 1).
    - The record ends as `applied`.
  - **Late health mark**: a child that marks healthy and exits at once, and a child that marks healthy just before the timeout, both end as `applied` with no rollback, because the parent reads the record once more before deciding (§2 step 6).
  - **Running executable**: a sleeper started from `<exe>` before the apply keeps running through the swap. It stands in for the parent's own image and for a running assistant bridge. Both the success path and a rollback complete on every system, and the test kills the sleeper at the end.
  - **Leftover `.old`**: a sleeper runs from a leftover `<exe>.old` of an earlier update. On Windows its delete fails for real; on Unix the failure is injected through the remove hook. The apply renames it to `<exe>.stale-<attemptId>-old` and completes (§2 step 3).
  - **Rollback with a process on the new file**: the rename hook starts a sleeper from the new `<exe>` right after the swap, and the crash fixture fails. The rollback renames the new file to `<exe>.stale-<attemptId>-new`, restores `<exe>`, and ends as `failed{start}`, not `failed{recovery}` (§4 step 3).
  - **Rollback** after an early child exit, or after a timeout shortened through an option:
    - the executable and the database are restored byte for byte;
    - a `<db>-journal` that the crash fixture left behind is deleted before the restore (§4 step 4);
    - when the rollback first renames a file, the record already reads `rolling-back` (checked through the rename hook);
    - the record ends as `failed{start}`;
    - the restored executable is started without the trial variables.
  - **Other failures**:
    - A rename failure in step 3 or 4, injected through an unexported rename hook in `ApplyOptions`, records `failed{apply}`, and `<exe>` is the old version again.
    - A rollback failure, injected through the same hook, records `failed{recovery, manual-restore}` and leaves `<exe>`, `<exe>.old`, `<db>`, and `<db>.pre-update` in place.
    - **Failed `applied` write**: the child marks healthy, and the `applied` write fails through the journal's injected failure. `ApplyAndRelaunch` returns success without rollback, the new `<exe>` stays, and the record stays `healthy` (§2 step 7).
- [x] T033 [P] [US2] Write a golden test in `internal/selfupdate/protocol_test.go` that pins the frozen apply-protocol v1 identifiers (`contracts/update-apply-protocol.md` §7): the variable names `FALLOUT_TRACKER_UPDATE_TRIAL` and `FALLOUT_TRACKER_UPDATE_STATE`, the record file name, the `.stale-` sibling prefix, and the schema-1 JSON field names and values (data-model.md `update-state.json.schema`, `update-state.json.state`, `update-state.json.failedStep`, `update-state.json.nextStep`). A failure message points to Principle VIII.
- [x] T034 [P] [US2] Add failing restart-dialog tests to `internal/ui/fyneui/update_dialog_test.go` (`contracts/desktop-ui.md` §4).
  - The dialog opens by itself once, when the status first reaches `ready-to-restart`, with the unsaved-input warning (FR-018).
  - `Later` and Escape call `PostponeRestart`.
  - `Restart now` calls `RequestRestart`.
  - The Updates dialog shows `Restart now…` in `ready-to-restart`.
  - A successful `LastOutcome` shows "Updated from vA to vB" in the Updates dialog, including one that arrives through a status change while the dialog is open (`contracts/desktop-ui.md` §2, §6).

### Implementation for User Story 2

- [x] T035 [US2] Implement `Accept`, `PostponeRestart`, `RequestRestart`, `PendingApply`, `DiscardPending`, and `CompleteTrial` in `internal/app/update_service.go` (data-model §4; data-model.md `UpdateStatus.BytesDone`, `UpdateStatus.BytesTotal`). `Accept` runs the stager in a goroutine under the service's background context, with throttled progress. `DiscardPending` cancels that work, waits for it, and calls `Stager.Discard`. This makes T028 pass. Depends on T023.
- [x] T036 [P] [US2] Implement the stager in `internal/selfupdate/stager.go` (R7, R9, R18; data-model §1.3). This makes T029 pass.
  - **Constructor**: `NewStager(exePath, dbPath, lockPath string, client *http.Client)`, with `lockPath` from `DefaultLockPath()`. `cmd` resolves `exePath` with `os.Executable` and `filepath.EvalSymlinks`.
  - **`CheckInstallable`** creates and removes a probe file in the executable's directory. It rejects a database path that is not a plain file (`file:` URIs, `:memory:`). Tests inject a probe failure through an unexported option, the same on every system.
  - **`Stage`**:
    - refuses an asset URL whose host is not `github.com`, and follows redirects only to `github.com` or hosts under `.githubusercontent.com` (`contracts/release-contract.md` §1, §3; Principle VI), with an unexported option that tests use to replace the host check;
    - enforces a 30 s idle-read deadline;
    - streams the file through SHA-256 into `<exe>.download` and requires exactly `Size` bytes;
    - on Unix, runs `chmod 0755`; then `fsync`, and rename to `<exe>.new`.
  - **`Discard`** removes `<exe>.new`.
  - **Windows names** keep `.exe`, for example `fallout-tracker.exe.new`.
- [x] T037 [P] [US2] Implement the journal write side in `internal/selfupdate/journal.go` (data-model.md `update-state.json.schema`, `update-state.json.attemptId`, `update-state.json.fromVersion`, `update-state.json.toVersion`, `update-state.json.state`, `update-state.json.failedStep`, `update-state.json.nextStep`, `update-state.json.executable`, `update-state.json.oldExecutable`, `update-state.json.database`, `update-state.json.databaseCopy`, `update-state.json.updatedAt`, `update-state.json.consumed`). This makes T030 pass.
  - `NewJournal(path string)`: `cmd` passes `os.UserConfigDir()/fallout-tracker/update-state.json`, and tests pass a temp path.
  - `Write(Record)` writes atomically. `Read()` returns the record.
  - `Read` and `Write` retry a failed open or rename every 50 ms for up to 1 s, through an unexported option that tests use to inject failures (`contracts/update-apply-protocol.md` §3, R18).
  - A record with an unknown `schema` is renamed to `update-state.json.unknown` (data-model §1.4).
- [x] T038 [US2] Implement the trial child side in `internal/selfupdate/trial.go`: `TrialFromEnv`, `MarkHealthy` (data-model.md `update-state.json.attemptId`, `update-state.json.toVersion`, `update-state.json.state`), and `Finish(ctx) (app.UpdateOutcome, bool)` (data-model.md `update-state.json.consumed`, `update-state.json.fromVersion`, `update-state.json.oldExecutable`). This makes T031 pass. Depends on T037.
  - `Finish` waits up to 10 s for the record to read `applied` and changes nothing before that (`contracts/update-apply-protocol.md` §3).
  - After `applied`, it deletes `<exe>.old` (on Windows it retries once after 5 s). It clears the record if the file is gone, and otherwise sets `consumed` and keeps it.
  - It returns the success outcome built from the record's `fromVersion` and `toVersion`. Without `applied` it returns no outcome and touches nothing.
- [x] T039 [US2] Implement `ApplyAndRelaunch(staged app.StagedUpdate, opts ApplyOptions)` in `internal/selfupdate/apply.go`, with process start and kill in `internal/selfupdate/apply_unix.go` and `internal/selfupdate/apply_windows.go`. This makes T032 pass. Depends on T037 and T038.
  - It runs parent steps 1–7 and the rollback of `contracts/update-apply-protocol.md` §2 and §4, and writes the record at each step (data-model.md `update-state.json.state`, `update-state.json.failedStep`, `update-state.json.nextStep`, `update-state.json.executable`, `update-state.json.oldExecutable`, `update-state.json.database`, `update-state.json.databaseCopy`, `update-state.json.updatedAt`).
  - On a child exit or the timeout, it reads the record once more. `healthy` with the matching attempt ID counts as success (§2 step 6).
  - While polling, a read that fails even after the journal's retries counts as "not yet". Only a failed final re-read leads to a rollback (§3).
  - `ApplyOptions` carries the executable, database, and journal paths, the original arguments and working directory, `HealthTimeout` (60 s), `PollInterval` (200 ms), and unexported rename and remove hooks for tests.
  - If writing `applied` fails even after the journal's retries, it logs the error and returns success without rollback, because the new version is already healthy (§2 step 7).
  - The rollback writes `rolling-back` once the child is gone, and continues if that write fails. Before restoring the database it deletes every `<db>-journal`, `<db>-wal`, and `<db>-shm` that has no counterpart in the copy set (§4).
  - Step 1 deletes any `<db>.pre-update-journal`, `-wal`, or `-shm` from an earlier copy that the new set lacks.
  - Step 3 deletes a leftover `<exe>.old`, or renames it to `<exe>.stale-<attemptId>-old` when the delete fails. The rollback never deletes the new `<exe>`: it renames it to `<exe>.stale-<attemptId>-new` (§2 step 3, §4 step 3).
  - The child's stdio is detached. It inherits the environment plus the trial variables.
- [x] T040 [US2] Add the restart dialog and the `Restart now…` button to `internal/ui/fyneui/update_dialog.go` (`contracts/desktop-ui.md` §4). `Restart now` calls `RequestRestart`. The app then quits through the existing `shutdownOnce` path, with the assistant stopped first. The Updates dialog status line shows "Updated from vA to vB" for a successful `LastOutcome` (§2). This makes T034 pass.
- [x] T041 [US2] Add `OnStarted func()` to `Options` in `internal/ui/fyneui/app.go`. `SetOnStarted` calls it once, before `Updates.StartAutomaticCheck` (`contracts/desktop-ui.md` §7, R11).
- [x] T042 [US2] Restructure `cmd/fallout-tracker/main.go` into `run() (app.StagedUpdate, bool, error)` (FR-020; `contracts/update-apply-protocol.md` §1).
  - The deferred `db.Close()` and the assistant stop finish before `main` calls `selfupdate.ApplyAndRelaunch` with the pending update.
  - A normal quit calls `DiscardPending()` (FR-017).
- [x] T043 [US2] Wire self-update in `cmd/fallout-tracker/main.go`. Depends on T014, T024, T036 through T042.
  - **Service**: build `app.NewUpdateService` from `installedBuild()`, `selfupdate.NewGitHubSource(updateRepo(), resolveVersion(), nil)`, `selfupdate.NewStager`, `selfupdate.NewJournal`, and the `EncounterStore` as the settings repository. Call `Load`.
  - **UI**: pass the service as `fyneui.Options{Updates, OnStarted}`.
  - **Trial**:
    - Read `selfupdate.TrialFromEnv()` before the service is built and before the assistant connection starts, so bridge subprocesses never see the variables. Pass the attempt ID as `UpdateServiceConfig.TrialAttemptID`.
    - In `OnStarted`, call `MarkHealthy`, then run `Finish` in a goroutine so that its wait never delays the window. When it returns an outcome, call `UpdateService.CompleteTrial` with it (R11; `contracts/update-apply-protocol.md` §3).
  - **Subcommands**: `mcp-bridge` and `selfupdate-verify` return before this wiring, so they never build the journal or read the recovery record (`contracts/update-apply-protocol.md` §3).

**Checkpoint**: The MVP is complete. Run quickstart §3 steps 1–7 in a test fork on the maintainer's system. Until T060 (US4) lands, skip only step 1's draft-visibility check. US1's manual test now works too.

---

## Phase 5: User Story 3 - Keep Working When Updating Is Unavailable Or Fails (Priority: P2)

**Goal**: The tracker runs no matter how updating fails. Every failure names its step and a next action, and diagnostics leak nothing. An interrupted or rolled-back update is reported once on the next start.

**Independent Test**: Run the quickstart §4 failure drills. Each one leaves the tracker usable, or restored automatically with a one-time notice.

### Tests for User Story 3

- [x] T044 [P] [US3] Add failing error-classification tests to `internal/selfupdate/github_source_test.go`. Each case must wrap the matching `app` sentinel from T004:
  - connection refused → `ErrReleaseUnavailable`;
  - a timeout (shortened through the client) → `ErrReleaseUnavailable`;
  - 403 with `X-RateLimit-Remaining: 0` → `ErrReleaseRateLimited`;
  - 429 → `ErrReleaseRateLimited`;
  - 5xx → `ErrReleaseUnavailable`;
  - malformed JSON → `ErrReleaseMalformed`.
- [x] T045 [P] [US3] Add failing failure-path tests to `internal/app/update_service_test.go` (SC-006, SC-016, FR-028).
  - **Failure statuses**: each step yields `failed{step}` with the fixed message and next step from one table, never the error text. The steps are `check` (offline, rate limit, malformed), `prepare` (not writable, data not backupable), `download`, and `verify`.
  - **No leaks**: a secret string planted in a fake error never appears in `Status().Message`, `Status().NextStep`, or `Logf` output.
  - **Retry**: after `failed{download}`, `CheckNow` offers the release again (US3 scenario 6).
  - **Last outcome**: `Load` copies the `UpdateJournal.TakeOutcome` result into `UpdateStatus.LastOutcome` (data-model.md `UpdateOutcome.FromVersion`, `UpdateOutcome.ToVersion`, `UpdateOutcome.Succeeded`, `UpdateOutcome.FailedStep`, `UpdateOutcome.NextStep`). A journal error is logged and does not block `Load`.
  - **Trial launch**: `Load` passes `UpdateServiceConfig.TrialAttemptID` to `TakeOutcome`. When `Load` has already set `LastOutcome`, a later `CompleteTrial` leaves it unchanged.
- [x] T046 [P] [US3] Add failing `TakeOutcome` tests to `internal/selfupdate/journal_test.go`, covering every row of the `contracts/update-apply-protocol.md` §5 table (data-model.md `update-state.json.state`, `update-state.json.consumed`).
  - **Trial's own record**: a record whose `attemptId` equals the `trialAttemptID` argument is left untouched in every state: no cleanup, no outcome, the file unchanged (`contracts/update-apply-protocol.md` §3).
  - `applying`, running version equal to `toVersion`: handled like `healthy`.
  - `applying`, running version equal to `fromVersion`: `failed{apply, retry-later}`. A leftover `.new` or `.old` is removed only when `<exe>` exists.
  - `applying`, `healthy`, or `applied` with any running version not covered above (for example `healthy` with `fromVersion`): a leftover `.new` or `.old` is removed only when the recorded `executable` exists, the record is cleared, and no outcome is reported.
  - `rolling-back`, any running version: `failed{recovery, manual-restore}` is reported once, `<exe>`, `<exe>.old`, `<db>`, and `<db>.pre-update` stay in place, and `consumed` is set.
  - `healthy` or `applied`: `.old` removed, record cleared, and "Updated from A to B" reported once. When `.old` cannot be removed, `consumed` is set and the record kept; the next call retries the cleanup and reports nothing.
  - `failed`: the outcome is reported once, then `consumed` is set to true.
  - Unknown `schema`: the file is renamed to `.unknown` and no outcome is reported.
- [x] T047 [P] [US3] Add failing failure-notice tests to `internal/ui/fyneui/update_dialog_test.go` (`contracts/desktop-ui.md` §5).
  - A background check failure shows `UPDATE: FAILED` and opens no dialog.
  - A failure after Accept shows "Update failed" with the step and the next step.
  - A failed `LastOutcome` is shown once, after the main window starts. For the `recovery` step it names `docs/self-update.md`.
- [x] T048 [P] [US3] Add failing stager failure tests to `internal/selfupdate/stager_test.go`.
  - **`CleanupStale`**: a leftover `<exe>.download` or `<exe>.new` from an interrupted earlier run is removed and never treated as ready (US3 scenario 3). Every `<exe>.stale-*` file is removed too. One that cannot be deleted (injected) stays and is logged, and the others are still removed.
  - **Classification**: an injected probe failure makes `CheckInstallable` return an error that wraps `ErrInstallNotWritable` and leaves no file (FR-026). A `file:` URI or `:memory:` database path wraps `ErrDataNotBackupable`.

### Implementation for User Story 3

- [x] T049 [US3] Wrap adapter errors with the `app` sentinels in `internal/selfupdate/github_source.go` and `internal/selfupdate/stager.go`. This makes T044 and the T048 classification cases pass.
  - `github_source.go`: rate-limit headers and 429, network and timeout errors, and decode errors.
  - `stager.go`: probe failure → `ErrInstallNotWritable`; a database path that is not a plain file → `ErrDataNotBackupable`.
- [x] T050 [US3] Fill the failure table in `internal/app/update_service.go` (data-model.md `UpdateStatus.FailedStep`, `UpdateStatus.Message`, `UpdateStatus.NextStep`, `UpdateStatus.LastOutcome`, `UpdateOutcome.FromVersion`, `UpdateOutcome.ToVersion`, `UpdateOutcome.Succeeded`, `UpdateOutcome.FailedStep`, `UpdateOutcome.NextStep`). This makes T045 pass.
  - `failStatus` maps the step and the sentinel to fixed GM text and a next step: retry later, download manually from the releases page, or restore by hand.
  - `Load` calls `UpdateJournal.TakeOutcome(ctx, installed, cfg.TrialAttemptID)`.
- [x] T051 [US3] Implement `TakeOutcome` in `internal/selfupdate/journal.go`, following `contracts/update-apply-protocol.md` §5 (data-model.md `update-state.json.state`, `update-state.json.fromVersion`, `update-state.json.toVersion`, `update-state.json.consumed`, `update-state.json.executable`, `update-state.json.oldExecutable`, `UpdateOutcome.FromVersion`, `UpdateOutcome.ToVersion`, `UpdateOutcome.Succeeded`, `UpdateOutcome.FailedStep`, `UpdateOutcome.NextStep`). It skips a record whose `attemptId` equals `trialAttemptID` (data-model.md `update-state.json.attemptId`). This makes T046 pass.
- [x] T052 [US3] Implement `CleanupStale()` in `internal/selfupdate/stager.go`. It removes `<exe>.download`, `<exe>.new`, and every `<exe>.stale-*` file it can delete, and logs the rest (`contracts/update-apply-protocol.md` §2 step 3, §4 step 3). This makes the T048 `CleanupStale` case pass.
- [x] T053 [US3] Add the failure notices to `internal/ui/fyneui/update_dialog.go` and `internal/ui/fyneui/app.go` (`contracts/desktop-ui.md` §5). This makes T047 pass.
  - A failure after Accept shows `dialog.ShowInformation("Update failed", …)`.
  - A `LastOutcome` notice is shown once, after the main window appears.
- [x] T054 [US3] In `cmd/fallout-tracker/main.go`, call `stager.CleanupStale()` before `fyneui.Run` (FR-027). An error from `CleanupStale`, from the journal read, or from `UpdateService.Load` is logged with `log.Printf`, and startup continues: no dialog opens and every tracker feature stays available. Depends on T043, T050, T052.

**Checkpoint**: The quickstart §4 failure drills pass on the maintainer's system.

---

## Phase 6: User Story 4 - Publish Releases That Every Installed Copy Can Update From (Priority: P2)

**Goal**: Tag builds embed the version, the distribution marker, and the update repository. A release becomes visible only after the oldest supported updater's own binary has accepted it.

**Independent Test**:

- Run quickstart §2 locally: v0.5.0 passes contract v1, and a corrupted file fails it.
- Tag a release in a test fork and confirm it stays a draft until the check passes.

### Tests for User Story 4

- [x] T055 [P] [US4] Write failing tests in `internal/selfupdate/verify_test.go` for `Verify(release io.Reader, assetsDir string, out io.Writer) (bool, error)` (`contracts/release-contract.md` §7).
  - **Fixture**: `internal/selfupdate/testdata/release-v1.json`, shaped like v0.5.0, with matching asset files written in the test.
  - **Accepted**: three `ok` target lines; an extra asset is ignored; a prerelease tag such as `v1.0.0-rc.1` passes like a stable one.
  - **Rejected, with every violation listed**:
    - a missing asset;
    - a duplicate asset;
    - a malformed digest;
    - a `state` other than `uploaded`;
    - file content that does not match its digest;
    - an asset URL outside `https://github.com/…/releases/download/…`;
    - `"draft": true`.
- [x] T056 [P] [US4] Write failing tests in `cmd/fallout-tracker/verify_cmd_test.go` for `runVerify(args []string, stdout, stderr io.Writer) int`. Exit codes are 0 for a valid release, 1 for violations, and 2 for missing or unknown flags. It opens no database and no UI.

### Implementation for User Story 4

- [x] T057 [US4] Implement `Verify` in `internal/selfupdate/verify.go`. This makes T055 pass.
  - It parses one GitHub release object.
  - It applies contract §2, §3, and §4.1 through the `app` policy (`NormalizeVersion`, `ValidateInventory`, and `AssetFor` for each target in contract §3). It does not apply the channel and "newer" rules of §4, so a prerelease candidate is checked like a stable one.
  - It recomputes the SHA-256 of `<dir>/<name>` and prints `ok` lines or the violations.
- [x] T058 [US4] Add the hidden `selfupdate-verify --release <file> --assets <dir>` subcommand to `cmd/fallout-tracker/main.go`, next to `mcp-bridge`. It goes through `runVerify` in `cmd/fallout-tracker/verify_cmd.go` with a `flag.NewFlagSet`, and returns before any UI or database setup. This makes T056 pass. Depends on T057.
- [x] T059 [P] [US4] Add to `Makefile` (`contracts/release-contract.md` §7):
  - **Variables**: `SELFUPDATE_OLDEST_VERSION ?=` (empty), `VERIFY_BIN ?= bin/fallout-tracker`, `UPDATE_REPOSITORY ?= obalunenko/fallout-2d20-combat-tracker`, `RELEASE_JSON`, and `ASSETS_DIR`.
  - **`release-compat-check` target**:
    1. Run `$(VERIFY_BIN) selfupdate-verify`.
    2. When `SELFUPDATE_OLDEST_VERSION` is set, download that release's asset for the host from `$(UPDATE_REPOSITORY)` with `gh release download`, verify it against that release's own digest (`gh api repos/$(UPDATE_REPOSITORY)/releases/tags/<tag>`), mark it executable, and run it the same way.
    3. Fail if either run fails.
  - **`help`**: list the target.
- [x] T060 [US4] Change the publish job of `.github/workflows/release.yml` (R5, FR-032; `contracts/release-contract.md` §5). The build-job variables are already set by T016.
  - **Publish job**:
    1. Upload with `draft: true` in `softprops/action-gh-release`.
    2. Fetch the draft's JSON with `GITHUB_TOKEN` by listing `repos/$REPO/releases` and selecting `tag_name == $TAG`. The tags endpoint does not return drafts.
    3. Set `.draft = false` with `jq`.
    4. Install the Fyne runtime libraries and mark the downloaded binaries executable (`chmod +x`).
    5. Run `make release-compat-check VERIFY_BIN=<downloaded fallout-tracker-linux-amd64> RELEASE_JSON=… ASSETS_DIR=… UPDATE_REPOSITORY=${{ github.repository }}`.
    6. Run `gh release edit "$TAG" --draft=false`.
  - **Existing rules stay**: published assets are never replaced or edited.
  - Depends on T015, T016, T058, and T059.
- [x] T061 [US4] Run `specs/005-self-update/quickstart.md` §2 locally: `make build`, download the v0.5.0 JSON and assets, and run `make release-compat-check`, which must exit 0. Then append a byte to one asset; it must exit 1 and name the digest mismatch. Keep the output for the PR (SC-015).

**Checkpoint**: The release pipeline publishes only checked, complete releases.

---

## Phase 7: Polish & Cross-Cutting Concerns

**Purpose**: Documentation, the boundary guard, reviews, and the full validation run.

- [x] T062 [P] Write `docs/self-update.md`.
  - **For the GM**:
    - how updating works and what is contacted (FR-030);
    - the automatic-check setting;
    - the files on disk: `<db>.pre-update`, `<exe>.old`, `<exe>.stale-*`, and `update-state.json`.
  - **Anchors**:
    - `#manual-update`, for v0.1.0–v0.5.0 and non-official builds;
    - `#manual-restore`, for the steps from `contracts/update-apply-protocol.md` §4, including deleting the `-journal`, `-wal`, and `-shm` files next to the database before copying `<db>.pre-update` back.
  - **For the maintainer**: the publish flow and when to set `SELFUPDATE_OLDEST_VERSION`.
- [x] T063 [P] Update `README.md`. Add a Self-update section that links `docs/self-update.md`. In the Release section, describe the draft → `make release-compat-check` → publish sequence.
- [x] T064 [P] Add an import-boundary test to `internal/selfupdate/boundary_test.go`, using `go/build` to read each package's direct imports (Principle I, FR-029):
  - `internal/selfupdate` imports none of `internal/store/...`, `internal/ui/...`, or `internal/mcpserver`;
  - none of `internal/mcpserver`, `internal/ui/fyneui`, `internal/app`, or `internal/domain` imports `internal/selfupdate`.
- [x] T065 [P] Add a `selfupdate-windows` job to `.github/workflows/ci.yml` (R18). It runs on `windows-latest`: checkout, `actions/setup-go@v6` with `go-version-file: go.mod`, then `go test ./internal/selfupdate/...` with `CGO_ENABLED=0` and `shell: bash`. The package tests must pass there: fixture executables get the `.exe` suffix, and the only check skipped on Windows is the Unix file mode 0755 (T029). Rename, probe, and rollback failures are injected and run on every system.
- [x] T066 Review the changed Go code with `.claude/skills/go-code-quality-review/SKILL.md` and then `.claude/skills/code-simplification-review/SKILL.md`, and fix the findings.
- [x] T067 Run the `specs/005-self-update/quickstart.md` §1 gates and fix any failures:
  - `make sqlc-generate && make db-doc-generate`, then `git diff --exit-code internal/store/sqlite/dbgen docs/db`;
  - `go test ./...` and `go test -race ./internal/app/... ./internal/selfupdate/...`;
  - `go vet ./...`, `make lint`, `make build`, and `make goreleaser-check`;
  - the T065 Windows job is green on the pull request.
- T068 and T069 were dropped by the GM: the tracker is for home use on macOS. Instead of the three-system matrix and the §4 drills, the first real releases show whether the update works on macOS. Setting `SELFUPDATE_OLDEST_VERSION` after the first self-updating release stays a step in `docs/self-update.md` (For maintainers), not a task.

---

## Dependencies & Execution Order

### Phase dependencies

- **Setup (Phase 1)** has no dependencies. T001 and T002 can run at once.
- **Foundational (Phase 2)** depends on Setup and blocks every story.
  - Inside it: T005 → T006 → T011; T007 → T008 → T011 → T012; T013 → T014; T003, T004, T006, and T013 → T017. T015 and T016 have no dependencies.
- **US1 (Phase 3)** depends on Foundational.
- **US2 (Phase 4)** depends on Foundational and on US1 for T023 (service discovery), T024 (source), and T026–T027 (UI). It completes the MVP wiring (T043).
- **US3 (Phase 5)** depends on US2: it extends the source, the stager, the journal, the service, the UI, and the `cmd` wiring.
- **US4 (Phase 6)**:
  - T055–T059 depend only on Foundational and T022, so they can run in parallel with US2 and US3.
  - T060–T061 need T058–T059.
- **Polish (Phase 7)** depends on every story. T065 needs only the US2 and US3 `internal/selfupdate` tests.

### Story dependency graph

```text
Setup ─► Foundational ─► US1 ─► US2 (MVP) ─► US3
                     │    │
                     │    └──(T022)──► US4 (T055–T061)
                     └─────────────────────────────► Polish
```

### Within each story

- Tests are written first and must fail. Then come policy and service, then adapters, then UI, then `cmd` wiring.
- Several tasks extend the same file one after another, so they are never `[P]` with each other:
  - `internal/app/update_service.go`: T017 → T023 → T035 → T050;
  - `internal/ui/fyneui/update_dialog.go`: T026 → T040 → T053;
  - `cmd/fallout-tracker/main.go`: T042 → T043 → T054 → T058.

## Parallel Opportunities

- **Phase 1**: T001 and T002.
- **Phase 2**: T003, T005, T007, T013, T015, and T016 start together. T009 and T010 run in parallel after T008.
- **US1**: the four test tasks T018–T021 run together. T024 (adapter) runs in parallel with T022–T023 (app).
- **US2**: the seven test tasks T028–T034 run together. T036 and T037 run in parallel.
- **US3**: the five test tasks T044–T048 run together.
- **US4**: T055, T056, and T059 run together, in parallel with US2 and US3.
- **Polish**: T062, T063, T064, and T065.

## Parallel Example: User Story 2

```bash
# Tests first, all in different files:
Task: "T028 UpdateService apply-flow tests in internal/app/update_service_test.go"
Task: "T029 Stager tests in internal/selfupdate/stager_test.go"
Task: "T030 Journal write-side tests in internal/selfupdate/journal_test.go"
Task: "T031 Trial tests in internal/selfupdate/trial_test.go"
Task: "T032 Apply and rollback tests in internal/selfupdate/apply_test.go"
Task: "T033 Protocol golden test in internal/selfupdate/protocol_test.go"
Task: "T034 Restart dialog tests in internal/ui/fyneui/update_dialog_test.go"

# Then the independent adapters:
Task: "T036 Stager in internal/selfupdate/stager.go"
Task: "T037 Journal write side in internal/selfupdate/journal.go"
```

## Implementation Strategy

### MVP first (US1 + US2)

1. Complete Phase 1 and Phase 2.
2. Complete US1, then validate it with its automated tests.
3. Complete US2, then **stop and validate**: run quickstart §3 steps 1–7 in a test fork, skipping the draft-visibility check until T060.
4. Do not ship the MVP in a real release before US4: the first self-updating release must go through the draft → check → publish flow.

### Incremental delivery

1. Foundation, then US1 and US2: updates work end to end in a fork.
2. US3: failures are explained and recovered; run the §4 drills.
3. US4, which can run in parallel from T022 onward: the release pipeline enforces contract v1.
4. Polish: docs, the boundary guard, reviews, and the full gates.

## Notes

- `[P]` means a different file and no dependency on an incomplete task.
- The cross-version contracts freeze when the first self-updating release ships (Principle VIII):
  - release contract v1;
  - apply protocol v1, including the trial variable names and the `update-state.json` schema 1.
- Changing either one after that needs a new spec.
- Commit after each task or logical group. The constitution change (T001) goes in the same PR as the feature.

## Phase 8: Convergence

- [x] T070 In `cmd/fallout-tracker/main.go` `newUpdateService`, resolve symlinks only for a plain-file database path, so that a `file:` or `:memory:` database keeps updates on and Accept stops at prepare with the data-not-backupable message per data-model §1.2 and research R9 (partial)
- [x] T071 Make `Stager.Stage` stop at prepare when another running copy holds the update lock, or narrow the guarantee in data-model §1.3 and apply protocol §5 to the startup cleanup per apply protocol §5 (partial)
- [x] T072 Record in data-model §2 and T006 that `UpdateSettingsRepository` reaches `newUpdateService` as its own argument instead of being embedded in `EncounterRepository`, or embed it per plan: `repository_contracts.go` decision (partial)
