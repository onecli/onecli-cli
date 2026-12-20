package cli

import (
	"net/url"
	"regexp"

	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// approveLinkShape is a link a person can open and an agent can hand to a
// command as it is: http or https, a host with or without a port, then a
// path and a query of letters, digits and / ? = . _ - alone. The API builds
// the link from its own address and two ids, which need nothing more. A
// character a shell acts on ($, a backtick, a quote, &, %, a space) is
// not in it, nor a name before the host, nor a character a terminal hides
// or reorders. Which page the path names is the API's to say: it is not
// checked here, so the page can move without a new CLI.
var approveLinkShape = regexp.MustCompile(
	`^(?i:https?)://([A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?/[A-Za-z0-9/?=._-]*$`)

// approveLink is the approve link the API sent, when it has that shape
// and is https, or http to this computer (a dashboard run locally).
// Anything else is not shown, in JSON or at a terminal, and never opened:
// the skill has an agent open this link in its person's browser.
func approveLink(sent string) string {
	if !approveLinkShape.MatchString(sent) || validate.URL(sent) != nil {
		return ""
	}
	u, err := url.Parse(sent)
	if err != nil || (u.Scheme != "https" && !isLoopbackHost(u.Hostname())) {
		return ""
	}
	return sent
}
