# Fallout 2d20 Combat Tracker

Desktop combat tracker for Fallout 2d20 built entirely with Go.

## Stack

- Go
- Fyne (native desktop UI)
- SQLite (`modernc.org/sqlite`)
- Goose migrations (`github.com/pressly/goose/v3`)
- sqlc generated data-access layer
- Modular architecture (`domain` -> `app` -> `store` -> `ui`)

## Current MVP (Iteration 1)

- Encounter creation from scratch in UI
- Initiative ordering (high to low)
- Round + active turn tracking
- Next turn progression
- Party AP / GM Threat controls (`+1` / `-1`)
- Persistent local storage in SQLite
- Pip-Boy themed interface with `STAT / CAMP / DATA` tabs

## Create Encounter

Use `NEW ENCOUNTER` in the app header, then:

- enter encounter name
- add combatant rows with `+ Add Combatant`
- fill each row with `Name`, `Side` (`party` or `npc`), `Level`, `XP` (for `npc`), `Initiative`, `HP`, global `Defense`, per-body `DR Phys`, `DR Energy`, `DR Rad`, and `DR Poison`
- for creatures you can enable `torso-only` to use simplified body setup (torso stats only)
- in DR fields you can enter a number or `IMM` for immunity

## Encounter Difficulty

Encounter list and editor summaries estimate difficulty from the current party and monster roster. A valid party with no monsters still calculates with total monster XP of `0`; if no party member is selected or draft numeric inputs are invalid, difficulty is shown as `Unknown`.

The calculator uses average selected-player level rounded up, total monster XP, and encounter level:

```text
average PC level = ceil(sum(selected player levels) / player count)
total monster XP = sum(monster XP * quantity)
XP baseline = total monster XP / player count
encounter level = max(1, floor((XP baseline - 10) / 10))
difference = encounter level - average PC level
```

Labels use these difference bands:

- `< -2`: `Trivial`
- `-2` or `-1`: `Simple`
- `0` or `1`: `Average`
- `2` through `5`: `Hard`
- `> 5`: `Deadly`

## Assistant (MCP)

The tracker can connect to an AI assistant (Claude Code, Claude Desktop, or any Model Context Protocol client) to manage campaigns and encounters and run live combat. Open **ASSISTANT** in the header to turn it on. See [docs/assistant.md](docs/assistant.md) for setup.

- Off by default; listens on `127.0.0.1` only and refuses web pages.
- Every request needs the tracker's access secret, which you can regenerate.
- Destructive actions ask you to confirm, in the assistant's chat or in the tracker window.
- Assistant changes are marked `[AI]` in the DATA view and listed in the ASSISTANT activity log.

## Storage

- DB path: `~/.config/fallout-tracker/tracker.db` by default
- Override DB path: `FALLOUT_TRACKER_DB_PATH=/path/to/tracker.db`
- Migrations: `internal/store/sqlite/migrations`
- Migrations are applied automatically on startup via Goose
- sqlc schema/queries:
  - `internal/store/sqlite/sqlc/schema.sql`
  - `internal/store/sqlite/sqlc/query.sql`
- generated sqlc code: `internal/store/sqlite/dbgen`
- Each tool lives in its own isolated Go module (`tools/<tool>/go.mod` with a `tool` directive), installed into `tools/bin` by `make <tool>-install`:
  - `tools/goose/go.mod`
  - `tools/sqlc/go.mod`
  - `tools/tbls/go.mod`
  - `tools/golangci-lint/go.mod`
  - `tools/goreleaser/go.mod`
- DB docs: `docs/db`

Examples:

```bash
make goose-status DB=~/.config/fallout-tracker/tracker.db
make goose-create NAME=add_new_field
make sqlc-generate
make db-doc-generate
make tools-list
make tools-verify
```

### DB Normalization Status

- Combat stats are normalized into `stat_profiles`.
- `combatants`, `player_characters`, and `monster_templates` reference a stat profile.
- Resistance rows are shared through `stat_profile_resistance_by_location`;
  global resistance uses the `body_locations.code = 'global'` dictionary row.
- Remaining deliberate snapshots are documented in `docs/db-normalization.md`.
- Legacy wide stat/resistance columns were removed by migrations.
- `internal/store/sqlite/sqlc/schema.sql` is generated from a clean database with all migrations applied.
- DB documentation is generated from the same clean migrated state via `tbls`.

## Self-update

Official release builds check the project's GitHub Releases once at startup and offer newer versions with their release notes. You approve the download and, separately, the restart. The downloaded file is checked against GitHub's SHA-256 digest, and if the new version does not start, the tracker restores the previous version and its data. Open **UPDATE** in the header to check now or to turn the automatic check off. See [docs/self-update.md](docs/self-update.md).

- Only builds made by the release workflow update themselves; local builds never contact GitHub.
- No account, token, or telemetry; offline play is unaffected.
- Releases v0.1.0–v0.5.0 have no updater: install the first self-updating release by hand.

## Run

```bash
make run
```

## Build (local)

```bash
make build
```

GoReleaser build for current platform only:

```bash
make goreleaser-local
```

This creates:

- `./bin/fallout-tracker-<goos>-<goarch>[.exe]`

Validate release config:

```bash
make goreleaser-check
```

## Release (tag)

Tag push `v*` triggers GitHub Actions workflow:

- file: `.github/workflows/release.yml`
- targets: `linux/amd64`, `windows/amd64`, `darwin/universal`
- behavior:
  - build Linux and Windows binaries with GoReleaser
  - build macOS universal binary with GoReleaser `universal_binaries` from `.goreleaser.darwin.yaml`
  - tag builds embed `main.distribution=github-release` and the repository, which makes them official self-updating builds
  - upload them as workflow artifacts
  - attach binaries to a **draft** GitHub Release for that tag
  - run `make release-compat-check` on the draft: the candidate's own `selfupdate-verify`, plus the oldest supported updater (`SELFUPDATE_OLDEST_VERSION`) when set
  - publish the release only when the check passes; a failed run leaves a draft to delete by hand

The asset names and digests are a contract with installed copies (constitution Principle VIII). To check a release locally:

```bash
make build
make release-compat-check RELEASE_JSON=release.json ASSETS_DIR=assets
```

Example:

```bash
git tag v0.1.0
git push origin v0.1.0
```

## Specs and Claude Code

Features are specified with [GitHub Spec Kit](https://github.com/github/spec-kit) under `specs/`. Project instructions for Claude Code live in `CLAUDE.md`; Spec Kit generates its skills into `.claude/skills` through the `claude` integration, next to the project skills `go-code-quality-review` and `code-simplification-review`. Invoke Spec Kit skills as `/speckit-<name>`, for example `/speckit-plan`.

Spec Kit needs Python 3.11+, [uv](https://docs.astral.sh/uv/getting-started/installation/), and [jq](https://jqlang.org/download/):

```bash
make speckit-install
make speckit-update-check
```

`make speckit-install` installs the pinned Specify CLI into `tools/bin` (a global `specify` is left untouched), installs the extensions, and regenerates the skills. Use `tools/bin/specify` for manual Spec Kit commands.

To upgrade Spec Kit or an extension, change its pin in the `Makefile` and run `make speckit-install`. When `.specify/` and `.claude/skills/` were generated by another release, the install upgrades them and keeps local edits; customized files that the new release renders differently are listed with a link to the upstream comparison, so their upstream changes can be ported by hand.

## Verify

```bash
go test ./...
```
