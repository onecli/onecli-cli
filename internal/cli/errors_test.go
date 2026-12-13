package cli

import (
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// A long wait the server asks for is said, with the seconds, and never
// slept: the command fails at once.
func TestALongRetryAfterFailsAtOnce(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.authKey = "", testAuthKey
	h.api.on("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "300")
		writeV2Error(w, 429, "rate_limited", "Too many requests.")
	})
	e := h.fails(exitcode.CodeRateLimited, exitcode.Error, "whoami")
	if e.Error != "Too many requests." || e.Action != "wait 5 minutes (300 seconds), then try again" {
		t.Fatalf("error = %+v", e)
	}
	if len(h.slept) != 0 || len(h.api.callsTo("GET /v2/identity")) != 1 {
		t.Fatalf("slept %v, calls %d", h.slept, len(h.api.callsTo("GET /v2/identity")))
	}
}

func TestAnOverSessionNamesTheNextStepForItsPlace(t *testing.T) {
	for _, tc := range []struct{ name, key, run, want string }{
		{"signed in", testKey, "", "Nobody is asked"},
		{"managed elsewhere", "", "", "whoever manages your session"},
		{"inside run", testKey, "inside", actionRunAgain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(runSessionVar, tc.run)
			h := newHarness(t)
			h.key = tc.key
			f := h.factory()
			err := sessionFail(&sessionapi.Error{StatusCode: 401, Code: sessionOverCode, Message: "This session is over."})
			if f.report(t.Context(), err) != exitcode.AuthRequired {
				t.Fatal("wrong exit")
			}
			text := h.stderr.String()
			if !strings.Contains(text, tc.want) || (tc.run == "" && !strings.Contains(text, "takes the proxy settings out of new shells")) || (tc.run != "" && strings.Contains(text, "disconnect")) {
				t.Fatalf("error = %s", text)
			}
		})
	}
}
