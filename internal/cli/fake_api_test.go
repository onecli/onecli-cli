package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
)

// The owner fixtures: what a person signed in with testKey sees.

var (
	fixVaults = []api.Vault{
		{ID: "vlt_1", Name: "Team", Slug: new("team"), ServiceCount: 2, SessionCount: 1, MemberCount: 1, CreatedAt: "2026-11-01T10:00:00Z", CanManage: true},
		{ID: "vlt_2", Name: "Production", Slug: new("production"), ServiceCount: 1, SessionCount: 0, MemberCount: 3, CreatedAt: "2026-11-02T10:00:00Z", LastUsedAt: new("2026-11-30T10:00:00Z"), CanManage: true},
		{ID: "vlt_3", Name: "Shared", Slug: new("shared-a"), CreatedAt: "2026-11-03T10:00:00Z"},
		{ID: "vlt_4", Name: "Shared", Slug: new("shared-b"), CreatedAt: "2026-11-04T10:00:00Z"},
	}
	// The password managers paired with each vault. The one of vlt_2 has
	// the name of a service there: that word names neither. A session can
	// list a Bitwarden, and never a 1Password.
	fixSources = map[string][]api.Source{
		"vlt_1": {
			{ID: "src_1", Provider: "bitwarden", Name: new("Team passwords"), Status: "paired", SessionsCanList: new(true), CreatedAt: "2026-11-08T10:00:00Z"},
			{ID: "src_2", Provider: "onepassword", Status: "paired", SessionsCanList: new(false), CreatedAt: "2026-11-09T10:00:00Z"},
		},
		"vlt_2": {
			{ID: "src_3", Provider: "bitwarden", Name: new("Gmail work"), Status: "paired", SessionsCanList: new(true), CreatedAt: "2026-11-08T10:00:00Z"},
			{ID: "src_4", Provider: "bitwarden", Status: "paired", SessionsCanList: new(true), CreatedAt: "2026-11-08T10:00:00Z"},
		},
	}
	fixServices = []api.Service{
		{ID: "svc_1", VaultID: "vlt_1", Kind: "app", Name: "GitHub", App: new("github"), Hosts: []string{"api.github.com"}, State: "ready",
			PermissionSummary: &api.PermissionSummary{Allow: 3, Ask: 1}, Enabled: true, Version: 1, CreatedAt: "2026-11-05T10:00:00Z", RotatedAt: "2026-11-05T10:00:00Z"},
		{ID: "svc_2", VaultID: "vlt_1", Kind: "api_key", Name: "Stripe", Hosts: []string{"api.stripe.com"}, State: "ready",
			Enabled: true, Version: 2, CreatedAt: "2026-11-06T10:00:00Z", RotatedAt: "2026-11-07T10:00:00Z", SentAs: new("Authorization: Bearer ••••••••"), AddedBy: &api.ServiceAuthor{Name: "Ada"}},
		// Two accounts of one app, and two keys for one host: neither the
		// app nor the host names one service.
		{ID: "svc_3", VaultID: "vlt_2", Kind: "app", Name: "Gmail work", App: new("gmail"), Hosts: []string{"gmail.googleapis.com"}, State: "ready", Enabled: true},
		{ID: "svc_4", VaultID: "vlt_2", Kind: "app", Name: "Gmail home", App: new("gmail"), Hosts: []string{"gmail.googleapis.com"}, State: "ready", Enabled: true},
	}
	fixSessions = []api.AgentSession{
		{ID: "ses_1", Name: "laptop", VaultID: "vlt_1", Vault: &api.SessionVault{ID: "vlt_1", Name: "Team"}, Runtime: new("macos"),
			Kind: new("claude"), Status: "live", CreatedAt: "2026-11-08T10:00:00Z", ExpiresAt: new("2026-12-08T10:00:00Z"), LastUsedAt: new("2026-11-30T09:00:00Z"),
			StartedBy:    &api.SessionStarter{Via: "key", Person: new("ada@example.com"), KeyName: new("CLI")},
			Services:     []api.SessionService{{ID: "svc_1", Kind: "app", Name: "GitHub", App: new("github")}},
			ServiceCount: 1},
		{ID: "ses_2", Name: "old run", VaultID: "vlt_2", Vault: &api.SessionVault{ID: "vlt_2", Name: "Production"},
			Status: "ended", CreatedAt: "2026-11-09T10:00:00Z", EndedAt: new("2026-11-10T10:00:00Z"),
			StartedBy: &api.SessionStarter{Via: "dashboard", Person: new("ada@example.com")}},
		// One this computer's identity started: the only one its auth key
		// is shown.
		{ID: "ses_4", Name: "claude · ada-mbp", VaultID: "vlt_1", Vault: &api.SessionVault{ID: "vlt_1", Name: "Team"}, Runtime: new("macos"),
			Kind: new("claude"), Status: "live", CreatedAt: "2026-12-01T08:00:00Z", ExpiresAt: new("2026-12-08T10:00:00Z"),
			StartedBy: &api.SessionStarter{Via: "identity", Person: new("ada@example.com"),
				Identity: &api.StarterIdentity{ID: "idn_2", Name: "ada-mbp", Kind: api.IdentityKindComputer}},
			Services:     []api.SessionService{{ID: "svc_1", Kind: "app", Name: "GitHub", App: new("github")}},
			ServiceCount: 1},
	}
	// The identities: one of the vault Team, the person's own computer
	// (the identity of testAuthKey), and a computer of someone else who can
	// use that vault, which the person sees and cannot change.
	fixIdentities = []api.Identity{
		{ID: "idn_1", Kind: api.IdentityKindVault, Name: "ci-runner", Description: new("Runs the nightly agents"), VaultID: new("vlt_1"),
			CanChange: true, CreatedAt: "2026-11-20T10:00:00Z", LastUsedAt: new("2026-12-01T03:00:00Z"), AuthKeyCount: 1, LiveSessionCount: 0,
			CreatedBy: &api.IdentityAuthor{Person: new("ada@example.com")}},
		{ID: "idn_2", Kind: api.IdentityKindComputer, Name: "ada-mbp", Owner: &api.IdentityOwner{ID: "usr_1", Name: new("Ada"), Email: "ada@example.com"},
			CanChange: true, CreatedAt: "2026-11-21T10:00:00Z", LastUsedAt: new("2026-12-01T08:00:00Z"), AuthKeyCount: 1, LiveSessionCount: 1,
			CreatedBy: &api.IdentityAuthor{Person: new("ada@example.com")}},
		{ID: "idn_3", Kind: api.IdentityKindComputer, Name: "grace-laptop", Owner: &api.IdentityOwner{ID: "usr_2", Name: new("Grace"), Email: "grace@example.com"},
			CreatedAt: "2026-11-22T10:00:00Z", AuthKeyCount: 1, CreatedBy: &api.IdentityAuthor{Person: new("grace@example.com")}},
	}
	fixAuthKeys = map[string][]api.AuthKey{
		"idn_1": {{ID: "akey_1", Name: "nightly", CreatedAt: "2026-11-20T10:00:00Z", ExpiresAt: "2027-02-18T10:00:00Z", LastUsedAt: new("2026-12-01T03:00:00Z")}},
		"idn_2": {{ID: "akey_2", Name: "onecli login", CreatedAt: "2026-11-21T10:00:00Z", ExpiresAt: "2027-02-19T10:00:00Z"}},
	}
	fixOrganization = api.SelfOrganization{ID: "org_1", Name: "Acme", Slug: "acme"}
	// identityKeys says which identity each auth key the fake knows is of.
	identityKeys = map[string]string{testAuthKey: "idn_2", testVaultAuthKey: "idn_1", testVaultAuthKeyNext: "idn_1"}
	fixRequests  = []api.AccessRequest{
		{ID: "req_1", VaultID: "vlt_1", SessionID: "ses_1", SessionName: "laptop", Kind: "service",
			Service: &api.SessionService{ID: "svc_2", Kind: "api_key", Name: "Stripe"}, Reason: new("to read invoices"), Status: "pending",
			URL: "https://app.example.com/v/vlt_1?request=req_1", CreatedAt: "2026-12-01T10:00:00Z", ExpiresAt: "2026-12-01T10:15:00Z"},
		{ID: "req_2", VaultID: "vlt_1", SessionID: "ses_1", SessionName: "laptop", Kind: "time", MoreSeconds: new(7200), Status: "pending",
			URL: "https://app.example.com/v/vlt_1?request=req_2", CreatedAt: "2026-12-01T10:01:00Z", ExpiresAt: "2026-12-01T10:16:00Z"},
		{ID: "req_3", VaultID: "vlt_2", SessionID: "ses_9", SessionName: "ci", Kind: "service", Wanted: new("gmail"), Status: "pending",
			URL: "https://app.example.com/v/vlt_2?request=req_3", CreatedAt: "2026-12-01T10:02:00Z", ExpiresAt: "2026-12-01T10:17:00Z"},
	}
	fixKeys = []api.Key{
		{ID: "key_1", Name: "CLI", Permissions: []string{"manage"}, CreatedVia: "cli_login", CreatedAt: "2026-11-01T10:00:00Z", LastUsedAt: new("2026-12-01T09:00:00Z"), AuthKeyCount: 2},
	}
	fixMe = api.Me{
		User:          api.MeUser{ID: "usr_1", Email: "ada@example.com", Name: new("Ada")},
		Organizations: []api.MeOrganization{{ID: "org_1", Name: "Acme", Slug: "acme", Role: "owner"}},
		ActiveOrgID:   new("org_1"),
	}
	fixDemo = api.DemoSandbox{ID: "dsb_1", State: "connected", SessionID: "ses_9", SessionName: "demo-sandbox", VaultID: "vlt_1",
		Provider: "boat", CreatedAt: "2026-12-01T10:00:00Z", EndsAt: "2026-12-02T10:00:00Z"}
	fixDemoDesktop = api.DemoSandboxDesktop{URL: "https://box-1-desktop.on.boat.dev/stream.html?hostId=1#token=DESKTOPTOKEN",
		ExpiresAt: "2026-12-01T10:10:00Z"}
	fixGateway = api.Gateway{Address: "gw.example.com:10255", Scheme: "http"}
)

// sessionCanary is the token of a session the fake starts: a canary, to
// assert it shows where it must and nowhere else.
const sessionCanary = "oc_agent_fresh_CANARY456"

// testVaultAuthKey is an auth key of the vault's identity ci-runner, made
// in the dashboard: testAuthKey is the one onecli login made for this
// computer.
const testVaultAuthKey = "oc_auth_cirunner_AUTH456"

// testVaultAuthKeyNext is a second auth key of ci-runner, live beside the
// first: an identity holds several at once.
const testVaultAuthKeyNext = "oc_auth_cirunner_NEXT654"

// authKeyCanary is the auth key the fake makes: a canary too.
const authKeyCanary = "oc_auth_fresh_CANARY789"

// The reasons of a refusal, as the API spells them.
const (
	wireIdentityNotAllowed = "identity_not_allowed"
	wireIdentityPaused     = "identity_paused"
)

// callerIdentity is the identity of the auth key a call carries, if the
// fake knows that key.
func callerIdentity(r *http.Request) (api.Identity, bool) {
	id, ok := identityKeys[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		return api.Identity{}, false
	}
	return findBy(fixIdentities, func(i api.Identity) bool { return i.ID == id })
}

// asPerson serves a route only a person may call: testKey. An auth key is
// refused with the API's 403, and anything else with a 401.
func asPerson(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := callerIdentity(r); ok {
			writeV2Error(w, 403, "forbidden", "An identity cannot do this.", map[string]string{"issue": wireIdentityNotAllowed})
			return
		}
		bearer(testKey, next)(w, r)
	}
}

// asPersonOrIdentity serves a route the API lets an identity call, for an
// identity: the vault reads and the agent session routes.
func asPersonOrIdentity(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := callerIdentity(r); ok {
			next(w, r)
			return
		}
		bearer(testKey, next)(w, r)
	}
}

// asIdentity serves a route only an auth key may call.
func asIdentity(next func(http.ResponseWriter, *http.Request, api.Identity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		me, ok := callerIdentity(r)
		if !ok {
			writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			return
		}
		next(w, r, me)
	}
}

// startedByCaller reports whether the caller may see the session a: a
// person sees every one, an identity only the ones it started.
func startedByCaller(r *http.Request, a api.AgentSession) bool {
	me, ok := callerIdentity(r)
	if !ok {
		return true
	}
	return a.StartedBy != nil && a.StartedBy.Identity != nil && a.StartedBy.Identity.ID == me.ID
}

// signInAnswer is the one ok answer of the sign-in poll, as the API
// has it. apiKey "" is a use-only sign-in: api_key is null.
func signInAnswer(apiKey, authKey string) string {
	answer := map[string]any{"status": "ok", "api_key": nil, "api_key_expires_at": nil,
		"auth_key": authKey, "auth_key_expires_at": "2027-03-09T10:00:00Z",
		"identity": map[string]any{"id": "idn_2", "name": "ada-mbp"}, "workspace_id": "org_1"}
	if apiKey != "" {
		answer["api_key"], answer["api_key_expires_at"] = apiKey, "2027-06-07T10:00:00Z"
	}
	data, _ := json.Marshal(answer)
	return string(data)
}

// page answers a /v2 list: one page, no cursor.
// notListableByAPI is the API's own words for a source no session can
// list, as seen on the live stack.
const notListableByAPI = "1Password is used through keys that point at it, so an agent session cannot list it."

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
// fixtures, and the routes an identity may call for the auth keys of
// identityKeys. Writes answer as the API does, without changing the
// fixtures.
func (f *fakeAPI) serveOwner() {
	mux := http.NewServeMux()
	handle := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, asPerson(h)) }
	// shared is a route an identity may call.
	shared := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, asPersonOrIdentity(h)) }
	body := func(r *http.Request) map[string]any {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}

	handle("GET /v2/me", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, fixMe) })
	shared("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) { page(w, fixVaults) })
	handle("POST /v2/vaults", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 201, api.Vault{ID: "vlt_new", Name: body(r)["name"].(string), Slug: new("new"), MemberCount: 1, CreatedAt: "2026-12-01T10:00:00Z"})
	})
	shared("GET /v2/vaults/{id}", func(w http.ResponseWriter, r *http.Request) {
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
	handle("DELETE /v2/vaults/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(204)
	})

	shared("GET /v2/vaults/{id}/services", func(w http.ResponseWriter, r *http.Request) {
		var out []api.Service
		for _, sv := range fixServices {
			if sv.VaultID == r.PathValue("id") {
				sv.SentAs, sv.AddedBy = nil, nil // detail fields
				out = append(out, sv)
			}
		}
		page(w, out)
	})
	shared("GET /v2/vaults/{id}/sources", func(w http.ResponseWriter, r *http.Request) {
		page(w, append([]api.Source{}, fixSources[r.PathValue("id")]...))
	})
	handle("POST /v2/vaults/{id}/services", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		sv := api.Service{ID: "svc_new", VaultID: r.PathValue("id"), Kind: b["kind"].(string), State: "ready", Enabled: true, Version: 1,
			Hosts: []string{}, CreatedAt: "2026-12-01T10:00:00Z", RotatedAt: "2026-12-01T10:00:00Z"}
		if name, ok := b["name"].(string); ok {
			sv.Name = name
		}
		if host, ok := b["hostPattern"].(string); ok {
			sv.Hosts = []string{host}
		}
		writeJSON(w, 201, sv)
	})
	handle("GET /v2/services/{id}", func(w http.ResponseWriter, r *http.Request) {
		if sv, ok := findBy(fixServices, func(sv api.Service) bool { return sv.ID == r.PathValue("id") }); ok {
			writeJSON(w, 200, sv)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/services/{id}", func(w http.ResponseWriter, r *http.Request) {
		sv, ok := findBy(fixServices, func(sv api.Service) bool { return sv.ID == r.PathValue("id") })
		if !ok {
			notFound(w)
			return
		}
		b := body(r)
		if name, ok := b["name"].(string); ok {
			sv.Name = name
		}
		if vault, ok := b["vaultId"].(string); ok {
			sv.VaultID = vault
		}
		writeJSON(w, 200, sv)
	})
	handle("DELETE /v2/services/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })

	session := func(r *http.Request) (api.AgentSession, bool) {
		return findBy(fixSessions, func(a api.AgentSession) bool { return a.ID == r.PathValue("id") && startedByCaller(r, a) })
	}
	shared("GET /v2/agent-sessions", func(w http.ResponseWriter, r *http.Request) {
		var out []api.AgentSession
		q := r.URL.Query()
		for _, a := range fixSessions {
			if v := q.Get("vault"); v != "" && v != a.VaultID {
				continue
			}
			if st := q.Get("status"); st != "" && st != a.Status {
				continue
			}
			if id := q.Get("identity"); id != "" && (a.StartedBy.Identity == nil || a.StartedBy.Identity.ID != id) {
				continue
			}
			if !startedByCaller(r, a) {
				continue
			}
			a.Services = nil // a list gives the count only
			out = append(out, a)
		}
		page(w, out)
	})
	// A started session has the services asked for ("all": the vault's),
	// lasts as long as asked (unsaid: one hour), and shows its token once.
	shared("POST /v2/agent-sessions", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		vault, _ := b["vaultId"].(string)
		a := api.AgentSession{ID: "ses_new", Name: "session-ab12", VaultID: vault, Status: "live", CreatedAt: "2026-12-01T10:00:00Z",
			StartedBy: &api.SessionStarter{Via: "key", Person: new("ada@example.com"), KeyName: new("CLI")}}
		if me, ok := callerIdentity(r); ok {
			// An identity's start: no copy of the answer is kept for it.
			if r.Header.Get("Idempotency-Key") != "" {
				writeV2Error(w, 400, "bad_request", "Idempotency-Key is not accepted on this call.")
				return
			}
			a.StartedBy = &api.SessionStarter{Via: "identity", Identity: &api.StarterIdentity{ID: me.ID, Name: me.Name, Kind: me.Kind}}
			if me.Owner != nil {
				a.StartedBy.Person = &me.Owner.Email
			}
		}
		if name, ok := b["name"].(string); ok {
			a.Name = name
		}
		want := func(id string) bool { return true }
		if ids, ok := b["services"].([]any); ok {
			want = func(id string) bool {
				for _, x := range ids {
					if x == id {
						return true
					}
				}
				return false
			}
		} else if b["services"] != "all" {
			writeV2Error(w, 422, "validation_failed", "services is required.")
			return
		}
		for _, sv := range fixServices {
			if sv.VaultID == vault && want(sv.ID) {
				a.Services = append(a.Services, api.SessionService{ID: sv.ID, Kind: sv.Kind, Name: sv.Name, App: sv.App})
			}
		}
		// A password manager the session was given is listed among its
		// services with the kind source, its provider as the app.
		given, _ := b["sourceIds"].([]any)
		for _, id := range given {
			if src, ok := findBy(fixSources[vault], func(s api.Source) bool { return s.ID == id }); ok && !*src.SessionsCanList {
				writeV2Error(w, 422, "validation_failed", notListableByAPI, map[string]string{"field": "sources", "issue": "source_not_listable"})
				return
			}
		}
		for _, id := range given {
			if src, ok := findBy(fixSources[vault], func(s api.Source) bool { return s.ID == id }); ok {
				a.Services = append(a.Services, api.SessionService{ID: src.ID, Kind: "source", Name: sourceLabel(src), App: new(src.Provider)})
			}
		}
		// The API's count is of that list: services and sources together.
		a.ServiceCount = len(a.Services)
		if b["noExpiry"] != true {
			seconds := 3600.0
			if n, ok := b["expiresIn"].(float64); ok {
				seconds = n
			}
			a.ExpiresAt = new(time.Now().Add(time.Duration(seconds) * time.Second).UTC().Format(time.RFC3339))
		}
		writeJSON(w, 201, api.StartedSession{AgentSession: a, Token: sessionCanary, Gateway: fixGateway})
	})
	shared("GET /v2/agent-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		if a, ok := session(r); ok {
			writeJSON(w, 200, a)
			return
		}
		notFound(w)
	})
	shared("PATCH /v2/agent-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		a, ok := session(r)
		switch {
		case !ok:
			notFound(w)
			return
		case a.Status != "live":
			writeV2Error(w, 409, "conflict", "This agent session has ended.")
			return
		}
		b := body(r)
		if name, ok := b["name"].(string); ok {
			a.Name = name
		}
		if n, ok := b["expiresIn"].(float64); ok {
			a.ExpiresAt = new(time.Now().Add(time.Duration(n) * time.Second).UTC().Format(time.RFC3339))
		}
		if b["noExpiry"] == true {
			a.ExpiresAt = nil
		}
		writeJSON(w, 200, a)
	})
	shared("DELETE /v2/agent-sessions/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	changeServices := func(w http.ResponseWriter, r *http.Request) {
		a, ok := session(r)
		sv, found := findBy(fixServices, func(sv api.Service) bool { return sv.ID == r.PathValue("sid") })
		src, source := findBy(fixSources[a.VaultID], func(s api.Source) bool { return s.ID == r.PathValue("sid") })
		switch {
		case ok && source && !*src.SessionsCanList && r.Method == http.MethodPut:
			writeV2Error(w, 422, "validation_failed", notListableByAPI, map[string]string{"field": "sources", "issue": "source_not_listable"})
		case !ok, !source && (!found || sv.VaultID != a.VaultID):
			notFound(w)
		case a.Status != "live":
			writeV2Error(w, 409, "conflict", "This agent session has ended.")
		default:
			w.WriteHeader(204)
		}
	}
	shared("PUT /v2/agent-sessions/{id}/services/{sid}", changeServices)
	shared("DELETE /v2/agent-sessions/{id}/services/{sid}", changeServices)

	handle("GET /v2/access-requests", func(w http.ResponseWriter, r *http.Request) {
		var out []api.AccessRequest
		for _, q := range fixRequests {
			if v := r.URL.Query().Get("vault"); v == "" || v == q.VaultID {
				out = append(out, q)
			}
		}
		page(w, out)
	})
	request := func(r *http.Request) (api.AccessRequest, bool) {
		return findBy(fixRequests, func(q api.AccessRequest) bool { return q.ID == r.PathValue("id") })
	}
	handle("GET /v2/access-requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		if q, ok := request(r); ok {
			writeJSON(w, 200, q)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/access-requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		q, ok := request(r)
		if !ok {
			notFound(w)
			return
		}
		b := body(r)
		q.Status, q.DecidedAt = "denied", new("2026-12-01T10:05:00Z")
		if b["decision"] == "allow" {
			q.Status = "allowed"
			if id, ok := b["serviceId"].(string); ok {
				if sv, ok := findBy(fixServices, func(sv api.Service) bool { return sv.ID == id }); ok {
					q.Service = &api.SessionService{ID: sv.ID, Kind: sv.Kind, Name: sv.Name, App: sv.App}
				}
			}
		}
		writeJSON(w, 200, q)
	})

	identity := func(r *http.Request) (api.Identity, bool) {
		// The identity POST /v2/vaults/{id}/identities answers with.
		if r.PathValue("id") == "idn_new" {
			return api.Identity{ID: "idn_new", Kind: api.IdentityKindVault, CanChange: true}, true
		}
		return findBy(fixIdentities, func(i api.Identity) bool { return i.ID == r.PathValue("id") })
	}
	handle("GET /v2/vaults/{id}/identities", func(w http.ResponseWriter, r *http.Request) {
		kind := r.URL.Query().Get("kind")
		if kind == "" {
			kind = api.IdentityKindVault
		}
		var out []api.Identity
		for _, i := range fixIdentities {
			// A vault's own identities, or the computers of the people
			// who can use it: here, everyone's.
			if i.Kind == kind && (i.VaultID == nil || *i.VaultID == r.PathValue("id")) {
				out = append(out, i)
			}
		}
		page(w, out)
	})
	// The body is strict: a field the route does not have is refused, so
	// nobody believes a computer was made.
	handle("POST /v2/vaults/{id}/identities", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		for field := range b {
			if field != "name" && field != "description" {
				writeV2Error(w, 422, "validation_failed", "Unknown field.", map[string]string{"field": field, "issue": "unknown_field"})
				return
			}
		}
		name, _ := b["name"].(string)
		if _, taken := findBy(fixIdentities, func(i api.Identity) bool { return i.Name == name && i.VaultID != nil }); taken {
			writeV2Error(w, 409, "conflict", "An identity of this vault already has this name.", map[string]string{"field": "name", "issue": issueNameTaken})
			return
		}
		i := api.Identity{ID: "idn_new", Kind: api.IdentityKindVault, Name: name, VaultID: new(r.PathValue("id")), CanChange: true,
			CreatedAt: "2026-12-01T10:00:00Z", CreatedBy: &api.IdentityAuthor{Person: new("ada@example.com"), KeyName: new("CLI")}}
		if d, ok := b["description"].(string); ok {
			i.Description = &d
		}
		writeJSON(w, 201, i)
	})
	handle("GET /v2/identities/{id}", func(w http.ResponseWriter, r *http.Request) {
		if i, ok := identity(r); ok {
			writeJSON(w, 200, i)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/identities/{id}", func(w http.ResponseWriter, r *http.Request) {
		i, ok := identity(r)
		switch {
		case !ok:
			notFound(w)
			return
		case !i.CanChange:
			writeV2Error(w, 403, "forbidden", "You cannot change this identity.")
			return
		}
		b := body(r)
		if name, ok := b["name"].(string); ok {
			i.Name = name
		}
		if d, ok := b["description"].(string); ok {
			i.Description = &d
		}
		if paused, ok := b["paused"].(bool); ok {
			i.Paused = paused
		}
		writeJSON(w, 200, i)
	})
	handle("DELETE /v2/identities/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := identity(r); !ok {
			notFound(w)
			return
		}
		w.WriteHeader(204)
	})
	handle("GET /v2/identities/{id}/auth-keys", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := identity(r); !ok {
			notFound(w)
			return
		}
		page(w, fixAuthKeys[r.PathValue("id")])
	})
	// The key comes back once, so no copy of the answer is kept: an
	// Idempotency-Key is refused. A computer's auth key is made by onecli
	// login alone.
	handle("POST /v2/identities/{id}/auth-keys", func(w http.ResponseWriter, r *http.Request) {
		i, ok := identity(r)
		b := body(r)
		days, hasDays := b["expiresInDays"].(float64)
		switch {
		case !ok:
			notFound(w)
		case r.Header.Get("Idempotency-Key") != "":
			writeV2Error(w, 400, "bad_request", "Idempotency-Key is not accepted on this call.")
		case i.Kind == api.IdentityKindComputer:
			writeV2Error(w, 409, "conflict", "A computer's auth key is made by onecli login.")
		case hasDays && (days < 1 || days > 365):
			writeV2Error(w, 422, "validation_failed", "expiresInDays must be 1 to 365.", map[string]string{"field": "expiresInDays", "issue": "out_of_range"})
		default:
			if !hasDays {
				days = 90
			}
			at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			writeJSON(w, 201, api.CreatedAuthKey{Key: authKeyCanary, AuthKey: api.AuthKey{ID: "akey_new", Name: b["name"].(string),
				CreatedAt: at.Format(time.RFC3339), ExpiresAt: at.AddDate(0, 0, int(days)).Format(time.RFC3339)}})
		}
	})
	handle("DELETE /v2/identities/{id}/auth-keys/{keyId}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := findBy(fixAuthKeys[r.PathValue("id")], func(k api.AuthKey) bool { return k.ID == r.PathValue("keyId") }); !ok {
			notFound(w)
			return
		}
		w.WriteHeader(204)
	})
	handle("GET /v2/computers", func(w http.ResponseWriter, _ *http.Request) {
		var out []api.Identity
		for _, i := range fixIdentities {
			if i.Owner != nil && i.Owner.ID == fixMe.User.ID {
				out = append(out, i)
			}
		}
		page(w, out)
	})
	// What an auth key learns about itself, and how it turns itself off:
	// only a computer's, which onecli login made.
	mux.HandleFunc("GET /v2/identity", asIdentity(func(w http.ResponseWriter, _ *http.Request, me api.Identity) {
		key := fixAuthKeys[me.ID][0]
		writeJSON(w, 200, api.Self{Identity: me, Organization: fixOrganization,
			AuthKey: api.SelfAuthKey{ID: key.ID, Name: key.Name, ExpiresAt: key.ExpiresAt}})
	}))
	mux.HandleFunc("DELETE /v2/identity/auth-key", asIdentity(func(w http.ResponseWriter, _ *http.Request, me api.Identity) {
		if me.Kind != api.IdentityKindComputer {
			writeV2Error(w, 409, "conflict", "This auth key was not made by onecli login.")
			return
		}
		w.WriteHeader(204)
	}))
	// The key of the fixtures was made by onecli login: it may turn itself off.
	handle("DELETE /v2/me/key", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })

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
	sessionHome(t)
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
