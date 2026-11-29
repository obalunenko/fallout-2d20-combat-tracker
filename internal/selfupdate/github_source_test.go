package selfupdate

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/obalunenko/fallout/internal/app"
)

const (
	testRepo         = "obalunenko/fallout-2d20-combat-tracker"
	testReleasesPath = "/repos/" + testRepo + "/releases"
)

// newTestSource returns a GitHubSource for testRepo that talks to srv.
func newTestSource(srv *httptest.Server) *GitHubSource {
	src := NewGitHubSource(testRepo, "v0.6.0", srv.Client())
	src.apiBase = srv.URL
	return src
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

// pageOf returns the page number a listing request asks for.
func pageOf(r *http.Request) int {
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil {
		return 1
	}
	return page
}

func TestNewGitHubSourceUsesTheFixedAPI(t *testing.T) {
	src := NewGitHubSource(testRepo, "v0.6.0", nil)

	assert.Equal(t, "https://api.github.com", src.apiBase)
	require.NotNil(t, src.client, "a nil client means the default client")
	transport, ok := src.client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.NotNil(t, transport.Proxy, "the default client honours proxy settings")
	assert.Equal(t, 10*time.Second, transport.TLSHandshakeTimeout)
}

func TestGitHubSourceRequestShape(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_never_sent")
	t.Setenv("GH_TOKEN", "ghp_never_sent")
	requests := make(chan *http.Request, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(r.Context())
		_, _ = w.Write([]byte("[]"))
	})

	releases, err := newTestSource(srv).ListReleases(t.Context())

	require.NoError(t, err)
	assert.Empty(t, releases)
	r := <-requests
	assert.Equal(t, http.MethodGet, r.Method)
	assert.Equal(t, testReleasesPath, r.URL.Path)
	assert.Equal(t, "per_page=100", r.URL.RawQuery)
	assert.Equal(t, "fallout-tracker/v0.6.0", r.Header.Get("User-Agent"))
	assert.Equal(t, "application/vnd.github+json", r.Header.Get("Accept"))
	assert.NotContains(t, r.Header, "Authorization", "requests are unauthenticated")
}

func TestGitHubSourceFollowsPages(t *testing.T) {
	var calls atomic.Int32
	var srv *httptest.Server
	srv = newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		page := pageOf(r)
		next := fmt.Sprintf("%s%s?per_page=100&page=%d", srv.URL, testReleasesPath, page+1)
		last := fmt.Sprintf("%s%s?per_page=100&page=3", srv.URL, testReleasesPath)
		switch page {
		case 1:
			w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="next", <%s>; rel="last"`, next, last))
			_, _ = w.Write([]byte(`[{"tag_name":"v0.9.0"},{"tag_name":"v0.8.0"}]`))
		case 2:
			w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="prev", <%s>; rel="next"`, srv.URL+testReleasesPath, next))
			_, _ = w.Write([]byte(`[{"tag_name":"v0.7.0"}]`))
		default:
			w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="first"`, srv.URL+testReleasesPath))
			_, _ = w.Write([]byte(`[{"tag_name":"v0.6.0"}]`))
		}
	})

	releases, err := newTestSource(srv).ListReleases(t.Context())

	require.NoError(t, err)
	tags := make([]string, 0, len(releases))
	for _, r := range releases {
		tags = append(tags, r.Tag)
	}
	assert.Equal(t, []string{"v0.9.0", "v0.8.0", "v0.7.0", "v0.6.0"}, tags)
	assert.Equal(t, int32(3), calls.Load())
}

func TestGitHubSourceStopsAfterTenPages(t *testing.T) {
	var calls atomic.Int32
	var srv *httptest.Server
	srv = newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?per_page=100&page=%d>; rel="next"`, srv.URL, testReleasesPath, pageOf(r)+1))
		_, _ = fmt.Fprintf(w, `[{"tag_name":"v0.%d.0"}]`, pageOf(r))
	})

	releases, err := newTestSource(srv).ListReleases(t.Context())

	require.Error(t, err, "an 11th page stops the check instead of truncating the changelog")
	assert.ErrorIs(t, err, app.ErrReleaseMalformed)
	assert.Nil(t, releases)
	assert.Equal(t, int32(10), calls.Load())
}

func TestGitHubSourceRefusesANextPageOnAnotherHost(t *testing.T) {
	var otherCalls atomic.Int32
	other := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		otherCalls.Add(1)
		_, _ = w.Write([]byte("[]"))
	})
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=2>; rel="next"`, other.URL, testReleasesPath))
		_, _ = w.Write([]byte(`[{"tag_name":"v0.7.0"}]`))
	})

	_, err := newTestSource(srv).ListReleases(t.Context())

	require.Error(t, err)
	assert.Zero(t, otherCalls.Load(), "the release service is the only host contacted (FR-030)")
}

func TestGitHubSourceMapsReleases(t *testing.T) {
	const page = `[
	  {
	    "tag_name": "v0.7.0",
	    "name": "Release v0.7.0",
	    "draft": false,
	    "prerelease": false,
	    "body": "## Changes\n- faster turns",
	    "assets": [
	      {
	        "name": "fallout-tracker-linux-amd64",
	        "size": 31457280,
	        "state": "uploaded",
	        "digest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	        "content_type": "application/octet-stream",
	        "browser_download_url": "https://github.com/obalunenko/fallout-2d20-combat-tracker/releases/download/v0.7.0/fallout-tracker-linux-amd64"
	      }
	    ]
	  },
	  {"tag_name": "v0.8.0-rc.1", "draft": true, "prerelease": true, "body": null,
	   "assets": [{"name": "fallout-tracker-darwin-universal", "size": 0, "state": "starter", "digest": null, "browser_download_url": ""}]}
	]`
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(page))
	})

	releases, err := newTestSource(srv).ListReleases(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []app.Release{
		{
			Tag:   "v0.7.0",
			Notes: "## Changes\n- faster turns",
			Assets: []app.ReleaseAsset{{
				Name:   "fallout-tracker-linux-amd64",
				Size:   31457280,
				State:  "uploaded",
				Digest: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				URL:    "https://github.com/obalunenko/fallout-2d20-combat-tracker/releases/download/v0.7.0/fallout-tracker-linux-amd64",
			}},
		},
		{
			Tag:        "v0.8.0-rc.1",
			Draft:      true,
			Prerelease: true,
			Assets:     []app.ReleaseAsset{{Name: "fallout-tracker-darwin-universal", State: "starter"}},
		},
	}, releases)
}

func TestGitHubSourceRejectsOversizedPage(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"tag_name":"v0.7.0","body":"` + strings.Repeat("x", 4<<20) + `"}]`))
	})

	releases, err := newTestSource(srv).ListReleases(t.Context())

	require.Error(t, err)
	assert.ErrorIs(t, err, app.ErrReleaseMalformed)
	assert.Nil(t, releases)
}

func TestGitHubSourceAcceptsAPageJustUnderTheLimit(t *testing.T) {
	prefix, suffix := `[{"tag_name":"v0.7.0","body":"`, `"}]`
	body := prefix + strings.Repeat("x", 4<<20-len(prefix)-len(suffix)) + suffix
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})

	releases, err := newTestSource(srv).ListReleases(t.Context())

	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Len(t, releases[0].Notes, 4<<20-len(prefix)-len(suffix))
}

func TestGitHubSourceFailures(t *testing.T) {
	// status answers with code and the given headers.
	status := func(code int, headers ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for i := 0; i+1 < len(headers); i += 2 {
				w.Header().Set(headers[i], headers[i+1])
			}
			w.WriteHeader(code)
		}
	}
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{name: "server error", handler: status(http.StatusInternalServerError), want: app.ErrReleaseUnavailable},
		{name: "bad gateway", handler: status(http.StatusBadGateway), want: app.ErrReleaseUnavailable},
		{name: "service unavailable", handler: status(http.StatusServiceUnavailable), want: app.ErrReleaseUnavailable},
		{name: "not found", handler: status(http.StatusNotFound), want: app.ErrReleaseUnavailable},
		{
			name:    "rate limit exhausted",
			handler: status(http.StatusForbidden, "X-RateLimit-Limit", "60", "X-RateLimit-Remaining", "0"),
			want:    app.ErrReleaseRateLimited,
		},
		{
			name:    "secondary rate limit",
			handler: status(http.StatusForbidden, "Retry-After", "60"),
			want:    app.ErrReleaseRateLimited,
		},
		{name: "too many requests", handler: status(http.StatusTooManyRequests), want: app.ErrReleaseRateLimited},
		{
			name:    "forbidden with limit left",
			handler: status(http.StatusForbidden, "X-RateLimit-Remaining", "12"),
			want:    app.ErrReleaseUnavailable,
		},
		{name: "not JSON", handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }, want: app.ErrReleaseMalformed},
		{name: "not a list", handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"message":"x"}`)) }, want: app.ErrReleaseMalformed},
		{name: "truncated JSON", handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[{"tag_name":"v0.7`)) }, want: app.ErrReleaseMalformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t, tc.handler)

			releases, err := newTestSource(srv).ListReleases(t.Context())

			require.Error(t, err)
			assert.ErrorIs(t, err, tc.want)
			assert.Nil(t, releases)
		})
	}
}

func TestGitHubSourceConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	src := newTestSource(srv)
	srv.Close()

	releases, err := src.ListReleases(t.Context())

	require.Error(t, err)
	assert.ErrorIs(t, err, app.ErrReleaseUnavailable)
	assert.Nil(t, releases)
}

func TestGitHubSourceTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := newTestServer(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	// Registered after the server, so it runs first and frees the handler.
	t.Cleanup(func() { close(release) })
	src := newTestSource(srv)
	src.client.Timeout = 50 * time.Millisecond

	start := time.Now()
	releases, err := src.ListReleases(t.Context())

	require.Error(t, err)
	assert.ErrorIs(t, err, app.ErrReleaseUnavailable)
	assert.Nil(t, releases)
	assert.Less(t, time.Since(start), 5*time.Second, "the client timeout ends the request")
}

func TestGitHubSourceFollowsRedirectsOnlyOnTheAPIHost(t *testing.T) {
	t.Run("same host", func(t *testing.T) {
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == testReleasesPath {
				// GitHub answers a renamed repository like this.
				http.Redirect(w, r, "/repositories/1/releases?per_page=100", http.StatusMovedPermanently)
				return
			}
			_, _ = fmt.Fprint(w, `[{"tag_name":"v0.7.0"}]`)
		})

		releases, err := newTestSource(srv).ListReleases(t.Context())

		require.NoError(t, err)
		require.Len(t, releases, 1)
		assert.Equal(t, "v0.7.0", releases[0].Tag)
	})

	t.Run("another host", func(t *testing.T) {
		var foreign atomic.Int32
		other := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			foreign.Add(1)
			_, _ = fmt.Fprint(w, `[]`)
		})
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+testReleasesPath, http.StatusFound)
		})

		_, err := newTestSource(srv).ListReleases(t.Context())

		require.ErrorIs(t, err, app.ErrReleaseUnavailable)
		assert.Zero(t, foreign.Load(), "the other host is never contacted (FR-030)")
	})
}

func TestNewGitHubSourceKeepsTheCallersClient(t *testing.T) {
	client := &http.Client{}
	NewGitHubSource(testRepo, "v0.6.0", client)
	assert.Nil(t, client.CheckRedirect, "the redirect policy applies to the source's own copy")
}
