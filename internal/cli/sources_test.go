package cli

import (
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// A key that reads from a password manager sends a source, never a
// value, and reads nothing from standard input.
func TestServicesAddFromAPasswordManager(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want map[string]any
	}{
		{"1password", []string{"--from", "1password", "--ref", "op://dev/stripe/key"},
			map[string]any{"provider": "onepassword", "ref": "op://dev/stripe/key"}},
		{"1password with a section", []string{"--from", "1password", "--ref", "op://dev/stripe/live/key"},
			map[string]any{"provider": "onepassword", "ref": "op://dev/stripe/live/key"}},
		{"bitwarden by item", []string{"--from", "bitwarden", "--item", "2b6e-41aa"},
			map[string]any{"provider": "bitwarden", "ref": "bw://2b6e-41aa/password"}},
		{"bitwarden by item, the username", []string{"--from", "bitwarden", "--item", "2b6e-41aa", "--field", "username"},
			map[string]any{"provider": "bitwarden", "ref": "bw://2b6e-41aa/username"}},
		{"bitwarden by website", []string{"--from", "bitwarden", "--find", "github.com"},
			map[string]any{"provider": "bitwarden", "ref": "bw://item-9/password", "label": []any{"ada · github.com", "Password"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.in = canary
			h.ok(append([]string{"vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com"}, tc.args...)...)
			h.mustNotContain(canary)
			stdinUnread(t, h, canary)
			adds := h.api.callsTo("POST /v2/vaults/vlt_1/services")
			if len(adds) != 1 {
				t.Fatalf("adds = %+v", adds)
			}
			if _, has := adds[0].Body["value"]; has {
				t.Fatalf("a value was sent with a source: %v", adds[0].Body)
			}
			if !reflect.DeepEqual(adds[0].Body["source"], tc.want) {
				t.Fatalf("source = %v, want %v", adds[0].Body["source"], tc.want)
			}
			src, _ := h.object()["source"].(map[string]any)
			if src["provider"] != tc.want["provider"] || src["ref"] != tc.want["ref"] {
				t.Fatalf("printed source = %v", src)
			}
		})
	}
}

// --find asks the vault's Bitwarden, by the website, once.
func TestServicesAddFindSearchesTheVaultsBitwarden(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com", "--from", "bitwarden", "--find", "github.com", "--field", "username")
	calls := h.api.callsTo("GET /v2/sources/src_1/entries")
	if len(calls) != 1 || !strings.Contains(calls[0].Query, "search=github.com") {
		t.Fatalf("calls = %+v", calls)
	}
	add := h.api.callsTo("POST /v2/vaults/vlt_1/services")[0]
	if add.Body["source"].(map[string]any)["ref"] != "bw://item-9/username" {
		t.Fatalf("body = %v", add.Body)
	}

	h = ownerHarness(t)
	e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com",
		"--from", "bitwarden", "--find", "nothing.example")
	if !strings.Contains(e.Action, "--item") || len(h.api.writes()) != 0 {
		t.Fatalf("e = %+v, writes = %d", e, len(h.api.writes()))
	}

	// A vault with no Bitwarden: connect it first.
	h = ownerHarness(t)
	e = h.fails(exitcode.CodeConflict, exitcode.Conflict, "vaults", "services", "add", "--vault", "vlt_3", "--name", "S", "--host", "h.com",
		"--from", "bitwarden", "--find", "github.com")
	if !strings.Contains(e.Action, "onecli vaults sources connect") {
		t.Fatalf("e = %+v", e)
	}
}

func TestSourceFlagRefusals(t *testing.T) {
	base := []string{"vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com"}
	cases := []struct {
		name string
		args []string
		code string
	}{
		{"an unknown manager", []string{"--from", "keepass", "--ref", "op://a/b/c"}, exitcode.CodeValidation},
		{"onepassword is spelled 1password", []string{"--from", "onepassword", "--ref", "op://a/b/c"}, exitcode.CodeValidation},
		{"1password with no ref", []string{"--from", "1password"}, exitcode.CodeValidation},
		{"a ref with two segments", []string{"--from", "1password", "--ref", "op://a/b"}, exitcode.CodeValidation},
		{"a ref with five segments", []string{"--from", "1password", "--ref", "op://a/b/c/d/e"}, exitcode.CodeValidation},
		{"a ref with an empty segment", []string{"--from", "1password", "--ref", "op://a//c"}, exitcode.CodeValidation},
		{"a ref with a query", []string{"--from", "1password", "--ref", "op://a/b/c?x=1"}, exitcode.CodeValidation},
		{"a ref of another scheme", []string{"--from", "1password", "--ref", "bw://a/password"}, exitcode.CodeValidation},
		{"a ref too long", []string{"--from", "1password", "--ref", "op://a/b/" + strings.Repeat("c", 1100)}, exitcode.CodeValidation},
		{"1password with --item", []string{"--from", "1password", "--ref", "op://a/b/c", "--field", "password"}, exitcode.CodeValidation},
		{"bitwarden with neither", []string{"--from", "bitwarden"}, exitcode.CodeValidation},
		{"bitwarden with a ref", []string{"--from", "bitwarden", "--ref", "op://a/b/c"}, exitcode.CodeValidation},
		{"bitwarden with a bad item", []string{"--from", "bitwarden", "--item", "../x"}, exitcode.CodeValidation},
		{"bitwarden with a bad field", []string{"--from", "bitwarden", "--item", "x", "--field", "totp"}, exitcode.CodeValidation},
		{"item and find", []string{"--from", "bitwarden", "--item", "x", "--find", "a.com"}, exitcode.CodeUsage},
		{"a ref with no --from", []string{"--ref", "op://a/b/c"}, exitcode.CodeValidation},
		{"an empty --from", []string{"--from", ""}, exitcode.CodeValidation},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.fails(tc.code, exitcode.Error, append(base, tc.args...)...)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes on a refusal", n)
			}
		})
	}
}

func TestServicesAddFromDryRun(t *testing.T) {
	h := ownerHarness(t)
	h.in = canary
	h.ok("vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com", "--from", "bitwarden", "--find", "github.com", "--dry-run")
	body := h.object()["payload"].(map[string]any)["body"].(map[string]any)
	if _, has := body["value"]; has || !strings.HasPrefix(body["source"].(map[string]any)["ref"].(string), "bw://") {
		t.Fatalf("body = %v", body)
	}
	if len(h.api.writes()) != 0 || len(h.api.callsTo("GET /v2/sources/src_1/entries")) != 0 {
		t.Fatal("a dry run asked Bitwarden or wrote")
	}
	stdinUnread(t, h, canary)
}

// A key's source shows in the list and in the detail, in JSON and on a
// terminal: a reference and its label, never a value.
func TestServicesShowTheirSource(t *testing.T) {
	src := &api.ServiceSource{Provider: "onepassword", Ref: "op://dev/stripe/key", Label: []string{"dev", "stripe", "key"}}
	sv := api.Service{ID: "svc_src", VaultID: "vlt_1", Kind: "api_key", Name: "Stripe", State: "ready", Enabled: true,
		Hosts: []string{"api.stripe.com"}, Version: 1, CreatedAt: "2026-12-01T10:00:00Z", RotatedAt: "2026-12-01T10:00:00Z", Source: src}
	serve := func(h *harness) {
		h.api.on("GET /v2/services/svc_src", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, sv) })
		h.api.on("GET /v2/vaults/vlt_1/services", func(w http.ResponseWriter, _ *http.Request) { page(w, []api.Service{sv}) })
	}
	want := map[string]any{"provider": "onepassword", "ref": "op://dev/stripe/key", "label": []any{"dev", "stripe", "key"}}

	h := ownerHarness(t)
	serve(h)
	h.ok("vaults", "services", "get", "svc_src")
	if got := h.object()["source"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("get source = %v", got)
	}
	h = ownerHarness(t)
	serve(h)
	h.ok("vaults", "services", "list", "--vault", "Team")
	if l := h.list(); len(l) != 1 || !reflect.DeepEqual(l[0]["source"], want) {
		t.Fatalf("list = %v", l)
	}

	h = ownerHarness(t).terminal()
	serve(h)
	h.ok("vaults", "services", "get", "svc_src")
	for _, s := range []string{"From", "onepassword", "Reference", "op://dev/stripe/key", "stripe"} {
		if !strings.Contains(h.stdout.String(), s) {
			t.Fatalf("detail lacks %q:\n%s", s, h.stdout)
		}
	}
	h = ownerHarness(t).terminal()
	serve(h)
	h.ok("vaults", "services", "list", "--vault", "Team")
	if out := h.stdout.String(); !strings.Contains(out, "FROM") || !strings.Contains(out, "onepassword") {
		t.Fatalf("table lacks the source:\n%s", out)
	}
}

func TestServicesSetValue(t *testing.T) {
	h := ownerHarness(t)
	h.in = canary + "\n"
	h.ok("vaults", "services", "set-value", "svc_2")
	h.mustNotContain(canary)
	puts := h.api.callsTo("PUT /v2/services/svc_2/value")
	if len(puts) != 1 || puts[0].Body["value"] != canary || puts[0].Body["source"] != nil {
		t.Fatalf("puts = %+v", puts)
	}

	h = ownerHarness(t)
	h.in = canary
	h.ok("vaults", "services", "set-value", "svc_2", "--from", "1password", "--ref", "op://dev/stripe/key")
	h.mustNotContain(canary)
	stdinUnread(t, h, canary)
	puts = h.api.callsTo("PUT /v2/services/svc_2/value")
	if len(puts) != 1 || puts[0].Body["value"] != nil ||
		!reflect.DeepEqual(puts[0].Body["source"], map[string]any{"provider": "onepassword", "ref": "op://dev/stripe/key"}) {
		t.Fatalf("puts = %+v", puts)
	}
	if src, _ := h.object()["source"].(map[string]any); src["provider"] != "onepassword" {
		t.Fatalf("printed = %v", h.object())
	}

	// --find searches the Bitwarden of the key's own vault.
	h = ownerHarness(t)
	h.ok("vaults", "services", "set-value", "svc_2", "--from", "bitwarden", "--find", "github.com")
	if len(h.api.callsTo("GET /v2/sources/src_1/entries")) != 1 {
		t.Fatal("the key's vault was not searched")
	}

	h = ownerHarness(t)
	h.in = canary
	h.ok("vaults", "services", "set-value", "svc_2", "--dry-run")
	h.mustNotContain(canary)
	stdinUnread(t, h, canary)
	if body := h.object()["payload"].(map[string]any)["body"].(map[string]any); body["value"] != "[hidden]" {
		t.Fatalf("body = %v", body)
	}

	h = ownerHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "services", "set-value", "svc_2")
	h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "services", "set-value", "svc_2", "--value", canary)
	h.mustNotContain(canary)
	if len(h.api.writes()) != 0 {
		t.Fatal("a refusal wrote")
	}
}

// A server or a proxy that echoes the token or the pairing code back in an
// error never has it printed: not in the message, not from a detail, in
// JSON or on a terminal.
func TestSourceSecretEchoedInErrorIsHidden(t *testing.T) {
	const token = "ops_eyJGAKEtokenCANARY0123456789abcdef"
	pairing := strings.Repeat("a1", 32) + "_" + strings.Repeat("b2", 32)
	for _, tc := range []struct{ provider, secret string }{{"1password", token}, {"bitwarden", pairing}} {
		for _, term := range []bool{false, true} {
			h := ownerHarness(t)
			h.api.on("POST /v2/vaults/vlt_1/sources", func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 422, "validation_failed", "Rejected "+tc.secret+".",
					map[string]string{"field": "secret", "issue": "connection_rejected", "message": "bad " + tc.secret})
			})
			h.in = tc.secret
			args := []string{"vaults", "sources", "connect", "--vault", "Team", "--provider", tc.provider}
			if term {
				h.outTTY, h.errTTY = true, true
				h.failsText(exitcode.Error, args...)
			} else {
				h.fails(exitcode.CodeValidation, exitcode.Error, args...)
			}
			h.mustNotContain(tc.secret, tc.secret[:20])
		}
	}
}

// Each refusal of a source names its next step, with the exit code of its
// status.
func TestSourceRefusalsSayWhatToDo(t *testing.T) {
	cases := []struct {
		issue  string
		status int
		code   string
		exit   int
		action string
	}{
		{"connection_rejected", 422, exitcode.CodeValidation, exitcode.Error, "connect again"},
		{"not_found", 422, exitcode.CodeValidation, exitcode.Error, "check the reference"},
		{"not_header_safe", 422, exitcode.CodeValidation, exitcode.Error, "pick another field"},
		{"invalid_ref", 422, exitcode.CodeValidation, exitcode.Error, "op://"},
		{"source_not_listable", 422, exitcode.CodeValidation, exitcode.Error, "point a key at an item"},
		{"source_key_not_movable", 422, exitcode.CodeValidation, exitcode.Error, "add it again"},
		{"not_connected", 409, exitcode.CodeConflict, exitcode.Conflict, "onecli vaults sources connect"},
		{"source_not_connected", 409, exitcode.CodeConflict, exitcode.Conflict, "onecli vaults sources connect"},
		{"not_supported", 422, exitcode.CodeValidation, exitcode.Error, "not searched"},
		{"value_or_source", 422, exitcode.CodeValidation, exitcode.Error, "not both"},
	}
	for _, tc := range cases {
		t.Run(tc.issue, func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on("POST /v2/vaults/vlt_1/services", func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, tc.status, "validation_failed", "Refused.", map[string]string{"field": "source", "issue": tc.issue})
			})
			e := h.fails(tc.code, tc.exit, "vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com",
				"--from", "1password", "--ref", "op://a/b/c")
			if e.Error != "Refused." || !strings.Contains(e.Action, tc.action) {
				t.Fatalf("e = %+v", e)
			}
		})
	}
	h := ownerHarness(t)
	h.api.on("POST /v2/vaults/vlt_1/sources", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "1Password did not answer.")
	})
	h.in = canary
	e := h.fails(exitcode.CodeUnavailable, exitcode.Error, "vaults", "sources", "connect", "--vault", "Team", "--provider", "1password")
	if !strings.Contains(e.Action, "try again") {
		t.Fatalf("e = %+v", e)
	}
	h.mustNotContain(canary)
}

// The API names a malformed reference on source.ref, on a key's new
// value as on a new key: the same next step.
func TestSetValueInvalidRefSaysWhatToDo(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("PUT /v2/services/svc_2/value", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 422, "validation_failed", "Refused.", map[string]string{"field": "source.ref", "issue": "invalid_ref"})
	})
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "services", "set-value", "svc_2",
		"--from", "1password", "--ref", "op://a/b/c")
	if !strings.Contains(e.Action, "op://") {
		t.Fatalf("e = %+v", e)
	}
}

// A source issue's step is for a 409 or a 422 only: a 404 that names
// not_found keeps the step of its status.
func TestSourceIssueActionOnlyOnConflictOrValidation(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{{404, false}, {403, false}, {500, false}, {409, true}, {422, true}} {
		got := sourceIssueAction(&api.APIError{StatusCode: tc.status, Issues: []string{"not_found"}}) != ""
		if got != tc.want {
			t.Errorf("status %d: action given = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestSourcesList(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "sources", "list", "--vault", "Team")
	l := h.list()
	if len(l) != 2 || l[0]["id"] != "src_1" || l[0]["search"] != true || l[0]["used_by"] != float64(1) ||
		l[1]["provider"] != "onepassword" || l[1]["browse"] != true || l[0]["vault_id"] != "vlt_1" {
		t.Fatalf("sources = %v", l)
	}
	h.terminal().ok("vaults", "sources", "list", "--vault", "Team")
	if out := h.stdout.String(); !strings.Contains(out, "src_2") || !strings.Contains(out, "onepassword") {
		t.Fatalf("table = %s", out)
	}
}

// The token or pairing code is read from standard input or a hidden
// prompt only, sent once, and never shown.
func TestSourcesConnectKeepsTheSecret(t *testing.T) {
	cases := []struct {
		provider, field, want string
		replaced              bool
	}{
		{"1password", "serviceAccountToken", "onepassword", true},
		{"bitwarden", "pairingCode", "bitwarden", true},
	}
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			h := ownerHarness(t)
			h.in = canary + "\n"
			h.ok("vaults", "sources", "connect", "--vault", "Team", "--provider", tc.provider)
			h.mustNotContain(canary)
			calls := h.api.callsTo("POST /v2/vaults/vlt_1/sources")
			if len(calls) != 1 || calls[0].Body[tc.field] != canary || calls[0].Body["provider"] != tc.want {
				t.Fatalf("calls = %+v", calls)
			}
			if got := h.object(); got["replaced"] != tc.replaced || got["provider"] != tc.want {
				t.Fatalf("printed = %v", got)
			}
		})
	}
	h := ownerHarness(t)
	h.terminal().secret = canary
	h.ok("vaults", "sources", "connect", "--vault", "vlt_3", "--provider", "1password")
	h.mustNotContain(canary)
	if !strings.Contains(h.stdout.String(), "Connected 1Password") {
		t.Fatalf("out = %s", h.stdout)
	}
}

func TestSourcesConnectRefusals(t *testing.T) {
	base := []string{"vaults", "sources", "connect", "--vault", "Team"}
	cases := []struct {
		name string
		in   string
		args []string
		code string
	}{
		{"the secret as an argument", "", []string{"--provider", "1password", canary}, exitcode.CodeUsage},
		{"a --token flag", "", []string{"--provider", "1password", "--token", canary}, exitcode.CodeUsage},
		{"no secret", "", []string{"--provider", "1password"}, exitcode.CodeValidation},
		{"an unknown provider", canary, []string{"--provider", "keepass"}, exitcode.CodeValidation},
		{"no provider", canary, nil, exitcode.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.in = tc.in
			h.fails(tc.code, exitcode.Error, append(base, tc.args...)...)
			h.mustNotContain(canary)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes on a refusal", n)
			}
		})
	}
	h := ownerHarness(t)
	h.in = canary
	h.ok("vaults", "sources", "connect", "--vault", "Team", "--provider", "bitwarden", "--dry-run")
	h.mustNotContain(canary)
	stdinUnread(t, h, canary)
	if body := h.object()["payload"].(map[string]any)["body"].(map[string]any); body["pairingCode"] != "[hidden]" {
		t.Fatalf("body = %v", body)
	}
	if len(h.api.writes()) != 0 {
		t.Fatal("a dry run wrote")
	}
}

func TestSourcesDisconnect(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "sources", "disconnect", "src_2", "--yes")
	if len(h.api.callsTo("DELETE /v2/sources/src_2")) != 1 || h.object()["deleted"] != true {
		t.Fatal("not disconnected")
	}
	h = ownerHarness(t)
	h.ok("vaults", "sources", "disconnect", "1password", "--vault", "Team", "--yes")
	if len(h.api.callsTo("DELETE /v2/sources/src_2")) != 1 {
		t.Fatal("the provider did not name its source")
	}
	h = ownerHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "sources", "disconnect", "bitwarden")
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "sources", "disconnect", "src_2", "--vault", "Team", "--yes")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "sources", "disconnect", "1password", "--vault", "vlt_3", "--yes")
	h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, "vaults", "sources", "disconnect", "src_2")
	if len(h.api.writes()) != 0 {
		t.Fatal("a refusal wrote")
	}
}

// --sources is gone: a removed spelling is an unknown one.
func TestSourcesFlagIsGone(t *testing.T) {
	for _, args := range [][]string{
		{"sessions", "create", "--vault", "Team", "--services", "all", "--sources", "bitwarden"},
		{"connect", "--vault", "Team", "--sources", "bitwarden"},
		{"run", "--sources", "bitwarden", "--", "true"},
	} {
		h := ownerHarness(t)
		h.fails(exitcode.CodeUsage, exitcode.Error, args...)
		if len(h.api.writes()) != 0 {
			t.Fatalf("%v wrote", args)
		}
	}
}

// stdinUnread fails when the command read standard input: a key that reads
// from a password manager, and a dry run, never hold a value.
func stdinUnread(t *testing.T, h *harness, want string) {
	t.Helper()
	if rest, _ := io.ReadAll(h.streams.In); string(rest) != want {
		t.Fatalf("standard input was read: %q left", rest)
	}
}

// A secret of any shape that the server echoes back is hidden: the exact
// text the command sent.
func TestConnectHidesAnEchoOfWhatItSent(t *testing.T) {
	const pasted = "ghp_NOTATOKEN_CANARY_42"
	h := ownerHarness(t)
	h.api.on("POST /v2/vaults/vlt_1/sources", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 422, "validation_failed", "Not a token: "+pasted, map[string]string{"issue": "connection_rejected"})
	})
	h.in = pasted + "\n"
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "sources", "connect", "--vault", "Team", "--provider", "1password")
	h.mustNotContain(pasted)
}

// A terminal no one answers is refused, never waited on: the secret is
// asked for on standard input instead.
func TestSecretsAreNotPromptedForWhereNoOneAnswers(t *testing.T) {
	for _, args := range [][]string{
		{"vaults", "sources", "connect", "--vault", "Team", "--provider", "1password", "--json"},
		{"vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com", "--json"},
		{"vaults", "services", "set-value", "svc_2", "--json"},
	} {
		h := ownerHarness(t).terminal()
		e := h.fails(exitcode.CodeValidation, exitcode.Error, args...)
		if !strings.Contains(e.Error, "standard input") || strings.Contains(h.stderr.String(), "input is hidden") || len(h.api.writes()) != 0 {
			t.Fatalf("%v: e = %+v, stderr = %s", args, e, h.stderr)
		}
	}
}

// Bitwarden answers not_found for a denied request or a locked vault too:
// the next step says so.
func TestNotFoundStepNamesBitwardensOtherCauses(t *testing.T) {
	a := sourceIssueAction(&api.APIError{StatusCode: 422, Issues: []string{"not_found"}})
	for _, s := range []string{"check the reference", "unlocked", "approved", "30 s"} {
		if !strings.Contains(a, s) || strings.Contains(a, "\n") {
			t.Fatalf("action = %q", a)
		}
	}
}

// --find that finds no single login says several may match, and names --item.
func TestFindNoSingleLogin(t *testing.T) {
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com",
		"--from", "bitwarden", "--find", "nothing.example")
	if e.Error != "No single login found for nothing.example. If several logins match it, use --item <id> instead." {
		t.Fatalf("e = %+v", e)
	}
}
