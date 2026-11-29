# Self-update

Official release builds of the tracker can find, download, verify, and install their own updates
from the project's public GitHub Releases. You decide twice: once to download an update, and once
to restart into it. If the new version does not start, the tracker puts the previous version and
your data back.

## Which copies update themselves

Only executables built by the project's release workflow from a version tag update themselves.
Copies built with `make build`, `go install`, or `go build` never check for updates, even at a
release tag. Their **UPDATE** dialog says "Updates are available only for official release
builds." To update them, see [Manual update](#manual-update).

Releases v0.1.0 to v0.5.0 contain no updater. Install the first self-updating release by hand
once; it updates itself from then on.

## What the tracker contacts

- `api.github.com`, to list the releases of the project repository. Requests carry no account, no
  token, and no identifiers apart from the `fallout-tracker/<version>` user agent.
- `github.com` and hosts under `githubusercontent.com`, to download the one file for your
  computer. A redirect to any other host stops the download.

The tracker never sends your campaigns, encounters, assistant settings, or usage data anywhere.
Every tracker feature works offline.

## Automatic checks

By default the tracker checks once at each start, in the background, after the main window
opens. To turn this off, click **UPDATE** in the header and clear **Check automatically at
startup**. The choice is stored in the tracker database, so it survives restarts and updates.
With automatic checks off the tracker contacts nothing at startup.

**Check for updates** in the same dialog runs a check at any time, whether automatic checks are on
or off.

## How an update runs

1. **Offer.** When a newer release exists, the **Update available** dialog shows your version,
   the new version, and the release notes of every release in between, newest first. The notes
   are plain text; links in them are not followed. **Later** keeps your version for this session;
   the release is offered again at the next start, or at once by **Check for updates**.
2. **Download.** **Update now** confirms that the tracker folder can be written, downloads the
   file for your computer, and checks its SHA-256 digest against the one GitHub publishes. A file
   that does not match is deleted. The tracker stays usable throughout, and the header shows the
   progress.
3. **Restart.** The **Restart to update** dialog warns that unsaved input in open dialogs will be
   lost. Saved combat state is kept. **Later** keeps the downloaded update for this session:
   click **UPDATE**, then **Restart now…** when you are ready. Quitting without restarting
   deletes the downloaded file and keeps your version.
4. **Swap.** After the normal shutdown, the old version copies the tracker database to
   `<db>.pre-update`, moves itself to `<exe>.old`, puts the new file in its place, and starts it.
   Shortcuts and assistant client configurations keep working, because the path does not change.
5. **Health check.** The new version reports healthy once its main window opens. If it does not
   within 60 seconds, the old version restores the executable and the database copy, starts
   itself again, and tells you which step failed.

After a successful update the **UPDATE** dialog shows "Updated from vA to vB".

If the update is interrupted after the swap, for example by a power loss, the next start of the
new version counts the update as successful only once its main window opens. Until then
`<exe>.old` stays for a manual restore. A second copy of the tracker, opened while the first
downloads an update, waits for its restart, or restarts into it, leaves that update alone. For
the same reason a start less than 3 minutes after the restart reports nothing about it. If the
database is a symbolic link, the update copies and restores the file it points to, so the link
keeps working.

## Files on disk

| File | Where | What it is |
|---|---|---|
| `<exe>.download` | next to the executable | A download in progress. Deleted on any failure. |
| `<exe>.new` | next to the executable | A verified update waiting for the restart. Deleted when you quit without restarting. |
| `<exe>.old` | next to the executable | The previous version during an update. The new version deletes it once it is healthy, or a later start does. |
| `<exe>.stale-*` | next to the executable | A file the update had to move aside while a process still ran from it. A later start deletes it. |
| `<db>.pre-update` | next to the database | Your data as it was before the most recent update. It is replaced only by the next update's complete copy, and never deleted otherwise. |
| `update-state.json` | the `fallout-tracker` folder in your configuration folder | The recovery record of the update in progress. It holds versions and file paths only. |
| `update.lock` | the `fallout-tracker` folder in your configuration folder | An empty file. A running tracker locks it, so that a second copy leaves its download and waiting update alone. |

`<exe>` is the tracker executable, for example `/Applications/fallout-tracker` or
`C:\Tools\fallout-tracker.exe`. `<db>` is the tracker database, `tracker.db` in the configuration
folder unless `FALLOUT_TRACKER_DB_PATH` points elsewhere. The configuration folder is
`~/Library/Application Support` on macOS, `~/.config` on Linux, and `%AppData%` on Windows.

## When updating fails

A failure never stops the tracker from starting and never disables a feature. The header shows
`UPDATE: FAILED`, and the **UPDATE** dialog names the step and what to do next:

| Step | Usual cause | What to do |
|---|---|---|
| check | offline, GitHub unavailable, or its rate limit reached | Try again later. |
| prepare | the tracker folder cannot be written, or the database is not a plain file | Use a [manual update](#manual-update), or move the tracker to a folder you can write. |
| download | the connection broke | Try again later. |
| verify | the file did not match its published digest | Try again later, or use a [manual update](#manual-update). |
| apply | the files could not be swapped; nothing changed | Try again later. |
| start | the new version did not start; the previous version and data were restored | Try again later, or use a [manual update](#manual-update). |
| recovery | the automatic restore did not finish | Follow [Manual restore](#manual-restore). |

## Manual update

Use this for releases v0.1.0 to v0.5.0, for copies that are not official release builds, and
whenever the tracker cannot update itself.

1. Quit the tracker.
2. Download the file for your computer from the project's
   [releases page](https://github.com/obalunenko/fallout-2d20-combat-tracker/releases):
   `fallout-tracker-darwin-universal` (macOS), `fallout-tracker-linux-amd64` (Linux), or
   `fallout-tracker-windows-amd64.exe` (Windows).
3. Replace your executable with it under the same name, so shortcuts and assistant
   configurations keep working. On macOS and Linux make it executable:
   `chmod +x fallout-tracker`.
4. Start the tracker. It upgrades your data on first start.

## Manual restore

Use this when the tracker reports a `recovery` failure. The previous version and your pre-update
data are still on disk.

1. Quit the tracker, if it runs.
2. In the executable's folder, delete or rename `<exe>`, then rename `<exe>.old` to `<exe>`.
3. Next to the database, delete `<db>-journal`, `<db>-wal`, and `<db>-shm` if they exist.
   SQLite would otherwise replay them onto the restored data.
4. Copy `<db>.pre-update` over `<db>`. If `<db>.pre-update-wal`, `<db>.pre-update-shm`, or
   `<db>.pre-update-journal` exist, copy each of them to the matching `<db>-…` name too.
5. Start the tracker.

## For maintainers

A `v*` tag runs `.github/workflows/release.yml`:

1. The build job builds the three files. Tag builds embed `main.distribution=github-release` and
   `main.updateRepository` (the repository that ran the workflow), which make them official.
2. The publish job uploads them to a **draft** release, which installed copies cannot see.
3. It runs `make release-compat-check` on the draft: the candidate's own `selfupdate-verify`, and
   the oldest supported updater's binary when `SELFUPDATE_OLDEST_VERSION` is set.
4. Only when the check passes does it publish the release. A failed run leaves a draft to delete
   by hand.

The asset names, the digest rule, and the update apply protocol are a contract with every
installed copy (constitution Principle VIII; `specs/005-self-update/contracts/`). After the first
self-updating release is published, set `SELFUPDATE_OLDEST_VERSION` in the `Makefile` to its tag.
Raise it only when a spec drops support for an older updater, and list the dropped versions under
[Manual update](#manual-update).

To test updates end to end, fork the repository and push tags there: a fork's tag builds update
from the fork (`specs/005-self-update/quickstart.md` §3).
