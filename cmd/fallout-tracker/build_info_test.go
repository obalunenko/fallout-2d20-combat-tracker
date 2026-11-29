package main

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/obalunenko/fallout/internal/app"
)

func setBuildVars(t *testing.T, ver, dist, repo string) {
	t.Helper()
	oldVersion, oldDist, oldRepo := version, distribution, updateRepository
	t.Cleanup(func() { version, distribution, updateRepository = oldVersion, oldDist, oldRepo })
	version, distribution, updateRepository = ver, dist, repo
}

func TestInstalledBuild(t *testing.T) {
	for _, tc := range []struct {
		name, version, distribution string
		wantVersion                 string
		wantOfficial                bool
	}{
		{name: "tag build", version: "v0.6.0", distribution: "github-release", wantVersion: "v0.6.0", wantOfficial: true},
		{name: "snapshot build", version: "v0.6.0-1-gabc", distribution: "", wantVersion: "v0.6.0-1-gabc"},
		{name: "local build with release version", version: "v0.6.0", distribution: "", wantVersion: "v0.6.0"},
		{name: "unknown distribution", version: "v0.6.0", distribution: "homebrew", wantVersion: "v0.6.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setBuildVars(t, tc.version, tc.distribution, "")
			assert.Equal(t, app.InstalledBuild{
				Version:  tc.wantVersion,
				Official: tc.wantOfficial,
				OS:       runtime.GOOS,
				Arch:     runtime.GOARCH,
			}, installedBuild())
		})
	}
}

func TestUpdateRepo(t *testing.T) {
	setBuildVars(t, "dev", "", "")
	assert.Equal(t, "obalunenko/fallout-2d20-combat-tracker", updateRepo())

	setBuildVars(t, "dev", "", "someone/fork")
	assert.Equal(t, "someone/fork", updateRepo())
}
