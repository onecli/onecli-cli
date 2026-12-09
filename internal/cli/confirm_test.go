package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// A command that cannot be undone asks, refuses without a person, and
// never runs on a dry run.
func TestDestructiveCommandsAskFirst(t *testing.T) {
	cases := []struct {
		args  []string
		route string
		// asks is what the question names: what is about to be lost.
		asks string
		// done is the key of the answer that says it happened.
		done string
	}{
		{[]string{"vaults", "delete", "Production"}, "DELETE /v2/vaults/vlt_2", `Delete vault "Production" with its 1 service`, "deleted"},
		{[]string{"vaults", "services", "delete", "svc_2"}, "DELETE /v2/services/svc_2", `Delete "Stripe" (svc_2)? It leaves every agent session at once.`, "deleted"},
		{[]string{"sessions", "end", "ses_1"}, "DELETE /v2/agent-sessions/ses_1", `End "laptop" (ses_1)? Its token stops working at once, for good.`, "ended"},
		{[]string{"keys", "revoke", "key_1"}, "DELETE /v2/keys/key_1", `Revoke "CLI" (key_1)? Every call made with it fails from now on. The 2 auth keys it made are left on (--revoke-auth-keys revokes them too).`, "deleted"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			deletes := func(h *harness) int { return len(h.api.callsTo(tc.route)) }

			// No one to ask: refused, with the flag that allows it.
			h := ownerHarness(t)
			e := h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, tc.args...)
			if !strings.Contains(e.Action, "--yes") || deletes(h) != 0 {
				t.Fatalf("no person: %+v, %d deletes", e, deletes(h))
			}

			// A person says no.
			h.terminal().in = "n\n"
			if code := h.run(tc.args...); code != exitcode.Error || !strings.Contains(h.stderr.String(), "cancelled") || deletes(h) != 0 {
				t.Fatalf("no: exit %d, %d deletes, stderr %s", code, deletes(h), h.stderr)
			}
			if !strings.Contains(h.stderr.String(), "? ") || !strings.Contains(h.stderr.String(), "[y/N]") {
				t.Fatalf("no question asked: %s", h.stderr)
			}
			if !strings.Contains(h.stderr.String(), tc.asks) {
				t.Fatalf("the question does not name it: %s", h.stderr)
			}

			// --json means a program reads the answer: never ask.
			h.in = "y\n"
			h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, append(tc.args, "--json")...)

			// An agent at a terminal is not a person.
			t.Setenv("CLAUDECODE", "1")
			if msg := h.failsText(exitcode.Error, tc.args...); !strings.Contains(msg, "no one here to confirm") {
				t.Fatalf("agent: %q", msg)
			}
			t.Setenv("CLAUDECODE", "")

			// Dry run: nothing deleted, even with --yes.
			h.ok(append(tc.args, "--dry-run", "--yes")...)
			if deletes(h) != 0 {
				t.Fatal("the dry run deleted")
			}

			// A person says yes.
			h.in = "y\n"
			h.ok(tc.args...)
			if deletes(h) != 1 {
				t.Fatalf("yes: %d deletes", deletes(h))
			}

			// --yes needs no person.
			h2 := ownerHarness(t)
			h2.ok(append(tc.args, "--yes")...)
			if deletes(h2) != 1 || h2.object()[tc.done] != true {
				t.Fatalf("--yes: %d deletes, %s", deletes(h2), h2.stdout)
			}
		})
	}
}

// When the name cannot be read, the question still says what goes, by id.
func TestConfirmNamesByIDWhenTheNameIsUnreadable(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.in = "n\n"
	if code := h.run("vaults", "services", "delete", "svc_gone"); code != exitcode.Error {
		t.Fatalf("exit %d", code)
	}
	want := "Delete service svc_gone? It leaves every agent session at once."
	if !strings.Contains(h.stderr.String(), want) {
		t.Fatalf("want %q in: %s", want, h.stderr)
	}
}

// A name in a question is cleaned before it reaches the terminal: a name
// with an escape sequence in it cannot clear the screen or hide the
// question it is part of.
func TestAConfirmQuestionCleansTheName(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.api.on("GET /v2/vaults/vlt_9", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"id": "vlt_9", "name": "Te\x1b[2Jam", "serviceCount": 2, "sessionCount": 1})
	})
	h.in = "n\n"
	h.run("vaults", "delete", "vlt_9")
	if strings.ContainsRune(h.stderr.String(), '\x1b') || !strings.Contains(h.stderr.String(), `Delete vault "Te [2Jam" with its`) {
		t.Fatalf("question = %q", h.stderr)
	}
}
