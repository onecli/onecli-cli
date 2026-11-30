package main

import (
	"strings"
	"testing"
)

// The embedded skill an agent reads when the server's copy is not reachable.
// A connect link holds &: an unquoted `open <url>` is cut there by a shell
// (bash backgrounds the rest, zsh refuses the ?), so the browser never gets
// the agent's id.
func TestGatewaySkillFallbackQuotesTheConnectLink(t *testing.T) {
	for _, want := range []string{
		`open "<url>"`,
		`xdg-open "<url>"`,
		`start "" "<url>"`,
		"Open only a link from the gateway's own answer",
		"you MUST also show it to the user as a bare URL",
	} {
		if !strings.Contains(gatewaySkillFallback, want) {
			t.Errorf("fallback skill is missing %q", want)
		}
	}
	for _, gone := range []string{"`open <url>`", "claim_required"} {
		if strings.Contains(gatewaySkillFallback, gone) {
			t.Errorf("fallback skill still has %q", gone)
		}
	}
}
