package app

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeVersion(t *testing.T) {
	for _, tc := range []struct {
		tag  string
		want string
		ok   bool
	}{
		{tag: "0.6.0", want: "v0.6.0", ok: true},
		{tag: "v0.6.0", want: "v0.6.0", ok: true},
		{tag: "v1.0.0-rc.1", want: "v1.0.0-rc.1", ok: true},
		{tag: "v1.0.0+meta", ok: false},
		{tag: "v1.0", ok: false},
		{tag: "v01.0.0", ok: false},
		{tag: "dev", ok: false},
		{tag: "", ok: false},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			got, ok := NormalizeVersion(tc.tag)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNewInstalledBuild(t *testing.T) {
	for _, tc := range []struct {
		name         string
		version      string
		distribution string
		want         InstalledBuild
		channel      UpdateChannel
	}{
		{
			name: "official release", version: "v0.6.0", distribution: OfficialDistribution,
			want:    InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "amd64"},
			channel: UpdateChannelStable,
		},
		{
			name: "official prerelease", version: "v1.0.0-rc.1", distribution: OfficialDistribution,
			want:    InstalledBuild{Version: "v1.0.0-rc.1", Official: true, OS: "linux", Arch: "amd64"},
			channel: UpdateChannelPrerelease,
		},
		{
			name: "git describe without distribution", version: "v0.5.0-12-gabc-dirty",
			want:    InstalledBuild{Version: "v0.5.0-12-gabc-dirty", OS: "linux", Arch: "amd64"},
			channel: UpdateChannelPrerelease,
		},
		{
			name: "release version without distribution", version: "v0.6.0",
			want:    InstalledBuild{Version: "v0.6.0", OS: "linux", Arch: "amd64"},
			channel: UpdateChannelStable,
		},
		{
			name: "dev", version: "dev", distribution: OfficialDistribution,
			want:    InstalledBuild{OS: "linux", Arch: "amd64"},
			channel: UpdateChannelStable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := NewInstalledBuild(tc.version, tc.distribution, "linux", "amd64")
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.channel, got.Channel())
		})
	}
}

func TestInstalledBuildAssetName(t *testing.T) {
	for _, tc := range []struct {
		os, arch string
		want     string
	}{
		{os: "darwin", arch: "amd64", want: "fallout-tracker-darwin-universal"},
		{os: "darwin", arch: "arm64", want: "fallout-tracker-darwin-universal"},
		{os: "linux", arch: "amd64", want: "fallout-tracker-linux-amd64"},
		{os: "windows", arch: "amd64", want: "fallout-tracker-windows-amd64.exe"},
		{os: "linux", arch: "arm64", want: ""},
		{os: "windows", arch: "arm64", want: ""},
		{os: "freebsd", arch: "amd64", want: ""},
	} {
		t.Run(tc.os+"/"+tc.arch, func(t *testing.T) {
			assert.Equal(t, tc.want, InstalledBuild{OS: tc.os, Arch: tc.arch}.AssetName())
		})
	}
}

// testRepoURL is the download prefix of the test releases.
const testRepoURL = "https://github.com/obalunenko/fallout-2d20-combat-tracker/releases/download/"

// testDigest is a well-formed asset digest.
var testDigest = "sha256:" + strings.Repeat("ab", 32)

// contractAssetNames are the required asset names of release contract v1.
var contractAssetNames = []string{
	"fallout-tracker-darwin-universal",
	"fallout-tracker-linux-amd64",
	"fallout-tracker-windows-amd64.exe",
}

// testAsset returns the valid asset called name of release tag.
func testAsset(tag, name string) ReleaseAsset {
	return ReleaseAsset{Name: name, Size: 4096, State: "uploaded", Digest: testDigest, URL: testRepoURL + tag + "/" + name}
}

// testRelease returns a release with a complete, valid contract v1 inventory.
func testRelease(tag, notes string) Release {
	r := Release{Tag: tag, Notes: notes}
	for _, name := range contractAssetNames {
		r.Assets = append(r.Assets, testAsset(tag, name))
	}
	return r
}

// withAsset returns r with the asset called name changed by change.
func withAsset(r Release, name string, change func(a *ReleaseAsset)) Release {
	r.Assets = slices.Clone(r.Assets)
	for i := range r.Assets {
		if r.Assets[i].Name == name {
			change(&r.Assets[i])
		}
	}
	return r
}

// withoutAsset returns r without the asset called name.
func withoutAsset(r Release, name string) Release {
	r.Assets = slices.DeleteFunc(slices.Clone(r.Assets), func(a ReleaseAsset) bool { return a.Name == name })
	return r
}

func changelogVersions(entries []ChangelogEntry) []string {
	versions := make([]string, 0, len(entries))
	for _, e := range entries {
		versions = append(versions, e.Version)
	}
	return versions
}

func TestIsNewer(t *testing.T) {
	for _, tc := range []struct {
		version, installed string
		want               bool
	}{
		{version: "v0.7.0", installed: "v0.6.0", want: true},
		{version: "v0.6.1", installed: "v0.6.0", want: true},
		{version: "v0.6.0", installed: "v0.6.0", want: false},
		{version: "v0.5.0", installed: "v0.6.0", want: false},
		{version: "v1.0.0-rc.10", installed: "v1.0.0-rc.9", want: true},
		{version: "v1.0.0", installed: "v1.0.0-rc.1", want: true},
		{version: "v1.0.0-rc.1", installed: "v1.0.0", want: false},
		{version: "v1.0.0-rc.1", installed: "v0.9.0", want: true},
		{version: "v0.7.0", installed: "", want: false},
		{version: "", installed: "v0.6.0", want: false},
		{version: "v0.7", installed: "v0.6.0", want: false},
	} {
		t.Run(tc.version+">"+tc.installed, func(t *testing.T) {
			assert.Equal(t, tc.want, IsNewer(tc.version, tc.installed))
		})
	}
}

func TestChannelAllows(t *testing.T) {
	for _, tc := range []struct {
		channel UpdateChannel
		version string
		want    bool
	}{
		{channel: UpdateChannelStable, version: "v0.7.0", want: true},
		{channel: UpdateChannelStable, version: "v0.7.0-rc.1", want: false},
		{channel: UpdateChannelPrerelease, version: "v0.7.0-rc.1", want: true},
		{channel: UpdateChannelPrerelease, version: "v0.7.0", want: true},
		{channel: "", version: "v0.7.0-rc.1", want: false},
	} {
		t.Run(string(tc.channel)+"/"+tc.version, func(t *testing.T) {
			assert.Equal(t, tc.want, ChannelAllows(tc.channel, tc.version))
		})
	}
}

func TestValidateInventory(t *testing.T) {
	const tag = "v0.7.0"
	const linux = "fallout-tracker-linux-amd64"
	valid := testRelease(tag, "")
	for _, tc := range []struct {
		name    string
		release Release
		// want lists one substring per expected violation; empty means valid.
		want []string
	}{
		{name: "complete inventory", release: valid},
		{
			name: "extra unknown assets are ignored",
			release: func() Release {
				r := valid
				r.Assets = append(slices.Clone(r.Assets),
					ReleaseAsset{Name: "checksums.txt", State: "starter"},
					testAsset(tag, "fallout-tracker-linux-arm64"),
				)
				return r
			}(),
		},
		{name: "missing asset", release: withoutAsset(valid, linux), want: []string{linux + ": missing"}},
		{
			name: "duplicate asset",
			release: func() Release {
				r := valid
				r.Assets = append(slices.Clone(r.Assets), testAsset(tag, linux))
				return r
			}(),
			want: []string{linux + ": listed 2 times"},
		},
		{name: "not uploaded", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.State = "starter" }), want: []string{`state "starter"`}},
		{name: "empty file", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.Size = 0 }), want: []string{"size 0"}},
		{name: "negative size", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.Size = -1 }), want: []string{"size -1"}},
		{name: "no digest", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.Digest = "" }), want: []string{"digest"}},
		{name: "uppercase digest", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.Digest = strings.ToUpper(testDigest) }), want: []string{"digest"}},
		{name: "short digest", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.Digest = testDigest[:len(testDigest)-2] }), want: []string{"digest"}},
		{name: "other algorithm", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.Digest = "sha512:" + strings.Repeat("ab", 32) }), want: []string{"digest"}},
		{name: "http URL", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.URL = strings.Replace(a.URL, "https://", "http://", 1) }), want: []string{"download URL"}},
		{name: "other host", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.URL = strings.Replace(a.URL, "github.com", "example.com", 1) }), want: []string{"download URL"}},
		{name: "not a release download", release: withAsset(valid, linux, func(a *ReleaseAsset) {
			a.URL = "https://github.com/obalunenko/fallout-2d20-combat-tracker/raw/v0.7.0/" + linux
		}), want: []string{"download URL"}},
		{name: "other tag", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.URL = testRepoURL + "v0.6.0/" + linux }), want: []string{"download URL"}},
		{name: "other file", release: withAsset(valid, linux, func(a *ReleaseAsset) { a.URL = testRepoURL + tag + "/other" }), want: []string{"download URL"}},
		{
			name: "every violation is reported",
			release: withAsset(withoutAsset(valid, "fallout-tracker-darwin-universal"), linux, func(a *ReleaseAsset) {
				a.State, a.Size, a.Digest = "", 0, ""
			}),
			want: []string{"fallout-tracker-darwin-universal: missing", "state", "size 0", "digest"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateInventory(tc.release)
			if len(tc.want) == 0 {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			violations := strings.Split(err.Error(), "\n")
			assert.Len(t, violations, len(tc.want), "one line per violation: %q", violations)
			for _, want := range tc.want {
				assert.ErrorContains(t, err, want)
			}
		})
	}
}

func TestAssetFor(t *testing.T) {
	const tag = "v0.7.0"
	valid := testRelease(tag, "")
	for _, tc := range []struct {
		name     string
		release  Release
		os, arch string
		want     string
	}{
		{name: "darwin amd64 gets the universal file", release: valid, os: "darwin", arch: "amd64", want: "fallout-tracker-darwin-universal"},
		{name: "darwin arm64 gets the universal file", release: valid, os: "darwin", arch: "arm64", want: "fallout-tracker-darwin-universal"},
		{name: "linux amd64", release: valid, os: "linux", arch: "amd64", want: "fallout-tracker-linux-amd64"},
		{name: "windows amd64", release: valid, os: "windows", arch: "amd64", want: "fallout-tracker-windows-amd64.exe"},
		{name: "unsupported platform", release: valid, os: "linux", arch: "arm64"},
		{name: "missing file", release: withoutAsset(valid, "fallout-tracker-linux-amd64"), os: "linux", arch: "amd64"},
		{
			name: "ambiguous file",
			release: func() Release {
				r := valid
				r.Assets = append(slices.Clone(r.Assets), testAsset(tag, "fallout-tracker-darwin-universal"))
				return r
			}(),
			os: "darwin", arch: "arm64",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := AssetFor(tc.release, tc.os, tc.arch)
			if tc.want == "" {
				assert.False(t, ok)
				assert.Zero(t, got)
				return
			}
			require.True(t, ok)
			assert.Equal(t, testAsset(tag, tc.want), got)
		})
	}
}

func TestSelectCandidate(t *testing.T) {
	stable := InstalledBuild{Version: "v0.6.0", Official: true, OS: "linux", Arch: "amd64"}
	prerelease := InstalledBuild{Version: "v0.7.0-rc.1", Official: true, OS: "linux", Arch: "amd64"}
	draft := testRelease("v0.9.0", "draft notes")
	draft.Draft = true
	flaggedRC := func(tag string) Release {
		r := testRelease(tag, "rc notes")
		r.Prerelease = true
		return r
	}
	for _, tc := range []struct {
		name     string
		build    InstalledBuild
		releases []Release
		// want is the offered version, or "" when nothing is offered.
		want          string
		wantChangelog []string
		wantSkipped   []string
	}{
		{
			name:     "newest of releases out of order",
			build:    stable,
			releases: []Release{testRelease("v0.6.1", ""), testRelease("v0.8.0", ""), testRelease("v0.5.0", ""), testRelease("v0.7.0", "")},
			want:     "v0.8.0", wantChangelog: []string{"v0.8.0", "v0.7.0", "v0.6.1"},
		},
		{
			name:  "releases split across pages",
			build: stable,
			releases: slices.Concat(
				[]Release{testRelease("v0.6.2", ""), testRelease("v0.5.0", "")},
				[]Release{testRelease("v0.7.0", ""), testRelease("v0.4.0", "")},
				[]Release{testRelease("v0.6.1", "")},
			),
			want: "v0.7.0", wantChangelog: []string{"v0.7.0", "v0.6.2", "v0.6.1"},
		},
		{
			name:     "duplicate versions appear once",
			build:    stable,
			releases: []Release{testRelease("v0.7.0", "first"), testRelease("0.7.0", "second"), testRelease("v0.7.0", "third")},
			want:     "v0.7.0", wantChangelog: []string{"v0.7.0"},
		},
		{
			name:     "drafts are never offered",
			build:    stable,
			releases: []Release{draft, testRelease("v0.7.0", "")},
			want:     "v0.7.0", wantChangelog: []string{"v0.7.0"},
		},
		{
			name:     "a stable install skips prereleases",
			build:    stable,
			releases: []Release{flaggedRC("v0.8.0-rc.1"), testRelease("v0.7.0", ""), flaggedRC("v0.7.0-rc.2")},
			want:     "v0.7.0", wantChangelog: []string{"v0.7.0"},
		},
		{
			name:     "a stable install with only newer prereleases is up to date",
			build:    stable,
			releases: []Release{flaggedRC("v0.8.0-rc.1")},
		},
		{
			name:     "a prerelease install gets a newer prerelease",
			build:    prerelease,
			releases: []Release{flaggedRC("v0.7.0-rc.2"), testRelease("v0.6.0", ""), flaggedRC("v0.7.0-rc.1")},
			want:     "v0.7.0-rc.2", wantChangelog: []string{"v0.7.0-rc.2"},
		},
		{
			name:     "a prerelease install gets the next stable release",
			build:    prerelease,
			releases: []Release{flaggedRC("v0.7.0-rc.2"), testRelease("v0.7.0", "")},
			want:     "v0.7.0", wantChangelog: []string{"v0.7.0", "v0.7.0-rc.2"},
		},
		{
			name:     "installed version newer than every release is never downgraded",
			build:    InstalledBuild{Version: "v0.9.0", Official: true, OS: "linux", Arch: "amd64"},
			releases: []Release{testRelease("v0.8.0", ""), testRelease("v0.7.0", "")},
		},
		{
			name:     "installed version is the newest",
			build:    stable,
			releases: []Release{testRelease("v0.6.0", ""), testRelease("v0.5.0", "")},
		},
		{
			name:     "tags that are not versions are ignored",
			build:    stable,
			releases: []Release{testRelease("nightly", ""), testRelease("v0.7", ""), testRelease("v0.7.0+build.1", "")},
		},
		{
			name:        "an incomplete newest release falls back to the previous one",
			build:       stable,
			releases:    []Release{withoutAsset(testRelease("v0.8.0", ""), "fallout-tracker-windows-amd64.exe"), testRelease("v0.7.0", "")},
			want:        "v0.7.0",
			wantSkipped: []string{"release v0.8.0: asset fallout-tracker-windows-amd64.exe: missing"},
		},
		{
			name:  "a release with an invalid file is skipped on every system",
			build: InstalledBuild{Version: "v0.6.0", Official: true, OS: "darwin", Arch: "arm64"},
			releases: []Release{withAsset(testRelease("v0.7.0", ""), "fallout-tracker-linux-amd64", func(a *ReleaseAsset) {
				a.Digest = ""
			})},
			wantSkipped: []string{"release v0.7.0: asset fallout-tracker-linux-amd64: digest"},
		},
		{
			name:     "older invalid releases are not diagnosed",
			build:    stable,
			releases: []Release{withoutAsset(testRelease("v0.5.0", ""), "fallout-tracker-linux-amd64")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, skipped := SelectCandidate(tc.build, tc.releases)
			require.Len(t, skipped, len(tc.wantSkipped), "skipped: %v", skipped)
			for i, want := range tc.wantSkipped {
				assert.ErrorContains(t, skipped[i], want)
			}
			if tc.want == "" {
				assert.False(t, ok)
				assert.Zero(t, got)
				return
			}
			require.True(t, ok)
			assert.Equal(t, tc.want, got.Version)
			assert.Equal(t, tc.build.AssetName(), got.Asset.Name)
			if tc.wantChangelog != nil {
				assert.Equal(t, tc.wantChangelog, changelogVersions(got.Changelog))
			}
		})
	}
}

func TestSelectCandidatePicksTheFileForThisComputer(t *testing.T) {
	releases := []Release{testRelease("v0.7.0", "")}
	for _, target := range ReleaseTargets() {
		t.Run(target.OS+"/"+target.Arch, func(t *testing.T) {
			build := InstalledBuild{Version: "v0.6.0", Official: true, OS: target.OS, Arch: target.Arch}
			got, ok, _ := SelectCandidate(build, releases)
			require.True(t, ok)
			assert.Equal(t, testAsset("v0.7.0", target.Asset), got.Asset)
		})
	}
}

func TestSelectCandidateChangelog(t *testing.T) {
	build := InstalledBuild{Version: "v0.6.0", Official: true, OS: "windows", Arch: "amd64"}
	changelogOf := func(t *testing.T, releases []Release) []ChangelogEntry {
		t.Helper()
		c, ok, _ := SelectCandidate(build, releases)
		require.True(t, ok)
		return c.Changelog
	}

	t.Run("range, order, and exclusions", func(t *testing.T) {
		draft := testRelease("v0.7.5", "draft")
		draft.Draft = true
		releases := []Release{
			testRelease("v0.5.0", "older"),
			testRelease("v0.8.0", "## Changes\r\n- [link](https://example.com)\r\n"),
			testRelease("v0.9.0", "newest"),
			draft,
			testRelease("v0.6.0", "installed"),
			testRelease("v0.7.0-rc.1", "prerelease"),
			testRelease("v0.7.0", ""),
			withoutAsset(testRelease("v0.7.1", "incomplete"), "fallout-tracker-linux-amd64"),
		}

		got := changelogOf(t, releases)

		assert.Equal(t, []ChangelogEntry{
			{Version: "v0.9.0", Notes: "newest"},
			{Version: "v0.8.0", Notes: "## Changes\n- [link](https://example.com)"},
			{Version: "v0.7.0", Notes: ""},
		}, got, "empty notes keep their entry; markup stays plain text")
	})

	t.Run("every eligible version once, newest first, in any order across pages", func(t *testing.T) {
		var releases []Release
		var want []string
		for minor := 40; minor > 6; minor-- {
			v := fmt.Sprintf("v0.%d.0", minor)
			want = append(want, v)
			releases = append(releases, testRelease(v, "notes "+v))
			if minor%5 == 0 {
				releases = append(releases, testRelease(v, "duplicate "+v))
			}
		}
		releases = append(releases, testRelease("v0.41.0-rc.1", ""), testRelease("v0.3.0", ""))
		rand.New(rand.NewPCG(1, 2)).Shuffle(len(releases), func(i, j int) {
			releases[i], releases[j] = releases[j], releases[i]
		})
		pages := [][]Release{releases[:10], releases[10:25], releases[25:]}

		got := changelogOf(t, slices.Concat(pages...))

		assert.Equal(t, want, changelogVersions(got))
	})

	t.Run("entry and total caps", func(t *testing.T) {
		const entryLimit, totalLimit = 8 << 10, 64 << 10
		long := strings.Repeat("é", 6<<10) // 12 KiB of two-byte runes
		var releases []Release
		for minor := 20; minor > 6; minor-- {
			releases = append(releases, testRelease(fmt.Sprintf("v0.%d.0", minor), long))
		}

		got := changelogOf(t, releases)

		require.Len(t, got, 14, "every version keeps its heading")
		total := 0
		for _, e := range got {
			assert.LessOrEqual(t, len(e.Notes), entryLimit, e.Version)
			assert.True(t, utf8.ValidString(e.Notes), "cut at a character boundary: %s", e.Version)
			assert.True(t, strings.HasSuffix(e.Notes, "…"), "a cut entry ends with the marker: %s", e.Version)
			total += len(e.Notes)
		}
		assert.LessOrEqual(t, total, totalLimit+len(got)*len("…"))
		assert.Greater(t, len(got[0].Notes), entryLimit-8, "the newest entry keeps a full 8 KiB")
		assert.Equal(t, "…", got[len(got)-1].Notes, "entries past the total cap keep only the marker")
	})

	t.Run("short notes are kept whole", func(t *testing.T) {
		got := changelogOf(t, []Release{testRelease("v0.7.0", "  Fixed the thing.\n")})
		assert.Equal(t, []ChangelogEntry{{Version: "v0.7.0", Notes: "Fixed the thing."}}, got)
	})
}
