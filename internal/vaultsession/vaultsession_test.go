package vaultsession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"

func session(vault string, ttl time.Duration) Session {
	return Session{
		AgentID: "agt_1", VaultID: vault, Credential: "oc_agent_canary_SECRET",
		ExpiresAt: time.Now().Add(ttl).UTC().Truncate(time.Second),
		Gateway:   Gateway{Address: "gw.example.com:443", Scheme: "https"}, CAPEM: testPEM,
	}
}

func minter(n *atomic.Int32, s Session) func(context.Context) (Session, error) {
	return func(context.Context) (Session, error) {
		n.Add(1)
		return s, nil
	}
}

func TestGetReusesAFreshSession(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "https://api.example.com", TokenID: "tok1", Vault: "Personal"}
	var n atomic.Int32
	for range 3 {
		got, err := st.Get(context.Background(), k, Options{}, minter(&n, session("vlt_1", time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		if got.VaultID != "vlt_1" || got.Key != k {
			t.Fatalf("got %v", got)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("minted %d times, want 1", n.Load())
	}
	info, err := os.Stat(filepath.Join(st.dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", info.Mode().Perm())
	}
}

func TestGetMintsWhenNearExpiryOrExpired(t *testing.T) {
	for name, ttl := range map[string]time.Duration{"near expiry": 4 * time.Minute, "expired": -time.Minute} {
		t.Run(name, func(t *testing.T) {
			st := NewStore(t.TempDir())
			k := Key{API: "a", TokenID: "t", Vault: "v"}
			if err := st.put(Session{Key: k, Credential: "oc_agent_old", ExpiresAt: time.Now().Add(ttl)}); err != nil {
				t.Fatal(err)
			}
			var n atomic.Int32
			got, err := st.Get(context.Background(), k, Options{}, minter(&n, session("vlt_new", time.Hour)))
			if err != nil {
				t.Fatal(err)
			}
			if n.Load() != 1 || got.VaultID != "vlt_new" {
				t.Fatalf("minted %d, got %v", n.Load(), got)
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
	if _, err := st.Get(context.Background(), Key{API: "a", TokenID: "t", Vault: "New"}, Options{}, minter(&n, session("vlt_1", time.Hour))); err != nil {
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

func TestConcurrentCallersMintOnce(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "a", TokenID: "t", Vault: "v"}
	var n atomic.Int32
	mint := func(context.Context) (Session, error) {
		n.Add(1)
		time.Sleep(50 * time.Millisecond)
		return session("vlt_1", time.Hour), nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Go(func() {
			if _, err := NewStore(st.dir).Get(context.Background(), k, Options{}, mint); err != nil {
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
		t.Fatalf("minted %d times, want 1", n.Load())
	}
}

func TestGetPassesTheMintErrorAndStoresNothing(t *testing.T) {
	st := NewStore(t.TempDir())
	boom := errors.New("boom")
	_, err := st.Get(context.Background(), Key{Vault: "v"}, Options{}, func(context.Context) (Session, error) { return Session{}, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	if len(st.read().Sessions) != 0 {
		t.Fatal("a failed mint stored a session")
	}
}

func TestClear(t *testing.T) {
	st := NewStore(t.TempDir())
	if err := st.Clear(); err != nil {
		t.Fatalf("clearing nothing: %v", err)
	}
	if err := st.put(session("vlt_1", time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(st.dir, FileName)); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
}

func TestTokenID(t *testing.T) {
	for key, want := range map[string]string{
		"oc_key_abc123_SECRETPART": "abc123",
		"oc_key_person_KEY123":     "person",
		"oc_key_nosecret":          "",
		"oc_agent_x_y":             "",
		"":                         "",
	} {
		if got := TokenID(key); got != want {
			t.Errorf("TokenID(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestStringHidesTheCredential(t *testing.T) {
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
		"credential": func(s *Session) { s.Credential = "nope" },
		"scheme":     func(s *Session) { s.Gateway.Scheme = "ftp" },
		"address":    func(s *Session) { s.Gateway.Address = "x:1@evil:2" },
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
		if _, err := st.Get(context.Background(), k, Options{Alias: ref}, minter(&n, session("vlt_1", time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("minted %d times, want 1", n.Load())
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
	if _, err := st.Get(context.Background(), old, Options{Alias: "Team"}, minter(&n, session("vlt_old", -time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.VaultOf("a", "t", "Team"); ok {
		t.Fatal("an alias with no fresh session was found")
	}
	if _, err := st.Get(context.Background(), Key{API: "a", TokenID: "t", Vault: "vlt_new"}, Options{Alias: "Team"}, minter(&n, session("vlt_new", time.Hour))); err != nil {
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

// put stores e as a mint would, with no alias.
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
	if err := st.Drop(k, "oc_agent_other"); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup(k); !ok {
		t.Fatal("a session with another credential was dropped")
	}
	if err := st.Drop(k, e.Credential); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Lookup(k); ok {
		t.Fatal("the refused session was kept")
	}
}

// Get hands back no session holding the credential the caller renews.
func TestGetAvoidsTheHeldCredential(t *testing.T) {
	st := NewStore(t.TempDir())
	k := Key{API: "a", TokenID: "t", Vault: "vlt_1"}
	held := session("vlt_1", time.Hour)
	held.Key = k
	if err := st.put(held); err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	next := session("vlt_1", time.Hour)
	next.Credential = "oc_agent_next"
	got, err := st.Get(context.Background(), k, Options{Avoid: held.Credential}, minter(&n, next))
	if err != nil || got.Credential != "oc_agent_next" || n.Load() != 1 {
		t.Fatalf("got %v (%v), %d mints", got, err, n.Load())
	}
}
