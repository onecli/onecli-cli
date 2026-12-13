package cli

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

var reasonCommands = [][]string{
	{"connect"},
	{"connect", "--vault", "Team"},
	{"sessions", "create", "--vault", "Team", "--services", "all"},
}

func TestSessionReasonIsSentOnlyWhenGiven(t *testing.T) {
	for _, args := range reasonCommands {
		for _, reason := range []string{"", "  Read the release issues  "} {
			t.Run(strings.Join(args, " ")+reason, func(t *testing.T) {
				h := ownerHarness(t)
				t.Setenv(vaultEnvVar, "Team")
				line := append([]string{}, args...)
				if reason != "" {
					line = append(line, "--reason", reason)
				}
				h.ok(line...)
				calls := h.api.callsTo("POST /v2/agent-sessions")
				if len(calls) != 1 {
					t.Fatalf("calls = %v", calls)
				}
				got, present := calls[0].Body["reason"]
				if reason == "" && present || reason != "" && got != strings.TrimSpace(reason) {
					t.Fatalf("reason = %v, present %v", got, present)
				}
				h.mustNotContain(testKey)
			})
		}
	}
}

func TestInvalidSessionReasonMakesNoCall(t *testing.T) {
	for _, args := range reasonCommands {
		for i, reason := range []string{"", "   ", strings.Repeat("x", 501), "a\nb", "a\x00b", "a\tb", strings.Repeat("😀", 251)} {
			t.Run(strings.Join(args, " ")+strconv.Itoa(i), func(t *testing.T) {
				h := ownerHarness(t)
				h.fails(exitcode.CodeValidation, exitcode.Error, append(append([]string{}, args...), "--reason", reason)...)
				if len(h.api.allCalls()) != 0 {
					t.Fatal("invalid reason made a call")
				}
			})
		}
	}
}

// A server older than --reason refuses the whole request, because its
// request body is strict, and names no flag. The CLI says what to do.
func TestAServerOlderThanReasonSaysToLeaveItOut(t *testing.T) {
	for _, args := range reasonCommands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			t.Setenv(vaultEnvVar, "Team")
			h.api.on("POST /v2/agent-sessions", func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 400, "validation_failed", "The request is not valid.",
					map[string]string{"field": "", "issue": issueUnknownField, "message": `Unrecognized key: "reason"`})
			})
			e := h.fails(exitcode.CodeValidation, exitcode.Error, append(append([]string{}, args...), "--reason", "Read issues")...)
			if !strings.Contains(e.Action, "run it again without --reason") {
				t.Fatalf("action = %q", e.Action)
			}
			// Without a reason the refusal is about something else: no guess.
			e = h.fails(exitcode.CodeValidation, exitcode.Error, args...)
			if strings.Contains(e.Action, "--reason") {
				t.Fatalf("action without a reason = %q", e.Action)
			}
		})
	}
}

func TestSessionReasonDryRunShowsTrimmedReason(t *testing.T) {
	for _, args := range reasonCommands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			t.Setenv(vaultEnvVar, "Team")
			h.ok(append(append([]string{}, args...), "--reason", "  Read issues  ", "--dry-run")...)
			if !strings.Contains(h.stdout.String(), `"reason":"Read issues"`) {
				t.Fatalf("dry run = %s", h.stdout)
			}
			if len(h.api.writes()) != 0 {
				t.Fatal("dry run wrote")
			}
		})
	}
}

func TestSessionReasonIsRefusedForAnExistingSessionOrAPersonsChoice(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"connect"}, "the person starting the session decides"},
		{[]string{"connect", "--from-env"}, "its session already exists"},
		{[]string{"connect", "--token", "-"}, "its session already exists"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			h.in = testToken + "\n"
			e := h.fails(exitcode.CodeValidation, exitcode.Error, append(append([]string{}, tc.args...), "--reason", "Read issues")...)
			if !strings.Contains(e.Error, tc.want) {
				t.Fatalf("error = %q", e.Error)
			}
			if len(h.api.allCalls()) != 0 {
				t.Fatal("refused reason made a call")
			}
			if _, err := os.Stat(os.Getenv(sessionenv.HomeVar)); !os.IsNotExist(err) {
				t.Fatal("refused reason wrote files")
			}
		})
	}
}
