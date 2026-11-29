// Command sleeper is a test fixture of the selfupdate package: a process that
// runs until it is killed. While it runs, Windows cannot delete its file.
package main

import "time"

func main() {
	time.Sleep(time.Hour)
}
