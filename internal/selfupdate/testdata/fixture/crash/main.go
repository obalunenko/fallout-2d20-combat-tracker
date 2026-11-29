// Command crash is a test fixture of the selfupdate package: a new version
// that exits at once without reporting healthy.
//
// It reads its behaviour from fixture-only variables:
//
//   - SELFUPDATE_FIXTURE_HOLD=1: run until killed instead, standing in for a
//     process such as the assistant bridge that runs from the same file.
//   - SELFUPDATE_FIXTURE_LEAVE: a file to create before exiting, such as the
//     <db>-journal of a migration that never finished.
package main

import (
	"os"
	"time"
)

func main() {
	if os.Getenv("SELFUPDATE_FIXTURE_HOLD") == "1" {
		time.Sleep(time.Hour)
		return
	}
	if path := os.Getenv("SELFUPDATE_FIXTURE_LEAVE"); path != "" {
		_ = os.WriteFile(path, []byte("journal left by the new version"), 0o600)
	}
	os.Exit(3)
}
