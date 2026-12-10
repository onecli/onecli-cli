package cli

import (
	"net/http"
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
