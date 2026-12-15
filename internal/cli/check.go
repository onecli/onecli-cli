package cli

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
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

var checkView = output.Message(func(c sessionapi.Check, st output.Style) string {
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
	return b.String()
})

func newCheckCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "check <method> <url>",
		Short: "Ask what a call would do, without sending it",
		Long: "Ask the gateway what would happen to one call: allowed, held for your\n" +
			"person's approval, or refused, and by which rule. Nothing is sent.\n" +
			"An unknown answer is never an allow: the command then fails.\n\n" +
			"When the vault has a service for the call and this session does not\n" +
			"list it, the answer is no_service with the code not_in_session.\n" +
			"Whoever can manage your session can add the service.\n" +
			"When the session lists the service and the vault does not give it to\n" +
			"agents, the answer is no_service with the code permission_not_set\n" +
			"(nobody set what agents may do with it) or permission_never (it is set\n" +
			"to never). Only your person can change that, so there is nothing to\n" +
			"ask for, and the call would go out with no credential.\n\n" +
			"Signed in with 'onecli login', it asks for your sign-in's session.",
		Example: `  onecli check GET https://api.github.com/user
  onecli check GET https://api.github.com/user --vault Production
  onecli check POST https://api.stripe.com/v1/refunds --fields decision,reason`,
		Args: exactArgs("<method>", "<url>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheck(cmd.Context(), f, args[0], args[1], vault)
		},
	}
	addSessionVaultFlag(cmd, &vault)
	return cmd
}

func runCheck(ctx context.Context, f *Factory, method, rawURL, vault string) error {
	if !checkMethodOK(method) {
		return validationErr("invalid method: use an HTTP method, for example GET")
	}
	if err := validate.URL(rawURL); err != nil {
		return validationErr("invalid url: " + err.Error())
	}
	if len(rawURL) > 8192 {
		return validationErr("invalid url: longer than 8192 characters")
	}
	a, err := f.sessionAccessFor(ctx, vault, false)
	if err != nil {
		return err
	}
	got, err := a.client.CheckCall(ctx, a.token, strings.ToUpper(method), rawURL)
	if errors.Is(err, sessionapi.ErrUnknown) {
		// Print the answer, and still fail: unknown is never allowed.
		_ = f.Printer().Print(got, checkView)
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: got.Reason,
			action: "the gateway could not answer the check, so nothing is known: the real call still decides. Try the check again later"}
	}
	if err != nil {
		if e, ok := errors.AsType[*sessionapi.Error](err); ok && e.StatusCode == http.StatusUnprocessableEntity {
			return validationErr(e.Message)
		}
		return sessionFail(err)
	}
	return f.Printer().Print(got, checkView)
}
