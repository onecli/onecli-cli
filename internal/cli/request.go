package cli

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// requestResult is what `onecli request` prints. Ready says the session
// can call the app now. Otherwise Line is the one line to send the
// person, and URL the link in it: both null when there is no link.
// Message is the whole text as a person reads it: one line when ready,
// three otherwise.
type requestResult struct {
	Ready   bool   `json:"ready"`
	Service string `json:"service"`
	// Name is how the app is called in the lines: the app's name when the
	// server knows it, else what was asked.
	Name     string            `json:"name"`
	App      *sessionapi.App   `json:"app"`
	Decision string            `json:"decision"`
	Reason   string            `json:"reason"`
	Code     *string           `json:"code"`
	URL      *string           `json:"url"`
	Line     *string           `json:"line"`
	Message  string            `json:"message"`
	Signup   *requestSignupOut `json:"signup"`
}

// requestSignupOut says the app was added to the unclaimed sign-up: the
// person adds it when they claim.
type requestSignupOut struct {
	Asked []string `json:"asked"`
}

// requestView builds the lines again from the fields: the printer makes
// each field one line.
var requestView = output.Message(func(r requestResult, st output.Style) string {
	if r.Ready {
		return st.Success(readyWords(r.Name)) + "\n"
	}
	return requestWords(r) + "\n"
})

// requestWords is the text of an answer that is not ready.
func requestWords(r requestResult) string {
	if r.Line != nil {
		return askWords(r.Name, *r.Line)
	}
	return "Nothing was sent. " + r.Name + " is not ready: " + strings.TrimSuffix(r.Reason, ".") +
		".\nThere is no link for this: tell your person."
}

// The words of a request. An agent relays the middle line as it is.
func readyWords(name string) string   { return name + " is ready." }
func tapLine(name, url string) string { return "Tap to add " + name + ": " + url }
func askWords(name, line string) string {
	return "Nothing was sent. Only your person can add " + name + ".\n" +
		"Send them this line, and nothing else: " + line + "\n" +
		"Then stop. Run this again when they say it's done."
}

func newRequestCmd(f *Factory) *cobra.Command {
	var vault string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "request <app|host>",
		Short: "Get the line to send your person to add Gmail, GitHub or any app",
		Long: `Ask whether this session can use an app, and when it cannot, get the
one line to send your person. Nothing is sent to the app.

<app|host> is an app id of the catalogue (gmail, github) or a host
(api.stripe.com).

Ready, it prints "Gmail is ready." Otherwise it prints three lines: that
nothing was sent, the line to send your person ("Tap to add Gmail:
<link>"), and to stop until they say it's done. Send that line as it
is, and nothing else: only your person can add an app, and the link
takes them to the one page where they do.

Before your person claimed the account 'onecli signup' made, it adds the
app to what the sign-up asks for, and the line is the claim link.

It succeeds (exit 0) either way: getting the line is what it is for. Read
ready, or the first line, to know which. It fails only when nothing is
known: no session, a server that did not answer, a name it refused.

The session is found as for 'onecli check': ONECLI_AGENT_TOKEN, the
'onecli run' it is inside, agent.env, then your sign-in.

--dry-run shows the change it would make to the sign-up, and sends no
change. With a session it sends nothing at all.

To ask about one call, use 'onecli check <method> <url>'. To send one,
use 'onecli exec -- <command>'.`,
		Example: `  onecli request gmail
  onecli request api.stripe.com
  onecli request github --fields ready,line
  onecli request linear --dry-run`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 && checkMethodOK(args[0]) {
				return errACall
			}
			return exactArgs("<app|host>")(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRequest(cmd.Context(), f, args[0], vault, dryRun)
		},
	}
	addSessionVaultFlag(cmd, &vault)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// errACall is the refusal of a call where an app or a host goes.
var errACall = validationErr("'onecli request' takes an app or a host, not a call: to send a call, run 'onecli exec -- <command>'")

// checkRequestName refuses what is no app id and no host, before any call.
func checkRequestName(name string) error {
	if strings.Contains(name, "://") || strings.Contains(name, "/") {
		return errACall
	}
	if len(name) > maxAskedName || validate.NoControlChars(name) != nil || strings.ContainsAny(name, " \t") {
		return validationErr("invalid app: give an app id of the catalogue (gmail) or a host (api.stripe.com)")
	}
	return nil
}

func runRequest(ctx context.Context, f *Factory, name, vault string, dryRun bool) error {
	if err := checkRequestName(name); err != nil {
		return err
	}
	// The sign-up answers only when the session would come from the
	// sign-in it made: a token handed to this place is another account.
	if way, err := f.sessionWayFor(vault); err == nil && way == waySignIn && vault == "" {
		if h, ok := f.signupHere(); ok && !h.rec.Claimed {
			h.preview = dryRun
			return requestBeforeClaim(ctx, f, h, name, dryRun)
		}
	}
	if dryRun {
		return f.Printer().DryRun("Would ask the session whether it can use "+name+". Nothing is changed",
			map[string]any{"request": map[string]any{"method": "POST", "path": "/v2/agent-sessions/me/check", "body": sessionapi.CheckRequest{Service: name}}})
	}
	return requestOfSession(ctx, f, name, vault)
}

// requestOfSession asks the session what it would do with calls to name.
// A session started with a key takes the vault's new services first, at
// once: the agent runs this again right after its person added the app.
func requestOfSession(ctx context.Context, f *Factory, name, vault string) error {
	a, err := f.sessionAccessFor(ctx, vault, true)
	if err != nil {
		return err
	}
	got, err := a.client.CheckCall(ctx, a.token, sessionapi.CheckRequest{Service: name})
	if errors.Is(err, sessionapi.ErrUnknown) {
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: got.Reason,
			action: "the gateway could not answer, so nothing is known: run 'onecli request' again later"}
	}
	if err != nil {
		if e, ok := errors.AsType[*sessionapi.Error](err); ok && e.StatusCode == http.StatusUnprocessableEntity {
			return validationErr(e.Message)
		}
		return sessionFail(err)
	}
	return f.Printer().Print(requestAnswer(name, got), requestView)
}

// requestAnswer is the check's answer as `request` prints it.
func requestAnswer(name string, c sessionapi.Check) requestResult {
	r := requestResult{Service: name, Name: name, App: c.App, Decision: c.Decision, Reason: output.Clean(c.Reason), Code: c.Code, URL: c.URL}
	if c.App != nil && c.App.Name != "" {
		r.Name = output.Clean(c.App.Name)
	}
	switch {
	case c.Decision == "allowed" || c.Decision == "needs_approval":
		r.Ready, r.Message = true, readyWords(r.Name)
	case c.URL != nil:
		r.Line = new(tapLine(r.Name, output.Clean(*c.URL)))
		r.Message = askWords(r.Name, *r.Line)
	default:
		// Nothing a person can open fixes it: a rule refuses it, say.
		r.Message = requestWords(r)
	}
	return r
}

// requestBeforeClaim adds name to what the unclaimed sign-up asks for,
// keeping what it asked, and answers with the claim link: the person adds
// the app as they claim.
func requestBeforeClaim(ctx context.Context, f *Factory, h *signupHere, name string, dryRun bool) error {
	// Reading the list and sending the longer one is one step: another
	// request at the same time would otherwise send a list without this
	// app, or this one without its app.
	release, err := h.store.LockSignupChange(ctx)
	if err != nil {
		return err
	}
	release = sync.OnceFunc(release)
	defer release()
	look, err := h.look(ctx)
	if err != nil {
		return ownerFail(err)
	}
	if look == nil || look.out.claimed() {
		// The claim happened just now: the session answers from here on.
		release()
		if dryRun {
			return f.Printer().DryRun("This machine's account was just claimed: would ask the session whether it can use "+name, nil)
		}
		return requestOfSession(ctx, f, name, "")
	}
	if look.out.Status == signupExpired {
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			msg:    "nobody claimed this OneCLI account by " + endDay(h.rec.ExpiresAt) + ", so it ended",
			action: "run 'onecli signup --computer " + h.computer() + " --services " + name + "' to start again"}
	}
	services := look.out.Services
	asked := mapRows(services, func(sv signupServiceOut) string { return sv.Name })
	if !slices.Contains(asked, name) {
		asked = append(asked, name)
		if len(asked) > maxAskedServices {
			return validationErr("the sign-up asks for the most services it can: your person adds more after the claim")
		}
		change := api.SignupChange{Services: asked}
		if dryRun {
			return f.Printer().DryRun("Would add "+name+" to what this machine's unclaimed account asks for",
				map[string]any{"api": h.rec.API, "request": map[string]any{"method": "PATCH", "path": "/v2/signups/me", "body": change}})
		}
		got, err := api.New(h.rec.API, h.key).ChangeSignup(ctx, change)
		if err != nil {
			return ownerFail(err)
		}
		for _, u := range got.UnknownServices {
			if u.Name == name {
				return unknownAppErr(u)
			}
		}
		services = h.read(got.Signup).Services
		asked = mapRows(services, func(sv signupServiceOut) string { return sv.Name })
	} else if dryRun {
		return f.Printer().DryRun("The unclaimed account asks for "+name+" already: nothing would change", map[string]any{"api": h.rec.API})
	}
	r := requestResult{Service: name, Name: labelOf(services, name), Decision: "claim_required", URL: new(h.rec.ClaimURL),
		Reason: "your person has not claimed this OneCLI account yet",
		Signup: &requestSignupOut{Asked: asked}}
	r.Line = new(tapLine(r.Name, h.rec.ClaimURL))
	r.Message = askWords(r.Name, *r.Line)
	return f.Printer().Print(r, requestView)
}

// unknownAppErr refuses an app the catalogue lacks: the server did not
// add it to the sign-up, so no line is given for it.
func unknownAppErr(u api.UnknownService) error {
	msg := output.Clean(u.Name) + " is not in the catalogue, so it was not added"
	if len(u.Closest) > 0 {
		closest := mapRows(u.Closest, output.Clean)
		msg += ". Closest: " + strings.Join(closest, ", ")
	}
	return validationErr(msg)
}
