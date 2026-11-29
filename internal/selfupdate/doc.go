// Package selfupdate is the outbound self-update adapter. It looks up releases
// in the project's public GitHub Releases, downloads the file for this
// computer, verifies its SHA-256 digest, replaces the installed executable,
// and recovers from a failed update. It implements the update ports declared
// in internal/app.
//
// Among internal packages it may import only internal/app and internal/domain
// (constitution Principle I).
package selfupdate
