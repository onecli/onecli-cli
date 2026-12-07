package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/vaultsession"
)

var sessionVaults = []api.Vault{
	{ID: "vlt_1", Name: "Personal", Slug: new("personal")},
	{ID: "vlt_2", Name: "Production", Slug: new("production")},
}

// sessionHarness is a person signed in with testKey and no agent
// credential, in an empty working folder, against an API that serves the
// vaults and mints sessions with the agent credential testCred.
func sessionHarness(t *testing.T, vaults []api.Vault) *harness {
	t.Helper()
	agentEnv(t)
	t.Chdir(t.TempDir())
	h := newHarness(t)
	h.key = testKey
	h.api.on("GET /v2/vaults", bearer(testKey, func(w http.ResponseWriter, r *http.Request) {
		data := vaults
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n < len(data) {
			data = data[:n]
		}
		page(w, data)
	}))
	for _, v := range vaults {
		h.api.on("GET /v2/vaults/"+v.ID, bearer(testKey, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, v) }))
		h.api.on("POST /v2/vaults/"+v.ID+"/sessions", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 201, map[string]any{
				"agentId": "agt_s", "vaultId": v.ID, "credential": testCred,
				"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				"gateway":   map[string]any{"address": "gw.example.com:10255", "scheme": "http"},
			})
		}))
	}
	return h
}

// minted is the vault ids sessions were asked for, in order.
func (h *harness) minted() []string {
	var ids []string
	for _, c := range h.api.allCalls() {
		if c.Method == "POST" && strings.HasSuffix(c.Path, "/sessions") {
			ids = append(ids, strings.Split(c.Path, "/")[3])
		}
	}
	return ids
}

func TestSessionVaultResolutionOrder(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) []string // returns extra args
		want  string
	}{
		{"only vault", func(*testing.T) []string { return nil }, "vlt_1"},
		{"config default", func(t *testing.T) []string {
			if err := config.SetConfigValue("vault", "production"); err != nil {
				t.Fatal(err)
			}
			return nil
		}, "vlt_2"},
		{"project file beats config", func(t *testing.T) []string {
			_ = config.SetConfigValue("vault", "personal")
			wd, _ := os.Getwd()
			writeFile(t, filepath.Join(wd, projectFileName), `{"vault":"Production"}`)
			sub := filepath.Join(wd, "a", "b")
			_ = os.MkdirAll(sub, 0o755)
			t.Chdir(sub)
			return nil
		}, "vlt_2"},
		{"env beats project file", func(t *testing.T) []string {
			wd, _ := os.Getwd()
			writeFile(t, filepath.Join(wd, projectFileName), `{"vault":"personal"}`)
			t.Setenv(vaultEnvVar, "vlt_2")
			return nil
		}, "vlt_2"},
		{"flag beats env", func(t *testing.T) []string {
			t.Setenv(vaultEnvVar, "vlt_2")
			return []string{"--vault", "Personal"}
		}, "vlt_1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vaults := sessionVaults
			if tc.name == "only vault" {
				vaults = sessionVaults[:1]
			}
			h := sessionHarness(t, vaults)
			args := append([]string{"items"}, tc.setup(t)...)
			h.ok(args...)
			if got := h.minted(); len(got) != 1 || got[0] != tc.want {
				t.Fatalf("minted %v, want [%s]", got, tc.want)
			}
			if !strings.Contains(h.stderr.String(), "Using vault ") {
				t.Fatalf("stderr %q does not say the vault", h.stderr)
			}
			if strings.Contains(h.stdout.String(), "Using vault") {
				t.Fatal("the vault note went to stdout")
			}
		})
	}
}

func TestSessionSeveralVaultsWithNoOneToAskIsAConflict(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "items")
	if !strings.Contains(e.Error, "Personal (vlt_1)") || !strings.Contains(e.Action, "onecli vaults use") {
		t.Fatalf("error %+v", e)
	}
	if len(h.minted()) != 0 {
		t.Fatal("minted with no vault chosen")
	}
}

func TestSessionPickerAtATerminal(t *testing.T) {
	h := sessionHarness(t, sessionVaults).terminal()
	h.in = "2\n"
	h.ok("items")
	if got := h.minted(); len(got) != 1 || got[0] != "vlt_2" {
		t.Fatalf("minted %v", got)
	}
	if !strings.Contains(h.stderr.String(), "onecli vaults use production --here") {
		t.Fatalf("no tip: %q", h.stderr)
	}
}

// With agent.env here and no vault named, the agent's own credential is
// used as before, even when a key is stored.
func TestAgentModeUnchangedWithAgentEnv(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	_, dir := agentEnv(t)
	writeEnvFile(t, dir)
	h.ok("status")
	if len(h.minted()) != 0 {
		t.Fatal("a session was minted although an agent is connected")
	}
	if h.object()["credential_source"] == sessionCredentialSource {
		t.Fatalf("status = %s", h.stdout)
	}
}

func TestNoCredentialAndNoKeyNamesLogin(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	h.key = ""
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "items")
	if !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("action %q", e.Action)
	}
}

func TestSessionIsReusedWithNoCall(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	h.ok("exec", "--", "true")
	before := len(h.api.allCalls())
	h.ok("exec", "--", "true")
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("a reused session made calls: %+v", calls)
	}
	if n := len(h.api.callsTo("GET /v1/gateway/ca")); n != 1 {
		t.Fatalf("CA fetched %d times", n)
	}
	dir, _ := config.CredentialsDir()
	data, err := os.ReadFile(filepath.Join(dir, vaultsession.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), testKey) || strings.Contains(string(data), "KEY123") {
		t.Fatal("the sessions file holds the key")
	}
	info, _ := os.Stat(filepath.Join(dir, vaultsession.FileName))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
}

func TestSessionNearExpiryMintsAgain(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	dir, _ := config.CredentialsDir()
	writeFile(t, filepath.Join(dir, vaultsession.FileName), fmt.Sprintf(
		`{"sessions":[{"api":%q,"tokenId":"person","vault":"vlt_1","vaultId":"vlt_1","credential":%q,"expiresAt":%q,"gateway":{"address":"gw:1","scheme":"http"},"caPem":%q}],"aliases":[{"api":%[1]q,"tokenId":"person","ref":"*","vaultId":"vlt_1"}]}`,
		h.api.srv.URL, testCred, time.Now().Add(2*time.Minute).UTC().Format(time.RFC3339), testPEM))
	h.ok("items")
	if len(h.minted()) != 1 {
		t.Fatalf("minted %v, want one new session", h.minted())
	}
}

func TestExecSessionChildEnv(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	t.Setenv(agentenv.CredentialVar, "") // set in the shell, it must not pass on
	h.ok("exec", "--vault", "personal", "--", "env")
	env := h.stdout.String()
	if strings.Contains(env, testCred) || strings.Contains(env, agentenv.CredentialVar+"=") {
		t.Fatalf("the child got the credential:\n%s", env)
	}
	if !strings.Contains(env, "\n"+vaultEnvVar+"=vlt_1\n") {
		t.Fatalf("no ONECLI_VAULT:\n%s", env)
	}
	if !strings.Contains(env, "HTTPS_PROXY=http://onecli:") || !strings.Contains(env, "@127.0.0.1:") {
		t.Fatalf("proxy not at the local forwarder:\n%s", env)
	}
	if !strings.Contains(env, "SSL_CERT_FILE=") {
		t.Fatalf("no CA bundle:\n%s", env)
	}
}

func TestExecSessionDryRunMintsNothing(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	h.ok("exec", "--dry-run", "--vault", "Production", "--", "true")
	if len(h.minted()) != 0 {
		t.Fatal("a dry run minted a session")
	}
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["vault"] != "Production" {
		t.Fatalf("payload %v", payload)
	}
}

func TestStatusInASession(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	h.ok("status")
	got := h.object()
	if got["credential_source"] != sessionCredentialSource || got["expires_at"] == nil {
		t.Fatalf("status %v", got)
	}
	h.terminal()
	h.ok("status")
	if !strings.Contains(h.stdout.String(), "This is your sign-in, using vault") {
		t.Fatalf("status text %q", h.stdout)
	}
}

func TestSessionRefusedKeyTellsToLogin(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	h.api.on("POST /v2/vaults/vlt_1/sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 422, "validation_failed", "Your key stops in 2 minutes.")
	})
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "items")
	if !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("action %q", e.Action)
	}
}

func TestSessionRequestBody(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	t.Setenv("CLAUDECODE", "1")
	h.ok("items")
	c := h.api.callsTo("POST /v2/vaults/vlt_1/sessions")
	if len(c) != 1 || c[0].Body["kind"] != "claude" || c[0].Body["runtime"] == nil {
		t.Fatalf("calls %+v", c)
	}
	for k := range c[0].Body {
		if k != "host" && k != "runtime" && k != "kind" {
			t.Fatalf("unexpected field %q", k)
		}
	}
}

func TestVaultsUse(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	h.ok("vaults", "use", "Production")
	if got := config.DefaultVault(); got != "production" {
		t.Fatalf("config vault %q", got)
	}
	h.ok("vaults", "use", "vlt_1", "--here")
	wd, _ := os.Getwd()
	var p map[string]string
	data, _ := os.ReadFile(filepath.Join(wd, projectFileName))
	if json.Unmarshal(data, &p) != nil || p["vault"] != "personal" {
		t.Fatalf(".onecli.json = %s", data)
	}
	h.ok("vaults", "use", "--unset", "--here")
	if _, err := os.Stat(filepath.Join(wd, projectFileName)); !os.IsNotExist(err) {
		t.Fatal(".onecli.json was left")
	}
	h.ok("vaults", "use", "--unset")
	if config.DefaultVault() != "" {
		t.Fatal("config vault was left")
	}
	h.ok("vaults", "use", "Production", "--dry-run")
	if config.DefaultVault() != "" {
		t.Fatal("a dry run saved")
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "use")
}

func TestLogoutAndLoginClearSessions(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	h.ok("items")
	dir, _ := config.CredentialsDir()
	path := filepath.Join(dir, vaultsession.FileName)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	h.ok("logout")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("logout left the sessions")
	}
}

// stubGatewaySession is a session harness whose sessions name a stand-in
// gateway. It answers "through-gateway" and keeps the Proxy-Authorization
// it last got. It skips the test where curl is not installed.
func stubGatewaySession(t *testing.T) (*harness, *atomic.Value) {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	seen := &atomic.Value{}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, "through-gateway")
	}))
	t.Cleanup(gw.Close)
	h := sessionHarness(t, sessionVaults[:1])
	h.api.on("POST /v2/vaults/vlt_1/sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{
			"agentId": "agt_s", "vaultId": "vlt_1", "credential": testCred,
			"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			"gateway":   map[string]any{"address": gw.Listener.Addr().String(), "scheme": "http"},
		})
	})
	return h, seen
}

// End to end: the command's call goes through the forwarder, which adds
// the session's credential on the way to the gateway.
func TestExecSessionCallReachesTheGatewayWithTheCredential(t *testing.T) {
	h, seen := stubGatewaySession(t)
	h.ok("exec", "--", "curl", "-s", "http://example.com/x")
	if h.stdout.String() != "through-gateway" {
		t.Fatalf("stdout %q", h.stdout)
	}
	if seen.Load() != localproxy.BasicAuth(gatewayUser, testCred) {
		t.Fatalf("gateway saw %v", seen.Load())
	}
}

// With --item in a session, the forwarder sends the session's credential
// with the item's proxy user name, once the session's items hold it.
func TestExecSessionItemReachesTheGatewayAsTheItem(t *testing.T) {
	h, seen := stubGatewaySession(t)
	h.ok("exec", "--item", "itm_1", "--", "curl", "-s", "http://example.com/x")
	if h.stdout.String() != "through-gateway" {
		t.Fatalf("stdout %q", h.stdout)
	}
	if seen.Load() != localproxy.BasicAuth(agentenv.ItemProxyUser("itm_1"), testCred) {
		t.Fatalf("gateway saw %v", seen.Load())
	}

	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "--item", "itm_9", "--", "curl", "-s", "http://example.com/x")
}

func TestExecSessionItemDryRunMintsNothing(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	h.ok("exec", "--dry-run", "--vault", "Production", "--item", "itm_1", "--", "true")
	if len(h.minted()) != 0 {
		t.Fatal("a dry run minted a session")
	}
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["item"] != "itm_1" {
		t.Fatalf("payload %v", payload)
	}
}

// A vault named by its name or slug is found in the list, with no request
// for it by id that would fail (and be audited) first. A slug wins over a
// name another vault has.
func TestVaultResolutionMakesNoFailingRequest(t *testing.T) {
	vaults := []api.Vault{
		{ID: "vlt_1", Name: "team", Slug: new("personal")},
		{ID: "vlt_2", Name: "Team", Slug: new("team")},
	}
	for ref, want := range map[string]string{"Team": "vlt_2", "team": "vlt_2", "vlt_1": "vlt_1"} {
		t.Run(ref, func(t *testing.T) {
			h := sessionHarness(t, vaults)
			h.ok("items", "--vault", ref)
			if got := h.minted(); len(got) != 1 || got[0] != want {
				t.Fatalf("minted %v, want [%s]", got, want)
			}
			for _, c := range h.api.allCalls() {
				if c.Method == "GET" && strings.HasPrefix(c.Path, "/v2/vaults/") {
					t.Fatalf("asked for a vault by id: %s", c.Path)
				}
			}
		})
	}
}

// A vault's name, id and slug share one session, and once each was used, a
// warm command with any of them makes no call.
func TestSessionNameIDAndSlugShareOneCredential(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	refs := []string{"Personal", "vlt_1", "personal"}
	for _, ref := range refs {
		h.ok("exec", "--vault", ref, "--", "true")
	}
	if got := h.minted(); len(got) != 1 {
		t.Fatalf("minted %v, want one session", got)
	}
	before := len(h.api.allCalls())
	for _, ref := range refs {
		h.ok("exec", "--vault", ref, "--", "true")
	}
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("a warm command made calls: %+v", calls)
	}
}

// countingMints makes each session the API mints carry its own credential,
// oc_agent_test_N, against gateway gw (host:port), and counts them.
func countingMints(h *harness, vault, gw string) *atomic.Int32 {
	var n atomic.Int32
	h.api.on("POST /v2/vaults/"+vault+"/sessions", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{
			"agentId": "agt_s", "vaultId": vault, "credential": "oc_agent_test_" + strconv.Itoa(int(n.Add(1))),
			"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			"gateway":   map[string]any{"address": gw, "scheme": "http"},
		})
	}))
	return &n
}

// heldSource is a run's session source holding sess, as a forwarder does.
func heldSource(t *testing.T, h *harness, sess vaultsession.Session) *sessionSource {
	t.Helper()
	src, err := h.factory().newSessionSource(testKey, "vlt_1")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName, src.cur = sess.VaultID, sess.VaultName, sess
	return src
}

// Long runs whose session runs low at the same time renew through the
// cache: they end on one new credential, not one each.
func TestRunsRenewingTogetherShareOneCredential(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	n := countingMints(h, "vlt_1", "gw.example.com:10255")
	h.ok("exec", "--vault", "vlt_1", "--", "true")
	dir, _ := config.CredentialsDir()
	st := vaultsession.NewStore(dir)
	low, ok := st.Lookup(vaultsession.Key{API: h.api.srv.URL, TokenID: "person", Vault: "vlt_1"})
	if !ok {
		t.Fatal("no session cached")
	}
	low.ExpiresAt = time.Now().Add(3 * time.Minute)
	srcs := make([]*sessionSource, 4)
	for i := range srcs {
		srcs[i] = heldSource(t, h, low)
	}
	got := make([]string, len(srcs))
	var wg sync.WaitGroup
	for i, src := range srcs {
		wg.Go(func() {
			sess, err := src.Session(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			got[i] = sess.Credential
		})
	}
	wg.Wait()
	if n.Load() != 2 {
		t.Fatalf("minted %d sessions, want the first and one renewal", n.Load())
	}
	for _, c := range got {
		if c != "oc_agent_test_2" {
			t.Fatalf("credentials %v, want all oc_agent_test_2", got)
		}
	}
}

// A credential the gateway refuses is replaced once: dropped from the
// cache, a new one minted, and the call tried again. The same credential
// refused again, or another within 30 seconds, is not replaced again.
func TestRefusedCredentialIsReplacedOnce(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	n := countingMints(h, "vlt_1", "gw.example.com:10255")
	src, err := h.factory().newSessionSource(testKey, "vlt_1")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID = "vlt_1"
	first, err := src.Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	refused := localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Credential)}
	if !src.Refused(refused) {
		t.Fatal("a refused credential was not replaced")
	}
	second, _ := src.Session(context.Background())
	if n.Load() != 2 || second.Credential == first.Credential {
		t.Fatalf("minted %d, still %s", n.Load(), second.Credential)
	}
	if cached, _ := src.cached(); cached.Credential != second.Credential {
		t.Fatal("the cache still holds the refused credential")
	}
	// A call that still had the old credential is tried with the new one.
	if !src.Refused(refused) {
		t.Fatal("a call with the replaced credential was not tried again")
	}
	// The new one refused at once: not replaced again within 30 seconds.
	if src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, second.Credential)}) || n.Load() != 2 {
		t.Fatalf("replaced again at once: %d mints", n.Load())
	}
}

// When the key stopped working, the forwarder says so once on stderr and
// refuses calls from then on with no more calls to the API.
func TestRefusedWithAStoppedKeyStopsWithOneLine(t *testing.T) {
	h := sessionHarness(t, sessionVaults[:1])
	countingMints(h, "vlt_1", "gw.example.com:10255")
	src, err := h.factory().newSessionSource(testKey, "Personal")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName = "vlt_1", "Personal"
	var warn strings.Builder
	src.warn = &warn
	first, err := src.Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h.api.on("POST /v2/vaults/vlt_1/sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 401, "unauthorized", "This key was revoked.")
	})
	if src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Credential)}) {
		t.Fatal("tried again with no credential")
	}
	before := len(h.api.allCalls())
	for range 3 {
		if _, err := src.Upstream(context.Background()); err == nil {
			t.Fatal("a call went through after the sign-in stopped")
		}
	}
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("kept calling the API: %+v", calls)
	}
	if got := warn.String(); got != "onecli: your sign-in stopped working for vault Personal: run onecli login\n" {
		t.Fatalf("stderr %q", got)
	}
}

// A server from before vault sessions answers 404 for a vault the CLI just
// found: that is said plainly, with what to do.
func TestOldServerSaysItCannotStartASession(t *testing.T) {
	h := sessionHarness(t, sessionVaults)
	h.api.on("POST /v2/vaults/vlt_1/sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 404, map[string]any{"error": "No route for POST /v2/vaults/vlt_1/sessions.", "code": "NOT_FOUND"})
	})
	e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "--vault", "Personal", "--", "true")
	if e.Error != "this OneCLI server can't start a vault session yet" ||
		e.Action != "update the server, or connect an agent with 'onecli connect'" {
		t.Fatalf("error %+v", e)
	}
}
