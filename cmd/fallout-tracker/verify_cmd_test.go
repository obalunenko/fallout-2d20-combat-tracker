package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// releaseFiles is a release that satisfies contract v1: the path of its
// release object and the directory with its asset files.
type releaseFiles struct {
	release, assets string
}

// writeContractRelease writes a contract v1 release object for tag v0.6.0
// and its three asset files.
func writeContractRelease(t *testing.T) releaseFiles {
	t.Helper()
	dir := t.TempDir()
	files := releaseFiles{release: filepath.Join(dir, "release.json"), assets: filepath.Join(dir, "assets")}
	require.NoError(t, os.Mkdir(files.assets, 0o700))

	const tag = "v0.6.0"
	var assets []map[string]any
	for _, name := range []string{"fallout-tracker-darwin-universal", "fallout-tracker-linux-amd64", "fallout-tracker-windows-amd64.exe"} {
		content := []byte("executable " + name)
		require.NoError(t, os.WriteFile(filepath.Join(files.assets, name), content, 0o600))
		sum := sha256.Sum256(content)
		assets = append(assets, map[string]any{
			"name":                 name,
			"state":                "uploaded",
			"size":                 len(content),
			"digest":               "sha256:" + hex.EncodeToString(sum[:]),
			"browser_download_url": "https://github.com/obalunenko/fallout-2d20-combat-tracker/releases/download/" + tag + "/" + name,
		})
	}
	data, err := json.Marshal(map[string]any{"tag_name": tag, "draft": false, "assets": assets})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(files.release, data, 0o600))
	return files
}

func TestRunVerify(t *testing.T) {
	const wantUsage = "usage: fallout-tracker selfupdate-verify --release <file> --assets <dir>"
	for _, tc := range []struct {
		name       string
		args       func(f releaseFiles) []string
		corrupt    bool
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "valid release",
			args:       func(f releaseFiles) []string { return []string{"--release", f.release, "--assets", f.assets} },
			wantCode:   0,
			wantStdout: "ok linux/amd64 fallout-tracker-linux-amd64 sha256:",
		},
		{
			name:       "single-dash flags",
			args:       func(f releaseFiles) []string { return []string{"-release=" + f.release, "-assets=" + f.assets} },
			wantCode:   0,
			wantStdout: "ok windows/amd64 fallout-tracker-windows-amd64.exe sha256:",
		},
		{
			name:       "violation",
			args:       func(f releaseFiles) []string { return []string{"--release", f.release, "--assets", f.assets} },
			corrupt:    true,
			wantCode:   1,
			wantStdout: "FAIL asset fallout-tracker-linux-amd64: digest mismatch",
		},
		{
			name: "unreadable release object",
			args: func(f releaseFiles) []string {
				return []string{"--release", f.release + ".missing", "--assets", f.assets}
			},
			wantCode:   1,
			wantStderr: "selfupdate-verify: ",
		},
		{
			name:       "missing release flag",
			args:       func(f releaseFiles) []string { return []string{"--assets", f.assets} },
			wantCode:   2,
			wantStderr: wantUsage,
		},
		{
			name:       "missing assets flag",
			args:       func(f releaseFiles) []string { return []string{"--release", f.release} },
			wantCode:   2,
			wantStderr: wantUsage,
		},
		{
			name:       "no flags",
			args:       func(releaseFiles) []string { return nil },
			wantCode:   2,
			wantStderr: wantUsage,
		},
		{
			name: "unknown flag",
			args: func(f releaseFiles) []string {
				return []string{"--release", f.release, "--assets", f.assets, "--force"}
			},
			wantCode:   2,
			wantStderr: "flag provided but not defined: -force",
		},
		{
			name:       "extra argument",
			args:       func(f releaseFiles) []string { return []string{"--release", f.release, "--assets", f.assets, "extra"} },
			wantCode:   2,
			wantStderr: wantUsage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The check must not touch tracker data: a database opened through
			// the override would create this file.
			dbPath := filepath.Join(t.TempDir(), "tracker.db")
			t.Setenv("FALLOUT_TRACKER_DB_PATH", dbPath)
			files := writeContractRelease(t)
			if tc.corrupt {
				f, err := os.OpenFile(filepath.Join(files.assets, "fallout-tracker-linux-amd64"), os.O_APPEND|os.O_WRONLY, 0)
				require.NoError(t, err)
				_, err = f.WriteString("x")
				require.NoError(t, err)
				require.NoError(t, f.Close())
			}
			var stdout, stderr strings.Builder

			code := runVerify(tc.args(files), &stdout, &stderr)

			assert.Equal(t, tc.wantCode, code, "stdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
			assert.Contains(t, stdout.String(), tc.wantStdout)
			assert.Contains(t, stderr.String(), tc.wantStderr)
			assert.NoFileExists(t, dbPath)
		})
	}
}
