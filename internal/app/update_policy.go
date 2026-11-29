package app

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/mod/semver"
)

// OfficialDistribution is the distribution marker that the tag release
// workflow embeds. Only builds that carry it update themselves (R3, FR-012).
const OfficialDistribution = "github-release"

// UpdateChannel is the set of releases an install may move to (FR-006).
type UpdateChannel string

const (
	// UpdateChannelStable accepts only versions without a prerelease suffix.
	UpdateChannelStable UpdateChannel = "stable"
	// UpdateChannelPrerelease accepts any newer version.
	UpdateChannelPrerelease UpdateChannel = "prerelease"
)

// ReleaseTarget is one platform of release contract v1 and the asset name
// that serves it.
type ReleaseTarget struct {
	OS, Arch, Asset string
}

// releaseTargets is the platform map of release contract v1 §3. It is frozen
// for every published self-updating release (Principle VIII).
var releaseTargets = []ReleaseTarget{
	{OS: "darwin", Arch: "amd64", Asset: "fallout-tracker-darwin-universal"},
	{OS: "darwin", Arch: "arm64", Asset: "fallout-tracker-darwin-universal"},
	{OS: "linux", Arch: "amd64", Asset: "fallout-tracker-linux-amd64"},
	{OS: "windows", Arch: "amd64", Asset: "fallout-tracker-windows-amd64.exe"},
}

// ReleaseTargets returns the platforms of release contract v1 §3.
func ReleaseTargets() []ReleaseTarget {
	return slices.Clone(releaseTargets)
}

// NormalizeVersion returns tag in canonical "vX.Y.Z[-pre]" form. It reports
// false for a tag that is not a complete SemVer 2.0 version or that carries
// build metadata (contract §2).
func NormalizeVersion(tag string) (string, bool) {
	v := tag
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !isCanonicalVersion(v) {
		return "", false
	}
	return v, true
}

// isCanonicalVersion reports whether v is a complete "vX.Y.Z[-pre]" version
// without build metadata.
func isCanonicalVersion(v string) bool {
	return semver.IsValid(v) && semver.Canonical(v) == v
}

// NewInstalledBuild describes the running executable. version is the
// embedded version, distribution the embedded distribution marker, and goos
// and goarch the running platform. A version that is not valid SemVer is
// stored as "".
func NewInstalledBuild(version, distribution, goos, goarch string) InstalledBuild {
	v, ok := NormalizeVersion(version)
	return InstalledBuild{
		Version:  v,
		Official: ok && distribution == OfficialDistribution,
		OS:       goos,
		Arch:     goarch,
	}
}

// Channel returns the release channel of the installed version.
func (b InstalledBuild) Channel() UpdateChannel {
	if semver.Prerelease(b.Version) != "" {
		return UpdateChannelPrerelease
	}
	return UpdateChannelStable
}

// AssetName returns the contract v1 asset name for the running platform, or
// "" when the platform has no update path.
func (b InstalledBuild) AssetName() string {
	return assetNameFor(b.OS, b.Arch)
}

func assetNameFor(goos, goarch string) string {
	for _, t := range releaseTargets {
		if t.OS == goos && t.Arch == goarch {
			return t.Asset
		}
	}
	return ""
}

// Release contract v1 asset rules (contract §3). They are frozen for every
// published self-updating release (Principle VIII).
const uploadedAssetState = "uploaded"

var assetDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Changelog bounds (R14). Notes past a bound end with changelogCutMarker.
const (
	changelogEntryLimit = 8 << 10
	changelogTotalLimit = 64 << 10
	changelogCutMarker  = "…"
)

// IsNewer reports whether version is strictly newer than installed under
// SemVer precedence (FR-005, FR-006). Both must be in canonical form (see
// NormalizeVersion); otherwise IsNewer reports false, so a development build
// never sees a newer release.
func IsNewer(version, installed string) bool {
	return isCanonicalVersion(version) && isCanonicalVersion(installed) && semver.Compare(version, installed) > 0
}

// ChannelAllows reports whether an install on channel may move to version
// (FR-006). Only a prerelease install accepts a version with a prerelease
// suffix.
func ChannelAllows(channel UpdateChannel, version string) bool {
	return channel == UpdateChannelPrerelease || semver.Prerelease(version) == ""
}

// ValidateInventory checks the assets of r against release contract v1 §3:
// each required asset exactly once, uploaded, not empty, with a SHA-256
// digest and a release download URL on github.com. It returns nil for a
// complete inventory and otherwise every violation, one per line. Assets with
// other names are ignored.
func ValidateInventory(r Release) error {
	var errs []error
	for _, name := range requiredAssetNames() {
		matches := assetsNamed(r.Assets, name)
		switch len(matches) {
		case 0:
			errs = append(errs, fmt.Errorf("asset %s: missing", name))
		case 1:
			errs = append(errs, assetViolations(r.Tag, matches[0])...)
		default:
			errs = append(errs, fmt.Errorf("asset %s: listed %d times", name, len(matches)))
		}
	}
	return errors.Join(errs...)
}

func assetViolations(tag string, a ReleaseAsset) []error {
	var errs []error
	if a.State != uploadedAssetState {
		errs = append(errs, fmt.Errorf("asset %s: state %q, want %q", a.Name, a.State, uploadedAssetState))
	}
	if a.Size <= 0 {
		errs = append(errs, fmt.Errorf("asset %s: size %d, want more than 0", a.Name, a.Size))
	}
	if !assetDigestPattern.MatchString(a.Digest) {
		errs = append(errs, fmt.Errorf("asset %s: digest is not sha256:<64 lowercase hex>", a.Name))
	}
	if !isReleaseDownloadURL(a.URL, tag, a.Name) {
		errs = append(errs, fmt.Errorf("asset %s: download URL is not https://github.com/{owner}/{repo}/releases/download/%s/%s", a.Name, tag, a.Name))
	}
	return errs
}

// isReleaseDownloadURL reports whether raw is
// https://github.com/{owner}/{repo}/releases/download/{tag}/{name}.
func isReleaseDownloadURL(raw, tag, name string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	return len(parts) == 6 && parts[0] != "" && parts[1] != "" &&
		parts[2] == "releases" && parts[3] == "download" && parts[4] == tag && parts[5] == name
}

// requiredAssetNames returns the distinct asset names of releaseTargets.
func requiredAssetNames() []string {
	var names []string
	for _, t := range releaseTargets {
		if !slices.Contains(names, t.Asset) {
			names = append(names, t.Asset)
		}
	}
	return names
}

func assetsNamed(assets []ReleaseAsset, name string) []ReleaseAsset {
	var matches []ReleaseAsset
	for _, a := range assets {
		if a.Name == name {
			matches = append(matches, a)
		}
	}
	return matches
}

// AssetFor returns the asset of r for the platform goos/goarch: the single
// asset with the platform's contract v1 name. It reports false for a platform
// without an update path, and for a missing or ambiguous file.
func AssetFor(r Release, goos, goarch string) (ReleaseAsset, bool) {
	name := assetNameFor(goos, goarch)
	if name == "" {
		return ReleaseAsset{}, false
	}
	matches := assetsNamed(r.Assets, name)
	if len(matches) != 1 {
		return ReleaseAsset{}, false
	}
	return matches[0], true
}

// SelectCandidate returns the newest release that build may move to
// (contract §4), with the changelog of every such release. skipped describes
// each release that is newer and fits the channel but breaks release
// contract v1; it is never offered (FR-007).
func SelectCandidate(build InstalledBuild, releases []Release) (candidate UpdateCandidate, ok bool, skipped []error) {
	eligible, skipped := eligibleReleases(build, releases)
	if len(eligible) == 0 {
		return UpdateCandidate{}, false, skipped
	}
	newest := eligible[0]
	return UpdateCandidate{Version: newest.version, Asset: newest.asset, Changelog: changelog(eligible)}, true, skipped
}

// eligibleRelease is a release that an install may move to.
type eligibleRelease struct {
	version string
	asset   ReleaseAsset
	notes   string
}

// eligibleReleases returns the releases that build may move to, newest first
// and one per version; the first eligible release of a version wins. skipped
// describes each newer release on build's channel that breaks release
// contract v1.
func eligibleReleases(build InstalledBuild, releases []Release) (eligible []eligibleRelease, skipped []error) {
	channel := build.Channel()
	seen := make(map[string]bool)
	for _, r := range releases {
		if r.Draft {
			continue
		}
		v, ok := NormalizeVersion(r.Tag)
		if !ok || seen[v] || !IsNewer(v, build.Version) || !ChannelAllows(channel, v) {
			continue
		}
		if err := ValidateInventory(r); err != nil {
			skipped = append(skipped, fmt.Errorf("release %s: %w", v, err))
			continue
		}
		asset, ok := AssetFor(r, build.OS, build.Arch)
		if !ok {
			skipped = append(skipped, fmt.Errorf("release %s: no single asset for %s/%s", v, build.OS, build.Arch))
			continue
		}
		seen[v] = true
		eligible = append(eligible, eligibleRelease{version: v, asset: asset, notes: r.Notes})
	}
	slices.SortFunc(eligible, func(a, b eligibleRelease) int { return semver.Compare(b.version, a.version) })
	return eligible, skipped
}

// changelog bounds the notes of eligible. Once the total limit is used up,
// later entries keep only the cut marker, so that every version keeps its
// heading.
func changelog(eligible []eligibleRelease) []ChangelogEntry {
	entries := make([]ChangelogEntry, 0, len(eligible))
	budget := changelogTotalLimit
	for _, e := range eligible {
		notes := boundNotes(e.notes, min(changelogEntryLimit, budget))
		budget = max(budget-len(notes), 0)
		entries = append(entries, ChangelogEntry{Version: e.version, Notes: notes})
	}
	return entries
}

// boundNotes returns notes as trimmed text with "\n" line ends, at most limit
// bytes long. Longer notes are cut at a character boundary and end with
// changelogCutMarker.
func boundNotes(notes string, limit int) string {
	notes = strings.TrimSpace(strings.ReplaceAll(notes, "\r\n", "\n"))
	if len(notes) <= limit {
		return notes
	}
	cut := max(limit-len(changelogCutMarker), 0)
	for cut > 0 && !utf8.RuneStart(notes[cut]) {
		cut--
	}
	return notes[:cut] + changelogCutMarker
}
