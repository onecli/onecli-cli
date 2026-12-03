package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// Release is one published release of the CLI.
type Release struct {
	Version   Version   `json:"version"`
	Published time.Time `json:"published_at"`
}

// RateLimitError is GitHub refusing more calls from this address until a
// time.
type RateLimitError struct {
	Until time.Time
}

func (e *RateLimitError) Error() string {
	return "GitHub limits how often releases can be read: try again after " + e.Until.Local().Format(time.Kitchen)
}

// githubRelease is the part of GitHub's release object read here.
type githubRelease struct {
	Tag        string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Published  time.Time     `json:"published_at"`
	Assets     []githubAsset `json:"assets"`
}

// githubAsset is one file of a release.
type githubAsset struct {
	Name string `json:"name"`
}

// has reports whether the release carries every file named.
func (r githubRelease) has(names ...string) bool {
	for _, name := range names {
		if !slices.ContainsFunc(r.Assets, func(a githubAsset) bool { return a.Name == name }) {
			return false
		}
	}
	return true
}

// releases lists the newest published releases this binary can install,
// newest version first. Drafts and pre-releases are left out: marking a
// release as a pre-release is how a bad one is held back from every update.
// So is a release without its signed checksums or this platform's archive:
// one still uploading, or one from before signing began.
func (u *Updater) releases(ctx context.Context) ([]Release, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		u.API+"/releases?per_page="+strconv.Itoa(listedReleases), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", u.UserAgent)
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if until, limited := rateLimited(resp, u.Now()); limited {
		return nil, &RateLimitError{Until: until}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: the release list: %s", ErrUnreachable, resp.Status)
	}
	var listed []githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxListBytes)).Decode(&listed); err != nil {
		return nil, fmt.Errorf("%w: the release list: %w", ErrUnreachable, err)
	}
	var out []Release
	for _, r := range listed {
		v, err := ParseVersion(r.Tag)
		if err != nil || r.Draft || r.Prerelease || r.Published.IsZero() ||
			!r.has(checksumsFile, signatureFile, assetName(v, u.OS, u.Arch)) {
			continue
		}
		out = append(out, Release{Version: v, Published: r.Published})
	}
	slices.SortFunc(out, func(a, b Release) int { return b.Version.Compare(a.Version) })
	return out, nil
}

// rateLimited reports whether resp is GitHub's rate limit, and until when.
// GitHub answers 403 or 429 with Retry-After, or with no calls remaining
// and the time they reset. A 403 without either is not a rate limit.
func rateLimited(resp *http.Response, now time.Time) (time.Time, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return time.Time{}, false
	}
	if secs, err := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 64); err == nil && secs > 0 {
		return now.Add(time.Duration(secs) * time.Second), true
	}
	if resp.Header.Get("X-Ratelimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-Ratelimit-Reset"), 10, 64); err == nil {
			return time.Unix(reset, 0), true
		}
		return now.Add(retryInterval), true
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return now.Add(retryInterval), true
	}
	return time.Time{}, false
}

// newestSettled is the newest release published at least settleTime before
// now: the one updates install on their own, so a bad release can be held
// back before it reaches anyone.
func newestSettled(rs []Release, now time.Time) (Release, bool) {
	for _, r := range rs {
		if !r.Published.After(now.Add(-settleTime)) {
			return r, true
		}
	}
	return Release{}, false
}
