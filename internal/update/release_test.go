package update

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// listServer answers the release list with body and the given status and
// headers, and passes on each request it gets.
func listServer(t *testing.T, status int, header map[string]string, body string) (*Updater, <-chan *http.Request) {
	t.Helper()
	got := make(chan *http.Request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Clone(context.Background())
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Updater{HTTP: srv.Client(), API: srv.URL, OS: "linux", Arch: "arm64", UserAgent: "onecli-cli/3.5.0", Now: time.Now}, got
}

// signed is a release's asset list with its signed checksums and the
// linux/arm64 archive.
func signed(v string) string {
	return `[{"name":"checksums.txt"},{"name":"checksums.txt.sig"},{"name":"onecli_` + v + `_linux_arm64.tar.gz"}]`
}

func TestReleasesListsInstallableReleasesNewestVersionFirst(t *testing.T) {
	t.Parallel()
	u, reqs := listServer(t, 200, nil, `[
		{"tag_name":"v3.4.1","published_at":"2026-12-03T09:00:00Z","assets":`+signed("3.4.1")+`},
		{"tag_name":"v3.6.0","published_at":"2026-12-02T09:00:00Z","prerelease":true,"assets":`+signed("3.6.0")+`},
		{"tag_name":"v3.5.0","published_at":"2026-12-02T08:00:00Z","assets":`+signed("3.5.0")+`},
		{"tag_name":"v3.7.0","draft":true,"published_at":null,"assets":`+signed("3.7.0")+`},
		{"tag_name":"v3.8.0","published_at":"2026-12-02T08:00:00Z","assets":[{"name":"checksums.txt"},{"name":"onecli_3.8.0_linux_arm64.tar.gz"}]},
		{"tag_name":"v3.9.0","published_at":"2026-12-02T08:00:00Z","assets":[{"name":"checksums.txt"},{"name":"checksums.txt.sig"},{"name":"onecli_3.9.0_linux_amd64.tar.gz"}]},
		{"tag_name":"nightly","published_at":"2026-12-02T07:00:00Z","assets":[]},
		{"tag_name":"v3.10.0","published_at":"2026-12-01T07:00:00Z","assets":`+signed("3.10.0")+`}
	]`)
	rs, err := u.releases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		got = append(got, r.Version.String())
	}
	if want := []string{"3.10.0", "3.5.0", "3.4.1"}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("releases = %v, want %v", got, want)
	}
	req := <-reqs
	if req.URL.Path != "/releases" || req.URL.Query().Get("per_page") != "10" {
		t.Errorf("asked %s", req.URL)
	}
	for k, want := range map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-Github-Api-Version": "2022-11-28",
		"User-Agent":           "onecli-cli/3.5.0",
	} {
		if req.Header.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, req.Header.Get(k), want)
		}
	}
}

func TestReleasesRateLimit(t *testing.T) {
	t.Parallel()
	reset := time.Now().Add(40 * time.Minute).Truncate(time.Second)
	for _, tc := range []struct {
		name    string
		status  int
		header  map[string]string
		limited bool
		until   func(now time.Time) time.Time
	}{
		{"403 with no calls left", 403,
			map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": strconv.FormatInt(reset.Unix(), 10)}, true,
			func(time.Time) time.Time { return reset }},
		{"429 with Retry-After", 429, map[string]string{"Retry-After": "90"}, true,
			func(now time.Time) time.Time { return now.Add(90 * time.Second) }},
		{"429 alone", 429, nil, true,
			func(now time.Time) time.Time { return now.Add(retryInterval) }},
		{"403 that is not a rate limit", 403, map[string]string{"X-Ratelimit-Remaining": "12"}, false, nil},
		{"500", 500, nil, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := time.Now().Truncate(time.Second)
			u, _ := listServer(t, tc.status, tc.header, "")
			u.Now = func() time.Time { return now }
			_, err := u.releases(context.Background())
			if err == nil {
				t.Fatal("no error")
			}
			rl, limited := errors.AsType[*RateLimitError](err)
			if limited != tc.limited {
				t.Fatalf("rate limited = %v (%v), want %v", limited, err, tc.limited)
			}
			if limited && !rl.Until.Equal(tc.until(now)) {
				t.Fatalf("until %v, want %v", rl.Until, tc.until(now))
			}
			if !limited && !errors.Is(err, ErrUnreachable) {
				t.Fatalf("err = %v, want ErrUnreachable", err)
			}
		})
	}
}

func TestReleasesRefusesAnAnswerThatIsNotAList(t *testing.T) {
	t.Parallel()
	u, _ := listServer(t, 200, nil, `{"message":"Not Found"}`)
	if _, err := u.releases(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}

func TestNewestSettledWaitsADay(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	rs := []Release{
		{Version: Version{3, 7, 0}, Published: now.Add(-2 * time.Hour)},
		{Version: Version{3, 6, 0}, Published: now.Add(-settleTime)},
		{Version: Version{3, 5, 0}, Published: now.Add(-72 * time.Hour)},
	}
	if r, ok := newestSettled(rs, now); !ok || r.Version != (Version{3, 6, 0}) {
		t.Fatalf("newest settled = %v, %v; want 3.6.0", r.Version, ok)
	}
	if _, ok := newestSettled(rs[:1], now); ok {
		t.Fatal("a release out for two hours counted as settled")
	}
}
