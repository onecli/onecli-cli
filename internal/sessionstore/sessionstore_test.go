package sessionstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/ownerfs"
)

// checkMode fails the test unless path has exactly mode, or on Windows,
// which keeps no mode, unless its access list lets in nobody but its owner.
func checkMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if err := ownerfs.CheckOwnerOnly(path); err != nil {
			t.Error(err)
		}
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("%s: mode %04o, want %04o", filepath.Base(path), got, mode)
	}
}

const testPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"

func session(vault string, ttl time.Duration) Session {
	return Session{
		SessionID: "ses_1", VaultID: vault, Token: "oc_agent_canary_SECRET",
		ExpiresAt: time.Now().Add(ttl).UTC().Truncate(time.Second),
		Gateway:   Gateway{Address: "gw.example.com:443", Scheme: "https"}, CAPEM: testPEM,
	}
}

func starter(n *atomic.Int32, s Session) func(context.Context, Session) (Session, error) {
	return func(context.Context, Session) (Session, error) {
		n.Add(1)
		return s, nil
	}
}

func TestGetReusesAFreshSession(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "https://api.example.com", TokenID: "tok1", Vault: "Team"}
	var n atomic.Int32
	for range 3 {
		got, err := st.Get(t.Context(), k, Options{}, starter(&n, session("vlt_1", time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		if got.VaultID != "vlt_1" || got.Key != k {
			t.Fatalf("got %v", got)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("started %d times, want 1", n.Load())
	}
	checkMode(t, filepath.Join(st.dir, FileName), 0o600)
}

func TestGetStartsWhenNearExpiryOrExpired(t *testing.T) {
	for name, ttl := range map[string]time.Duration{"near expiry": 4 * time.Minute, "expired": -time.Minute} {
		t.Run(name, func(t *testing.T) {
			st := NewStore(t.TempDir())
			k := Key{API: "a", TokenID: "t", Vault: "v"}
			if err := st.put(Session{Key: k, Token: "oc_agent_old", ExpiresAt: time.Now().Add(ttl)}); err != nil {
				t.Fatal(err)
			}
			var n atomic.Int32
			got, err := st.Get(t.Context(), k, Options{}, starter(&n, session("vlt_new", time.Hour)))
			if err != nil {
				t.Fatal(err)
			}
			if n.Load() != 1 || got.VaultID != "vlt_new" {
				t.Fatalf("started %d, got %v", n.Load(), got)
			}
			if len(st.read().Sessions) != 1 {
				t.Fatalf("the old session was kept: %d sessions", len(st.read().Sessions))
			}
		})
	}
}

func TestSaveDropsExpiredSessionsAndKeepsOthers(t *testing.T) {
	st := NewStore(t.TempDir())
	other := session("vlt_2", time.Hour)
	other.Key = Key{API: "a", TokenID: "t", Vault: "Other"}
	stale := session("vlt_3", -time.Hour)
	stale.Key = Key{API: "a", TokenID: "t", Vault: "Stale"}
	for _, s := range []Session{other, stale} {
		if err := st.put(s); err != nil {
			t.Fatal(err)
		}
	}
	var n atomic.Int32
	if _, err := st.Get(t.Context(), Key{API: "a", TokenID: "t", Vault: "New"}, Options{}, starter(&n, session("vlt_1", time.Hour))); err != nil {
		t.Fatal(err)
	}
	var vaults []string
	for _, s := range st.read().Sessions {
		vaults = append(vaults, s.Vault)
	}
	if strings.Join(vaults, ",") != "Other,New" {
		t.Fatalf("stored %v, want Other,New", vaults)
	}
}

func TestConcurrentCallersStartOnce(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "a", TokenID: "t", Vault: "v"}
	var n atomic.Int32
	start := func(context.Context, Session) (Session, error) {
		n.Add(1)
		// A real wait, on purpose: the stores are told apart by a lock on
		// a real file, and the start must last long enough for the other
		// nine to reach it.
		time.Sleep(50 * time.Millisecond)
		return session("vlt_1", time.Hour), nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Go(func() {
			if _, err := NewStore(st.dir).Get(t.Context(), k, Options{}, start); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if n.Load() != 1 {
		t.Fatalf("started %d times, want 1", n.Load())
	}
}

func TestGetPassesTheStartErrorAndStoresNothing(t *testing.T) {
	st := NewStore(t.TempDir())
	boom := errors.New("boom")
	_, err := st.Get(t.Context(), Key{Vault: "v"}, Options{}, func(context.Context, Session) (Session, error) { return Session{}, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	if len(st.read().Sessions) != 0 {
		t.Fatal("a failed start stored a session")
	}
}

func TestClear(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.Clear(t.Context()); err != nil {
		t.Fatalf("clearing nothing: %v", err)
	}
	if err := st.put(session("vlt_1", time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.Clear(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(st.dir, FileName)); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
}

// A change that read the sessions before a sign-out does not write them back
// after it.
func TestClearIsNotUndoneByAChangeInFlight(t *testing.T) {
	st := NewStore(t.TempDir())
	sess := session("vlt_1", time.Hour)
	if err := st.put(sess); err != nil {
		t.Fatal(err)
	}
	cleared := make(chan error, 1)
	if err := st.change(t.Context(), func(*file) bool {
		go func() { cleared <- NewStore(st.dir).Clear(t.Context()) }()
		// Time for a Clear that takes no lock to remove the file.
		time.Sleep(100 * time.Millisecond)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-cleared; err != nil {
		t.Fatal(err)
	}
	if n := len(st.read().Sessions); n != 0 {
		t.Fatalf("%d sessions came back after the sign-out", n)
	}
}

func TestClearRemovesTheSessionsWhenTheLockDoesNotCome(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.put(session("vlt_1", time.Hour)); err != nil {
		t.Fatal(err)
	}
	unlock, err := st.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := st.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(st.read().Sessions); n != 0 {
		t.Fatalf("a sign-out left %d sessions", n)
	}
}

func TestTokenID(t *testing.T) {
	for key, want := range map[string]string{
		"oc_key_abc123_SECRETPART": "abc123",
		"oc_key_person_KEY123":     "person",
		"oc_key_nosecret":          "",
		"oc_auth_def456_SECRET":    "def456",
		"oc_auth_nosecret":         "",
		"oc_agent_x_y":             "",
		"":                         "",
	} {
		if got := TokenID(key); got != want {
			t.Errorf("TokenID(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestStringHidesTheToken(t *testing.T) {
	s := session("vlt_1", time.Hour)
	for _, text := range []string{s.String(), s.GoString()} {
		if strings.Contains(text, "SECRET") {
			t.Fatalf("credential shown: %s", text)
		}
	}
}

func TestCheck(t *testing.T) {
	ok := session("vlt_1", time.Hour)
	if err := ok.Check(); err != nil {
		t.Fatalf("a good session failed: %v", err)
	}
	bad := map[string]func(*Session){
		"credential": func(s *Session) { s.Token = "nope" },
		"scheme":     func(s *Session) { s.Gateway.Scheme = "ftp" },
		"ca":         func(s *Session) { s.CAPEM = "" },
		"expiry":     func(s *Session) { s.ExpiresAt = time.Time{} },
	}
	for name, mutate := range bad {
		s := ok
		mutate(&s)
		if s.Check() == nil {
			t.Errorf("%s: a bad session passed", name)
		}
	}
}

// A vault's id, name and slug share one session: it is filed by the
// vault's id, and each reference typed is remembered for it, so the next
// command finds it with no call.
func TestAliasesShareOneSession(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	var n atomic.Int32
	for _, ref := range []string{"Team", "vlt_1", "team-slug", Implicit} {
		if _, err := st.Get(t.Context(), k, Options{Alias: ref}, starter(&n, session("vlt_1", time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("started %d times, want 1", n.Load())
	}
	for _, ref := range []string{"Team", "vlt_1", "team-slug", Implicit} {
		if e, ok := st.VaultOf("a", "t", ref); !ok || e.VaultID != "vlt_1" {
			t.Fatalf("%s: VaultOf = %v %v", ref, e, ok)
		}
	}
	if _, ok := st.VaultOf("a", "other-key", "Team"); ok {
		t.Fatal("another key's alias was found")
	}
	if _, ok := st.VaultOf("a", "t", "Nope"); ok {
		t.Fatal("an unknown reference was found")
	}
}

// An alias is forgotten with its vault's last session, so a name that now
// means another vault is looked up again.
func TestAliasGoesWithItsSession(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	old := Key{API: "a", TokenID: "t", Vault: "vlt_old"}
	if _, err := st.Get(t.Context(), old, Options{Alias: "Team"}, starter(&n, session("vlt_old", -time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.VaultOf("a", "t", "Team"); ok {
		t.Fatal("an alias with no fresh session was found")
	}
	if _, err := st.Get(t.Context(), Key{API: "a", TokenID: "t", Vault: "vlt_new"}, Options{Alias: "Team"}, starter(&n, session("vlt_new", time.Hour))); err != nil {
		t.Fatal(err)
	}
	if e, ok := st.VaultOf("a", "t", "Team"); !ok || e.VaultID != "vlt_new" {
		t.Fatalf("VaultOf = %v %v", e, ok)
	}
	if strings.Count(string(must(os.ReadFile(filepath.Join(st.dir, FileName)))), `"ref": "Team"`) != 1 {
		t.Fatal("the alias was stored twice")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// put stores e as a start would, with no alias.
func (s *Store) put(e Session) error { return s.save(s.read(), e, "") }

// Drop removes a session only while it holds the refused credential.
func TestDropOnlyTheRefusedCredential(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	e := session("vlt_1", time.Hour)
	e.Key = k
	if err := st.put(e); err != nil {
		t.Fatal(err)
	}
	if err := st.Drop(t.Context(), k, "oc_agent_other"); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup(k); !ok {
		t.Fatal("a session with another credential was dropped")
	}
	if err := st.Drop(t.Context(), k, e.Token); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup(k); ok {
		t.Fatal("the refused session was kept")
	}
}

// Get hands back no session holding the token the caller renews.
func TestGetAvoidsTheRefusedToken(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	held := session("vlt_1", time.Hour)
	held.Key = k
	if err := st.put(held); err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	next := session("vlt_1", time.Hour)
	next.Token = "oc_agent_next"
	got, err := st.Get(t.Context(), k, Options{Avoid: held.Token}, starter(&n, next))
	if err != nil || got.Token != "oc_agent_next" || n.Load() != 1 {
		t.Fatalf("got %v (%v), %d starts", got, err, n.Load())
	}
}

// A session that runs low but is still live is handed to start, to extend
// rather than replace. One that ran out, or the one to avoid, is not.
func TestGetHandsTheLiveSessionToStart(t *testing.T) {
	k := Key{API: "a", TokenID: "t", Vault: "v"}
	low := session("vlt_1", 4*time.Minute)
	low.Key = k
	for name, tc := range map[string]struct {
		stored Session
		avoid  string
		want   string
	}{
		"running low": {stored: low, want: low.Token},
		"to avoid":    {stored: low, avoid: low.Token},
		"ran out":     {stored: Session{Key: k, Token: "oc_agent_old", ExpiresAt: time.Now().Add(-time.Minute)}},
	} {
		t.Run(name, func(t *testing.T) {
			st := NewStore(t.TempDir())
			if err := st.put(tc.stored); err != nil {
				t.Fatal(err)
			}
			var got Session
			extended := session("vlt_1", time.Hour)
			if _, err := st.Get(t.Context(), k, Options{Avoid: tc.avoid}, func(_ context.Context, stale Session) (Session, error) {
				got = stale
				return extended, nil
			}); err != nil {
				t.Fatal(err)
			}
			if got.Token != tc.want {
				t.Fatalf("start was handed %v, want the token %q", got, tc.want)
			}
		})
	}
}

// A stored session with no token is never used, nor listed.
func TestASessionWithNoTokenIsNotUsed(t *testing.T) {
	st := NewStore(t.TempDir())
	old := `{"sessions":[{"api":"a","tokenId":"t","vault":"v","vaultId":"v","expiresAt":"2999-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(st.dir, FileName), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup(Key{API: "a", TokenID: "t", Vault: "v"}); ok {
		t.Fatal("a session with no token was used")
	}
	if len(st.All()) != 0 {
		t.Fatal("a session with no token is listed as live")
	}
}

// The credentials folder is made for its owner alone: the sessions file
// in it holds tokens.
func TestTheFolderIsMadePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not Unix modes on Windows")
	}
	dir := filepath.Join(t.TempDir(), "credentials")
	st := NewStore(dir)
	var n atomic.Int32
	k := Key{API: "https://api.example.com", TokenID: "tok1", Vault: "Team"}
	if _, err := st.Get(t.Context(), k, Options{}, starter(&n, session("vlt_1", time.Hour))); err != nil {
		t.Fatal(err)
	}
	checkMode(t, dir, 0o700)
}

// Forget removes a vault's session whatever its token, with what was
// remembered for the vault. Another vault's stays.
func TestForgetRemovesTheSessionAndItsAliases(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	gone, kept := Key{API: "a", TokenID: "t", Vault: "vlt_old"}, Key{API: "a", TokenID: "t", Vault: "vlt_new"}
	for k, alias := range map[Key]string{gone: Implicit, kept: "team"} {
		if _, err := st.Get(t.Context(), k, Options{Alias: alias}, starter(&n, session(k.Vault, time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Forget(t.Context(), gone); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup(gone); ok {
		t.Fatal("the session was kept")
	}
	if _, ok := st.VaultOf("a", "t", Implicit); ok {
		t.Fatal("the vault is still remembered")
	}
	if e, ok := st.VaultOf("a", "t", "team"); !ok || e.VaultID != "vlt_new" {
		t.Fatalf("the other vault's session: %v, %t", e, ok)
	}
}

// Follow records when a session was checked against its vault and which
// services it has seen, for the session that holds the token only. A
// check that learned nothing keeps what was seen before, and one that
// was not made records nothing.
func TestFollowRecordsTheCheckOfTheSessionWithTheToken(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	sess, err := st.Get(t.Context(), k, Options{}, starter(&n, session("vlt_1", time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	seen := []string{"svc_1", "svc_2"}
	records := func(at time.Time, seen []string) func(Session) (time.Time, []string) {
		return func(Session) (time.Time, []string) { return at, seen }
	}
	if err := st.Follow(t.Context(), k, "oc_agent_another", records(at, seen)); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Lookup(k); !got.ServicesSyncedAt.IsZero() || got.SeenServices != nil {
		t.Fatalf("another token's check was recorded: %v, %v", got.ServicesSyncedAt, got.SeenServices)
	}
	if err := st.Follow(t.Context(), k, sess.Token, records(at, seen)); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Lookup(k); !got.ServicesSyncedAt.Equal(at) || !slices.Equal(got.SeenServices, seen) {
		t.Fatalf("recorded %v and %v, want %v and %v", got.ServicesSyncedAt, got.SeenServices, at, seen)
	}
	later := at.Add(time.Second)
	if err := st.Follow(t.Context(), k, sess.Token, records(later, nil)); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Lookup(k); !got.ServicesSyncedAt.Equal(later) || !slices.Equal(got.SeenServices, seen) {
		t.Fatalf("a check that learned nothing recorded %v and %v", got.ServicesSyncedAt, got.SeenServices)
	}
	if err := st.Follow(t.Context(), k, sess.Token, records(time.Time{}, []string{"svc_9"})); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Lookup(k); !got.ServicesSyncedAt.Equal(later) || !slices.Equal(got.SeenServices, seen) {
		t.Fatalf("no check recorded %v and %v", got.ServicesSyncedAt, got.SeenServices)
	}
}

// Checks that race take turns: each is handed the session as the one
// before left it, so none records over what another has seen.
func TestFollowHandsEachCheckWhatTheOneBeforeStored(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	sess, err := st.Get(t.Context(), k, Options{}, starter(&n, session("vlt_1", time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	const checks = 20
	var wg sync.WaitGroup
	for i := range checks {
		wg.Go(func() {
			_ = NewStore(st.dir).Follow(t.Context(), k, sess.Token, func(stored Session) (time.Time, []string) {
				return time.Now(), append(slices.Clone(stored.SeenServices), fmt.Sprintf("svc_%d", i))
			})
		})
	}
	wg.Wait()
	if got, _ := st.Lookup(k); len(got.SeenServices) != checks {
		t.Fatalf("%d checks left %d services seen: %v", checks, len(got.SeenServices), got.SeenServices)
	}
}

// A start runs under the lock, and may take as long as the server does.
// Whatever needs the lock meanwhile waits for it only until its context
// ends, and is done as usual once the start is over.
func TestTheLockIsWaitedForOnlyUntilTheContextEnds(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	sess, err := st.Get(t.Context(), k, Options{}, starter(&n, session("vlt_1", time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	// Another command starts a session of another vault, slowly.
	const hang = 5 * time.Second
	starting, stop, started := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(started)
		_, _ = NewStore(st.dir).Get(context.Background(), Key{API: "a", TokenID: "t", Vault: "vlt_2"}, Options{},
			func(context.Context, Session) (Session, error) {
				close(starting)
				select {
				case <-stop:
				case <-time.After(hang):
				}
				return Session{}, errors.New("stopped")
			})
	}()
	<-starting
	over := sync.OnceFunc(func() { close(stop); <-started })
	t.Cleanup(over)

	seen := func(Session) (time.Time, []string) { return time.Now(), []string{"svc_1"} }
	calls := map[string]func(context.Context) error{
		"Follow": func(ctx context.Context) error { return st.Follow(ctx, k, sess.Token, seen) },
		"Forget": func(ctx context.Context) error { return st.Forget(ctx, k) },
		"Drop":   func(ctx context.Context) error { return st.Drop(ctx, k, sess.Token) },
		"Get": func(ctx context.Context) error {
			_, err := st.Get(ctx, Key{API: "a", TokenID: "t", Vault: "vlt_3"}, Options{}, starter(&n, session("vlt_3", time.Hour)))
			return err
		},
	}
	start := time.Now()
	for name, call := range calls {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		err := call(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: got %v while a start held the lock, want the context's error", name, err)
		}
	}
	if took := time.Since(start); took >= hang/2 {
		t.Fatalf("four calls with 100ms each waited %s for the lock", took)
	}
	if got, ok := st.Lookup(k); !ok || got.SeenServices != nil || n.Load() != 1 {
		t.Fatalf("a call that gave up changed the stored session: %v (found %v), %d starts", got.SeenServices, ok, n.Load())
	}

	over()
	if err := st.Follow(t.Context(), k, sess.Token, seen); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Lookup(k); !slices.Equal(got.SeenServices, []string{"svc_1"}) {
		t.Fatalf("after the start was over the check recorded %v", got.SeenServices)
	}
}

func TestReplaceCAOnlyForTheSessionThatWasRead(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	k, other := Key{API: "a", TokenID: "t", Vault: "vlt_1"}, Key{API: "a", TokenID: "t", Vault: "vlt_2"}
	sess := must(st.Get(t.Context(), k, Options{Alias: "team"}, starter(&n, session("vlt_1", time.Hour))))
	must(st.Get(t.Context(), other, Options{}, starter(&n, session("vlt_2", time.Hour))))

	if err := st.ReplaceCA(t.Context(), k, "oc_agent_another", testPEM, "new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Lookup(k); got.CAPEM != testPEM {
		t.Fatal("a session whose token changed meanwhile was given the certificates")
	}
	if err := st.ReplaceCA(t.Context(), k, sess.Token, testPEM, "new"); err != nil {
		t.Fatal(err)
	}
	// A slower refresh that read testPEM too brings an older answer.
	if err := st.ReplaceCA(t.Context(), k, sess.Token, testPEM, "older"); err != nil {
		t.Fatal(err)
	}
	if got, ok := st.VaultOf("a", "t", "team"); !ok || got.CAPEM != "new" || got.Token != sess.Token {
		t.Fatalf("the certificates were not replaced, or the session was changed: %v, %v", got, ok)
	}
	if got, _ := st.Lookup(other); got.CAPEM != testPEM {
		t.Fatal("another vault's session was given the certificates")
	}

	before := must(os.Stat(st.path()))
	if err := st.ReplaceCA(t.Context(), k, sess.Token, "new", "new"); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, must(os.Stat(st.path()))) {
		t.Fatal("the same certificates were written again")
	}
}

func TestReplaceCALosesNoOtherChange(t *testing.T) {
	st := NewStore(t.TempDir())
	var n atomic.Int32
	const vaults = 10
	keys := make([]Key, vaults)
	for i := range keys {
		vault := fmt.Sprintf("vlt_%d", i)
		keys[i] = Key{API: "a", TokenID: "t", Vault: vault}
		must(st.Get(t.Context(), keys[i], Options{}, starter(&n, session(vault, time.Hour))))
	}
	var wg sync.WaitGroup
	for _, k := range keys {
		token := session("", 0).Token
		wg.Go(func() { _ = NewStore(st.dir).ReplaceCA(t.Context(), k, token, testPEM, "new") })
		wg.Go(func() {
			_ = NewStore(st.dir).Follow(t.Context(), k, token, func(Session) (time.Time, []string) {
				return time.Now(), []string{"svc_1"}
			})
		})
	}
	wg.Wait()
	for _, k := range keys {
		if got, ok := st.Lookup(k); !ok || got.CAPEM != "new" || len(got.SeenServices) != 1 {
			t.Errorf("%s lost a change: %v, services %v", k.Vault, ok, got.SeenServices)
		}
	}
}
