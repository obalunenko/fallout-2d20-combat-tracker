package selfupdate

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
)

const testAssetPath = "/obalunenko/fallout-2d20-combat-tracker/releases/download/v0.7.0/fallout-tracker-linux-amd64"

// assetServer is a TLS server that stands in for GitHub and records the
// paths it was asked for.
type assetServer struct {
	*httptest.Server
	mu    sync.Mutex
	paths []string
}

func newAssetServer(t *testing.T, handler http.HandlerFunc) *assetServer {
	t.Helper()
	s := &assetServer{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *assetServer) host() string {
	u, _ := url.Parse(s.URL)
	return u.Host
}

func (s *assetServer) requested() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.paths)
}

// newBody returns the content of a random release file.
func newBody(t *testing.T) []byte {
	t.Helper()
	body := make([]byte, 256<<10)
	_, err := rand.Read(body)
	require.NoError(t, err)
	return body
}

// testAsset returns the release asset of body at srv.
func testAsset(srv *assetServer, body []byte) app.ReleaseAsset {
	return app.ReleaseAsset{
		Name:   "fallout-tracker-linux-amd64",
		Size:   int64(len(body)),
		State:  "uploaded",
		Digest: sha256Digest(string(body)),
		URL:    srv.URL + testAssetPath,
	}
}

// newTestStager returns a stager for an install folder in a temp dir whose
// downloads may use only hosts.
func newTestStager(t *testing.T, client *http.Client, hosts ...string) *Stager {
	t.Helper()
	dir := t.TempDir()
	db := filepath.Join(dir, "tracker.db")
	require.NoError(t, os.WriteFile(db, []byte("tracker data"), 0o600))
	s := NewStager(filepath.Join(dir, exeName("fallout-tracker")), db, filepath.Join(t.TempDir(), lockFileName), client)
	t.Cleanup(s.release)
	s.allowHost = func(host string, _ bool) bool { return slices.Contains(hosts, host) }
	return s
}

// otherCopy returns the stager of a second tracker process with the same
// executable, data, and update lock as s.
func otherCopy(t *testing.T, s *Stager) *Stager {
	t.Helper()
	other := NewStager(s.exePath, s.dbPath, s.lockPath, nil)
	t.Cleanup(other.release)
	return other
}

// release drops the update lock, so that Windows can delete the temp folder
// that holds it. The tracker keeps the lock until it exits.
func (s *Stager) release() {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

// assertNoStagedFiles checks that neither <exe>.download nor <exe>.new
// exists.
func assertNoStagedFiles(t *testing.T, s *Stager) {
	t.Helper()
	assert.False(t, exists(t, s.exePath+downloadSuffix), "no .download remains")
	assert.False(t, exists(t, s.exePath+newSuffix), "no .new remains")
}

func TestStagerCheckInstallable(t *testing.T) {
	t.Parallel()

	t.Run("writable", func(t *testing.T) {
		t.Parallel()
		s := newTestStager(t, nil)

		require.NoError(t, s.CheckInstallable(t.Context()))

		assert.Equal(t, []string{"tracker.db"}, dirNames(t, filepath.Dir(s.exePath)), "the probe file is removed")
	})

	t.Run("not writable", func(t *testing.T) {
		t.Parallel()
		s := newTestStager(t, nil)
		s.probe = func(string) error { return errInjected }

		err := s.CheckInstallable(t.Context())

		assert.ErrorIs(t, err, errInjected)
		assert.ErrorIs(t, err, app.ErrInstallNotWritable)
		assert.NotErrorIs(t, err, app.ErrDataNotBackupable)
		assert.Equal(t, []string{"tracker.db"}, dirNames(t, filepath.Dir(s.exePath)), "the failed probe leaves no file (FR-026)")
	})

	t.Run("read-only folder", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("folder permissions do not stop file creation on Windows")
		}
		if os.Geteuid() == 0 {
			t.Skip("root writes to read-only folders")
		}
		s := newTestStager(t, nil)
		dir := filepath.Dir(s.exePath)
		require.NoError(t, os.Chmod(dir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		err := s.CheckInstallable(t.Context())

		assert.ErrorIs(t, err, app.ErrInstallNotWritable)
		assert.Equal(t, []string{"tracker.db"}, dirNames(t, dir), "the failed probe leaves no file (FR-026)")
	})

	for name, dbPath := range map[string]string{
		"file URI": "file:tracker.db?mode=rwc",
		"memory":   ":memory:",
		"missing":  filepath.Join(t.TempDir(), "missing.db"),
		"folder":   t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newTestStager(t, nil)
			s.dbPath = dbPath
			probed := false
			s.probe = func(string) error { probed = true; return nil }

			err := s.CheckInstallable(t.Context())

			assert.ErrorIs(t, err, app.ErrDataNotBackupable)
			assert.False(t, probed)
		})
	}
}

func TestStagerStageVerifiedFile(t *testing.T) {
	t.Parallel()
	body := newBody(t)
	srv := newAssetServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	asset := testAsset(srv, body)
	s := newTestStager(t, srv.Client(), srv.host())
	var progress [][2]int64

	staged, err := s.Stage(t.Context(), asset, func(done, total int64) {
		progress = append(progress, [2]int64{done, total})
	})

	require.NoError(t, err)
	assert.Equal(t, app.StagedUpdate{NewPath: s.exePath + newSuffix}, staged, "the app fills in the rest")
	assert.Equal(t, body, readFile(t, staged.NewPath))
	assert.False(t, exists(t, s.exePath+downloadSuffix))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(staged.NewPath)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	}
	assert.Equal(t, []string{testAssetPath}, srv.requested(), "only the requested asset is fetched")
	require.NotEmpty(t, progress)
	for i, p := range progress {
		assert.Equal(t, asset.Size, p[1])
		if i > 0 {
			assert.Greater(t, p[0], progress[i-1][0])
		}
	}
	assert.Equal(t, asset.Size, progress[len(progress)-1][0])
}

// TestStagerKeepsItsUpdateFromASecondCopy starts a second tracker while the
// first waits to restart into its update. The second must leave that update
// alone (apply protocol §5).
func TestStagerKeepsItsUpdateFromASecondCopy(t *testing.T) {
	t.Parallel()
	body := newBody(t)
	srv := newAssetServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	s := newTestStager(t, srv.Client(), srv.host())
	staged, err := s.Stage(t.Context(), testAsset(srv, body), func(int64, int64) {})
	require.NoError(t, err)

	require.NoError(t, otherCopy(t, s).CleanupStale())

	assert.Equal(t, body, readFile(t, staged.NewPath), "the update still waits for its restart")
}

func TestStagerStageFollowsAllowedRedirect(t *testing.T) {
	t.Parallel()
	body := newBody(t)
	storage := newAssetServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	github := newAssetServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, storage.URL+"/blob", http.StatusFound)
	})
	asset := testAsset(github, body)
	s := newTestStager(t, github.Client(), github.host(), storage.host())

	staged, err := s.Stage(t.Context(), asset, nil)

	require.NoError(t, err)
	assert.Equal(t, body, readFile(t, staged.NewPath))
}

func TestStagerStageRejects(t *testing.T) {
	t.Parallel()
	other := newAssetServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("elsewhere")) })
	var plainRequests atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainRequests.Add(1)
		_, _ = w.Write([]byte("plain"))
	}))
	t.Cleanup(plain.Close)
	// The subtests run in parallel, after this function returns.
	t.Cleanup(func() {
		assert.Empty(t, other.requested(), "a redirect to another host is never followed")
		assert.Zero(t, plainRequests.Load(), "nothing is fetched over http")
	})

	tests := map[string]struct {
		// serve answers the asset request, given the asset's true body. Nil
		// serves that body.
		serve func(w http.ResponseWriter, r *http.Request, body []byte)
		// asset changes the published asset.
		asset func(a *app.ReleaseAsset)
		// realHostCheck keeps the GitHub host check.
		realHostCheck bool
		unverified    bool
		noRequest     bool
	}{
		"digest mismatch": {
			serve:      func(w http.ResponseWriter, _ *http.Request, body []byte) { _, _ = w.Write(append(body[1:], 'x')) },
			unverified: true,
		},
		"short body": {
			serve: func(w http.ResponseWriter, _ *http.Request, body []byte) { _, _ = w.Write(body[:len(body)-1]) },
		},
		"truncated body": {
			serve: func(w http.ResponseWriter, _ *http.Request, body []byte) {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				_, _ = w.Write(body[:len(body)/2])
			},
		},
		"long body": {
			serve:      func(w http.ResponseWriter, _ *http.Request, body []byte) { _, _ = w.Write(append(body, 'x')) },
			unverified: true,
		},
		"malformed digest": {
			asset:      func(a *app.ReleaseAsset) { a.Digest = "sha1:0123" },
			unverified: true,
			noRequest:  true,
		},
		"not found": {
			serve: func(w http.ResponseWriter, _ *http.Request, _ []byte) { http.NotFound(w, nil) },
		},
		"redirect to http": {
			serve: func(w http.ResponseWriter, r *http.Request, _ []byte) {
				http.Redirect(w, r, plain.URL+"/blob", http.StatusFound)
			},
		},
		"redirect to another host": {
			serve: func(w http.ResponseWriter, r *http.Request, _ []byte) {
				http.Redirect(w, r, other.URL+"/blob", http.StatusFound)
			},
		},
		"asset not on github.com": {
			realHostCheck: true,
			noRequest:     true,
		},
		"asset over http": {
			asset:     func(a *app.ReleaseAsset) { a.URL = plain.URL + testAssetPath },
			noRequest: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body := newBody(t)
			srv := newAssetServer(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.serve == nil {
					_, _ = w.Write(body)
					return
				}
				tc.serve(w, r, body)
			})
			asset := testAsset(srv, body)
			if tc.asset != nil {
				tc.asset(&asset)
			}
			s := newTestStager(t, srv.Client(), srv.host(), plain.Listener.Addr().String())
			if tc.realHostCheck {
				s.allowHost = githubDownloadHost
			}

			_, err := s.Stage(t.Context(), asset, nil)

			require.Error(t, err)
			assert.Equal(t, tc.unverified, errors.Is(err, app.ErrAssetUnverified),
				"only a size or digest mismatch fails verification: %v", err)
			assertNoStagedFiles(t, s)
			if tc.noRequest {
				assert.Empty(t, srv.requested(), "refused before any request")
			}
		})
	}
}

// stallingServer sends the first half of body and then nothing until the
// client goes away.
func stallingServer(t *testing.T, body []byte) *assetServer {
	t.Helper()
	return newAssetServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body[:len(body)/2])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
}

func TestStagerStageIdleTimeout(t *testing.T) {
	t.Parallel()
	body := newBody(t)
	srv := stallingServer(t, body)
	asset := testAsset(srv, body)
	s := newTestStager(t, srv.Client(), srv.host())
	s.idleTimeout = 200 * time.Millisecond

	_, err := s.Stage(t.Context(), asset, nil)

	assert.ErrorIs(t, err, errDownloadIdle)
	assert.NotErrorIs(t, err, app.ErrAssetUnverified)
	assertNoStagedFiles(t, s)
}

func TestStagerStageCancel(t *testing.T) {
	t.Parallel()
	body := newBody(t)
	srv := stallingServer(t, body)
	asset := testAsset(srv, body)
	s := newTestStager(t, srv.Client(), srv.host())
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	_, err := s.Stage(ctx, asset, func(done, _ int64) {
		if done > 0 {
			cancel()
		}
	})

	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, app.ErrAssetUnverified)
	assertNoStagedFiles(t, s)
}

func TestStagerDiscard(t *testing.T) {
	t.Parallel()
	s := newTestStager(t, nil)
	newPath := s.exePath + newSuffix
	require.NoError(t, os.WriteFile(newPath, []byte("staged"), 0o755))

	require.NoError(t, s.Discard(app.StagedUpdate{NewPath: newPath}))
	assert.False(t, exists(t, newPath))
	assert.NoError(t, s.Discard(app.StagedUpdate{}), "nothing to discard is not an error")
}

// dirNames returns the sorted names in dir.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestStagerCleanupStale(t *testing.T) {
	t.Parallel()

	// leftovers are the files an interrupted earlier run can leave next to
	// the executable, by suffix of <exe>.
	leftovers := []string{
		downloadSuffix,
		newSuffix,
		staleInfix + "0f8c4b1e-old",
		staleInfix + "0f8c4b1e-new",
		staleInfix + "9a7d2c3b-old",
	}
	// kept are the files the cleanup must never touch: <exe>, <exe>.old (the
	// recovery record governs it), the tracker data and its copy, and files
	// that only look alike.
	kept := []string{"", oldSuffix, ".stale", ".newer"}

	setup := func(t *testing.T) (*Stager, string) {
		t.Helper()
		s := newTestStager(t, nil)
		for _, sfx := range append(slices.Clone(leftovers), kept...) {
			require.NoError(t, os.WriteFile(s.exePath+sfx, []byte("file"+sfx), 0o755))
		}
		require.NoError(t, os.WriteFile(s.dbPath+".pre-update", []byte("copy"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(s.exePath), "other.stale-1-old"), nil, 0o600))
		return s, filepath.Dir(s.exePath)
	}
	wantKept := func(s *Stager) []string {
		base := filepath.Base(s.exePath)
		names := []string{"other.stale-1-old", "tracker.db", "tracker.db.pre-update"}
		for _, sfx := range kept {
			names = append(names, base+sfx)
		}
		slices.Sort(names)
		return names
	}

	t.Run("removes every leftover", func(t *testing.T) {
		t.Parallel()
		s, dir := setup(t)

		require.NoError(t, s.CleanupStale())

		assert.Equal(t, wantKept(s), dirNames(t, dir), "no partial file is treated as ready (US3 scenario 3)")
		assertNoStagedFiles(t, s)
		require.NoError(t, s.CleanupStale(), "nothing left to remove is not an error")
	})

	t.Run("keeps an undeletable file and removes the rest", func(t *testing.T) {
		t.Parallel()
		s, dir := setup(t)
		locked := s.exePath + staleInfix + "0f8c4b1e-old"
		s.remove = func(name string) error {
			if name == locked {
				return &fs.PathError{Op: "remove", Path: name, Err: errInjected}
			}
			return os.Remove(name)
		}

		err := s.CleanupStale()

		require.Error(t, err, "the file that stays is reported for the log")
		assert.ErrorIs(t, err, errInjected)
		assert.Contains(t, err.Error(), filepath.Base(locked))
		want := append(wantKept(s), filepath.Base(locked))
		slices.Sort(want)
		assert.Equal(t, want, dirNames(t, dir), "the other leftovers are still removed")
	})

	t.Run("keeps the update of another running copy", func(t *testing.T) {
		t.Parallel()
		s, dir := setup(t)
		owned, err := otherCopy(t, s).own()
		require.NoError(t, err)
		require.True(t, owned)

		require.NoError(t, s.CleanupStale())

		want := append(wantKept(s), filepath.Base(s.exePath+downloadSuffix), filepath.Base(s.exePath+newSuffix))
		slices.Sort(want)
		assert.Equal(t, want, dirNames(t, dir), "only the .stale-* files go while another copy holds the lock (apply protocol §5)")
	})

	t.Run("no install folder listing", func(t *testing.T) {
		t.Parallel()
		s := NewStager(filepath.Join(t.TempDir(), "missing", exeName("fallout-tracker")), "", filepath.Join(t.TempDir(), lockFileName), nil)
		t.Cleanup(s.release)

		assert.NoError(t, s.CleanupStale(), "a missing folder has nothing to clean up")
	})
}

func TestGitHubDownloadHost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		host          string
		asset, follow bool
	}{
		{host: "github.com", asset: true, follow: true},
		{host: "GitHub.com", asset: true, follow: true},
		{host: "objects.githubusercontent.com", follow: true},
		{host: "release-assets.githubusercontent.com", follow: true},
		{host: "githubusercontent.com"},
		{host: "api.github.com"},
		{host: "github.com:8443"},
		{host: "github.com.example.org"},
		{host: "evilgithub.com"},
		{host: "objects.githubusercontent.com.example.org"},
		{host: "objects.githubusercontent.com:443"},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.asset, githubDownloadHost(tc.host, false), "asset URL host %q", tc.host)
		assert.Equal(t, tc.follow, githubDownloadHost(tc.host, true), "redirect host %q", tc.host)
	}
}

func TestNewStagerDefaults(t *testing.T) {
	t.Parallel()
	s := NewStager("/opt/fallout/fallout-tracker", "/data/tracker.db", "", nil)

	require.NotNil(t, s.client, "a nil client means the default client")
	assert.Equal(t, 30*time.Second, s.idleTimeout)
}
