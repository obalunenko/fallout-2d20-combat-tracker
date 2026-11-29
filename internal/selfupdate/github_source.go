package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/obalunenko/fallout/internal/app"
)

// githubAPIBase is the only release service the tracker contacts (release
// contract §1, FR-030). It is fixed at build time and has no runtime
// override.
const githubAPIBase = "https://api.github.com"

// Limits of one release listing (R14, R15).
const (
	maxReleasePages     = 10
	maxReleasePageBytes = 4 << 20
)

// Timeouts of the default HTTP client (R15).
const (
	dialTimeout         = 10 * time.Second
	tlsHandshakeTimeout = 10 * time.Second
)

// GitHubSource lists the releases of one GitHub repository through the public
// REST API, without a token (R1, R15). It implements app.ReleaseSource.
type GitHubSource struct {
	repo      string
	userAgent string
	client    *http.Client
	// apiBase is githubAPIBase; tests point it at a local server.
	apiBase string
}

var _ app.ReleaseSource = (*GitHubSource)(nil)

// NewGitHubSource returns a source for repo ("owner/name"). version is the
// running version, sent in the User-Agent. A nil client means a client that
// honours the proxy environment and bounds the dial and TLS handshake.
func NewGitHubSource(repo, version string, client *http.Client) *GitHubSource {
	if client == nil {
		client = defaultHTTPClient()
	}
	// A copy, so that the redirect policy never changes the caller's client.
	own := *client
	own.CheckRedirect = sameOriginRedirect
	return &GitHubSource{
		repo:      repo,
		userAgent: "fallout-tracker/" + version,
		client:    &own,
		apiBase:   githubAPIBase,
	}
}

// sameOriginRedirect follows a redirect only to the scheme and host of the
// first request, so the listing never leaves the API host or its encrypted
// connection (FR-030).
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if err := tooManyRedirects(via); err != nil {
		return err
	}
	if first := via[0].URL; req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("redirect to %s://%s refused", req.URL.Scheme, req.URL.Host)
	}
	return nil
}

func defaultHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	return &http.Client{Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: tlsHandshakeTimeout,
		ForceAttemptHTTP2:   true,
		IdleConnTimeout:     90 * time.Second,
	}}
}

// ListReleases returns every published release, following the result pages
// (FR-009). It fails rather than return a partial list when the listing has
// more than 10 pages, a page is larger than 4 MiB, or a next page lies on
// another host.
func (s *GitHubSource) ListReleases(ctx context.Context) ([]app.Release, error) {
	base, err := url.Parse(s.apiBase)
	if err != nil {
		return nil, fmt.Errorf("list releases: %w", err)
	}
	next := base.JoinPath("repos", s.repo, "releases")
	next.RawQuery = "per_page=100"

	var releases []app.Release
	for page := 1; next != nil; page++ {
		if page > maxReleasePages {
			return nil, fmt.Errorf("list releases: more than %d pages: %w", maxReleasePages, app.ErrReleaseMalformed)
		}
		var pageReleases []app.Release
		pageReleases, next, err = s.fetchPage(ctx, next)
		if err != nil {
			return nil, fmt.Errorf("list releases: page %d: %w", page, err)
		}
		if next != nil && (next.Scheme != base.Scheme || next.Host != base.Host) {
			return nil, fmt.Errorf("list releases: page %d links to another host: %w", page, app.ErrReleaseMalformed)
		}
		releases = append(releases, pageReleases...)
	}
	return releases, nil
}

// fetchPage reads one page of the listing and returns its releases and the
// URL of the next page, or nil on the last page.
func (s *GitHubSource) fetchPage(ctx context.Context, pageURL *url.URL) ([]app.Release, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", s.userAgent)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", app.ErrReleaseUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if rateLimited(resp) {
		return nil, nil, fmt.Errorf("status %d: %w", resp.StatusCode, app.ErrReleaseRateLimited)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("status %d: %w", resp.StatusCode, app.ErrReleaseUnavailable)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleasePageBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read body: %w: %w", app.ErrReleaseUnavailable, err)
	}
	if len(body) > maxReleasePageBytes {
		return nil, nil, fmt.Errorf("body larger than %d bytes: %w", maxReleasePageBytes, app.ErrReleaseMalformed)
	}
	var page []githubRelease
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", app.ErrReleaseMalformed, err)
	}

	var next *url.URL
	if link := nextLink(resp.Header.Values("Link")); link != "" {
		if next, err = pageURL.Parse(link); err != nil {
			return nil, nil, fmt.Errorf("next page link: %w: %w", app.ErrReleaseMalformed, err)
		}
	}

	releases := make([]app.Release, 0, len(page))
	for _, r := range page {
		releases = append(releases, r.release())
	}
	return releases, next, nil
}

// rateLimited reports whether GitHub refused resp's request because of a rate
// limit (R15): 429, or 403 with the primary limit used up or a Retry-After
// that marks a secondary limit.
func rateLimited(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
	default:
		return false
	}
}

// nextLink returns the target of the rel="next" entry of the Link header
// values, or "" when there is none.
func nextLink(values []string) string {
	for _, value := range values {
		for entry := range strings.SplitSeq(value, ",") {
			target, params, _ := strings.Cut(entry, ";")
			target = strings.TrimSpace(target)
			if !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
				continue
			}
			for param := range strings.SplitSeq(params, ";") {
				key, val, _ := strings.Cut(param, "=")
				if strings.TrimSpace(key) == "rel" && slices.Contains(strings.Fields(strings.Trim(strings.TrimSpace(val), `"`)), "next") {
					return target[1 : len(target)-1]
				}
			}
		}
	}
	return ""
}

// githubRelease is the part of a GitHub release object the tracker reads.
type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Body       string        `json:"body"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	State              string `json:"state"`
	Digest             string `json:"digest"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (r githubRelease) release() app.Release {
	out := app.Release{Tag: r.TagName, Draft: r.Draft, Prerelease: r.Prerelease, Notes: r.Body}
	for _, a := range r.Assets {
		out.Assets = append(out.Assets, app.ReleaseAsset{
			Name:   a.Name,
			Size:   a.Size,
			State:  a.State,
			Digest: a.Digest,
			URL:    a.BrowserDownloadURL,
		})
	}
	return out
}
