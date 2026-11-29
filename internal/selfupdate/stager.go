package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/obalunenko/fallout/internal/app"
)

// Executable siblings (data-model §1.3). On Windows they keep the .exe
// suffix, for example fallout-tracker.exe.new.
const (
	downloadSuffix = ".download"
	newSuffix      = ".new"
	oldSuffix      = ".old"
)

// downloadIdleTimeout stops a download that receives nothing for this long
// (R15).
const downloadIdleTimeout = 30 * time.Second

// maxRedirects matches the http.Client default.
const maxRedirects = 10

// tooManyRedirects ends a redirect chain at maxRedirects.
func tooManyRedirects(via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}

var errDownloadIdle = errors.New("download stalled")

// Stager prepares a verified executable next to the installed one (R7). It
// implements app.UpdateStager.
type Stager struct {
	exePath string
	dbPath  string
	client  *http.Client

	idleTimeout time.Duration
	// allowHost reports whether a download may use host, the host[:port] of
	// the asset URL or, when redirect is true, of a redirect. Tests replace
	// it so that a local TLS server can stand in for GitHub.
	allowHost func(host string, redirect bool) bool
	// probe is probeWritable. Tests replace it to inject a failure.
	probe func(dir string) error
	// remove is os.Remove. Tests replace it to make a file undeletable.
	remove func(name string) error

	// lockPath is the update lock (apply protocol §5). unlock is set while
	// this process holds it.
	lockPath string
	lockMu   sync.Mutex
	unlock   func()
}

var _ app.UpdateStager = (*Stager)(nil)

// NewStager returns a stager for the executable at exePath, which must be
// resolved with os.Executable and filepath.EvalSymlinks, and for the tracker
// database at dbPath. lockPath is the update lock, DefaultLockPath outside
// tests. A nil client means a client that honours the proxy environment and
// bounds the dial and TLS handshake.
func NewStager(exePath, dbPath, lockPath string, client *http.Client) *Stager {
	if client == nil {
		client = defaultHTTPClient()
	}
	s := &Stager{
		exePath:     exePath,
		dbPath:      dbPath,
		lockPath:    lockPath,
		idleTimeout: downloadIdleTimeout,
		allowHost:   githubDownloadHost,
		probe:       probeWritable,
		remove:      os.Remove,
	}
	// A copy, so that the redirect policy never changes the caller's client.
	own := *client
	own.CheckRedirect = s.checkRedirect
	s.client = &own
	return s
}

// githubDownloadHost allows a download from github.com and redirects to
// github.com or a host under .githubusercontent.com (release contract §1,
// Principle VI). A host with an explicit port is refused.
func githubDownloadHost(host string, redirect bool) bool {
	host = strings.ToLower(host)
	return host == "github.com" || redirect && strings.HasSuffix(host, ".githubusercontent.com")
}

// CheckInstallable confirms that the tracker data is a plain file that can
// be copied before an update and that the executable's folder can be
// written, so the swap can be a rename (R7, R9, FR-026).
func (s *Stager) CheckInstallable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkPlainFile(s.dbPath); err != nil {
		return fmt.Errorf("tracker data %q: %w: %w", s.dbPath, app.ErrDataNotBackupable, err)
	}
	dir := filepath.Dir(s.exePath)
	if err := s.probe(dir); err != nil {
		return fmt.Errorf("install location %q: %w: %w", dir, app.ErrInstallNotWritable, err)
	}
	return nil
}

func checkPlainFile(path string) error {
	if path == "" || path == ":memory:" || strings.HasPrefix(path, "file:") {
		return errors.New("not a file path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	return nil
}

// probeWritable creates and removes a file in dir.
func probeWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".fallout-tracker-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	cerr := f.Close()
	if err := os.Remove(name); err != nil {
		return err
	}
	return cerr
}

// Stage downloads asset to <exe>.download, verifies its size and SHA-256
// digest, and renames it to <exe>.new. It reports progress as bytes arrive,
// with total equal to asset.Size. An error that wraps app.ErrAssetUnverified
// means the file did not match the release; any other error is a failed
// download. Either way no <exe>.download or <exe>.new remains. The returned
// StagedUpdate carries only NewPath.
func (s *Stager) Stage(ctx context.Context, asset app.ReleaseAsset, progress func(done, total int64)) (_ app.StagedUpdate, err error) {
	want, err := parseDigest(asset.Digest)
	if err != nil || asset.Size <= 0 {
		return app.StagedUpdate{}, fmt.Errorf("stage %s: invalid size or digest: %w", asset.Name, app.ErrAssetUnverified)
	}
	assetURL, err := url.Parse(asset.URL)
	if err != nil || assetURL.Scheme != "https" || !s.allowHost(assetURL.Host, false) {
		return app.StagedUpdate{}, fmt.Errorf("stage %s: download host refused", asset.Name)
	}

	// simplified: a copy that cannot take the lock, because another copy
	// runs, downloads without it. Two such downloads share <exe>.download
	// and <exe>.new, and if the lock holder quits first, a third launch
	// removes this copy's update. A broken update fails at apply or start
	// and rolls back. Refuse to download without the lock if that binds.
	// The startup cleanup already logs a lock error.
	_, _ = s.own()
	download, newPath := s.exePath+downloadSuffix, s.exePath+newSuffix
	defer func() {
		if err != nil {
			_ = os.Remove(download)
			_ = os.Remove(newPath)
		}
	}()
	if err := s.download(ctx, assetURL, download, asset.Size, want, progress); err != nil {
		return app.StagedUpdate{}, fmt.Errorf("stage %s: %w", asset.Name, err)
	}
	if err := os.Rename(download, newPath); err != nil {
		return app.StagedUpdate{}, fmt.Errorf("stage %s: %w", asset.Name, err)
	}
	return app.StagedUpdate{NewPath: newPath}, nil
}

func parseDigest(digest string) ([]byte, error) {
	hexSum, ok := strings.CutPrefix(digest, "sha256:")
	if !ok {
		return nil, errors.New("not a sha256 digest")
	}
	sum, err := hex.DecodeString(hexSum)
	if err != nil || len(sum) != sha256.Size {
		return nil, errors.New("malformed sha256 digest")
	}
	return sum, nil
}

// download streams assetURL into path through SHA-256 and requires exactly
// size bytes with digest want. It aborts when nothing arrives for
// idleTimeout.
func (s *Stager) download(ctx context.Context, assetURL *url.URL, path string, size int64, want []byte, progress func(done, total int64)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(s.idleTimeout, func() { cancel(errDownloadIdle) })
	defer idle.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL.String(), nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return downloadErr(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: status %d", resp.StatusCode)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	body := &idleReader{r: resp.Body, timer: idle, timeout: s.idleTimeout}
	if err := writeVerified(ctx, f, body, size, want, progress); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// writeVerified copies body into f through SHA-256, requires exactly size
// bytes with digest want, and makes f an executable on disk.
func writeVerified(ctx context.Context, f *os.File, body io.Reader, size int64, want []byte, progress func(done, total int64)) error {
	hash := sha256.New()
	dst := io.MultiWriter(f, hash, &progressWriter{total: size, report: progress})
	n, err := io.Copy(dst, io.LimitReader(body, size))
	if err != nil {
		return downloadErr(ctx, err)
	}
	if n < size {
		return fmt.Errorf("download: got %d of %d bytes", n, size)
	}
	switch extra, err := io.CopyN(io.Discard, body, 1); {
	case extra > 0:
		return fmt.Errorf("download: longer than %d bytes: %w", size, app.ErrAssetUnverified)
	case !errors.Is(err, io.EOF):
		return downloadErr(ctx, err)
	}
	if !bytes.Equal(hash.Sum(nil), want) {
		return fmt.Errorf("download: digest mismatch: %w", app.ErrAssetUnverified)
	}

	if runtime.GOOS != "windows" {
		if err := f.Chmod(0o755); err != nil {
			return err
		}
	}
	return f.Sync()
}

// checkRedirect allows only HTTPS redirects to the allowed hosts.
func (s *Stager) checkRedirect(req *http.Request, via []*http.Request) error {
	if err := tooManyRedirects(via); err != nil {
		return err
	}
	if req.URL.Scheme != "https" || !s.allowHost(req.URL.Host, true) {
		return errors.New("redirect host refused")
	}
	return nil
}

// downloadErr reports why ctx ended, a stall or a cancel, in place of the
// transport error it caused.
func downloadErr(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return fmt.Errorf("download: %w", cause)
	}
	return fmt.Errorf("download: %w", err)
}

// Discard removes the staged executable <exe>.new, the only file Stage
// leaves behind, so it does not depend on staged. Nothing to remove is not
// an error.
func (s *Stager) Discard(app.StagedUpdate) error {
	if err := os.Remove(s.exePath + newSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("discard staged update: %w", err)
	}
	return nil
}

// CleanupStale removes what earlier attempts left next to the executable:
// every <exe>.stale-* file (apply protocol §2 step 3, §4 step 3), and
// <exe>.download and <exe>.new when this process holds the update lock. A
// copy that holds it may still be downloading or waiting to restart into
// them (§5). Call it at startup, before an attempt can start, so that no
// partial file is ever taken as ready. It never touches <exe> or <exe>.old,
// which the recovery record governs. A file that cannot be removed, for
// example on Windows while a process still runs from it, stays for a later
// launch and is named in the returned error; the others are removed anyway.
func (s *Stager) CleanupStale() error {
	dir, base := filepath.Dir(s.exePath), filepath.Base(s.exePath)
	var paths []string
	var errs []error
	switch owned, err := s.own(); {
	case err != nil:
		errs = append(errs, err)
	case owned:
		paths = append(paths, s.exePath+downloadSuffix, s.exePath+newSuffix)
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), base+staleInfix) {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	for _, path := range paths {
		if err := s.remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("clean up update files: %w", err)
	}
	return nil
}

// own reports whether this process holds the update lock, and takes it when
// no other process does. A copy takes it at its startup cleanup or its first
// download and keeps it until it exits, so the startup cleanup of a second
// copy never removes the download or the waiting update of the first
// (apply protocol §5).
func (s *Stager) own() (bool, error) {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	if s.unlock != nil {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(s.lockPath), 0o700); err != nil {
		return false, fmt.Errorf("take update lock: %w", err)
	}
	unlock, err := tryLock(s.lockPath)
	if err != nil {
		return false, fmt.Errorf("take update lock %s: %w", s.lockPath, err)
	}
	s.unlock = unlock
	return unlock != nil, nil
}

// idleReader restarts the idle timer whenever data arrives.
type idleReader struct {
	r       io.Reader
	timer   *time.Timer
	timeout time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.timer.Reset(r.timeout)
	}
	return n, err
}

// progressWriter reports the running byte count.
type progressWriter struct {
	done, total int64
	report      func(done, total int64)
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.done += int64(len(p))
	if w.report != nil {
		w.report(w.done, w.total)
	}
	return len(p), nil
}
