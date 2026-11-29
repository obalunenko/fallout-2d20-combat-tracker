package selfupdate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fixtures holds the paths of the fixture executables that TestMain builds
// from testdata/fixture.
var fixtures struct {
	healthy, crash, sleeper string
}

// Fixture-only variables, read by testdata/fixture.
const (
	fixtureHold         = "SELFUPDATE_FIXTURE_HOLD"
	fixtureVersion      = "SELFUPDATE_FIXTURE_VERSION"
	fixtureHealthyDelay = "SELFUPDATE_FIXTURE_HEALTHY_DELAY"
	fixtureFinish       = "SELFUPDATE_FIXTURE_FINISH"
	fixtureLinger       = "SELFUPDATE_FIXTURE_LINGER"
	fixtureReport       = "SELFUPDATE_FIXTURE_REPORT"
	fixtureLeave        = "SELFUPDATE_FIXTURE_LEAVE"
)

// fixtureReportData is what the healthy fixture writes to
// SELFUPDATE_FIXTURE_REPORT just before it exits.
type fixtureReportData struct {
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

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "selfupdate-fixtures-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create fixture dir:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	build := exec.Command("go", "build", "-o", dir+string(filepath.Separator),
		"./testdata/fixture/healthy", "./testdata/fixture/crash", "./testdata/fixture/sleeper")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build fixtures: %v\n%s", err, out)
		return 1
	}
	fixtures.healthy = filepath.Join(dir, exeName("healthy"))
	fixtures.crash = filepath.Join(dir, exeName("crash"))
	fixtures.sleeper = filepath.Join(dir, exeName("sleeper"))
	return m.Run()
}

// exeName adds the executable suffix of this system to name.
func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// installFile copies src to dst as an executable.
func installFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dst, data, 0o755))
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	require.NoError(t, err)
	return true
}

// startHolder starts path as a process that runs until the test ends, with
// extra variables added to the test's environment.
func startHolder(t *testing.T, path string, env ...string) {
	t.Helper()
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), env...)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
}

// waitForReport waits for the healthy fixture's report at path.
func waitForReport(t *testing.T, path string) fixtureReportData {
	t.Helper()
	var data []byte
	require.Eventually(t, func() bool {
		var err error
		data, err = os.ReadFile(path)
		return err == nil
	}, 15*time.Second, 20*time.Millisecond, "the fixture never wrote its report")
	var r fixtureReportData
	require.NoError(t, json.Unmarshal(data, &r))
	return r
}

// readRecord reads the record at path, which must exist.
func readRecord(t *testing.T, path string) Record {
	t.Helper()
	rec, found, err := NewJournal(path).Read()
	require.NoError(t, err)
	require.True(t, found, "the record must exist")
	return rec
}

// writeRecord writes rec to path.
func writeRecord(t *testing.T, path string, rec Record) {
	t.Helper()
	require.NoError(t, NewJournal(path).Write(rec))
}
