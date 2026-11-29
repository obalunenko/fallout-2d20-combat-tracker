# Feature Specification: Application Self-Update

**Feature Branch**: `005-self-update`

**Created**: 2026-11-28

**Status**: Draft

**Input**: User description: "реализуй функционал self update как в github.com/obalunenko/fallout-terminal" (Implement self-update the way fallout-terminal does it. Reference: that project's `specs/024-application-self-update`, including its BUG-001 lesson that every new release must stay installable by the oldest published updater.)

## Clarifications

### Session 2026-11-28

- Q: How should update checks run? fallout-terminal checks at every launch with no setting and no manual action, while this tracker's constitution puts offline play first. → A: The automatic check at startup is on by default. The GM can turn it off in the desktop app, and a manual "Check for updates" action is always available (FR-001 to FR-003).
- Q: Is the SHA-256 digest that the release service publishes for each file enough to trust a downloaded update, or must releases also be signed with a project key? → A: The digest is enough, as in fallout-terminal. No project signing key, signature files, or attestations are added (FR-015).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Discover An Update (Priority: P1)

The GM launches the tracker as usual. Unless the GM has turned automatic checks off, the tracker checks once for a newer release in the background, and the GM can run combat without waiting for the check. The GM can also check manually at any time. When a newer release exists for this computer, the GM sees a prompt that names the installed and available versions and shows what changed. The GM chooses to update now or to keep the current version.

**Why this priority**: Timely discovery with the GM's explicit consent is the core value of self-update. Today the GM has to watch the release page and replace the executable by hand.

**Independent Test**: Launch an older official build while a newer release is published. Confirm that the main window is usable immediately, and that exactly one prompt appears with the correct versions and changelog and both choices. Then turn automatic checks off, restart, and confirm that no check runs until the GM starts one manually.

**Acceptance Scenarios**:

1. **Given** an official build older than the newest eligible release for this computer and automatic checks on, **When** the tracker starts, **Then** it checks once and asks the GM whether to update.
2. **Given** a newer eligible release was found, **When** the prompt appears, **Then** it shows the installed version, the available version, and the release notes, and no download has started.
3. **Given** the check is still running, **When** the main window appears, **Then** the GM can use every tracker screen without waiting for the check.
4. **Given** the installed version is the newest eligible release or newer, **When** the automatic check finishes, **Then** no prompt interrupts the GM.
5. **Given** the GM chooses to keep the current version, **When** the prompt closes, **Then** the tracker stays fully usable and does not offer the same release automatically again until the next launch.
6. **Given** several eligible releases were published after the installed version, **When** the newest one is offered, **Then** the prompt shows the notes of every intervening eligible release, grouped by version, newest first.
7. **Given** the GM has turned automatic checks off, **When** the tracker starts, **Then** it does not contact the release service, and the setting is still off after restarts and after updates.
8. **Given** any official build, automatic checks on or off, **When** the GM starts a manual check, **Then** the tracker checks and reports one result: up to date, update available (with the same prompt as above), or failed with a reason.

---

### User Story 2 - Apply A Trusted Update (Priority: P1)

The GM accepts the offered update and sees its progress while continuing to use the tracker. The tracker downloads the release for this computer, refuses a damaged or unverified download, and asks before restarting. When the GM approves, the tracker closes cleanly, replaces itself in the same place, and starts again as the new version. Campaigns, encounters, characters, and assistant settings are all still there.

**Why this priority**: A discovered update helps only if the tracker can apply it safely and keep the GM's data.

**Independent Test**: On each supported system, accept a valid update, wait for preparation to finish, approve the restart, and confirm that the tracker starts at the offered version from the same location with all previous data intact.

**Acceptance Scenarios**:

1. **Given** a newer eligible release is offered, **When** the GM accepts it, **Then** the tracker downloads only the release file for this computer's operating system and architecture and shows progress without blocking the tracker.
2. **Given** the release file has downloaded, **When** its integrity evidence is missing, invalid, or does not match, **Then** the tracker refuses the update, explains why, and leaves the installed version unchanged.
3. **Given** a verified update is ready, **When** the tracker asks to restart, **Then** the GM can postpone the restart and keep working, and can restart later in the same session without downloading again.
4. **Given** the restart prompt is shown, **When** the GM reads it, **Then** it warns that unsaved input in open dialogs will be lost. Combat state that is already saved is not affected.
5. **Given** the GM approves the restart, **When** the update is applied, **Then** the tracker first shuts down in its normal order (the assistant connection stops and the tracker data is closed), then replaces itself and starts the new version.
6. **Given** the new version has started, **When** its startup check runs, **Then** it reports the installed version as current and does not offer the same release again.
7. **Given** campaigns, characters, encounters, monster templates, operation logs, assistant connection settings, the assistant activity log, and the update check setting existed before the update, **When** the update completes, **Then** all of them are still available in the new version.
8. **Given** an assistant client was configured to start the tracker's assistant bridge from the tracker's executable, **When** the update completes, **Then** that configuration keeps working without changes.

---

### User Story 3 - Keep Working When Updating Is Unavailable Or Fails (Priority: P2)

The GM can always run the tracker, even when the computer is offline, the release service is down or slow, a release is incomplete, a download is interrupted, or replacement fails. Each failure is explained in plain language, and the GM can try again later without reinstalling anything.

**Why this priority**: The tracker is a local tool for live game sessions. An external release service must never become a reason the tracker cannot start or run.

**Independent Test**: Simulate an offline start, a release-service timeout, an incomplete release, an interrupted download, a failed integrity check, an unwritable install location, and a new version that fails to start. Confirm that the tracker stays usable or is restored automatically in each case.

**Acceptance Scenarios**:

1. **Given** the computer is offline, or the release service refuses, rate-limits, or times out the request, **When** the automatic check fails, **Then** the tracker starts and works normally, with no blocking dialog, and the failure is visible only in the update status.
2. **Given** a published release lacks the file for this computer or its integrity evidence, **When** a check evaluates it, **Then** the tracker does not offer that release and records a diagnostic.
3. **Given** a download is interrupted or the GM quits during preparation, **When** the tracker next runs, **Then** no partial file is treated as ready and the installed version is unchanged.
4. **Given** the tracker's install location cannot be written, **When** the GM accepts an update, **Then** the tracker explains that it cannot replace itself there, suggests a manual download, and keeps running.
5. **Given** the new version fails to start after the GM approved the restart, **When** recovery completes, **Then** the previous version is restored and started, the tracker data is back in its pre-update state, and the GM sees what failed and what to do next.
6. **Given** an earlier attempt failed or the GM postponed it, **When** a later check runs and the release is still eligible, **Then** the update is offered again.

---

### User Story 4 - Publish Releases That Every Installed Copy Can Update From (Priority: P2)

The maintainer tags a release. Publication makes the release visible to installed copies only after the files for every supported system and their integrity evidence are complete. Before publication, the maintainer can prove that the oldest released version that can update itself accepts the new release.

**Why this priority**: An updater that is already installed on users' computers cannot learn new rules. fallout-terminal shipped a release that its previous version rejected (its BUG-001), and the affected users had to replace the app by hand. The release process must prevent that here.

**Independent Test**: Tag a candidate release in a test repository. Confirm that installed copies do not see it while files are still uploading, that it appears with a complete file set, and that the oldest supported updating version installs it and starts again.

**Acceptance Scenarios**:

1. **Given** a release is being published, **When** some of its files or their integrity evidence are not yet available, **Then** no installed copy is offered that release.
2. **Given** a release was published with a missing or damaged file for one supported system, **When** an installed copy checks for updates, **Then** that release is not offered on any system.
3. **Given** a candidate release is ready, **When** the release checks run, **Then** they confirm that the oldest published self-updating version accepts the candidate's files, and they block publication if it does not.
4. **Given** each official release, **When** it is built, **Then** its exact release version is embedded in the executable and shown by the tracker.

---

### Edge Cases

- A development or locally built copy has no release version. It never checks for updates, automatically or manually, so it cannot treat every published release as newer. Its update control says that updates are available only for official releases.
- A locally built copy reports a version newer than the newest public release. No update is offered, and the tracker never offers a downgrade.
- A stable install must not be moved to a prerelease automatically. A prerelease install may receive a newer prerelease or the next stable release.
- Releases may be returned out of version order or split across several result pages. They may include drafts, prereleases that do not fit the installed channel, or entries with empty notes. The cumulative changelog must still list every eligible version exactly once, newest first. Empty notes keep their version heading.
- Release notes are shown as plain text. Links and formatting in the notes are never acted on.
- More than one release file may appear to match this computer. The release is then ambiguous and is not offered.
- On macOS, one release file covers both Intel and Apple Silicon. The tracker selects it on either architecture.
- A second check (automatic or manual) or a second Accept or Restart click can arrive while a check, download, verification, preparation, or restart is already running. It does not start a second operation.
- The GM turns automatic checks off while a check is running. The running check finishes, and no automatic check runs on later launches.
- The GM closes the prompt or quits the tracker during download or preparation. The attempt is abandoned, temporary files are removed, and the installed version is unchanged.
- The disk is full, the connection drops mid-download, the release service rate-limits, or the install location is read-only. Each case is explained, and the installed version keeps working.
- The tracker data uses a custom location set through the database-location override. That data is protected and backed up the same way as data in the default location.
- An assistant client has started the tracker's assistant bridge from the same executable while the update runs. Replacement must still complete. The bridge either keeps the old version until the client restarts it or is restarted from the replaced executable, and its configuration stays valid.
- The new version upgrades the tracker data on its first start and then fails to start. Recovery restores the data copy taken before the update, so the restored previous version can open its data.
- The operating system's security checks (code signing, quarantine, antivirus) block the new executable. The tracker must not report success. It restores the previous version and names the step that failed.
- Releases published before this feature (v0.1.0 to v0.5.0) contain no updater. Copies of those versions are never offered automatic updates and must be updated by hand once.

## Requirements *(mandatory)*

### Functional Requirements

**Discovery**

- **FR-001**: Automatic update checks MUST be on by default. While they are on, every launch of an official release build MUST start exactly one automatic check after the main window is shown. While they are off, the tracker MUST NOT contact the release service at startup.
- **FR-002**: The GM MUST be able to turn automatic checks on or off from the desktop app. The choice MUST persist across restarts and across updates.
- **FR-003**: The GM MUST be able to start a manual check at any time in an official release build, whether automatic checks are on or off. A manual check MUST report one result to the GM: up to date, update available, or failed with a reason.
- **FR-004**: Every check MUST run in the background. It MUST NOT delay the main window or block any tracker action.
- **FR-005**: The tracker MUST compare its installed version with published release versions using semantic-version precedence.
- **FR-006**: The tracker MUST offer only a release that is strictly newer than the installed version and eligible for the installed channel. A stable install is offered only stable releases. A prerelease install may be offered a newer prerelease or a newer stable release.
- **FR-007**: The tracker MUST offer a release only when it contains, for every supported system, exactly one release file with publisher-provided integrity evidence, and exactly one of those files matches this computer's operating system and architecture. Missing, extra matching, or ambiguous files MUST cause the release to be skipped and recorded in diagnostics.
- **FR-008**: When an eligible update exists, the tracker MUST show the GM the installed version, the available version, the cumulative release notes, and two choices: update now, or keep the current version.
- **FR-009**: The cumulative release notes MUST include every eligible published release that is newer than the installed version and no newer than the offered one. Each release MUST appear under its own version heading, newest first. A heading MUST be kept even when a release has no notes. Drafts, ineligible prereleases, the installed version, and older releases MUST be excluded. The check MUST read every page of release results, not only the first.
- **FR-010**: Release notes MUST be shown as plain, bounded text. Links and formatting in them MUST NOT be followed or executed.
- **FR-011**: When the GM keeps the current version, the tracker MUST stay fully usable and MUST NOT offer that release automatically again during the same run. A manual check during the same run MUST offer it again. The release MUST be offered again on a later launch while it is still the newest eligible one. No version is skipped permanently.
- **FR-012**: Only executables built and published by the official release process MUST check for updates. Development builds, local builds, and copies installed from source MUST NOT check for updates, automatically or manually, and MUST NOT show an update prompt. This includes copies installed from source at a release tag, which carry a release number but were not built by the release process.

**Consent And Preparation**

- **FR-013**: The tracker MUST NOT download, prepare, replace, or restart for an update until the GM explicitly accepts the offer.
- **FR-014**: After acceptance, the tracker MUST download only the release file that matches this computer.
- **FR-015**: Before preparing the downloaded file, the tracker MUST verify it against the publisher-provided integrity evidence: the SHA-256 digest that the release service publishes for that file. No separate signature is required. Missing, malformed, or mismatched evidence MUST stop the update, remove the downloaded file, and leave the installed version unchanged.
- **FR-016**: The tracker MUST show the GM each update state: checking, up to date, update available, preparing (confirming that the install location can be replaced), downloading (with progress), verifying, ready to restart, and failed. Preparation, download, and verification MUST NOT block the tracker.
- **FR-017**: A prepared update MUST require a separate GM decision to restart. Postponing MUST keep the prepared update for the rest of the run, and the GM MUST be able to restart later from the update status without downloading again. Quitting the tracker without approving the restart MUST NOT apply the update and MUST remove the prepared files.
- **FR-018**: The restart prompt MUST warn the GM that unsaved input in open dialogs will be lost.
- **FR-019**: The tracker MUST allow only one update attempt at a time. A repeated check, Accept, or Restart request during an attempt MUST NOT start a second download, preparation, or replacement.

**Apply And Recovery**

- **FR-020**: Applying an update MUST go through the tracker's normal ordered shutdown. The assistant connection stops and the tracker data is closed before the executable is replaced.
- **FR-021**: The new version MUST be placed at the same location and under the same file name as the installed executable. Shortcuts and assistant client configurations that point to it MUST keep working without changes.
- **FR-022**: Before the new version first opens the tracker data, the tracker MUST keep a copy of the tracker data as it was before the update. The tracker MUST always keep exactly one complete copy: the one from the most recent update attempt. A new copy MUST replace it only after the new copy has been completely written.
- **FR-023**: The update MUST count as successful only after the new version has opened the tracker data and shown its main window. The tracker MUST then report the new version as installed.
- **FR-024**: If replacement fails, or the new version does not reach its main window within 60 seconds of being started, the tracker MUST restore the previous executable and the pre-update copy of the tracker data, start the previous version, and show the GM which step failed and what to do next. It MUST NOT report success.
- **FR-025**: No update step, successful or failed, MUST lose or corrupt campaigns, characters, encounters, monster templates, operation logs, assistant connection settings (including the access secret), the assistant activity log, or the update check setting. After a successful update the tracker data may change only through the new version's normal data upgrade.
- **FR-026**: If the install location cannot be written, the tracker MUST explain that it cannot update itself there, suggest a manual download, and keep running the installed version.

**Failures And Diagnostics**

- **FR-027**: A failed or unavailable automatic check MUST NOT stop the tracker from starting, MUST NOT disable any local feature, and MUST NOT show a blocking dialog. The failure MUST be visible in the update status.
- **FR-028**: Every update failure MUST identify the failed step (check, download, verify, prepare, apply, start new version, or recovery) and give the GM a next step. Diagnostics MUST NOT contain the assistant access secret, credentials, or tracker data contents.

**Boundaries**

- **FR-029**: The GM MUST be the only one who can change the check setting, check for, accept, or restart for an update, and only from the desktop app. The assistant connection MUST NOT expose any update operation.
- **FR-030**: The update feature MUST contact only the project's public release service, over an encrypted connection, and MUST NOT need an account or access token. Downloads MUST come only from the release service's own hosts, and a redirect to any other host MUST stop the download. It MUST NOT send tracker data, identifiers, or usage telemetry.

**Release Publication**

- **FR-031**: Every official release MUST embed its exact release version in the executable for every supported system.
- **FR-032**: A release MUST become visible to installed copies only after its files and integrity evidence for every supported system are published. Publication MUST NOT leave a visible release with an incomplete file set.
- **FR-033**: Self-update MUST support the existing release matrix: Windows x64, Linux x64, and macOS (one universal file for Intel and Apple Silicon).
- **FR-034**: Before publication, every release candidate MUST be validated as installable by the oldest published self-updating version, using that version's exact rules for file names, file format, and integrity evidence. A change to those rules MUST keep the old rules working for already-installed copies. If a published version can no longer update automatically, it MUST be documented with manual update steps and MUST NOT count as a supported update path.

### Fallout 2d20 Rules Impact

- No combat rule changes. The update replaces the application but does not change damage, resistance, immunity, healing, HP normalization, initiative order, turn progression, the Party AP cap, GM Threat, or difficulty bands.

### Data & Persistence Impact

- No new combat data and no combat schema change.
- **New durable setting**: the automatic update check on/off choice (FR-002). Its default is on. It must survive restarts and updates, so it lives in the tracker database next to the assistant connection settings, not in the executable. This needs migration `00045`, sqlc schema and query updates, dbgen regeneration, and `docs/db` regeneration (plan, data-model §1.1).
- **New files outside the tracker database**: the pre-update copy of the tracker data (FR-022), a small recovery record that lets the restored version report a failed update on its next start (FR-024), and temporary download and preparation files that are removed after each attempt (FR-015, FR-017). The pre-update copy sits next to the tracker data. The recovery record sits in the tracker's configuration folder. The temporary download and preparation files sit next to the installed executable, on the same disk, so that replacing it is a single rename. None of them is inside the replaced executable (data-model §1).
- The new version upgrades the tracker data with its normal migrations on first start. The pre-update copy is what makes recovery to the previous version safe (FR-024).

### UI Impact

- **New**: an UPDATE control in the main screen header, next to the ASSISTANT button, shown in every build. In official release builds it shows checking, up to date, update available, download progress, ready to restart, and failed (FR-016, FR-027). In other builds it only explains that updates are available only for official releases (FR-012).
- **New**: an update dialog opened from that control. It shows the installed version and the current update status, and offers a "Check for updates" action and a "Check automatically at startup" switch (FR-001 to FR-003). It also leads to the offer and restart dialogs when they apply.
- **New**: an update offer dialog with the installed version, the available version, a scrollable cumulative changelog, and Update now / Later actions (FR-008 to FR-011).
- **New**: a restart dialog with Restart now / Later actions and the unsaved-input warning (FR-017, FR-018).
- **New**: a failure notice with the failed step and next step. After a recovered failed update, it appears on the restored version's first start (FR-024, FR-028).
- **Refresh**: update status changes redraw only the UPDATE control and its open dialog. Campaign, encounter, and log views are not refreshed by update events. Download and preparation are non-modal.
- No other screens change.

### Key Entities

- **Installed Version**: The release version embedded in the running executable, with its channel (stable or prerelease), operating system, and architecture. Development builds have none.
- **Update Check Setting**: The GM's on/off choice for automatic checks at startup. Default on. It is kept across restarts and updates.
- **Published Release**: A version on the public release service, with release notes and a set of release files, each with publisher-provided integrity evidence.
- **Update Candidate**: The newest published release that is strictly newer than the installed version, fits its channel, has a complete file set, and has exactly one file for this computer.
- **Update File**: The release file for one supported system, with its size and integrity evidence. It replaces the installed executable.
- **Update Attempt**: One pass in a single run through check, GM decision, download, verification, preparation, restart decision, replacement, start of the new version, and recovery if needed.
- **Pre-Update Data Copy**: The copy of the tracker data taken before the new version first opens it. Only the copy from the most recent update is kept.
- **Recovery Record**: A small record kept outside the executable. It lets a restored previous version tell the GM which update step failed. It holds no tracker data and no secrets.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: In every acceptance run on the three supported systems with automatic checks on and a newer eligible release, exactly one update prompt appears, and the main window is usable before the check finishes.
- **SC-002**: Startup time to a usable main window with the automatic check differs by no more than 1 second from startup with the computer offline.
- **SC-003**: With automatic checks off, the tracker makes zero requests to the release service across 10 consecutive launches, and the setting is still off after a successful update.
- **SC-004**: In every acceptance run where the installed version is current, newer, a development build, or has no complete eligible release, zero update prompts appear.
- **SC-005**: Every manual check in the acceptance tests reports exactly one of up to date, update available, or failed with a reason, within 15 seconds on a working connection.
- **SC-006**: Offline, timeout, rate-limit, malformed-response, and service-unavailable tests produce zero startup failures and zero blocking dialogs, and every tracker feature stays available.
- **SC-007**: On each of the three supported systems, accepting a valid update downloads only the matching file and never a file for another system.
- **SC-008**: 100% of corrupted, incomplete, unverified, ambiguous, or wrong-system files are rejected before replacement, and the installed version keeps working.
- **SC-009**: On a 10 Mbit/s connection, a GM goes from accepting an update to the new version's main window in under 2 minutes.
- **SC-010**: In successful end-to-end runs, the tracker restarts at the offered version from the same location, and a following check offers that version zero times.
- **SC-011**: In controlled failures of replacement and of the new version's start, the previous version and its data are restored and started in 100% of runs, and no run reports success.
- **SC-012**: A representative tracker data set (campaigns, characters, encounters with logs, monster templates, assistant settings, activity log, and the update check setting) has identical content before and after every failed update. After every successful update it has identical content apart from the new version's schema upgrade.
- **SC-013**: An assistant client configured before a successful update connects through the bridge afterwards without any configuration change.
- **SC-014**: In changelog tests with two or more eligible intervening releases in random order and across several result pages, each eligible version appears exactly once, newest first, and each excluded version appears zero times.
- **SC-015**: Every published release from the first self-updating version onward is accepted by the oldest supported self-updating version in a release check, and at least one real update from that version to the candidate, including the restart, is recorded per release.
- **SC-016**: Every simulated failure step produces a diagnostic that names the step and a next action, and a secret scan of all update diagnostics finds zero assistant secrets or tracker data contents.

## Assumptions

- The public GitHub Releases of `obalunenko/fallout-2d20-combat-tracker` stay the only source of updates. No new account, update server, or private key service is introduced.
- Today each release publishes one standalone executable per system: `fallout-tracker-darwin-universal`, `fallout-tracker-linux-amd64`, and `fallout-tracker-windows-amd64.exe`. The release service supplies a SHA-256 digest for each file, and that digest is the integrity evidence. The replaced unit is that executable. The tracker has no bundled resource files to keep in step. Planning may change packaging only within FR-034.
- Releases v0.1.0 to v0.5.0 contain no updater. The GM installs the first self-updating release by hand once. That release becomes the oldest supported updater for FR-034.
- "Later" in the offer dialog means "not again automatically in this run". There is no permanent skip list.
- Only one running copy of the tracker uses the tracker data at a time, as in spec 004.
- The update flow adds no installer, forced update, downgrade, delta update, or background service that runs while the tracker is closed.
- This feature adds no code signing or notarization. A replaced executable has the same signing state as the published file.
- Releases are not signed with a project key (Clarifications, 2026-11-28). The threat model does not cover an attacker who controls the project's release account, because such an attacker could equally replace the files that users download by hand. The digest protects against damaged or incomplete downloads.
- Update dialogs and messages are in English, like the rest of the tracker.

## Constitution Check

- **Affected Layers**: The update decision logic (version comparison, channel eligibility, candidate selection, changelog assembly, attempt states) is pure behavior. It belongs in the application layer, or in the domain layer where it is rule-like, with tests. Release lookup, download, and executable replacement are external concerns. They sit behind ports declared in `internal/app` and are implemented in the new outbound adapter `internal/selfupdate` (constitution 1.3.0). The Fyne UI only shows update state, holds the check-setting switch, and collects the GM's decisions through `internal/app`. `cmd/fallout-tracker` wires the adapter, supplies the embedded version, and hands control to the replacement step after the normal shutdown. `internal/mcpserver` gains nothing (FR-029).
- **Domain Rules**: No Fallout 2d20 rule changes (Principle II).
- **Persistence Impact**: No combat schema change. The update check setting is stored in the tracker database and follows the migration, sqlc, dbgen, and docs workflow (Principles III and V). The pre-update data copy and the recovery record are files outside the database.
- **Local Operation (Principle VI)**: This spec introduces outbound internet access, which the 004 exception explicitly forbids. Constitution 1.3.0 adds the named exception for spec 005: the tracker contacts only the public release service over an encrypted connection, sends no tracker data or telemetry, and needs no account. The automatic check can be turned off, after which the network is contacted only when the GM asks. No local feature depends on the network. Offline play stays unaffected (FR-001, FR-004, FR-027, FR-030).
- **Audit Side Effects (Principle VII)**: Update activity is not combat activity and writes no encounter operation-log entries. Update diagnostics are best-effort and never fail the tracker.
- **Test Impact**: Tests cover version precedence and channel rules, the check setting and its default, manual and automatic check results, candidate and file selection on all three systems, changelog assembly across pages and out-of-order input, integrity rejection, single-attempt guarding, recovery-record handling, and data-copy restore. It also needs UI tests for the UPDATE control and its dialogs, and a release check that runs each candidate through the oldest supported updater (Principle IV, FR-034).
- **Release Workflow**: Publication must change so that a release is visible only when complete (FR-032). Release workflow changes must pass `make goreleaser-check` and the Principle VIII release compatibility check, `make release-compat-check`.
- **New Dependency**: The application module adds `golang.org/x/mod`, used only for semantic-version precedence. No update library is added (research R1, R2). Tool dependencies stay in their own `tools/<tool>` modules.
- **Layering Result**: Pass. Constitution 1.3.0 (amended 2026-11-28) adds the Principle VI exception for spec 005, names the `internal/selfupdate` outbound adapter in Principle I and the structure rules, and adds Principle VIII for the release contract.
