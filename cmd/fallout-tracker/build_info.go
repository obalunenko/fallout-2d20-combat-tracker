package main

import (
	"runtime"

	"github.com/obalunenko/fallout/internal/app"
)

// defaultUpdateRepository is the GitHub repository whose releases official
// builds update from when the build sets no other (R3).
const defaultUpdateRepository = "obalunenko/fallout-2d20-combat-tracker"

// distribution and updateRepository are set at build time with
// -ldflags "-X main.distribution=... -X main.updateRepository=...". Only tag
// builds of the release workflow set them, so every other build is
// unofficial and never updates itself (FR-012).
var (
	distribution     string
	updateRepository string
)

// installedBuild describes this executable for self-update.
func installedBuild() app.InstalledBuild {
	return app.NewInstalledBuild(resolveVersion(), distribution, runtime.GOOS, runtime.GOARCH)
}

// updateRepo returns the repository this build updates from.
func updateRepo() string {
	if updateRepository == "" {
		return defaultUpdateRepository
	}
	return updateRepository
}
