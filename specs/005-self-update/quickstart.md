# Quickstart: Validating Application Self-Update

This guide covers the runnable checks that show the feature works. Behavior details live in
`contracts/` and `data-model.md`. This file lists only how to exercise them.

## 1. Automated gates

Run these from the repository root:

```bash
make sqlc-generate && make db-doc-generate   # migration 00045, then regenerate
git diff --exit-code internal/store/sqlite/dbgen docs/db   # generated output committed
go test ./...
go test -race ./internal/app/... ./internal/selfupdate/...
go vet ./...
make lint
make build
make goreleaser-check
```

Expected coverage (Principle IV):

- `internal/app`:
  - policy table tests for precedence, channel, inventory, platform mapping, and changelog
    (SC-004, SC-007, SC-008, SC-014);
  - `UpdateService` state-machine tests with fake ports for single attempt, stale decisions,
    Defer suppression, manual re-offer, setting default, and sanitized failures (SC-003, SC-005,
    SC-016).
- `internal/selfupdate`:
  - `httptest` release source with pagination, rate limit, malformed JSON, and drafts;
  - stager tests for digest match and mismatch, short and long bodies, non-HTTPS and non-GitHub
    redirects, and an injected probe failure;
  - apply and rollback tests that build three tiny fixture executables in `TestMain`: one that
    marks healthy, one that exits immediately, and one that keeps running from `<exe>` during the
    swap. They cover a health mark that arrives just before the timeout (SC-010, SC-011), a
    leftover journal file that the rollback deletes, a leftover `<exe>.old` that a running process
    holds, injected rename and rollback failures, and a failed `applied` write that ends without
    rollback;
  - a golden test for the frozen apply-protocol v1 identifiers;
  - recovery-record round trip, retries on transient read and write errors, and
    interrupted-protocol cases, including a trial launch that leaves its own record alone, an
    interrupted rollback, and a version installed by hand;
  - the same package tests on `windows-latest` in CI.
- `internal/store/sqlite`: migration 00045 up and down, the missing-row default, and upsert.
- `internal/ui/fyneui`: header labels per state, dialog contents and actions, Escape as the safe
  choice, and no tracker refresh on update events.
- `cmd/fallout-tracker`: distribution and version resolution, and `selfupdate-verify` exit codes.

## 2. Release contract check (local)

```bash
make build
gh api repos/obalunenko/fallout-2d20-combat-tracker/releases/tags/v0.5.0 > /tmp/rel.json
mkdir -p /tmp/assets && gh release download v0.5.0 -D /tmp/assets
make release-compat-check RELEASE_JSON=/tmp/rel.json ASSETS_DIR=/tmp/assets
```

The expected result is exit 0 and three `ok` target lines: v0.5.0 already satisfies contract v1.
Then corrupt one file, for example `printf x >> /tmp/assets/fallout-tracker-linux-amd64`, and
re-run. Expected: the verifier exits 1 with the digest mismatch named, and `make` reports
`Error 1` and exits 2.

## 3. End-to-end update (per supported system)

Use a **test fork** of the repository. Its release workflow embeds the fork as the update source
(R3), so the production repository is not touched.

1. In the fork, tag `v0.90.0`, wait for the workflow, and confirm that the release appears only
   after all three files are uploaded (US4 scenario 1). That visibility check needs the draft
   publish flow from US4; before US4, tag and wait for the release, and skip only the check.
2. Install `v0.90.0` from the fork's release into a writable folder. Start it, create a campaign
   with an encounter, and connect Claude Desktop through `mcp-bridge` using the installed path.
3. Tag `v0.91.0` in the fork and wait for it to be published.
4. Start `v0.90.0`. Expected: the main window is usable at once, then the offer dialog shows
   `Installed: v0.90.0`, `Available: v0.91.0`, and the changelog (US1, SC-001).
5. Click `Update now`. Expected: the header shows the download percentage while the encounter
   screens keep working. The restart dialog then shows the unsaved-input warning (US2 scenarios 1,
   3, 4).
6. Click `Restart now`. Expected: the tracker closes and reopens as `v0.91.0` from the same path,
   with the campaign and encounter intact. `<db>.pre-update` exists, and Claude Desktop still
   connects (SC-010, SC-012, SC-013). `<exe>.old` is gone within a few seconds on macOS and
   Linux. On Windows it stays while Claude Desktop still runs the old bridge from it (R16). Time
   from Accept to the new window is under 2 minutes at 10 Mbit/s (SC-009).
7. Open Updates. Expected: "Updated from v0.90.0 to v0.91.0". `Check for updates` reports
   up to date (US2 scenario 6).
8. Windows only, without restarting Claude Desktop: tag `v0.92.0` and update to it. Expected: the
   update completes, the locked `<exe>.old` becomes `<exe>.stale-…-old`, and that file is gone on
   the first launch after Claude Desktop restarts.

Run steps 2–7 on macOS (Apple Silicon and Intel if available), Linux x64, and Windows x64, and
step 8 on Windows.

## 4. Failure drills

| Drill | How | Expected |
|---|---|---|
| Offline start | Disable the network, start the tracker. | No dialog. The header shows `UPDATE: FAILED` and the tracker works (SC-006). |
| Automatic checks off | Untick the box, restart 10 times while watching traffic (for example with Little Snitch or `tcpdump`). | Zero requests to `api.github.com` (SC-003). |
| Manual check | With automatic checks off, click `Check for updates`. | Exactly one result within 15 s (SC-005). |
| Incomplete release | In the fork, publish a release by hand with one file missing. | Not offered on any system (US4 scenario 2). |
| Read-only folder | Put the binary in a folder without write permission, then Accept. | "Not writable" message. The tracker keeps running (FR-026). |
| Bad new version | In the fork, publish a release whose binary exits at once (for example `os.Exit(1)` in `main`). | Previous version restored and started, data restored, failure notice `start` (SC-011). |
| Quit during download | Accept, then quit mid-download. | On the next start, no `<exe>.download` or `<exe>.new` is left, and the installed version is unchanged. |

## 5. Release verification evidence (SC-015)

For every release from the first self-updating version onward, record in the PR or release notes:

- the `make release-compat-check` output from CI;
- one real update journey from `SELFUPDATE_OLDEST_VERSION` to the candidate, including the
  restart (§3, on at least the maintainer's system).
