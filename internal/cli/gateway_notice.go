package cli

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
)

// gatewayNotices says on a command's stderr, once each, what the gateway
// did that the command's own client cannot explain: curl and the like
// print only "CONNECT tunnel failed, response 429".
type gatewayNotices struct {
	w                           io.Writer
	throttled, ended, unclaimed sync.Once
}

// Throttled is the forwarder's localproxy.Server.Throttled.
func (n *gatewayNotices) Throttled(wait time.Duration) {
	n.throttled.Do(func() { _, _ = fmt.Fprintln(n.w, throttledLine(wait)) })
}

// Refused is the Refused of a forwarder that holds one token and cannot
// get another: it says once that the session is over. Never a retry.
func (n *gatewayNotices) Refused(localproxy.Upstream) bool {
	n.ended.Do(func() {
		_, _ = fmt.Fprintln(n.w, "onecli: the gateway no longer takes this agent session's token: the session has ended or run out. See 'onecli status'")
	})
	return false
}

// ClaimRequired is the forwarder's localproxy.Server.ClaimRequired. The
// line names no link: a command's stderr ends up in logs.
func (n *gatewayNotices) ClaimRequired() {
	n.unclaimed.Do(func() {
		_, _ = fmt.Fprintln(n.w, "onecli: the gateway did not send this call: this OneCLI account waits for your person to claim it, "+
			"and until then only the Test key's host ("+testKeyHost+") is reached. Run 'onecli status' for the link")
	})
}

// throttledLine is the one line for a gateway that blocks this address.
func throttledLine(wait time.Duration) string {
	long := "for a while"
	switch {
	case wait >= time.Minute:
		long = "for the next " + plural(int((wait+time.Minute-1)/time.Minute), "minute")
	case wait > 0:
		long = "for the next " + plural(int(wait/time.Second), "second")
	}
	return "onecli: the gateway is refusing every call from this address " + long +
		": too many refused tokens came from it. Wait, then run the command again"
}
