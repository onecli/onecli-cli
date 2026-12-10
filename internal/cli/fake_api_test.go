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
		// One this device started: the only one its device key is shown.
		{ID: "ses_4", Name: "claude · ada-mbp", VaultID: "vlt_1", Vault: &api.SessionVault{ID: "vlt_1", Name: "Team"}, Runtime: new("macos"),
			Kind: new("claude"), Status: "live", CreatedAt: "2026-12-01T08:00:00Z", ExpiresAt: new("2026-12-08T10:00:00Z"),
			StartedBy: &api.SessionStarter{Via: "identity", Person: new("ada@example.com"),
				Identity: &api.StarterIdentity{ID: "dev_1", Name: "ada-mbp", Kind: api.SelfKindDevice}},
			Services:     []api.SessionService{{ID: "svc_1", Kind: "app", Name: "GitHub", App: new("github")}},
			ServiceCount: 1},
	}
	// The machines of the vault Team: ci-runner (testVaultAuthKey)
	// and build-box (testAuthKey).
	fixMachines = []api.Machine{
		{ID: "mch_1", Name: "ci-runner", Description: new("Runs the nightly agents"), VaultID: "vlt_1",
			CanChange: true, CreatedAt: "2026-11-20T10:00:00Z", LastUsedAt: new("2026-12-01T03:00:00Z"), AuthKeyCount: 1, LiveSessionCount: 0,
			CreatedBy: &api.MachineAuthor{Person: new("ada@example.com")}},
		{ID: "mch_2", Name: "build-box", VaultID: "vlt_1",
			CanChange: true, CreatedAt: "2026-11-21T10:00:00Z", LastUsedAt: new("2026-12-01T08:00:00Z"), AuthKeyCount: 1, LiveSessionCount: 1,
			CreatedBy: &api.MachineAuthor{Person: new("ada@example.com")}},
	}
	fixAuthKeys = map[string][]api.AuthKey{
		"mch_1": {{ID: "akey_1", Name: "nightly", CreatedAt: "2026-11-20T10:00:00Z", ExpiresAt: "2027-02-18T10:00:00Z", LastUsedAt: new("2026-12-01T03:00:00Z")}},
		"mch_2": {{ID: "akey_2", Name: "First key", CreatedAt: "2026-11-21T10:00:00Z", ExpiresAt: "2027-02-19T10:00:00Z"}},
	}
	// The person's devices: this one (testDeviceKey), a use-only one
	// (testUseOnlyDeviceKey), one signed out, and two that share a name.
	fixDevices = []api.Device{
		{ID: "dev_1", Name: "ada-mbp", Organization: api.DeviceOrganization{ID: "org_1", Name: "Acme"}, AgentKind: new("claude"),
			Status: api.DeviceSignedIn, Manages: new(true), SignedInAt: new("2026-12-01T08:00:00Z"), ExpiresAt: new("2027-03-01T08:00:00Z"),
			LastUsedAt: new("2026-12-01T09:00:00Z"), LiveSessionCount: 1, CreatedAt: "2026-11-02T09:00:00Z"},
		{ID: "dev_2", Name: "ada-phone", Organization: api.DeviceOrganization{ID: "org_1", Name: "Acme"},
			Status: api.DeviceSignedIn, Manages: new(false), SignedInAt: new("2026-12-01T08:00:00Z"), ExpiresAt: new("2027-03-01T08:00:00Z"),
			CreatedAt: "2026-11-03T09:00:00Z"},
		{ID: "dev_3", Name: "old-laptop", Organization: api.DeviceOrganization{ID: "org_1", Name: "Acme"},
			Status: api.DeviceSignedOut, CreatedAt: "2026-10-01T09:00:00Z"},
		{ID: "dev_4", Name: "twin", Organization: api.DeviceOrganization{ID: "org_1", Name: "Acme"}, Status: api.DeviceSignedOut, CreatedAt: "2026-09-01T09:00:00Z"},
		{ID: "dev_5", Name: "twin", Organization: api.DeviceOrganization{ID: "org_1", Name: "Acme"}, Status: api.DeviceSignedOut, CreatedAt: "2026-09-02T09:00:00Z"},
	}
	fixOrganization = api.SelfOrganization{ID: "org_1", Name: "Acme", Slug: "acme"}
	// machineKeys says which machine each auth key the fake knows is of,
	// and deviceKeys which device each device key is of.
	machineKeys = map[string]string{testAuthKey: "mch_2", testVaultAuthKey: "mch_1", testVaultAuthKeyNext: "mch_1"}
	deviceKeys  = map[string]string{testDeviceKey: "dev_1", testUseOnlyDeviceKey: "dev_2"}
	fixRequests = []api.AccessRequest{
		{ID: "req_1", VaultID: "vlt_1", SessionID: "ses_1", SessionName: "laptop", Kind: "service",
			Service: &api.SessionService{ID: "svc_2", Kind: "api_key", Name: "Stripe"}, Reason: new("to read invoices"), Status: "pending",
			URL: "https://app.example.com/v/vlt_1?request=req_1", CreatedAt: "2026-12-01T10:00:00Z", ExpiresAt: "2026-12-01T10:15:00Z"},
		{ID: "req_2", VaultID: "vlt_1", SessionID: "ses_1", SessionName: "laptop", Kind: "time", MoreSeconds: new(7200), Status: "pending",
			URL: "https://app.example.com/v/vlt_1?request=req_2", CreatedAt: "2026-12-01T10:01:00Z", ExpiresAt: "2026-12-01T10:16:00Z"},
		{ID: "req_3", VaultID: "vlt_2", SessionID: "ses_9", SessionName: "ci", Kind: "service", Wanted: new("gmail"), Status: "pending",
			URL: "https://app.example.com/v/vlt_2?request=req_3", CreatedAt: "2026-12-01T10:02:00Z", ExpiresAt: "2026-12-01T10:17:00Z"},
	}
	fixKeys = []api.Key{
		{ID: "key_1", Name: "CLI", Permissions: []string{"manage"}, CreatedVia: "dashboard", CreatedAt: "2026-11-01T10:00:00Z", LastUsedAt: new("2026-12-01T09:00:00Z"), AuthKeyCount: 2},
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

// testVaultAuthKey is an auth key of the machine ci-runner, made
// in the dashboard.
const testVaultAuthKey = "oc_auth_cirunner_AUTH456"

// testVaultAuthKeyNext is a second auth key of ci-runner, live beside the
// first: a machine holds several at once.
const testVaultAuthKeyNext = "oc_auth_cirunner_NEXT654"

// authKeyCanary is the auth key the fake makes: a canary too.
const authKeyCanary = "oc_auth_fresh_CANARY789"

// The reasons of a refusal, as the API spells them.
const (
	wireIdentityNotAllowed = "identity_not_allowed"
	wireIdentityPaused     = "identity_paused"
	wireKeyPermission      = "key_permission"
)

// caller is who a call's key belongs to, when it is not a person's API
// key: a machine, or a device.
type caller struct {
	machine *api.Machine
	device  *api.Device
}

// id is the id of the identity the caller is.
func (c caller) id() string {
	if c.machine != nil {
		return c.machine.ID
	}
	return c.device.ID
}

// self is what GET /v2/identity answers the caller.
func (c caller) self() api.Self {
	if c.machine != nil {
		key := fixAuthKeys[c.machine.ID][0]
		return api.Self{Identity: api.SelfIdentity{ID: c.machine.ID, Kind: api.SelfKindMachine, Name: c.machine.Name, VaultID: new(c.machine.VaultID)},
			Organization: fixOrganization, Key: api.SelfKey{ID: key.ID, Name: key.Name, ExpiresAt: key.ExpiresAt}}
	}
	return api.Self{Identity: api.SelfIdentity{ID: c.device.ID, Kind: api.SelfKindDevice, Name: c.device.Name},
		Organization: fixOrganization, Key: api.SelfKey{ID: "k_" + c.device.ID, Name: "onecli login", ExpiresAt: *c.device.ExpiresAt}}
}

// callerOf is the machine or the device of the key a call carries, if
// the fake knows that key.
func callerOf(r *http.Request) (caller, bool) {
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if id, ok := machineKeys[key]; ok {
		m, found := findBy(fixMachines, func(m api.Machine) bool { return m.ID == id })
		return caller{machine: &m}, found
	}
	if id, ok := deviceKeys[key]; ok {
		d, found := findBy(fixDevices, func(d api.Device) bool { return d.ID == id })
		return caller{device: &d}, found
	}
	return caller{}, false
}

// asPerson serves a route a person may call: testKey, or a device key,
// which acts as its person. A machine's auth key is refused with the
// API's 403, a use-only device key on a change too (key_permission), and
// anything else with a 401.
func asPerson(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := callerOf(r)
		switch {
		case !ok:
			bearer(testKey, next)(w, r)
		case c.machine != nil:
			writeV2Error(w, 403, "forbidden", "A machine cannot do this.", map[string]string{"issue": wireIdentityNotAllowed})
		case r.Method != http.MethodGet && !*c.device.Manages:
			writeV2Error(w, 403, wireKeyPermission, "This key cannot manage.")
		default:
			next(w, r)
		}
	}
}

// asPersonOrIdentity serves a route the API lets a machine call too: the
// vault reads and the agent session routes.
func asPersonOrIdentity(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := callerOf(r); ok {
			next(w, r)
			return
		}
		bearer(testKey, next)(w, r)
	}
}

// asIdentity serves a route only a machine's or a device's key may call.
func asIdentity(next func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		me, ok := callerOf(r)
		if !ok {
			writeV2Error(w, 401, "unauthenticated", "Invalid API key or token.")
			return
		}
		next(w, r, me)
	}
}

// startedByCaller reports whether the caller may see the session a: a
// person sees every one, a machine or a device only the ones it started.
func startedByCaller(r *http.Request, a api.AgentSession) bool {
	me, ok := callerOf(r)
	if !ok {
		return true
	}
	return a.StartedBy != nil && a.StartedBy.Identity != nil && a.StartedBy.Identity.ID == me.id()
}

// signInAnswer is the one ok answer of the sign-in poll, as the API has
// it: the device key of the device dev_1, ada-mbp.
func signInAnswer(deviceKey string, manages bool) string {
	data, _ := json.Marshal(map[string]any{"status": "ok", "device_key": deviceKey, "device_key_expires_at": "2027-03-09T10:00:00Z",
		"device": map[string]any{"id": "dev_1", "name": "ada-mbp"}, "manages": manages, "workspace_id": "org_1"})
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
		if me, ok := callerOf(r); ok {
			// A machine's or a device's start: no copy of the answer is
			// kept for it.
			if r.Header.Get("Idempotency-Key") != "" {
				writeV2Error(w, 400, "bad_request", "Idempotency-Key is not accepted on this call.")
				return
			}
			self := me.self()
			a.StartedBy = &api.SessionStarter{Via: "identity", Identity: &api.StarterIdentity{ID: self.Identity.ID, Name: self.Identity.Name, Kind: self.Identity.Kind}}
			if me.device != nil {
				a.StartedBy.Person = new(fixMe.User.Email)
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

	machine := func(r *http.Request) (api.Machine, bool) {
		// The machine POST /v2/vaults/{id}/machines answers with.
		if r.PathValue("id") == "mch_new" {
			return api.Machine{ID: "mch_new", CanChange: true}, true
		}
		return findBy(fixMachines, func(m api.Machine) bool { return m.ID == r.PathValue("id") })
	}
	handle("GET /v2/vaults/{id}/machines", func(w http.ResponseWriter, r *http.Request) {
		var out []api.Machine
		for _, m := range fixMachines {
			if m.VaultID == r.PathValue("id") {
				out = append(out, m)
			}
		}
		page(w, out)
	})
	// The body is strict: a field the route does not have is refused.
	handle("POST /v2/vaults/{id}/machines", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		for field := range b {
			if field != "name" && field != "description" {
				writeV2Error(w, 422, "validation_failed", "Unknown field.", map[string]string{"field": field, "issue": "unknown_field"})
				return
			}
		}
		name, _ := b["name"].(string)
		if _, taken := findBy(fixMachines, func(m api.Machine) bool { return m.Name == name }); taken {
			writeV2Error(w, 409, "conflict", "A machine of this vault already has this name.", map[string]string{"field": "name", "issue": issueNameTaken})
			return
		}
		m := api.Machine{ID: "mch_new", Name: name, VaultID: r.PathValue("id"), CanChange: true,
			CreatedAt: "2026-12-01T10:00:00Z", CreatedBy: &api.MachineAuthor{Person: new("ada@example.com"), KeyName: new("CLI")}}
		if d, ok := b["description"].(string); ok {
			m.Description = &d
		}
		writeJSON(w, 201, m)
	})
	handle("GET /v2/machines/{id}", func(w http.ResponseWriter, r *http.Request) {
		if m, ok := machine(r); ok {
			writeJSON(w, 200, m)
			return
		}
		notFound(w)
	})
	handle("PATCH /v2/machines/{id}", func(w http.ResponseWriter, r *http.Request) {
		m, ok := machine(r)
		switch {
		case !ok:
			notFound(w)
			return
		case !m.CanChange:
			writeV2Error(w, 403, "forbidden", "You cannot change this machine.")
			return
		}
		b := body(r)
		if name, ok := b["name"].(string); ok {
			m.Name = name
		}
		if d, ok := b["description"].(string); ok {
			m.Description = &d
		}
		if paused, ok := b["paused"].(bool); ok {
			m.Paused = paused
		}
		writeJSON(w, 200, m)
	})
	handle("DELETE /v2/machines/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := machine(r); !ok {
			notFound(w)
			return
		}
		w.WriteHeader(204)
	})
	handle("GET /v2/machines/{id}/auth-keys", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := machine(r); !ok {
			notFound(w)
			return
		}
		page(w, fixAuthKeys[r.PathValue("id")])
	})
	// The key comes back once, so no copy of the answer is kept: an
	// Idempotency-Key is refused.
	handle("POST /v2/machines/{id}/auth-keys", func(w http.ResponseWriter, r *http.Request) {
		_, ok := machine(r)
		b := body(r)
		days, hasDays := b["expiresInDays"].(float64)
		switch {
		case !ok:
			notFound(w)
		case r.Header.Get("Idempotency-Key") != "":
			writeV2Error(w, 400, "bad_request", "Idempotency-Key is not accepted on this call.")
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
	handle("DELETE /v2/machines/{id}/auth-keys/{keyId}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := findBy(fixAuthKeys[r.PathValue("id")], func(k api.AuthKey) bool { return k.ID == r.PathValue("keyId") }); !ok {
			notFound(w)
			return
		}
		w.WriteHeader(204)
	})

	// The person's devices. current is the one whose key calls.
	handle("GET /v2/me/devices", func(w http.ResponseWriter, r *http.Request) {
		me, _ := callerOf(r)
		out := append([]api.Device{}, fixDevices...)
		for i := range out {
			out[i].Current = me.device != nil && out[i].ID == me.device.ID
		}
		page(w, out)
	})
	device := func(r *http.Request) (api.Device, bool) {
		return findBy(fixDevices, func(d api.Device) bool { return d.ID == r.PathValue("id") })
	}
	handle("PATCH /v2/me/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		d, ok := device(r)
		if !ok {
			notFound(w)
			return
		}
		d.Name, _ = body(r)["name"].(string)
		writeJSON(w, 200, d)
	})
	handle("DELETE /v2/me/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := device(r); !ok {
			notFound(w)
			return
		}
		w.WriteHeader(204)
	})

	// What a machine's or a device's key learns about itself, and how a
	// device signs itself out (a use-only one too).
	mux.HandleFunc("GET /v2/identity", asIdentity(func(w http.ResponseWriter, _ *http.Request, me caller) {
		writeJSON(w, 200, me.self())
	}))
	mux.HandleFunc("DELETE /v2/me/device", asIdentity(func(w http.ResponseWriter, _ *http.Request, me caller) {
		if me.device == nil {
			writeV2Error(w, 403, "forbidden", "Only a device key signs its device out.")
			return
		}
		w.WriteHeader(204)
	}))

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
