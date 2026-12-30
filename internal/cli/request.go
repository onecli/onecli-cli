package cli

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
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
// With --another Ready is always false: the other account is not added yet.
// Message is the whole text as a person reads it.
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
	// Accounts is the accounts of the app the session has. null when the
	// server does not say.
	Accounts []requestAccountOut `json:"accounts"`
}

// requestAccountOut is one account of the app. ID is what
// `onecli exec --service-id` takes.
type requestAccountOut struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// toRequestAccountOut cleans an account for the lines. One with no name
// goes by its id.
func toRequestAccountOut(a sessionapi.Account) requestAccountOut {
	out := requestAccountOut{ID: output.Clean(a.ID), Name: output.Clean(a.Name), State: output.Clean(a.State)}
	if strings.TrimSpace(out.Name) == "" {
		out.Name = out.ID
	}
	return out
}

// label is the account's name, and what is wrong with it.
func (a requestAccountOut) label() string {
	if a.State == sessionapi.AccountNeedsReconnecting {
		return a.Name + " (needs reconnecting)"
	}
	return a.Name
}

// signedIn reports whether any of the app's accounts can be called. The
// decision is about the vault's rules only: a call with an account that
// needs reconnecting is refused whatever they allow. No account named (an
// older server, a host) leaves it to the decision.
func signedIn(accounts []requestAccountOut) bool {
	return len(accounts) == 0 || slices.ContainsFunc(accounts, func(a requestAccountOut) bool {
		return a.State != sessionapi.AccountNeedsReconnecting
	})
}

// requestSignupOut says the app was added to the unclaimed sign-up: the
// person adds it when they claim.
type requestSignupOut struct {
	Asked []string `json:"asked"`
}

// printRequest prints r. The text is r.Message as it was built, from words
// already cleaned: the printer would make its lines one.
func (f *Factory) printRequest(r requestResult) error {
	return f.Printer().Print(r, output.Message(func(_ requestResult, st output.Style) string {
		if r.Ready {
			return st.Success(r.Message) + "\n"
		}
		return r.Message + "\n"
	}))
}

// readyWords is the text of an app the session can call: which account
// that is, and how to pick one of several. canAdd says the server has a
// link for one more, so --another gives a line. With no account named,
// by an older server say, it is the first line alone.
func readyWords(r requestResult, vault string, canAdd bool) string {
	var b strings.Builder
	switch len(r.Accounts) {
	case 0:
		return r.Name + " is ready."
	case 1:
		b.WriteString(r.Name + " is ready: " + r.Accounts[0].label() + ".")
	default:
		b.WriteString(r.Name + " is ready, with " + strconv.Itoa(len(r.Accounts)) + " accounts:")
		for _, a := range r.Accounts {
			b.WriteString("\n  " + a.label() + ", id " + a.ID)
		}
		b.WriteString("\nName the one to use: " + withVault("onecli exec", vault) + " --service-id <id> -- <command>")
	}
	if canAdd {
		b.WriteString("\nFor a different account: " + withVault("onecli request "+output.Clean(r.Service)+" --another", vault))
	}
	return b.String()
}

// The words of an answer that is not ready. An agent relays the line as
// it is.
func tapLine(name, url string) string { return "Tap to add " + name + ": " + url }
func askWords(name, line, then string) string {
	return "Nothing was sent. Only your person can add " + name + ".\n" +
		"Send them this line, and nothing else: " + line + "\n" +
		"Then stop. " + then
}

// notReadyWords is the text when no link fixes it.
func notReadyWords(name, why string) string {
	return "Nothing was sent. " + name + " is not ready: " + why + ".\nThere is no link for this: tell your person."
}

const thenAskAgain = "Run this again when they say it's done."

// thenListServices is the step after another account: the app may be
// ready already, so asking again says nothing new.
func thenListServices(vault string) string {
	return "When they say it's done, see the new account and its id with: " + withVault("onecli services", vault)
}

func newRequestCmd(f *Factory) *cobra.Command {
	var vault string
	var another, dryRun bool
	cmd := &cobra.Command{
		Use:   "request <app|host>",
		Short: "Get the line to send your person to add Gmail, GitHub or any app",
		Long: `Ask whether this session can use an app, and when it cannot, get the
one line to send your person. Nothing is sent to the app.

<app|host> is an app id of the catalogue (gmail, github) or a host
(api.stripe.com).

Ready, it prints which account that is: "Gmail is ready: sam@acme.com."
Ready is about the accounts it names and no other. With two or more it
lists each with its id: name the one to use with
'onecli exec --service-id <id> -- <command>'.

For a different account of an app (a personal Gmail next to the work one),
use --another. It gives the line to send, "Tap to add another Gmail
account: <link>", whether or not the app is ready, and ready is then
false. When your person says it's done, 'onecli services' lists the new
account and its id. It takes an app, not a host, and works once your
person claimed the account. Never build or change a link yourself.

Not ready, it prints three lines: that nothing was sent, the line to send
your person ("Tap to add Gmail: <link>"), and to stop until they say it's
done. Send that line as it is, and nothing else: only your person can add
an app, and the link takes them to the one page where they do.

Before your person claimed the account 'onecli signup' made, it adds the
app to what the sign-up asks for, and the line is the claim link.

It succeeds (exit 0) either way: getting the line is what it is for. Read
ready, or the first line, to know which. It fails only when nothing is
known: no session, a server that did not answer, a name it refused. With
--another it also fails when the server has no link for another account.

With --vault, the commands it prints name that vault too: keep it.

The session is found as for 'onecli check': ONECLI_AGENT_TOKEN, the
'onecli run' it is inside, agent.env, then your sign-in.

--dry-run shows the change it would make to the sign-up, and sends no
change. With a session it sends nothing at all.

To ask about one call, use 'onecli check <method> <url>'. To send one,
use 'onecli exec -- <command>'.`,
		Example: `  onecli request gmail
  onecli request gmail --another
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
			return runRequest(cmd.Context(), f, args[0], vault, another, dryRun)
		},
	}
	addSessionVaultFlag(cmd, &vault)
	cmd.Flags().BoolVar(&another, "another", false, "Get the line to add one more account of the app, even when it is ready")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// errACall is the refusal of a call where an app or a host goes.
var errACall = validationErr("'onecli request' takes an app or a host, not a call: to send a call, run 'onecli exec -- <command>'")

// errAnotherOfHost is the refusal of --another with a host. A host has a
// dot, which no app id has.
var errAnotherOfHost = validationErr("--another takes an app id of the catalogue (gmail), not a host")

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

func runRequest(ctx context.Context, f *Factory, name, vault string, another, dryRun bool) error {
	if err := checkRequestName(name); err != nil {
		return err
	}
	if another && strings.Contains(name, ".") {
		return errAnotherOfHost
	}
	// The sign-up answers only when the session would come from the
	// sign-in it made: a token handed to this place is another account.
	if way, err := f.sessionWayFor(vault); err == nil && way == waySignIn && vault == "" {
		if h, ok := f.signupHere(); ok && !h.rec.Claimed {
			h.preview = dryRun
			return requestBeforeClaim(ctx, f, h, name, another, dryRun)
		}
	}
	return requestOfSession(ctx, f, name, vault, another, dryRun)
}

// requestOfSession asks the session what it would do with calls to name.
// A session started with a key takes the vault's new services first, at
// once: the agent runs this again right after its person added the app.
func requestOfSession(ctx context.Context, f *Factory, name, vault string, another, dryRun bool) error {
	ask := sessionapi.CheckRequest{Service: name}
	if dryRun {
		would := "Would ask the session whether it can use " + name
		if another {
			would = "Would ask the session for the link to add another " + name + " account"
		}
		return f.Printer().DryRun(would+". Nothing is changed",
			map[string]any{"request": map[string]any{"method": "POST", "path": "/v2/agent-sessions/me/check", "body": ask}})
	}
	a, err := f.sessionAccessFor(ctx, vault, true)
	if err != nil {
		return err
	}
	got, err := a.client.CheckCall(ctx, a.token, ask)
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
	r := requestAnswer(name, vault, got)
	if another {
		if r, err = anotherAnswer(r, vault, got); err != nil {
			return err
		}
	}
	return f.printRequest(r)
}

// anotherAnswer is r with the line to add one more account of the app,
// whatever the decision is on the ones the session has. The link is the
// server's: with none there is no line, and none is made up.
func anotherAnswer(r requestResult, vault string, c sessionapi.Check) (requestResult, error) {
	if c.AnotherURL == nil {
		return r, &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error,
			msg:    "this OneCLI server gives no link to add another account",
			action: "tell your person: they add the account on the vault's page in the dashboard. Do not build a link yourself"}
	}
	link := output.Clean(*c.AnotherURL)
	what := "another " + r.Name + " account"
	r.Ready, r.URL, r.Line = false, &link, new(tapLine(what, link))
	r.Message = askWords(what, *r.Line, thenListServices(vault))
	return r, nil
}

// requestAnswer is the check's answer as `request` prints it.
func requestAnswer(name, vault string, c sessionapi.Check) requestResult {
	r := requestResult{Service: name, Name: output.Clean(name), App: c.App, Decision: c.Decision, Reason: output.Clean(c.Reason), Code: c.Code, URL: c.URL}
	if c.App != nil && c.App.Name != "" {
		r.Name = output.Clean(c.App.Name)
	}
	if c.Accounts != nil {
		r.Accounts = mapRows(c.Accounts, toRequestAccountOut)
	}
	usable := c.Decision == "allowed" || c.Decision == "needs_approval"
	switch {
	case usable && signedIn(r.Accounts):
		r.Ready = true
		r.Message = readyWords(r, vault, c.AnotherURL != nil)
	case c.URL != nil:
		r.Line = new(tapLine(r.Name, output.Clean(*c.URL)))
		r.Message = askWords(r.Name, *r.Line, thenAskAgain)
	case usable:
		// The rules allow it, and every account needs reconnecting.
		r.Message = notReadyWords(r.Name, strings.Join(mapRows(r.Accounts, requestAccountOut.label), ", "))
	default:
		// Nothing a person can open fixes it: a rule refuses it, say.
		r.Message = notReadyWords(r.Name, strings.TrimSuffix(r.Reason, "."))
	}
	return r
}

// requestBeforeClaim adds name to what the unclaimed sign-up asks for,
// keeping what it asked, and answers with the claim link: the person adds
// the app as they claim. One more account of an app is refused: a sign-up
// asks for apps, not for accounts, and has no vault of the person's yet.
func requestBeforeClaim(ctx context.Context, f *Factory, h *signupHere, name string, another, dryRun bool) error {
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
		return requestOfSession(ctx, f, name, "", another, dryRun)
	}
	if look.out.Status == signupExpired {
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			msg:    "nobody claimed this OneCLI account by " + endDay(h.rec.ExpiresAt) + ", so it ended",
			action: "run 'onecli signup --computer " + h.computer() + " --services " + name + "' to start again"}
	}
	if another {
		return &cliError{code: exitcode.CodeClaimRequired, exit: exitcode.Forbidden,
			msg:    "your person has to claim this OneCLI account before another account of an app can be added",
			action: "send your person the claim link 'onecli status' shows. Once they claimed, run 'onecli request " + name + " --another' again"}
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
	r := requestResult{Service: name, Name: output.Clean(labelOf(services, name)), Decision: "claim_required", URL: new(h.rec.ClaimURL),
		Reason: "your person has not claimed this OneCLI account yet",
		Signup: &requestSignupOut{Asked: asked}}
	r.Line = new(tapLine(r.Name, output.Clean(h.rec.ClaimURL)))
	r.Message = askWords(r.Name, *r.Line, thenAskAgain)
	return f.printRequest(r)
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
