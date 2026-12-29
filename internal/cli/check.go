package cli

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// checkMethodOK mirrors the server's rule: 1 to 16 letters.
func checkMethodOK(m string) bool {
	if m == "" || len(m) > 16 {
		return false
	}
	for _, r := range m {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

// checkResult is what `onecli check` prints: the API's answer, with the
// approve link under the name the CLI prints it by.
type checkResult struct {
	Decision string             `json:"decision"`
	Service  *sessionapi.IDRef  `json:"service,omitempty"`
	Rule     *sessionapi.RuleOf `json:"rule,omitempty"`
	Reason   string             `json:"reason"`
	// Code is the error code the real call would be refused with.
	Code *string `json:"code,omitempty"`
	// URL is the link a person opens to make the call work, and App the
	// app the call is for: both as the API sent them.
	URL *string         `json:"url,omitempty"`
	App *sessionapi.App `json:"app,omitempty"`
	// ApproveURL is the page where the session's person answers the call,
	// when the decision is needs_approval.
	ApproveURL string `json:"approve_url,omitempty"`
}

func newCheckResult(c sessionapi.Check) checkResult {
	res := checkResult{Decision: c.Decision, Service: c.Service, Rule: c.Rule, Reason: c.Reason, Code: c.Code,
		URL: c.URL, App: c.App}
	if c.Decision == "needs_approval" && c.ApproveURL != nil {
		res.ApproveURL = approveLink(*c.ApproveURL)
	}
	return res
}

var checkView = output.Message(func(c checkResult, st output.Style) string {
	decision := c.Decision
	switch decision {
	case "allowed":
		decision = st.Green(decision)
	case "needs_approval", "no_service":
		decision = st.Yellow(decision)
	default:
		decision = st.Red(decision)
	}
	var b strings.Builder
	b.WriteString(st.Bold("Decision:") + " " + decision + "\n")
	if c.Reason != "" {
		b.WriteString(st.Dim("Reason:  ") + " " + c.Reason + "\n")
	}
	if c.Service != nil {
		b.WriteString(st.Dim("Service: ") + " " + c.Service.ID + "\n")
	}
	if c.Rule != nil {
		b.WriteString(st.Dim("Rule:    ") + " " + c.Rule.Name + "\n")
	}
	if c.App != nil {
		b.WriteString(st.Dim("App:     ") + " " + output.Clean(c.App.Name) + "\n")
	}
	if c.URL != nil {
		b.WriteString(st.Dim("Link:    ") + " " + st.Cyan(output.Clean(*c.URL)) + "\n")
	}
	if c.ApproveURL != "" {
		b.WriteString(st.Dim("Approve: ") + " " + c.ApproveURL + "\n")
	}
	return b.String()
})

func newCheckCmd(f *Factory) *cobra.Command {
	var vault, serviceID string
	cmd := &cobra.Command{
		Use:   "check <method> <url>",
		Short: "Ask what a call would do, without sending it",
		Long: "Ask the gateway what would happen to one call: allowed, in need of your\n" +
			"person's approval, or refused, and by which rule. Nothing is sent.\n" +
			"An unknown answer is never an allow: the command then fails.\n\n" +
			"With needs_approval, approve_url is the page where your person\n" +
			"approves or denies the call once it was made: it then answers 403\n" +
			"approval_pending, and 'onecli approvals wait <id>' gets its answer.\n\n" +
			"When the vault has a service for the call and this session does not\n" +
			"list it, the answer is no_service with the code not_in_session.\n" +
			"'onecli request <app>' gives the line to send your person to add it.\n" +
			"When the session lists the service and the vault does not give it to\n" +
			"agents, the answer is no_service with the code permission_not_set\n" +
			"(nobody set what agents may do with it) or permission_never (it is set\n" +
			"to never). Only your person can change that, and the call would go\n" +
			"out with no credential.\n\n" +
			"When a person can fix it, the answer's url is the one link they open\n" +
			"(and app the app the call is for): send it as it is, and nothing else.\n\n" +
			"When more than one service of the session could serve the call,\n" +
			"--service-id answers for the one the call would name with its\n" +
			"x-onecli-service-id header (as 'onecli exec --service-id' does).\n" +
			"An id the session does not have answers blocked with the code\n" +
			"service_not_found. 'onecli services' lists the ids.\n\n" +
			"Signed in with 'onecli login', it asks for your sign-in's session.",
		Example: `  onecli check GET https://api.github.com/user
  onecli check GET https://api.github.com/user --vault Production
  onecli check POST https://api.stripe.com/v1/refunds --fields decision,reason
  # A git push, pinned to one of two GitHub services
  onecli check POST https://github.com/acme/app.git/git-receive-pack \
    --service-id <service>`,
		Args: exactArgs("<method>", "<url>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheck(cmd.Context(), f, args[0], args[1], vault, serviceID)
		},
	}
	addSessionVaultFlag(cmd, &vault)
	cmd.Flags().StringVar(&serviceID, "service-id", "", "Answer for the service with this `id` where more than one could serve the call")
	return cmd
}

func runCheck(ctx context.Context, f *Factory, method, rawURL, vault, serviceID string) error {
	if !checkMethodOK(method) {
		return validationErr("invalid method: use an HTTP method, for example GET")
	}
	if err := validate.URL(rawURL); err != nil {
		return validationErr("invalid url: " + err.Error())
	}
	if len(rawURL) > 8192 {
		return validationErr("invalid url: longer than 8192 characters")
	}
	if serviceID != "" && (!sessionenv.ValidServiceID(serviceID) || len(serviceID) > 64) {
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "invalid service id: give the id of one of your services", action: actionSeeServices}
	}
	a, err := f.sessionAccessFor(ctx, vault, false)
	if err != nil {
		return err
	}
	got, err := a.client.CheckCall(ctx, a.token, sessionapi.CheckRequest{
		Method: strings.ToUpper(method), URL: rawURL, ServiceID: serviceID,
	})
	if errors.Is(err, sessionapi.ErrUnknown) {
		// Print the answer, and still fail: unknown is never allowed.
		_ = f.Printer().Print(newCheckResult(got), checkView)
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: got.Reason,
			action: "the gateway could not answer the check, so nothing is known: the real call still decides. Try the check again later"}
	}
	if err != nil {
		if e, ok := errors.AsType[*sessionapi.Error](err); ok && e.StatusCode == http.StatusUnprocessableEntity {
			return validationErr(e.Message)
		}
		return sessionFail(err)
	}
	return f.Printer().Print(newCheckResult(got), checkView)
}
