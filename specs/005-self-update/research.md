# Phase 0 Research: Application Self-Update

Every unknown in the plan's Technical Context is resolved here. Decisions are numbered R1–R20 and
referenced from `plan.md`, `data-model.md`, and the contracts.

## R1: Use the standard library against the GitHub REST API instead of an updater library

**Decision**: Implement release lookup, download, digest verification, staging, and replacement in
`internal/selfupdate` with `net/http`, `encoding/json`, `crypto/sha256`, and `os`. Release lookup uses
`GET https://api.github.com/repos/{owner}/{repo}/releases?per_page=100` and follows the `Link: rel="next"`
header.

**Rationale**:

- The flow needs two separate GM consents (FR-013, FR-017), a launch-scoped state machine, the
  release-inventory rule (FR-007), a cumulative changelog across pages (FR-009), a pre-update data
  copy (FR-022), and a supervised relaunch with rollback (FR-024). No library covers all of these.
  Each one would end up as a thin wrapper with the real logic built around it.
- What we would borrow from a library is small: a REST call, a streamed SHA-256, and two renames.
- The project prefers the standard library. A recent commit replaced `google/uuid` with the standard
  library package.

**Alternatives considered**:

- `github.com/creativeprojects/go-selfupdate`: combines detection and update. It brings its own
  checksum-file convention and a large dependency graph (GitHub, GitLab, and Gitea clients).
- `github.com/minio/selfupdate`: apply only. It removes or hides the old file, but rollback driven
  by a health check needs that file kept.
- `fyne.io/selfupdate` (fynelabs): requires an ed25519 signature, which the 2026-11-28
  clarification rejected. It also drives its own scheduling and confirmation callbacks.
- `github.com/google/go-github`: a heavy client for two endpoints.

## R2: Use `golang.org/x/mod/semver` for version precedence

**Decision**: Add `golang.org/x/mod` as a direct dependency. Use only `semver.IsValid`,
`semver.Compare`, `semver.Prerelease`, and `semver.Canonical`. Normalize versions to the `v`
form first, because GoReleaser's `{{.Version}}` has no `v`.

**Rationale**: The package is maintained by the Go team, has no dependencies, and implements
SemVer 2.0 precedence, including prerelease ordering (FR-005, FR-006). A hand-rolled comparator
would need its own precedence tests for no benefit.

**Alternatives considered**: `Masterminds/semver` has a larger API and constraint parsing we do
not need. A hand-rolled comparator is easy to get subtly wrong, for example `-rc.10` against
`-rc.9`.

## R3: Mark official builds with a build-time distribution value, not by the version string

**Decision**: Add two linker variables in `cmd/fallout-tracker`:

- `main.distribution`: set to `github-release` only when the release workflow builds a tag.
  GoReleaser reads it from `{{ index .Env "FALLOUT_TRACKER_DISTRIBUTION" }}`.
- `main.updateRepository`: GoReleaser reads it from
  `{{ index .Env "FALLOUT_TRACKER_UPDATE_REPOSITORY" }}`, which the workflow sets to
  `${{ github.repository }}`. An empty value means `obalunenko/fallout-2d20-combat-tracker`.

Self-update is enabled only when `distribution == "github-release"` and the embedded version is valid
SemVer.

**Rationale**:

- `make build` stamps `git describe` output such as `v0.5.0-12-gabc-dirty`, and `go install …@v0.6.0`
  yields module version `v0.6.0`. Both carry a version but are not release-process builds, so
  FR-012 forbids them from updating. A version check alone cannot tell them apart from official
  builds.
- `index .Env` returns an empty string when the variable is unset. Local `goreleaser-local`,
  snapshot builds, and `make goreleaser-check` therefore keep working and produce non-official
  binaries.
- A fork's tagged builds update from the fork. This is what US4's "test repository" acceptance run
  needs. Every binary still contacts exactly one fixed repository (FR-030).

**Alternatives considered**:

- Treating any valid SemVer as official violates FR-012.
- A runtime environment override for the repository or API base would let any process redirect an
  official binary, contrary to FR-030.

## R4: Release contract v1 keeps today's three asset names and uses GitHub's asset digest

**Decision**: Contract v1 is in `contracts/release-contract.md`. A release is a candidate only when it
meets all of these conditions:

- It is not a draft.
- Its tag is valid SemVer without build metadata.
- Each **required** asset appears exactly once with `state == "uploaded"`, `size > 0`, and a
  `digest` of the form `sha256:<64 lowercase hex>`. The required assets are
  `fallout-tracker-darwin-universal`, `fallout-tracker-linux-amd64`, and
  `fallout-tracker-windows-amd64.exe`.

Assets with other names are **ignored**. They neither block nor satisfy the contract. The runtime maps
`darwin/amd64` and `darwin/arm64` to the universal file, `linux/amd64` to the Linux file, and
`windows/amd64` to the Windows file. Any other platform has no update path, and its status says so.

**Rationale**:

- The current release already publishes these files, and GitHub already reports a SHA-256 for
  each of them (confirmed on v0.5.0).
- Ignoring unknown extra assets keeps the contract forward-compatible. A future release can add
  `linux-arm64` without old updaters rejecting it.
- fallout-terminal's exact-inventory rule caused its BUG-001 (Principle VIII).

**Alternatives considered**:

- An exact asset inventory blocks adding targets later.
- A checksum sidecar file or manifest is redundant with GitHub's digest and becomes another contract
  file forever.
- Archives with a manifest are not needed: the tracker is a single executable with no resources
  (spec Assumptions).

## R5: Publish as a draft, verify, then undraft

**Decision**: The release workflow's publish job proceeds in this order:

1. Upload all assets to a **draft** release (`softprops/action-gh-release` with `draft: true`).
2. Fetch the draft's JSON with `GITHUB_TOKEN`.
3. Run the compatibility check (R6) against it and the downloaded files.
4. Only then run `gh release edit "$TAG" --draft=false`.

**Rationale**:

- Unauthenticated release listings never include drafts, so installed copies cannot see a
  half-uploaded release (FR-032).
- The runtime rule in R4 also rejects an incomplete release that was published by hand.

**Alternatives considered**: Publishing directly, as today, leaves a window where the release is
visible with missing files. A GoReleaser-managed GitHub release would need the per-runner native
builds to move into one GoReleaser run, which does not work with CGO and Fyne across three OS
runners.

## R6: The compatibility check runs the oldest updater's own verifier binary

**Decision**: Add a hidden subcommand:

```text
fallout-tracker selfupdate-verify --release <release.json> --assets <dir>
```

It evaluates the release JSON with the binary's compiled-in contract rules as if every supported
target checked it, and recomputes each required file's SHA-256 from `<dir>`. It exits 0 or 1 and
prints the reasons.

It checks only contract §2, §3, and the draft flag, plus the per-target file mapping. The channel
and "newer" rules depend on the installed copy, not on the release, so they are not applied, and
a prerelease candidate passes the same check as a stable one.

`make release-compat-check RELEASE_JSON=… ASSETS_DIR=…` runs that subcommand twice:

1. With the candidate's freshly built Linux binary.
2. With the Linux binary of `SELFUPDATE_OLDEST_VERSION` (a `Makefile` variable), downloaded from its
   own release.

While the variable is empty, the bootstrap case before the first self-updating release ships, only
step 1 runs.

**Rationale**:

- FR-034 requires the oldest updater's *exact* rules. Running its own binary is the only way to get
  them without re-implementing old logic in new code.
- The Linux binary runs on `ubuntu-latest` once the Fyne runtime libraries are installed. The
  subcommand returns before any UI starts.
- This also resolves `TODO(RELEASE_COMPAT_CHECK)` in constitution 1.3.0: the command is
  `make release-compat-check`.

**Alternatives considered**:

- Checking out the old tag and running its Go tests is slow, and tests are not the shipped rules.
- A golden-file test inside the current repository only proves that current code accepts the new
  release.

## R7: Stage next to the executable, after a writability probe, with a streamed digest

**Decision**:

1. Resolve the install path with `os.Executable` followed by `filepath.EvalSymlinks`.
2. After Accept, **before** downloading, create and remove a probe file in the executable's
   directory. If that fails, stop with `prepare` / "install location is not writable" (FR-026).
3. Download `browser_download_url`, which must be an `https://github.com/…/releases/download/…`
   URL. Follow redirects only to `github.com` or hosts under `.githubusercontent.com`, and refuse
   any other host or a non-HTTPS redirect (Principle VI).
4. Write to `<exe>.download` while hashing with SHA-256. Cap the write at the asset's `size` and
   require exactly that many bytes.
5. Compare the hash with the digest (FR-015), `chmod 0755` on Unix, `fsync`, and rename the file to
   `<exe>.new`.
6. Any failure removes the attempt's files. Quitting without a restart also removes `<exe>.new`
   (FR-017).

**Rationale**:

- Staging on the same volume makes the later swap an atomic `rename`.
- The early probe means the GM is not made to wait through a download that can never be applied.

**Alternatives considered**: Downloading to `os.TempDir` would need a cross-volume copy at apply
time. That copy is not atomic and can fail late.

## R8: The old process supervises the relaunch, so no separate helper copy is needed

**Decision**:

- **Hand-off**: Restart approval records the staged update as the pending apply and quits the Fyne
  app. `fyneui.Run` returns, `main` closes the database and runs the normal ordered shutdown
  (FR-020), then calls `selfupdate.ApplyAndRelaunch`. The **same, still-running old process** then
  takes these steps:
  1. Copy the database (R9).
  2. Write the recovery record `applying` (R10).
  3. Move a leftover `<exe>.old` out of the way: delete it, or rename it to
     `<exe>.stale-<attemptId>-old` when a running bridge holds it. Then rename `<exe>` to
     `<exe>.old`.
  4. Rename `<exe>.new` to `<exe>`.
  5. Start `<exe>` with the trial environment (R11).
  6. Wait up to 60 s for the child to report healthy, while also watching whether the child has
     exited.
- **On success**: record `applied`, then exit. If that write fails, exit anyway without rollback,
  because the new version is already healthy.
- **On failure** (a rename error, or a child exit or timeout after which a final re-read of the
  record still shows no `healthy`):
  1. Kill the child if it is still running.
  2. Record `rolling-back`, so that a launch after an interruption knows the rollback had begun.
  3. Rename the new file to `<exe>.stale-<attemptId>-new`. A delete would fail on Windows while
     anything runs from it.
  4. Rename `<exe>.old` back to `<exe>`.
  5. Restore the database copy (R9).
  6. Record `failed` with the step.
  7. Start the restored `<exe>` normally, then exit (FR-024).

**Rationale**:

- Here the replaced unit is one file. On all three systems a **running** executable can be renamed,
  including on Windows, where it cannot be deleted or overwritten but can be renamed.
- So the old process can move itself aside and keep running from `<exe>.old`. fallout-terminal
  copies a temporary helper because it replaces a directory or `.app` bundle, which we do not need.
- A parent that waits for a health signal is what FR-023 and FR-024 require.

**Alternatives considered**:

- A copied helper executable adds files and a second handshake for no gain.
- Replacing and exiting without supervision cannot detect a new version that fails to start.
- An external watchdog service is excluded by the spec.

## R9: The pre-update data copy is a file copy taken after the database is closed

**Decision**:

- After `db.Close()`, copy the database file and any `-wal`, `-shm`, or `-journal` siblings that
  exist to `<db>.pre-update` (plus the same suffixes). Use temp-then-rename and `fsync`.
- Restore first deletes every `-journal`, `-wal`, or `-shm` file next to `<db>` that the copy set
  lacks. The new version may have left one, for example when it was killed during a migration,
  and SQLite would replay it onto the restored file. Then it copies the set back the same way.
- The copy replaces the previous `<db>.pre-update` set only after it has been written completely,
  so the copy from the most recent update is always kept (FR-022). Siblings of the previous set
  that the new set lacks are then deleted, so a restore never brings back an old journal.
- When the database path is a `file:` URI, a `:memory:` path, or otherwise not a plain file, Accept
  stops at `prepare` with "tracker data location cannot be backed up". The update is not offered
  as applicable.

**Rationale**:

- The database uses the default rollback journal and runs in a single process (spec Assumptions).
  After `Close`, the main file is consistent.
- Copying the siblings defensively covers a future WAL switch.
- SQLite's `VACUUM INTO` would need an open connection after shutdown and is not needed here.

**Alternatives considered**:

- `VACUUM INTO` before shutdown misses writes made between the copy and the close.
- Relying on Goose down migrations is not a reliable rollback, and old binaries do not know the
  new migrations.

## R10: A recovery record in the user config directory

**Decision**:

- Store the record as `os.UserConfigDir()/fallout-tracker/update-state.json`. The location does not
  depend on the database override.
- Writes are atomic: temp file, `fsync`, rename. Reads and writes are retried every 50 ms for up
  to 1 s, because on Windows a replace or an open fails while the other process has the file open
  (R18).
- The record holds:
  - the schema version and attempt ID;
  - the from and to versions;
  - the state: `applying`, `healthy`, `applied`, `rolling-back`, or `failed`;
  - the failed step and next-step code;
  - absolute paths of the executable, the `.old` file, the database, and its copy;
  - the time of the last change.
- It holds no tracker data and no secrets.
- On startup the desktop app reads the record (`internal/app` port `UpdateJournal`). The
  `mcp-bridge` and `selfupdate-verify` subcommands never read it. A trial launch skips the record
  of its own attempt, because the trial side finishes it (R11). Otherwise:
  - `failed`: show the failure notice once, then mark it consumed.
  - `applied`, or `healthy` with the record's to-version equal to the running version: remove the
    leftover `<exe>.old`, then clear the record. If `<exe>.old` cannot be removed yet, mark the
    record consumed and retry on the next launch.
  - `applying`: the supervising process died. If the running version equals the to-version,
    treat the start as healthy and clean up. If it equals the from-version, the rollback never
    began and the data is untouched: report `apply` as interrupted and suggest retrying later.
  - `rolling-back`: the supervising process died during the rollback, so the files may be only
    partly restored. Report `recovery` with the manual restore steps once, and leave the files
    that the manual restore needs: `<exe>`, `<exe>.old`, `<db>`, and `<db>.pre-update`.
  - Any other running version, for a record that is neither `failed` nor `rolling-back`: the GM
    installed or restored another version by hand. Remove leftover `.old` and `.new` files if the
    recorded executable exists, then clear the record without a notice.

**Rationale**: FR-024 needs the restored previous version to learn which step failed. A file outside
both the executable and the database survives the swap and the data restore.

## R11: The health signal is the new process marking the record healthy after its window starts

**Decision**:

- The parent starts the child with `FALLOUT_TRACKER_UPDATE_TRIAL=<attempt-id>` and
  `FALLOUT_TRACKER_UPDATE_STATE=<record path>`.
- In the child, `main` reads both values. After the database is open and Fyne's
  `Lifecycle().SetOnStarted` fires, it rewrites the record to `healthy`, but only if the attempt ID
  matches.
- The parent polls the record every 200 ms. It treats `cmd.Wait` returning first as "new version
  exited".
- The child's startup journal read skips the record with its own attempt ID. Applying the
  interrupted-protocol rules to it would delete `<exe>.old` and clear the record before the parent
  sees `healthy`, and every update would then end in a failed rollback.
- After the health mark, the child waits up to 10 s for `applied`. It then deletes `<exe>.old`,
  clears the record (or marks it consumed if the file is still locked), and passes the success
  outcome to `UpdateService.CompleteTrial`. The GM sees "Updated from A to B" in the first session.
- The variable names and values form trial protocol v1. They are part of the cross-version contract
  (`contracts/update-apply-protocol.md`): every later version must honor v1 as a child.

**Rationale**:

- "Opened the tracker data and shown its main window" is FR-023's definition of success.
- `OnStarted` fires after the event loop begins.
- File polling behaves the same on all three systems. A pipe would need inherited handle setup per
  OS.

**Alternatives considered**: showing the success notice only on the next launch is simpler, but
the GM would learn about the update only in a later session.

## R12: The check setting lives in the tracker database (migration 00045)

**Decision**:

- Migration `00045_add_update_settings.sql` creates a single-row `update_settings` table:
  `id = 1`, `auto_check INTEGER NOT NULL DEFAULT 1 CHECK (auto_check IN (0, 1))`, and timestamps.
- A missing row means automatic checks are on (FR-001).
- Domain type: `domain.UpdateSettings`. Repository: `UpdateSettingsRepository` in
  `internal/app/repository_contracts.go`. sqlc queries: `GetUpdateSettings` and
  `UpsertUpdateSettings`. Regenerate dbgen and `docs/db`.

**Rationale**:

- The setting must survive updates (FR-002), and the assistant settings already live in a
  single-row table, so this follows the same pattern.
- The app uses `fyneapp.New()` without an app ID, so Fyne preferences would not persist reliably.
  Adding an ID would also move the storage location.
- The pre-update copy (R9) then covers the setting too.

**Alternatives considered**: Fyne preferences, rejected for the reasons above. A JSON file next to
the record would be a second settings store.

## R13: The status model follows `AssistantConnection`

**Decision**:

- `internal/app` owns `UpdateService`. It holds a mutex-guarded, revisioned `UpdateStatus` snapshot
  and calls `OnStatusChange` listeners after every visible transition.
- The UI wraps redraws in `fyne.Do`, as `onAssistantStatus` does.
- Decisions carry the attempt ID. A stale or invalid decision returns an error and starts nothing
  (FR-019).
- Download progress events are throttled to one every 100 ms or 1 % of the file, whichever comes
  later. Terminal transitions are never dropped.
- `UpdateService` owns a cancellable background context created by `NewUpdateService`. Work that
  `Accept` starts derives from it. `DiscardPending` cancels it and waits for the stager to clean
  up, so quitting mid-download leaves no files (FR-017).

**Rationale**: This reuses a pattern already tested in the codebase. A port interface,
`appsvc.Updater`, keeps `fyneui` testable with a fake.

## R14: Changelog assembly and display

**Decision**:

- `internal/app` builds the changelog from all pages:
  - Include every eligible release in the range (installed, offered].
  - Sort with `semver.Compare` descending and de-duplicate by version.
  - Keep a `## vX.Y.Z` heading even when the notes are empty.
  - Cap each body at 8 KiB and the whole changelog at 64 KiB, with a `…` marker.
- The UI shows it in a read-only multi-line `widget.Entry` inside a scroll container. It is never
  rendered as Markdown or with hyperlinks (FR-010).
- The release service returns at most 10 pages of 100 releases. If more pages would be needed, the
  check stops and reports `check`, never a silently truncated changelog.

**Rationale**: Plain text cannot trigger navigation. Bounded sizes keep the dialog responsive even
with GitHub's generated notes.

## R15: HTTP behavior

**Decision**:

- One `http.Client` with `Proxy: http.ProxyFromEnvironment`, a 10 s dial/TLS timeout, a 15 s total
  deadline per check (SC-005), and a 30 s idle-read deadline during download.
- `User-Agent: fallout-tracker/<version>` and `Accept: application/vnd.github+json`. No token and no
  identifiers (FR-030).
- 403 or 429 responses with exhausted rate-limit headers map to `check` / "GitHub rate limit
  reached, try later".
- Responses are capped at 4 MiB per JSON page.
- The automatic check happens once per launch, about one request per 100 releases, which stays far
  below the unauthenticated limit of 60 requests per hour.

## R16: The assistant bridge keeps working across the swap

**Decision**:

- The executable path and name never change (FR-021). Claude Desktop's configured `command`
  therefore stays valid.
- Bridge processes already running keep executing the old image: on Unix the inode survives the
  rename, and on Windows a running image may be renamed. The next client restart picks up the new
  file.
- On Windows such a bridge keeps `<exe>.old` locked until the client restarts it. The next update
  therefore renames a leftover `.old` that it cannot delete to `<exe>.stale-<attemptId>-old`, and
  a later startup cleanup removes it (apply protocol §2 step 3).
- `internal/mcpserver` gains no update tool (FR-029). It cannot import `internal/selfupdate`
  (constitution 1.3.0).

## R17: macOS specifics

**Decision**: Release builds ship as a raw universal Mach-O, not an app bundle.

- Files our own process writes get no `com.apple.quarantine` attribute, because the tracker is not
  an `LSFileQuarantineEnabled` app.
- The Go linker's ad-hoc signature on each slice is preserved byte for byte, so the replaced file
  has exactly the signing state of the published file.
- `chmod 0755` is applied before the swap.
- If the operating system kills the new process (for example on a code-signing failure), the child
  never reports healthy and R8 rolls back.

## R18: Linux and Windows specifics

**Decision**:

- **Linux**:
  - Symlinked installs, such as `/usr/local/bin/fallout-tracker` pointing at `/opt/…`, replace the
    resolved target and leave the link in place.
  - Root-owned locations fail the probe from R7 and give the FR-026 message.
  - The child inherits `DISPLAY`, `WAYLAND_DISPLAY`, and the working directory.
- **Windows**:
  - The `.exe` suffix is preserved: `fallout-tracker.exe.new` and `fallout-tracker.exe.old`.
  - `<exe>.old` cannot be deleted while the parent runs. The child deletes it only after the
    record reads `applied`, retries after 5 s, and otherwise marks the record consumed and leaves
    the file for the next launch.
  - Replacing `update-state.json` fails while the other process has it open, and so can opening
    it. Every record read and write retries every 50 ms for up to 1 s (R10).
  - A `windows-latest` job in `.github/workflows/ci.yml` runs `go test ./internal/selfupdate/...`
    on every push and pull request. It exercises the record retries, the rollback, and two real
    Windows locks: a fixture process runs from `<exe>` during the swap, and another runs from
    `<exe>.old` while the child tries to delete it.
  - Antivirus locking during a rename maps to `apply`, followed by rollback.
  - A file that cannot be deleted because a process still runs from it is renamed instead. A
    leftover `<exe>.old` before the swap and the new file during a rollback become
    `<exe>.stale-<attemptId>-old` and `-new`. Startup cleanup removes them once nothing runs from
    them.

## R19: Constitution status

**Decision**:

- Constitution 1.3.0, amended 2026-11-28, already contains:
  - the Principle VI exception for spec 005;
  - `internal/selfupdate` in Principle I, the identity diagram, and the structure rules;
  - Principle VIII for the release contract.
- The plan resolves `TODO(RELEASE_COMPAT_CHECK)` as `make release-compat-check`.
- Implementation replaces the TODO line and removes the Sync Impact Report comment before commit.

## R20: Exclusions

These items are out of scope, as the spec states:

- release signing;
- new arm64 Linux or Windows targets;
- a GM-initiated rollback UI;
- a command-line `update` subcommand for users (`selfupdate-verify` is a release tool);
- a background update service;
- delta updates;
- notarization.

The pre-update copy and `<exe>.old` are documented in `docs/self-update.md` for manual recovery
only.
