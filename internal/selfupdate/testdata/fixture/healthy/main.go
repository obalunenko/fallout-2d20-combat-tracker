// Command healthy is a test fixture of the selfupdate package: a new version
// that reports healthy through the real trial protocol and exits.
//
// It reads its behaviour from fixture-only variables:
//
//   - SELFUPDATE_FIXTURE_VERSION: the version it reports healthy as.
//   - SELFUPDATE_FIXTURE_HEALTHY_DELAY: how long to wait before that.
//   - SELFUPDATE_FIXTURE_FINISH=1: run Trial.Finish afterwards.
//   - SELFUPDATE_FIXTURE_LINGER: how long to keep running before exiting.
//   - SELFUPDATE_FIXTURE_REPORT: where to write what it saw, just before it
//     exits.
package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/obalunenko/fallout/internal/selfupdate"
)

type report struct {
	Args        []string `json:"args"`
	Dir         string   `json:"dir"`
	Trial       string   `json:"trial"`
	State       string   `json:"state"`
	VarsCleared bool     `json:"varsCleared"`
	MarkErr     string   `json:"markErr"`
	Finished    bool     `json:"finished"`
	From        string   `json:"from"`
	To          string   `json:"to"`
}

func main() {
	r := report{
		Args:  os.Args[1:],
		Trial: os.Getenv("FALLOUT_TRACKER_UPDATE_TRIAL"),
		State: os.Getenv("FALLOUT_TRACKER_UPDATE_STATE"),
	}
	r.Dir, _ = os.Getwd()
	trial, ok := selfupdate.TrialFromEnv()
	_, trialLeft := os.LookupEnv("FALLOUT_TRACKER_UPDATE_TRIAL")
	_, stateLeft := os.LookupEnv("FALLOUT_TRACKER_UPDATE_STATE")
	r.VarsCleared = !trialLeft && !stateLeft

	if ok {
		time.Sleep(envDuration("SELFUPDATE_FIXTURE_HEALTHY_DELAY"))
		if err := trial.MarkHealthy(os.Getenv("SELFUPDATE_FIXTURE_VERSION")); err != nil {
			r.MarkErr = err.Error()
		}
		if os.Getenv("SELFUPDATE_FIXTURE_FINISH") == "1" {
			outcome, done := trial.Finish(context.Background())
			r.Finished, r.From, r.To = done && outcome.Succeeded, outcome.FromVersion, outcome.ToVersion
		}
	}
	time.Sleep(envDuration("SELFUPDATE_FIXTURE_LINGER"))
	writeReport(os.Getenv("SELFUPDATE_FIXTURE_REPORT"), r)
}

func envDuration(key string) time.Duration {
	d, _ := time.ParseDuration(os.Getenv(key))
	return d
}

// writeReport writes r atomically, so a test that polls for the file never
// reads it half written.
func writeReport(path string, r report) {
	if path == "" {
		return
	}
	data, err := json.Marshal(r)
	if err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		os.Exit(2)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		os.Exit(2)
	}
}
