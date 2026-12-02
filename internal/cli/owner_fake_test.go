package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
)

// The owner fixtures: what a person signed in with testKey sees.

var (
	fixVaults = []api.Vault{
		{ID: "vlt_1", Name: "Personal", Slug: new("personal"), Personal: true, ItemCount: 2, AgentCount: 1, MemberCount: 1, CreatedAt: "2026-11-01T10:00:00Z"},
		{ID: "vlt_2", Name: "Production", Slug: new("production"), ItemCount: 1, AgentCount: 0, MemberCount: 3, CreatedAt: "2026-11-02T10:00:00Z", LastUsedAt: new("2026-11-30T10:00:00Z")},
		{ID: "vlt_3", Name: "Shared", Slug: new("shared-a"), CreatedAt: "2026-11-03T10:00:00Z"},
		{ID: "vlt_4", Name: "Shared", Slug: new("shared-b"), CreatedAt: "2026-11-04T10:00:00Z"},
	}
	fixItems = []api.Item{
		{ID: "itm_1", VaultID: "vlt_1", Kind: "app", Name: "GitHub", Service: new("github"), Hosts: []string{"api.github.com"}, State: "working",
			PermissionSummary: &api.PermissionSummary{Allow: 3, Ask: 1}, Enabled: true, Version: 1, CreatedAt: "2026-11-05T10:00:00Z", RotatedAt: "2026-11-05T10:00:00Z"},
		{ID: "itm_2", VaultID: "vlt_1", Kind: "api_key", Name: "Stripe", Hosts: []string{"api.stripe.com"}, State: "working",
			Enabled: true, Version: 2, CreatedAt: "2026-11-06T10:00:00Z", RotatedAt: "2026-11-07T10:00:00Z", SentAs: new("Authorization: Bearer ••••••••"), AddedBy: &api.ItemAuthor{Name: "Ada"}},
	}
	fixAgents = []api.Agent{
		{ID: "agt_1", Name: "laptop", VaultID: "vlt_1", Vault: &api.AgentVault{ID: "vlt_1", Name: "Personal", Personal: true}, Runtime: new("macos"),
			Kind: new("claude"), Status: "active", CreatedAt: "2026-11-08T10:00:00Z", LastSeenAt: new("2026-11-30T09:00:00Z"),
			CreatedBy: &api.AgentCreator{Via: "connect_token", Person: new("ada@example.com"), KeyName: new("CLI")}},
	}
	fixTokens = []api.ConnectToken{
		{ID: "ctk_1", VaultID: "vlt_2", Name: new("Release bot"), CreatedAt: "2026-11-30T10:00:00Z", ExpiresAt: "2026-11-30T10:15:00Z"},
	}
	fixKeys = []api.Key{
		{ID: "key_1", Name: "CLI", Permissions: []string{"vaults:read", "vaults:write"}, CreatedVia: "cli", CreatedAt: "2026-11-01T10:00:00Z", LastUsedAt: new("2026-12-01T09:00:00Z")},
	}
	fixMe = api.Me{
		User:          api.MeUser{ID: "usr_1", Email: "ada@example.com", Name: new("Ada")},
		Organizations: []api.MeOrganization{{ID: "org_1", Name: "Acme", Slug: "acme", Role: "owner"}},
		ActiveOrgID:   new("org_1"),
	}
	fixDemo = api.DemoSandbox{ID: "dsb_1", State: "connected", AgentID: "agt_9", AgentName: "demo-sandbox", VaultID: "vlt_1",
		Provider: "boat", CreatedAt: "2026-12-01T10:00:00Z", EndsAt: "2026-12-02T10:00:00Z"}
	fixDemoDesktop = api.DemoSandboxDesktop{URL: "https://box-1-desktop.on.boat.dev/stream.html?hostId=1#token=DESKTOPTOKEN",
		ExpiresAt: "2026-12-01T10:10:00Z"}
)

// testConnectToken is the value of a connect token the fake makes.
const testConnectToken = "oc_connect_fresh_TOKEN456"

// page answers a /v2 list: one page, no cursor.
func page[T any](w http.ResponseWriter, data []T) {
	if data == nil {
		data = []T{}
	}
	writeJSON(w, 200, map[string]any{"data": data, "nextCursor": nil})
}

func findBy[T any](list []T, match func(T) bool) (T, bool) {
	for _, v := range list {
		if match(v) {
			return v, true
		}
	}
	var zero T
	return zero, false
}

func notFound(w http.ResponseWriter) { writeV2Error(w, 404, "not_found", "Not found.") }

// serveOwner makes the fake answer the owner routes for testKey, from the
// fixtures. Writes answer as the API does, without changing the fixtures.
func (f *fakeAPI) serveOwner() {
	mux := http.NewServeMux()
	handle := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, bearer(testKey, h)) }
	body := func(r *http.Request) map[string]any {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}

	handle("GET /v2/me", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, fixMe) })
	handle("GET /v1/user", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, fixMe.User) })

	handle("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) { page(w, fixVaults) })
	handle("POST /v2/vaults", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 201, api.Vault{ID: "vlt_new", Name: body(r)["name"].(string), Slug: new("new"), MemberCount: 1, CreatedAt: "2026-12-01T10:00:00Z"})
	})
	handle("GET /v2/vaults/{id}", func(w http.ResponseWriter, r *http.Request) {
		if v, ok := findBy(fixVaults, func(v api.Vault) bool { return v.ID == r.PathValue("id") }); ok {
			writeJSON(w, 200, v)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/vaults/{id}", func(w http.ResponseWriter, r *http.Request) {
		v, ok := findBy(fixVaults, func(v api.Vault) bool { return v.ID == r.PathValue("id") })
		if !ok {
			notFound(w)
			return
		}
		v.Name = body(r)["name"].(string)
		writeJSON(w, 200, v)
	})
	handle("DELETE /v2/vaults/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "vlt_1" {
			writeV2Error(w, 409, "conflict", "Your personal vault cannot be deleted.")
			return
		}
		w.WriteHeader(204)
	})

	handle("GET /v2/vaults/{id}/items", func(w http.ResponseWriter, r *http.Request) {
		var out []api.Item
		for _, it := range fixItems {
			if it.VaultID == r.PathValue("id") {
				it.SentAs, it.AddedBy = nil, nil // detail fields
				out = append(out, it)
			}
		}
		page(w, out)
	})
	handle("POST /v2/vaults/{id}/items", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		it := api.Item{ID: "itm_new", VaultID: r.PathValue("id"), Kind: b["kind"].(string), State: "working", Enabled: true, Version: 1,
			Hosts: []string{}, CreatedAt: "2026-12-01T10:00:00Z", RotatedAt: "2026-12-01T10:00:00Z"}
		if name, ok := b["name"].(string); ok {
			it.Name = name
		}
		if host, ok := b["hostPattern"].(string); ok {
			it.Hosts = []string{host}
		}
		writeJSON(w, 201, it)
	})
	handle("GET /v2/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		if it, ok := findBy(fixItems, func(it api.Item) bool { return it.ID == r.PathValue("id") }); ok {
			writeJSON(w, 200, it)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		it, ok := findBy(fixItems, func(it api.Item) bool { return it.ID == r.PathValue("id") })
		if !ok {
			notFound(w)
			return
		}
		b := body(r)
		if name, ok := b["name"].(string); ok {
			it.Name = name
		}
		if vault, ok := b["vaultId"].(string); ok {
			it.VaultID = vault
		}
		writeJSON(w, 200, it)
	})
	handle("DELETE /v2/items/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })

	handle("GET /v2/agents", func(w http.ResponseWriter, r *http.Request) {
		var out []api.Agent
		for _, a := range fixAgents {
			if v := r.URL.Query().Get("vault"); v == "" || v == a.VaultID {
				out = append(out, a)
			}
		}
		page(w, out)
	})
	handle("GET /v2/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if a, ok := findBy(fixAgents, func(a api.Agent) bool { return a.ID == r.PathValue("id") }); ok {
			writeJSON(w, 200, a)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		a, ok := findBy(fixAgents, func(a api.Agent) bool { return a.ID == r.PathValue("id") })
		if !ok {
			notFound(w)
			return
		}
		a.Name = body(r)["name"].(string)
		writeJSON(w, 200, a)
	})
	handle("DELETE /v2/agents/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })

	handle("GET /v2/vaults/{id}/connect-tokens", func(w http.ResponseWriter, r *http.Request) {
		var out []api.ConnectToken
		for _, t := range fixTokens {
			if t.VaultID == r.PathValue("id") {
				out = append(out, t)
			}
		}
		page(w, out)
	})
	handle("POST /v2/vaults/{id}/connect-tokens", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		t := api.CreatedConnectToken{ConnectToken: api.ConnectToken{ID: "ctk_new", VaultID: r.PathValue("id"),
			CreatedAt: "2026-12-01T10:00:00Z", ExpiresAt: "2026-12-01T10:15:00Z"}, Token: testConnectToken}
		if name, ok := b["name"].(string); ok {
			t.Name = &name
		}
		writeJSON(w, 201, t)
	})
	handle("DELETE /v2/vaults/{id}/connect-tokens/{tid}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })

	handle("GET /v2/keys", func(w http.ResponseWriter, _ *http.Request) { page(w, fixKeys) })
	handle("GET /v2/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		if k, ok := findBy(fixKeys, func(k api.Key) bool { return k.ID == r.PathValue("id") }); ok {
			writeJSON(w, 200, k)
			return
		}
		notFound(w)
	})
	handle("DELETE /v2/keys/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })

	// The person's demo sandbox is running; a command answers what it ran.
	handle("POST /v2/demo-sandbox", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, fixDemo) })
	handle("GET /v2/demo-sandbox", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, fixDemo) })
	handle("DELETE /v2/demo-sandbox", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	handle("POST /v2/demo-sandbox/desktop", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, fixDemoDesktop)
	})
	handle("POST /v2/demo-sandbox/exec", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, api.DemoSandboxExec{Stdout: "ran: " + body(r)["command"].(string) + "\n"})
	})

	f.mu.Lock()
	defer f.mu.Unlock()
	f.owner = mux
}

// ownerHarness is a harness signed in as the fixtures' person.
func ownerHarness(t *testing.T) *harness {
	t.Helper()
	agentEnv(t)
	h := newHarness(t)
	h.key = testKey
	h.api.serveOwner()
	return h
}

// writes are the calls a run made that change something.
func (f *fakeAPI) writes() []recorded {
	var out []recorded
	for _, c := range f.allCalls() {
		if c.Method != http.MethodGet {
			out = append(out, c)
		}
	}
	return out
}

// mustNotContain fails when any output holds one of secrets.
func (h *harness) mustNotContain(secrets ...string) {
	h.t.Helper()
	for _, s := range secrets {
		if strings.Contains(h.stdout.String(), s) || strings.Contains(h.stderr.String(), s) {
			h.t.Fatalf("the output holds %q:\nstdout: %s\nstderr: %s", s, h.stdout, h.stderr)
		}
	}
}
