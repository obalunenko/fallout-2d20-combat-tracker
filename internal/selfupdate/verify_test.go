package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Asset names of release contract v1 §3.
const (
	v1DarwinAsset  = "fallout-tracker-darwin-universal"
	v1LinuxAsset   = "fallout-tracker-linux-amd64"
	v1WindowsAsset = "fallout-tracker-windows-amd64.exe"
)

// v1AssetContent is the content of each asset of
// testdata/release-v1.json; the fixture lists its size and SHA-256 digest.
var v1AssetContent = map[string]string{
	v1DarwinAsset:  "fallout-tracker darwin universal",
	v1LinuxAsset:   "fallout-tracker linux amd64",
	v1WindowsAsset: "fallout-tracker windows amd64",
}

func TestVerifyAccepts(t *testing.T) {
	wantLines := []string{
		"ok darwin/amd64,darwin/arm64 " + v1DarwinAsset + " " + sha256Digest(v1AssetContent[v1DarwinAsset]),
		"ok linux/amd64 " + v1LinuxAsset + " " + sha256Digest(v1AssetContent[v1LinuxAsset]),
		"ok windows/amd64 " + v1WindowsAsset + " " + sha256Digest(v1AssetContent[v1WindowsAsset]),
	}
	for _, tc := range []struct {
		name    string
		release func(r *githubRelease)
	}{
		{name: "contract v1 release", release: func(*githubRelease) {}},
		{name: "extra asset is ignored", release: func(r *githubRelease) {
			r.Assets = append(r.Assets, githubAsset{Name: "fallout-tracker-linux-arm64", State: "starter"})
		}},
		{name: "prerelease tag", release: func(r *githubRelease) {
			retag(r, "v1.0.0-rc.1")
			r.Prerelease = true
		}},
		{name: "tag without leading v", release: func(r *githubRelease) { retag(r, "0.6.0") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := releaseFixture(t)
			tc.release(&r)

			ok, out := verifyRelease(t, r, writeReleaseAssets(t))

			assert.True(t, ok, out)
			assert.Equal(t, wantLines, verifyOutputLines(out))
		})
	}
}

func TestVerifyRejects(t *testing.T) {
	for _, tc := range []struct {
		name    string
		release func(t *testing.T, r *githubRelease)
		files   func(t *testing.T, dir string)
		want    []string
	}{
		{
			name: "missing asset",
			release: func(t *testing.T, r *githubRelease) {
				i := indexOfAsset(t, r, v1LinuxAsset)
				r.Assets = slices.Delete(r.Assets, i, i+1)
			},
			want: []string{
				"asset " + v1LinuxAsset + ": missing",
				"target linux/amd64: no single asset " + v1LinuxAsset,
			},
		},
		{
			name: "duplicate asset",
			release: func(t *testing.T, r *githubRelease) {
				r.Assets = append(r.Assets, r.Assets[indexOfAsset(t, r, v1WindowsAsset)])
			},
			want: []string{
				"asset " + v1WindowsAsset + ": listed 2 times",
				"target windows/amd64: no single asset " + v1WindowsAsset,
			},
		},
		{
			name: "malformed digest",
			release: func(t *testing.T, r *githubRelease) {
				r.Assets[indexOfAsset(t, r, v1DarwinAsset)].Digest = "sha256:ABC"
			},
			want: []string{"asset " + v1DarwinAsset + ": digest is not sha256:<64 lowercase hex>"},
		},
		{
			name:    "asset not uploaded",
			release: func(t *testing.T, r *githubRelease) { r.Assets[indexOfAsset(t, r, v1LinuxAsset)].State = "starter" },
			want:    []string{`asset ` + v1LinuxAsset + `: state "starter", want "uploaded"`},
		},
		{
			name:  "file content does not match its digest",
			files: func(t *testing.T, dir string) { corruptFile(t, filepath.Join(dir, v1LinuxAsset)) },
			want:  []string{"asset " + v1LinuxAsset + ": digest mismatch"},
		},
		{
			name:  "file missing from the assets directory",
			files: func(t *testing.T, dir string) { require.NoError(t, os.Remove(filepath.Join(dir, v1WindowsAsset))) },
			want:  []string{"asset " + v1WindowsAsset + ": open "},
		},
		{
			name: "download URL outside the release downloads",
			release: func(t *testing.T, r *githubRelease) {
				r.Assets[indexOfAsset(t, r, v1WindowsAsset)].BrowserDownloadURL = "https://objects.githubusercontent.com/obalunenko/fallout-2d20-combat-tracker/releases/download/v0.6.0/" + v1WindowsAsset
			},
			want: []string{"asset " + v1WindowsAsset + ": download URL is not https://github.com/"},
		},
		{
			name:    "draft",
			release: func(t *testing.T, r *githubRelease) { r.Draft = true },
			want:    []string{"release is a draft"},
		},
		{
			name:    "tag is not SemVer",
			release: func(t *testing.T, r *githubRelease) { retag(r, "v0.6") },
			want:    []string{`tag "v0.6" is not a SemVer 2.0 version without build metadata`},
		},
		{
			name: "every violation is listed",
			release: func(t *testing.T, r *githubRelease) {
				r.Draft = true
				r.Assets[indexOfAsset(t, r, v1DarwinAsset)].State = "starter"
			},
			files: func(t *testing.T, dir string) { corruptFile(t, filepath.Join(dir, v1WindowsAsset)) },
			want: []string{
				"release is a draft",
				`asset ` + v1DarwinAsset + `: state "starter", want "uploaded"`,
				"asset " + v1WindowsAsset + ": digest mismatch",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := releaseFixture(t)
			if tc.release != nil {
				tc.release(t, &r)
			}
			dir := writeReleaseAssets(t)
			if tc.files != nil {
				tc.files(t, dir)
			}

			ok, out := verifyRelease(t, r, dir)

			assert.False(t, ok, out)
			lines := verifyOutputLines(out)
			for _, line := range lines {
				assert.True(t, strings.HasPrefix(line, "FAIL "), "every line names a violation: %q", line)
			}
			for _, want := range tc.want {
				assert.True(t, slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, want) }),
					"output must list %q:\n%s", want, out)
			}
		})
	}
}

func TestVerifyRejectsUnreadableRelease(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{name: "malformed JSON", input: `{"tag_name": "v0.6.0"`},
		{name: "release listing instead of one release", input: `[]`},
		{name: "two release objects", input: `{"tag_name": "v0.6.0"} {"tag_name": "v0.7.0"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			ok, err := Verify(strings.NewReader(tc.input), writeReleaseAssets(t), &out)

			require.Error(t, err)
			assert.False(t, ok)
			assert.Empty(t, out.String())
		})
	}
}

// releaseFixture reads testdata/release-v1.json.
func releaseFixture(t *testing.T) githubRelease {
	t.Helper()
	var r githubRelease
	require.NoError(t, json.Unmarshal(readFile(t, filepath.Join("testdata", "release-v1.json")), &r))
	return r
}

// writeReleaseAssets writes the asset files of the fixture release to a new
// directory and returns it.
func writeReleaseAssets(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range v1AssetContent {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	return dir
}

// verifyRelease runs Verify on r and the files in dir and returns its verdict
// and output.
func verifyRelease(t *testing.T, r githubRelease, dir string) (bool, string) {
	t.Helper()
	data, err := json.Marshal(r)
	require.NoError(t, err)
	var out strings.Builder
	ok, err := Verify(strings.NewReader(string(data)), dir, &out)
	require.NoError(t, err)
	return ok, out.String()
}

// retag moves r to tag, download URLs included.
func retag(r *githubRelease, tag string) {
	for i := range r.Assets {
		r.Assets[i].BrowserDownloadURL = strings.Replace(r.Assets[i].BrowserDownloadURL, "/download/"+r.TagName+"/", "/download/"+tag+"/", 1)
	}
	r.TagName = tag
}

func indexOfAsset(t *testing.T, r *githubRelease, name string) int {
	t.Helper()
	i := slices.IndexFunc(r.Assets, func(a githubAsset) bool { return a.Name == name })
	require.GreaterOrEqual(t, i, 0, "the fixture has no asset %s", name)
	return i
}

func corruptFile(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("x")
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func sha256Digest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func verifyOutputLines(out string) []string {
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}
