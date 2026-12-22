package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/claim"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

const caRoute = "GET /v2/agent-sessions/me/gateway-ca"

// caLists are a gateway's old certificate, and the list that follows it:
// the old one and the new one.
func caLists(t *testing.T) (old, both string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "sessionapi", "testdata", "gateway-ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	const end = "-----END CERTIFICATE-----\n"
	old, _, _ = strings.Cut(string(data), end)
	return old + end, string(data)
}

func caFingerprint(t *testing.T, list string) string {
	t.Helper()
	fingerprint, err := sessionapi.CAFingerprint([]byte(list))
	if err != nil {
		t.Fatal(err)
	}
	return fingerprint
}

// servesCA answers a session's read of the certificates with list.
func servesCA(t *testing.T, list string) http.HandlerFunc {
	fingerprint := caFingerprint(t, list)
	return session(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"pem": list, "fingerprint": fingerprint})
	})
}

// connected leaves dir as a connect to api did, with the certificates ca.
func connected(t *testing.T, dir, api, ca string) {
	t.Helper()
	if err := writeCA(t.Context(), dir, []byte(ca)); err != nil {
		t.Fatal(err)
	}
	if _, err := sessionenv.Write(dir, sessionenv.Settings{
		SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: api,
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	}); err != nil {
		t.Fatal(err)
	}
}

// storeSession stores a sign-in's session at api with the certificates ca,
// and returns the store and the session's key.
func storeSession(t *testing.T, api, ca string) (*sessionstore.Store, sessionstore.Key) {
	t.Helper()
	k := sessionstore.Key{API: api, TokenID: "t", Vault: "vlt_1"}
	return putSession(t, k, sessionstore.Session{SessionID: "ses_2", VaultID: "vlt_1", Token: testRunToken,
		ExpiresAt: time.Now().Add(time.Hour), Gateway: sessionstore.Gateway{Address: "gw.example.com:10255", Scheme: "http"}, CAPEM: ca}), k
}

func putSession(t *testing.T, k sessionstore.Key, sess sessionstore.Session) *sessionstore.Store {
	t.Helper()
	dir, err := config.CredentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	sess.Key = k
	store := sessionstore.NewStore(dir)
	// A session stored under k gives way to sess.
	if err := store.Forget(t.Context(), k); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(t.Context(), k, sessionstore.Options{}, func(context.Context, sessionstore.Session) (sessionstore.Session, error) {
		return sess, nil
	}); err != nil {
		t.Fatal(err)
	}
	return store
}

// wantFiles fails unless dir holds the certificates ca, alone and after the
// system roots.
func wantFiles(t *testing.T, dir, ca string) {
	t.Helper()
	bundle, err := os.ReadFile(filepath.Join(dir, sessionenv.CABundleFileName))
	if err != nil {
		t.Fatal(err)
	}
	if got := readCA(dir); got != ca {
		t.Errorf("%s holds %d certificates, not the ones wanted", sessionenv.CAFileName, strings.Count(got, "BEGIN"))
	}
	if string(bundle) != testRootPEM+ca {
		t.Errorf("%s holds %d certificates, not the roots and the ones wanted", sessionenv.CABundleFileName, strings.Count(string(bundle), "BEGIN"))
	}
}

// refreshed runs the refresh as the run that claimed it starts it.
func refreshed(t *testing.T, fileAPI string) {
	t.Helper()
	if !testSchedule(t).claim() {
		t.Fatal("the refresh is not due, or is claimed")
	}
	runCARefresh(fileAPI)
}

// testSchedule is this place's schedule, its folder made as a claim makes it.
func testSchedule(t *testing.T) caSchedule {
	t.Helper()
	s, err := newCASchedule()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCARefreshReplacesWhatEverySessionHolds(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, h.api.sessionSrv.URL, old)
	store, k := storeSession(t, h.api.srv.URL, old)
	h.api.on(caRoute, servesCA(t, both))

	runCARefresh(h.api.sessionSrv.URL)

	wantFiles(t, dir, both)
	if got, _ := store.Lookup(k); got.CAPEM != both || got.Token != testRunToken {
		t.Error("the stored session does not hold the new list")
	}
	calls := h.api.callsTo(caRoute)
	if len(calls) != 2 {
		t.Fatalf("%d reads, want one for each session", len(calls))
	}
	// Each with its own token, at its own API (see also checkDoors).
	for _, c := range calls {
		want := map[string]string{doorSession: testToken, doorPerson: testRunToken}[c.Door]
		if c.Auth != "Bearer "+want || c.Query != "held="+strings.Replace(caFingerprint(t, old), ":", "%3A", 1) {
			t.Errorf("the read at the %s API: query %q", c.Door, c.Query)
		}
	}

	// The gateway drops the old one: what is held is replaced, not added to.
	newOnly := strings.TrimPrefix(both, old)
	h.api.on(caRoute, servesCA(t, newOnly))
	runCARefresh(h.api.sessionSrv.URL)
	wantFiles(t, dir, newOnly)
	if got, _ := store.Lookup(k); got.CAPEM != newOnly {
		t.Error("the stored session still holds the old list")
	}
}

func TestCARefreshFallsBackOnAnOlderAPI(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, h.api.sessionSrv.URL, old)
	h.api.on("GET /v1/gateway/ca", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, both) })
	runCARefresh(h.api.sessionSrv.URL)
	wantFiles(t, dir, both)
}

func TestCARefreshKeepsWhatIsHeldWithoutAGoodAnswer(t *testing.T) {
	old, both := caLists(t)
	for _, tc := range []struct {
		name   string
		answer http.HandlerFunc
		// wait is how long until the next refresh.
		wait time.Duration
	}{
		{"a server fault", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, caRetryInterval},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") }, caRetryInterval},
		{"garbage in a PEM header", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"pem": testPEM, "fingerprint": "sha256:00"})
		}, caRetryInterval},
		{"no answer", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, caRetryInterval},
		{"a token the server does not know", func(w http.ResponseWriter, _ *http.Request) {
			writeV2Error(w, 401, "unauthenticated", "Not signed in.")
		}, caRetryInterval},
		{"the session is over", func(w http.ResponseWriter, _ *http.Request) {
			writeV2Error(w, 401, sessionOverCode, "This agent session has ended or run out.")
		}, caRefreshInterval},
		{"the same list", servesCA(t, old), caRefreshInterval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			h := newHarness(t)
			connected(t, dir, h.api.sessionSrv.URL, old)
			store, k := storeSession(t, h.api.srv.URL, old)
			before := fileInfos(t, dir)
			h.api.on(caRoute, tc.answer)
			refreshed(t, h.api.sessionSrv.URL)

			wantFiles(t, dir, old)
			if !slices.EqualFunc(before, fileInfos(t, dir), os.SameFile) {
				t.Error("a file was written again with nothing changed")
			}
			if got, _ := store.Lookup(k); got.CAPEM != old {
				t.Error("the stored session lost its list")
			}
			s := testSchedule(t)
			if !claim.Take(s.claimPath(), time.Now(), caClaimTTL) {
				t.Error("the refresh kept its claim")
			}
			ran := s.read().Tried
			s.now = func() time.Time { return ran.Add(tc.wait - time.Second) }
			if s.due() {
				t.Errorf("due again before %v", tc.wait)
			}
			s.now = func() time.Time { return ran.Add(tc.wait) }
			if !s.due() {
				t.Errorf("not due after %v", tc.wait)
			}
			if tc.wait != caRetryInterval {
				return
			}
			// The retry finds the API well again.
			h.api.on(caRoute, servesCA(t, both))
			runCARefresh(h.api.sessionSrv.URL)
			wantFiles(t, dir, both)
		})
	}
}

// fileInfos are the certificate files in dir, for os.SameFile: every write
// puts a new file in place.
func fileInfos(t *testing.T, dir string) []os.FileInfo {
	t.Helper()
	var infos []os.FileInfo
	for _, name := range []string{sessionenv.CAFileName, sessionenv.CABundleFileName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		infos = append(infos, info)
	}
	return infos
}

// An API that does not answer ends the refresh of its session alone.
func TestCARefreshOfOneSessionDoesNotNeedTheOthers(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, "http://127.0.0.1:1", old)
	store, k := storeSession(t, h.api.srv.URL, old)
	h.api.on(caRoute, servesCA(t, both))
	refreshed(t, "http://127.0.0.1:1")
	wantFiles(t, dir, old)
	if got, _ := store.Lookup(k); got.CAPEM != both {
		t.Error("the stored session was not refreshed")
	}
	if st := testSchedule(t).read(); st.Tried.IsZero() || !st.Refreshed.IsZero() {
		t.Error("a refresh that failed in part was kept as one that succeeded")
	}
}

func TestCARefreshLeavesAFolderItCannotSafelyWrite(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs folder modes that hold for this user")
	}
	old, both := caLists(t)
	for _, tc := range []struct {
		name  string
		spoil func(t *testing.T, dir string)
		calls int
	}{
		{"others can write it", func(t *testing.T, dir string) { chmod(t, dir, 0o777) }, 0},
		{"read-only", func(t *testing.T, dir string) {
			chmod(t, dir, 0o500)
			t.Cleanup(func() { chmod(t, dir, 0o700) })
		}, 1},
		{"no system roots", func(*testing.T, string) { sessionenv.SystemCAPaths = []string{"/no/such/file"} }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			h := newHarness(t)
			connected(t, dir, h.api.sessionSrv.URL, old)
			h.api.on(caRoute, servesCA(t, both))
			tc.spoil(t, dir)
			h.ok("version")
			if h.stderr.Len() != 0 {
				t.Errorf("the command said %q", h.stderr)
			}
			runCARefresh(h.api.sessionSrv.URL)
			wantFiles(t, dir, old)
			if got := len(h.api.callsTo(caRoute)); got != tc.calls {
				t.Errorf("%d reads, want %d", got, tc.calls)
			}
		})
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// The files belong to the session agent.env holds. With another token in
// the shell they are still read with the file's token, at the file's API.
func TestCARefreshUsesTheTokenAndAPIOfAgentEnv(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, h.api.sessionSrv.URL, old)
	h.api.on(caRoute, servesCA(t, both))
	t.Setenv(sessionenv.TokenVar, "oc_agent_test_SHELL789")
	f := h.factory()
	f.SessionAPI = func() *sessionapi.Client { return sessionapi.New("https://shell.example.com") }
	if code := Run(t.Context(), f, []string{"version"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(h.detached) != 1 || !slices.Equal(h.detached[0], []string{caRefreshArg, h.api.sessionSrv.URL}) {
		t.Fatalf("started %v, want the refresh at agent.env's API", h.detached)
	}
	runCARefresh(h.detached[0][1])
	wantFiles(t, dir, both)
	if calls := h.api.callsTo(caRoute); len(calls) != 1 || calls[0].Auth != "Bearer "+testToken {
		t.Fatal("the read was not made once with agent.env's token")
	}
}

func TestCARefreshSkipsPlainHTTPToAnotherHost(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, _ := caLists(t)
	const plain = "http://onecli.example.com"
	connected(t, dir, plain, old)
	storeSession(t, plain, old)
	if held := heldCAs(plain); len(held) != 0 {
		t.Fatalf("%d lists would be read over plain http", len(held))
	}
	f := h.factory()
	f.SessionAPI = func() *sessionapi.Client { return sessionapi.New(plain) }
	Run(t.Context(), f, []string{"version"})
	if len(h.detached) != 0 {
		t.Fatalf("started %v", h.detached)
	}
}

// What changes while the read is on its way is newer than the read.
func TestCARefreshLeavesWhatChangedMeanwhile(t *testing.T) {
	old, both := caLists(t)
	newOnly := strings.TrimPrefix(both, old)
	const newToken = "oc_agent_test_NEXT000"

	t.Run("the stored session has another token", func(t *testing.T) {
		sessionHome(t)
		h := newHarness(t)
		store, k := storeSession(t, h.api.srv.URL, old)
		h.api.on(caRoute, func(w http.ResponseWriter, r *http.Request) {
			next, _ := store.Lookup(k)
			next.Token = newToken
			putSession(t, k, next)
			servesCA(t, both)(w, r)
		})
		runCARefresh("")
		if got, _ := store.Lookup(k); got.CAPEM != old || got.Token != newToken {
			t.Error("the session put in its place was changed")
		}
	})
	for name, change := range map[string]func(t *testing.T, dir string){
		"a connect wrote its certificates": func(t *testing.T, dir string) {
			if err := writeCA(t.Context(), dir, []byte(newOnly)); err != nil {
				t.Error(err)
			}
		},
		"a disconnect removed agent.env": func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, sessionenv.FileName)); err != nil {
				t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, dir := sessionHome(t)
			h := newHarness(t)
			connected(t, dir, h.api.sessionSrv.URL, old)
			var left string
			h.api.on(caRoute, func(w http.ResponseWriter, r *http.Request) {
				change(t, dir)
				left = readCA(dir)
				servesCA(t, both)(w, r)
			})
			runCARefresh(h.api.sessionSrv.URL)
			wantFiles(t, dir, left)
		})
	}
}

// A connect may replace the session after the refresh was started and told
// an API. The new session's token goes to its own API alone.
func TestCARefreshSendsATokenOnlyToTheAPIOfItsFile(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, h.api.sessionSrv.URL, old)
	h.api.on(caRoute, servesCA(t, both))
	runCARefresh(h.api.srv.URL)
	wantFiles(t, dir, both)
	if calls := h.api.callsTo(caRoute); len(calls) != 1 || calls[0].Door != doorSession {
		t.Fatalf("%d reads, want one, at the API agent.env names", len(calls))
	}
}

// A refresh that runs while connect waits for its new session finds the new
// certificates beside the session before it, and puts that one's in their
// place. connect ends with those of the session it wrote.
func TestConnectKeepsItsCertificatesOverARefreshInBetween(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	newOnly := strings.TrimPrefix(both, old)
	// The API of the session before: an older one, which hands out old.
	before := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/gateway/ca":
			_, _ = io.WriteString(w, old)
		case "/v2/agent-sessions/me":
			writeV2Error(w, 401, sessionOverCode, "This agent session has ended or run out.")
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(before.Close)
	connected(t, dir, before.URL, old)
	const fresh = "oc_agent_test_NEXT000"
	t.Setenv(sessionenv.TokenVar, fresh)
	h.api.on("GET /v1/gateway/ca", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, newOnly) })
	h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
		runCARefresh("")
		if readCA(dir) != old {
			t.Error("the refresh did not write in between, so this proves nothing")
		}
		writeJSON(w, 200, map[string]any{"id": "ses_2", "vault": map[string]any{"id": "vlt_1"}, "gateway": fixGateway})
	})
	h.ok("connect", "--from-env")
	if sessionenv.HeldToken(dir) != fresh {
		t.Fatal("the new session was not written")
	}
	wantFiles(t, dir, newOnly)
}

// The refresh gives up on the files with its own time, however long another
// process holds their lock.
func TestCARefreshWaitsForTheFilesOnlyUntilItsTimeEnds(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, h.api.sessionSrv.URL, old)
	h.api.on(caRoute, servesCA(t, both))
	release, err := lockCA(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- refreshCAs(ctx, heldCAs("")) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v, want the end of its time", err)
		}
		release()
	case <-time.After(5 * time.Second):
		release()
		t.Fatal("still waiting for the lock after its time ended")
	}
	wantFiles(t, dir, old)
}

func TestCARefreshesAtOnceLeaveWholeFiles(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, both := caLists(t)
	connected(t, dir, h.api.sessionSrv.URL, old)
	store, k := storeSession(t, h.api.srv.URL, old)
	h.api.on(caRoute, servesCA(t, both))
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { runCARefresh(h.api.sessionSrv.URL) })
	}
	wg.Wait()
	wantFiles(t, dir, both)
	if got, _ := store.Lookup(k); got.CAPEM != both {
		t.Error("the stored session does not hold the new list")
	}
}

func TestCARefreshStartsOnceWhenDue(t *testing.T) {
	_, dir := sessionHome(t)
	// An agent's sandbox often looks like CI, and is refreshed all the same.
	t.Setenv("CI", "true")
	h := newHarness(t)
	old, _ := caLists(t)
	connected(t, dir, "", old)
	want := []string{caRefreshArg, h.api.sessionSrv.URL}
	h.ok("version")
	h.ok("version")
	if len(h.detached) != 1 || !slices.Equal(h.detached[0], want) {
		t.Fatalf("two runs started %v, want one %v", h.detached, want)
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatal("a command waited on the network for the certificates")
	}

	// A refresh that died gives its claim up after caClaimTTL.
	s := testSchedule(t)
	died := time.Now().Add(-caClaimTTL)
	if err := os.Chtimes(s.claimPath(), died, died); err != nil {
		t.Fatal(err)
	}
	h.ok("version")
	if len(h.detached) != 2 {
		t.Fatal("the claim of a refresh that died was not taken over")
	}
	s.release()
	if err := s.record(true); err != nil {
		t.Fatal(err)
	}
	h.ok("version")
	if len(h.detached) != 2 {
		t.Fatal("started again right after a refresh")
	}
	s.now = func() time.Time { return time.Now().Add(-caRefreshInterval) }
	if err := s.record(true); err != nil {
		t.Fatal(err)
	}
	h.ok("version")
	if len(h.detached) != 3 {
		t.Fatal("not started a day after the last refresh")
	}
}

func TestCARefreshDoesNotStart(t *testing.T) {
	old, _ := caLists(t)
	for _, tc := range []struct {
		name string
		held bool
		args []string
	}{
		{"no session here", false, []string{"version"}},
		{"a completion request", true, []string{"__complete", "vaults", ""}},
		{"no-desc completion request", true, []string{"__completeNoDesc", "vaults", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			h := newHarness(t)
			if tc.held {
				connected(t, dir, "", old)
			}
			h.run(tc.args...)
			if len(h.detached) != 0 {
				t.Fatalf("started %v", h.detached)
			}
		})
	}
}

func TestCARefreshReleasesAClaimWhenStartingFails(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	old, _ := caLists(t)
	connected(t, dir, "", old)
	f := h.factory()
	f.StartDetached = func(...string) error { return errors.New("cannot start") }
	if code := Run(t.Context(), f, []string{"version"}); code != 0 || h.stderr.Len() != 0 {
		t.Fatalf("a failed start showed in the command: exit %d, %q", code, h.stderr)
	}
	if !testSchedule(t).claim() {
		t.Fatal("a failed start kept its claim")
	}
}

// Two agents that share a home, each with its own folder for agent.env, do
// not take each other's turn.
func TestCARefreshIsScheduledForEachPlace(t *testing.T) {
	sessionHome(t)
	if err := testSchedule(t).record(true); err != nil {
		t.Fatal(err)
	}
	if testSchedule(t).due() {
		t.Fatal("due right after a refresh")
	}
	t.Setenv(sessionenv.HomeVar, filepath.Join(t.TempDir(), "another"))
	if !testSchedule(t).due() {
		t.Fatal("another place's refresh counted for this one")
	}
}
