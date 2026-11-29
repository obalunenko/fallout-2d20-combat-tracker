# Update Apply Protocol v1

The **old** version runs this protocol as the parent and the **new** version runs it as the child.
That makes it a cross-version contract (Principle VIII): every later version must honor the v1
child side, because the release it replaces may still run the v1 parent side.

## 1. Preconditions

- **GM decisions**:
  - Accept is done. The stager has verified `<exe>.new` (`contracts/release-contract.md` §3,
    data-model §1.3).
  - Restart is approved. `UpdateService.Shutdown()` returns the staged update.
- **Ordered shutdown is complete** (FR-020): Fyne has stopped, the assistant connection is stopped,
  and `db.Close()` has returned.
- **Data location**: the tracker data path is a plain file. Accept already checked this.

## 2. Parent steps (`selfupdate.ApplyAndRelaunch`)

| # | Step | Failure handling |
|---|---|---|
| 1 | Copy `<db>` (+ siblings) to `<db>.pre-update.tmp`, `fsync`, rename to `<db>.pre-update`. Then delete any `<db>.pre-update-journal`, `-wal`, or `-shm` left from an earlier copy that the new set lacks. | `apply` failure. Nothing has been swapped. Remove the tmp files and `<exe>.new`, write record `failed{apply, retry-later}`, start `<exe>`, exit. |
| 2 | Write record `applying` (data-model §1.4). | Same as step 1. |
| 3 | If a leftover `<exe>.old` exists, delete it. When it cannot be deleted, because on Windows a process such as the assistant bridge still runs from it, rename it to `<exe>.stale-<attemptId>-old`. Then rename `<exe>` to `<exe>.old`. | Same as step 1. |
| 4 | Rename `<exe>.new` to `<exe>`. | Rename `<exe>.old` back to `<exe>`, write `failed{apply}`, start `<exe>`, exit. |
| 5 | Start `<exe>` with the arguments of the original launch, the original working directory, the inherited environment, and the trial variables (§3). Detach the child from the parent's stdio. | Roll back (§4) with `start`. |
| 6 | Poll the record every 200 ms for at most 60 s. Watch for the child exiting. | On a child exit or the timeout, read the record once more. `healthy` with the matching attempt ID goes to step 7. Anything else triggers rollback (§4) with `start`. |
| 7 | When the record says `healthy` with a matching attempt ID, write `applied` and exit 0. | If the write still fails after the retries (§3), log it and exit 0 without rollback: the new version is healthy. It finds no `applied` and leaves the record for the next launch (§5). |

The parent never touches the user's tracker data except in step 1 and §4 step 4. It never
touches the assistant settings, the activity log, or any other file.

## 3. Child side (trial protocol v1)

| Variable | Value |
|---|---|
| `FALLOUT_TRACKER_UPDATE_TRIAL` | The attempt ID (hex). |
| `FALLOUT_TRACKER_UPDATE_STATE` | The absolute path of `update-state.json`. |

The child does the following:

- It starts normally: resolves the database path, opens it, and migrates.
- Its startup journal read skips the record whose `attemptId` equals
  `FALLOUT_TRACKER_UPDATE_TRIAL`. That record belongs to the attempt in progress, so the §5 rules
  do not apply to it: the child must not delete `<exe>.old` or clear the record before the parent
  has written `applied`.
- It removes both variables from its own environment before it starts any subprocess. The
  assistant bridge never sees them.
- When Fyne's `Lifecycle().SetOnStarted` fires, it rewrites the record to `healthy` atomically,
  but only if the record's `attemptId` equals `FALLOUT_TRACKER_UPDATE_TRIAL`, its `toVersion`
  equals the running version, and its `state` is `applying`.
- After it reports healthy, it waits up to 10 s for the record to read `applied`. Until then the
  parent may still need `<exe>.old` for a rollback, so the child changes nothing.
- When the record reads `applied`, the parent has stopped writing, and the child finishes the
  attempt:
  1. It deletes `<exe>.old`. On Windows the parent's image can still be locked, so it retries
     once after 5 s.
  2. If `<exe>.old` is gone, it clears the record. Otherwise it sets `consumed: true` and keeps
     the record, so the next launch retries the cleanup without showing the notice again (§5).
  3. It reports "Updated from A to B" in the running session.
- If `applied` does not appear within 10 s, the child leaves the record and `<exe>.old` alone.
  The next normal launch handles them (§5) and shows the notice then.

**One writer at a time.** The parent writes `applying`, `applied`, `rolling-back`, and `failed`.
Once the child has started, the parent writes `rolling-back` or `failed` only after the child has
exited or been killed. The child writes `healthy` once, and after `applied` it is the only writer
left.

**Transient file errors.** Each side reads the record while the other may replace it. On Windows
a replace or an open fails while the other process has the file open. Every read and write of the
record is therefore retried every 50 ms for up to 1 s before the error counts, on every system.
While polling, the parent treats a read that still fails as "not yet" and polls again. Only a
failure of the final re-read (§2 step 6) leads to a rollback.

**Desktop launches only.** Only a launch that opens the desktop window reads or writes the
record. The `mcp-bridge` and `selfupdate-verify` subcommands never touch it. Claude Desktop can
start the bridge from the new `<exe>` while an attempt is still in progress, and a bridge that
applied §5 would delete `<exe>.old` and clear the record under the parent.

## 4. Rollback (parent)

1. If the child is still running, kill it and wait up to 5 s.
2. Write record `rolling-back`. From here on, a launch after an interruption reports `recovery`
   (§5). If the write still fails after the retries (§3), continue: restoring the files matters
   more than the record.
3. Rename `<exe>`, the new file, to `<exe>.stale-<attemptId>-new`, then rename `<exe>.old` to
   `<exe>`. A rename works on every system even while a process runs from the file, for example a
   bridge that the assistant client restarted from the new file; a delete would fail on Windows.
4. Delete every `<db>-journal`, `<db>-wal`, and `<db>-shm` that has no counterpart in the copy
   set. The new version may have left one, for example when it was killed during a migration,
   and SQLite would replay it onto the restored data. Then copy `<db>.pre-update` (+ siblings)
   back over `<db>` through tmp files and renames.
5. Write record `failed{start, retry-later}`.
6. Start `<exe>` normally, without trial variables, and exit.

If step 3 or 4 fails:

- Write `failed{recovery, manual-restore}`.
- Leave `<exe>`, `<exe>.old`, `<db>`, and `<db>.pre-update` in place: the manual restore needs
  them. The startup cleanup of a later launch still removes `<exe>.stale-*`, `<exe>.download`,
  and `<exe>.new`. Do not start anything.
- Exit non-zero.

`docs/self-update.md#manual-restore` explains how to rename `<exe>.old`, delete the `-journal`,
`-wal`, and `-shm` files next to `<db>`, and copy `<db>.pre-update` back by hand.

## 5. Interrupted protocol (power loss, killed parent)

On the next launch, the running version reads the record (data-model §1.4). A trial launch
skips the record of its own attempt, and the subcommands never read it (§3).

A record in any state other than `failed` whose `updatedAt` is less than 3 minutes old may belong
to an attempt in progress: the parent waits up to 60 s for the health mark and then rolls back. A
second start by the GM during an update must not finish, report, or clean up that attempt, so
every other launch leaves such a record alone and shows nothing. A record stamped more than
3 minutes in the future, after a clock change, does not count as in progress.

The startup cleanup protects a download and an update waiting for its restart the same way,
before any record exists. It removes `<exe>.stale-*` on every launch, but `<exe>.download` and
`<exe>.new` only while the launch holds the update lock. A copy takes the lock at its startup
cleanup or its first download and keeps it until it exits, so a second copy started meanwhile
leaves both files alone at startup. Two copies that both download an update at the same time are
not protected from each other.

Every other desktop launch applies these rules:

| Record state | Running version | Action |
|---|---|---|
| `applying` | equals `toVersion` | The new version never reported healthy. Change nothing at startup. Once this launch's main window has started, treat it as `healthy` (next rows), because only then does the update count as successful (FR-023). |
| `applying` | equals `fromVersion` | The rollback never began, so the tracker data is untouched. Report `failed{apply, retry-later}`. Remove a leftover `<exe>.new` or `<exe>.old` only if `<exe>` is intact, then clear the record. |
| `healthy` / `applied` | equals `toVersion` | Delete `<exe>.old`, then clear the record. If `<exe>.old` remains, set `consumed` and keep the record for the next launch. Show "Updated from A to B" only for a record that was not consumed. |
| `applying` / `healthy` / `applied` | any combination not covered above | The GM installed or restored another version by hand. Remove a leftover `<exe>.new` or `<exe>.old` only if the record's `executable` exists, then clear the record. Show nothing, and leave `<db>.pre-update`. |
| `rolling-back` | any | The parent died during the rollback, so the executable or the data may be only partly restored. Report `failed{recovery, manual-restore}` once, leave `<exe>`, `<exe>.old`, `<db>`, and `<db>.pre-update` in place for the manual restore, and mark the record consumed. The startup cleanup of `.stale-*`, `.download`, and `.new` runs as usual. |
| `failed` | any | Show the failure notice once (FR-024, FR-028), then mark it consumed. |

## 6. Failure table

| Failure | Executable | Tracker data | GM sees |
|---|---|---|---|
| check / download / verify / prepare | unchanged | untouched | Status `failed{step}` and a next step. The tracker keeps running. |
| parent step 1–3 | unchanged | untouched (copy may be partial; tmp files removed) | On restart: failure notice `apply`, retry later. |
| parent step 4 | restored | untouched | Failure notice `apply`. |
| child exit or timeout | restored | restored from copy | Failure notice `start`. |
| rollback failure | as left (see notice) | as left | Failure notice `recovery`, with the manual restore steps. |
| parent dies during rollback | possibly partly restored | possibly partly restored | On restart: failure notice `recovery`, with the manual restore steps. |
| `<exe>.old` cleanup fails | new version active | upgraded | Nothing. Retried on later launches. |
| `<exe>.stale-*` cleanup fails | unchanged by the cleanup | untouched | Nothing. Retried on later launches. |

## 7. Frozen identifiers

These identifiers are part of protocol v1 and never change. A golden test in
`internal/selfupdate/protocol_test.go` pins them (Principle VIII):

- the variables `FALLOUT_TRACKER_UPDATE_TRIAL` and `FALLOUT_TRACKER_UPDATE_STATE`;
- the record location `os.UserConfigDir()/fallout-tracker/update-state.json`;
- the update lock `os.UserConfigDir()/fallout-tracker/update.lock`, an exclusive non-blocking
  `flock` on Unix and a handle that shares nothing on Windows (§5);
- the sibling prefix `<exe>.stale-`: no record points to these files, so the startup cleanup of
  every later version removes them;
- the schema-1 JSON field names of data-model §1.4;
- the values of `state` (`applying`, `healthy`, `applied`, `rolling-back`, `failed`),
  `failedStep` (`apply`, `start`, `recovery`), and `nextStep` (`retry-later`, `manual-download`,
  `manual-restore`).

A later version may add optional fields. It must keep reading and writing schema 1 for as long as
any supported updater can be the parent.
