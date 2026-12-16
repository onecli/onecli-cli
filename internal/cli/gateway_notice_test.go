package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
)

// What the gateway did is said once, however many calls it happens to.
func TestGatewayNoticesAreSaidOnce(t *testing.T) {
	var w strings.Builder
	n := &gatewayNotices{w: &w}
	n.Throttled(5 * time.Minute)
	n.Throttled(4 * time.Minute)
	n.ClaimRequired()
	n.ClaimRequired()
	for range 2 {
		if n.Refused(localproxy.Upstream{}) {
			t.Fatal("a forwarder with one token asked for another try")
		}
	}
	want := "onecli: the gateway is refusing every call from this address for the next 5 minutes: too many refused tokens came from it. Wait, then run the command again\n" +
		"onecli: the gateway did not send this call: this OneCLI account waits for your person to claim it, and until then only the Test key's host (httpbin.org) is reached. Run 'onecli status' for the link\n" +
		"onecli: the gateway no longer takes this agent session's token: the session has ended or run out. See 'onecli status'\n"
	if w.String() != want {
		t.Fatalf("stderr:\n%s", w.String())
	}
}

func TestThrottledLineSaysHowLong(t *testing.T) {
	for wait, want := range map[time.Duration]string{
		0:                 "for a while",
		time.Second:       "for the next 1 second",
		45 * time.Second:  "for the next 45 seconds",
		time.Minute:       "for the next 1 minute",
		290 * time.Second: "for the next 5 minutes",
	} {
		if got := throttledLine(wait); !strings.Contains(got, "this address "+want+":") {
			t.Errorf("%v: %q", wait, got)
		}
	}
}
