package cli

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// The names from before 3.3 keep working: same flags, JSON even at a terminal, and a
// note on stderr that names the new command.
func TestCompatAliasesPrintJSONAndWarn(t *testing.T) {
	cases := []struct {
		args []string
		next string
	}{
		{[]string{"manager", "vaults", "list"}, "onecli vaults list"},
		{[]string{"manager", "agents", "list", "--vault", "vlt_1"}, "onecli agents list"},
		{[]string{"manager", "tokens", "list", "--vault", "vlt_2"}, "onecli tokens list"},
		{[]string{"auth", "status"}, "onecli whoami"},
		{[]string{"auth", "api-key"}, "onecli keys list"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			h := ownerHarness(t).terminal()
			h.ok(tc.args...)
			if !json.Valid(h.stdout.Bytes()) {
				t.Fatalf("not JSON at a terminal: %s", h.stdout)
			}
			want := "'onecli " + strings.Join(cmdWords(tc.args), " ") + "' is deprecated and will be removed in 4.0: use '" + tc.next + "'"
			if !strings.Contains(h.stderr.String(), want) {
				t.Fatalf("stderr = %q, want %q", h.stderr, want)
			}
		})
	}
}

// cmdWords is the command path in args: the words before the first flag.
func cmdWords(args []string) []string {
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			return args[:i]
		}
	}
	return args
}

// The 3.2 shapes, key for key: scripts read them.
func TestCompatShapes(t *testing.T) {
	h := ownerHarness(t)
	h.ok("manager", "vaults", "list")
	var vaults []map[string]any
	_ = json.Unmarshal(h.stdout.Bytes(), &vaults)
	if got := keysOf(vaults[0]); got != "agent_count,created_at,id,item_count,last_used_at,name,personal,slug" {
		t.Fatalf("vault keys = %s", got)
	}
	h.ok("manager", "agents", "list")
	var agents []map[string]any
	_ = json.Unmarshal(h.stdout.Bytes(), &agents)
	if got := keysOf(agents[0]); got != "created_at,created_by,expires_at,id,last_seen_at,name,provider,runtime,status,vault_id" {
		t.Fatalf("agent keys = %s", got)
	}
	h.ok("manager", "tokens", "create", "--vault", "vlt_2")
	if got := keysOf(h.object()); got != "connect_command,connect_token,created_at,expires_at,id,install_command,name,provider,vault_id" {
		t.Fatalf("token keys = %s", got)
	}
	h.ok("auth", "status")
	if h.stdout.String() != `{"authenticated":true,"email":"ada@example.com","name":"Ada"}`+"\n" {
		t.Fatalf("auth status = %s", h.stdout)
	}
	h.ok("auth", "api-key")
	if got := keysOf(h.object()); got != "keys,makeKey" {
		t.Fatalf("auth api-key keys = %s", got)
	}
	h.mustNotContain("oc_key_")
}

// keysOf is m's keys, sorted and joined with commas.
func keysOf(m map[string]any) string {
	return strings.Join(slices.Sorted(maps.Keys(m)), ",")
}

// The cloud's migration script reads the email from `onecli auth status
// 2>&1` with this grep. It must keep finding it.
func TestAuthStatusFeedsTheMigrationScript(t *testing.T) {
	h := ownerHarness(t)
	h.ok("auth", "status")
	grep := regexp.MustCompile(`"email":"[^"]*"`)
	both := h.stdout.String() + h.stderr.String()
	if got := grep.FindString(both); got != `"email":"ada@example.com"` {
		t.Fatalf("grep found %q in %q", got, both)
	}
}

// The commands the cloud's install script and docs run.
func TestCompatLoginForms(t *testing.T) {
	t.Run("auth login --api-key", func(t *testing.T) {
		h := ownerHarness(t)
		h.ok("auth", "login", "--api-key", testKey)
		if h.object()["email"] != "ada@example.com" {
			t.Fatal(h.stdout.String())
		}
		h.mustNotContain(testKey)
	})
	t.Run("echo key | auth login", func(t *testing.T) {
		h := ownerHarness(t)
		h.in = testKey + "\n"
		h.ok("auth", "login")
		h.mustNotContain(testKey)
	})
	t.Run("refusals", func(t *testing.T) {
		h := ownerHarness(t)
		h.fails(exitcode.CodeValidation, exitcode.Error, "auth", "login")
		h.fails(exitcode.CodeValidation, exitcode.Error, "auth", "login", "--api-key", "")
		h.fails(exitcode.CodeValidation, exitcode.Error, "auth", "login", "--api-key", "nope")
		h.fails(exitcode.CodeValidation, exitcode.Error, "auth", "login", "--no-open")
		h.fails(exitcode.CodeValidation, exitcode.Error, "auth", "login", "--browser", "--api-key", testKey)
	})
}

func TestCompatRefusals(t *testing.T) {
	h := ownerHarness(t)
	// 3.2 refused an empty value before anything else.
	h.fails(exitcode.CodeValidation, exitcode.Error, "manager", "tokens", "list", "--vault", "")
	h.fails(exitcode.CodeValidation, exitcode.Error, "manager", "agents", "disconnect", "--id", "")
	// The aliases take ids only, as in 3.2.
	h.fails(exitcode.CodeValidation, exitcode.Error, "manager", "tokens", "create", "--vault", "../x")
	// A key cannot make a key.
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "auth", "regenerate-api-key")
	if !strings.Contains(e.Action, "onecli keys revoke") {
		t.Fatalf("action = %q", e.Action)
	}
	h.ok("auth", "regenerate-api-key", "--revoke", "key_1")
	if len(h.api.callsTo("DELETE /v2/keys/key_1")) != 1 {
		t.Fatal("not revoked")
	}
	// 3.2 deletes never asked.
	h.ok("manager", "agents", "disconnect", "--id", "agt_1")
	if len(h.api.callsTo("DELETE /v2/agents/agt_1")) != 1 {
		t.Fatal("not disconnected")
	}
}

// The 2.x commands answer where their work went, with any flags.
func TestRemovedCommands(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"secrets", "list"},
		{"secrets", "create", "--name", "x", "--value", canary},
		{"apps", "list", "--json"},
		{"projects"},
		{"rules", "list", "--agent", "a"},
		{"agents", "create", "--name", "x"},
		{"agents", "set-secrets", "--id", "a"},
		{"auth", "update", "--name", "Ada"},
	} {
		e := h.fails(exitcode.CodeRemoved, exitcode.Error, args...)
		if !strings.Contains(e.Error, "removed in OneCLI CLI 3.3") || !strings.Contains(e.Action, "ONECLI_VERSION=3.2.0") {
			t.Fatalf("%v: %+v", args, e)
		}
		h.mustNotContain(canary)
	}
	// Hidden: none is in help.
	h.ok("--help")
	for _, name := range []string{"secrets", "apps", "projects", "rules", "manager", "auth"} {
		if strings.Contains(h.stdout.String(), "\n  "+name+" ") {
			t.Fatalf("%s shows in help", name)
		}
	}
}
