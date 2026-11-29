package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/obalunenko/fallout/internal/selfupdate"
)

// verifyCommand is the hidden subcommand that the release compatibility check
// runs (release contract §7).
const verifyCommand = "selfupdate-verify"

const verifyUsage = "usage: fallout-tracker " + verifyCommand + " --release <file> --assets <dir>"

// runVerify runs "selfupdate-verify --release <file> --assets <dir>": it
// checks a GitHub release object and its downloaded asset files with this
// binary's release contract and returns the exit code: 0 when the release
// passes, 1 when it does not, and 2 on a usage error. It opens no database
// and no UI.
func runVerify(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(verifyCommand, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, verifyUsage)
		flags.PrintDefaults()
	}
	releasePath := flags.String("release", "", "GitHub release object (JSON) `file`")
	assetsDir := flags.String("assets", "", "`directory` with the release's asset files")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *releasePath == "" || *assetsDir == "" || flags.NArg() > 0 {
		flags.Usage()
		return 2
	}

	f, err := os.Open(*releasePath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", verifyCommand, err)
		return 1
	}
	defer func() { _ = f.Close() }()

	ok, err := selfupdate.Verify(f, *assetsDir, stdout)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", verifyCommand, err)
		return 1
	}
	if !ok {
		return 1
	}
	return 0
}
