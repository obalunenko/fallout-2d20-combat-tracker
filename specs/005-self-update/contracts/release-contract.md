# Release Contract v1

This contract is governed by Principle VIII. Every published self-updating release enforces it at
run time, so changing it affects copies already installed. The compatibility rules are in §6.

## 1. Source

- The source is the public GitHub Releases of the repository embedded at build time as
  `main.updateRepository`. The default is `obalunenko/fallout-2d20-combat-tracker` (R3).
- The listing endpoint is `GET https://api.github.com/repos/{repo}/releases?per_page=100`. Follow
  `Link: rel="next"` for at most 10 pages.
- Requests are unauthenticated. They send `User-Agent: fallout-tracker/<version>` and
  `Accept: application/vnd.github+json`.
- Downloads start at the asset's `browser_download_url` and follow redirects only to `github.com`
  or a host under `.githubusercontent.com`. Any other host, or a non-HTTPS redirect, stops the
  download (Principle VI).

## 2. Tag and version

- A tag is a SemVer 2.0 version, with or without a leading `v`, and with no build metadata.
  Examples: `v0.7.0`, `v1.0.0-rc.1`.
- The version is the tag normalized to `v` form.
- Each official executable embeds that exact version (`main.version`) and
  `main.distribution=github-release`. Only tag builds of the release workflow set both (R3, FR-031).

## 3. Required assets

Each required asset must appear **exactly once**, with all of these properties:

- `state == "uploaded"`
- `size > 0`
- `digest` matching `^sha256:[0-9a-f]{64}$`
- a download URL of the form `https://github.com/{owner}/{repo}/releases/download/{tag}/{name}`

| Target (`GOOS/GOARCH`) | Asset name |
|---|---|
| `darwin/amd64`, `darwin/arm64` | `fallout-tracker-darwin-universal` |
| `linux/amd64` | `fallout-tracker-linux-amd64` |
| `windows/amd64` | `fallout-tracker-windows-amd64.exe` |

- Every asset is a standalone executable for its target. It is never an archive.
- Assets with **other names are ignored**. They do not invalidate the release and cannot satisfy a
  required name.
- A release that misses any required asset, or that has a duplicate or invalid one, is **not a
  candidate on any system** (FR-007, US4 scenario 2).

## 4. Eligibility, evaluated by the installed copy

A release is eligible when all of these hold:

1. It is not a draft.
2. Its tag satisfies §2.
3. Its assets satisfy §3.
4. It is strictly newer than the installed version under SemVer precedence.
5. Its channel fits: a stable install accepts only stable versions; a prerelease install accepts
   any newer version.

The candidate is the newest eligible release. The changelog lists every eligible release in the
range (installed, candidate], newest first (FR-009).

## 5. Publication

The release workflow (`.github/workflows/release.yml`) on a `v*` tag:

1. Builds the three assets on their native runners, with `FALLOUT_TRACKER_DISTRIBUTION=github-release`
   and `FALLOUT_TRACKER_UPDATE_REPOSITORY=${{ github.repository }}`.
2. Uploads all assets to a **draft** release with generated notes.
3. Fetches the draft's JSON with `GITHUB_TOKEN` by listing the releases and selecting `tag_name`
   (the tags endpoint does not return drafts). It sets `"draft": false` in that copy, so the
   check evaluates it as published. GitHub gives a draft's assets an `untagged-…` placeholder in
   place of the tag in `browser_download_url`, so the copy also rewrites
   `/releases/download/untagged-…/` to `/releases/download/<tag>/`, the URL the assets get on
   publication.
4. Runs `make release-compat-check RELEASE_JSON=… ASSETS_DIR=…` (§7). The release is not published
   if this fails.
5. Runs `gh release edit "$TAG" --draft=false`.

The release becomes visible only at step 5 (FR-032).

The workflow keeps its existing rules:

- It never edits or replaces assets of an already published release.
- A failed run leaves a draft, which the maintainer deletes by hand.

## 6. Change rules (Principle VIII)

- **Adding** a target means adding a new asset name. This is compatible: old updaters ignore the
  name (§3).
- **Renaming or removing** a required asset name, changing an asset's format (for example to an
  archive), or changing the digest rules is **incompatible**. It needs:
  - a new contract version that new updaters understand in addition to v1;
  - continued publication of the v1 assets for as long as any supported updater relies on them;
  - an updated `SELFUPDATE_OLDEST_VERSION` decision, recorded in a spec.
- If a published version can no longer update automatically, add it to
  `docs/self-update.md#manual-update` with manual steps. It stops counting as a supported update
  path.

## 7. Compatibility check CLI

```text
fallout-tracker selfupdate-verify --release <release.json> --assets <dir>
```

The subcommand works as follows:

- It returns before any UI or database is initialized.
- It treats `<release.json>` as one GitHub release object.
- It applies §2, §3, and §4.1 (not a draft) from the binary's compiled-in rules, and checks that
  every target in §3 maps to exactly one asset. It does not apply the channel and "newer" rules of
  §4, which depend on the installed copy, so a prerelease candidate is checked like a stable one.
- For each required asset, it computes the SHA-256 of `<dir>/<name>` and compares it with the
  digest.
- On success it prints one `ok` line per asset, naming the targets it serves, and exits 0. The
  two macOS targets share one line.
- Otherwise it prints each violation and exits 1.
- Exit code 2 means a usage error.

`make release-compat-check`:

1. Runs the candidate binary `VERIFY_BIN`. The default is `bin/fallout-tracker`. CI passes the
   candidate's `fallout-tracker-linux-amd64`.
2. When `SELFUPDATE_OLDEST_VERSION` is set, downloads that release's asset for the host system
   (Linux in CI) from `UPDATE_REPOSITORY`. The default is `obalunenko/fallout-2d20-combat-tracker`,
   and CI passes `${{ github.repository }}`. It verifies the download against the oldest release's
   own digest, marks it executable, and runs it too. A fork test run sets
   `SELFUPDATE_OLDEST_VERSION` to one of the fork's releases or leaves it empty.
3. Fails if either run fails.

The CI job installs the Fyne runtime libraries first, because the Linux binary links them
dynamically. It also marks the downloaded candidate binary executable (`chmod +x`), because
workflow artifacts do not keep the file mode.
