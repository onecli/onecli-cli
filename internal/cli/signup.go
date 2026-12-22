package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// testKeyHost is the host of the Test key every new account has. It is
// the one host an unclaimed account reaches.
const testKeyHost = "httpbin.org"

// proofURL answers 401 to a call with no credential and 200 to one the
// gateway added the Test key to. Tests point it at a stand-in.
var proofURL = "https://" + testKeyHost + "/bearer"

// proofTimeout bounds each of the proof's two calls.
const proofTimeout = 20 * time.Second

// The most services a sign-up asks for, and the longest name of one, as
// the server has them.
const (
	maxAskedServices = 20
	maxAskedName     = 253
)

// signupResult is what `onecli signup` prints. The device key is in no
// field of it. ClaimURL is the one secret shown: it is what the agent
// hands to its person.
type signupResult struct {
	// Status is unclaimed, opened or claimed.
	Status    string  `json:"status"`
	ClaimURL  string  `json:"claim_url,omitempty"`
	Code      string  `json:"code,omitempty"`
	ExpiresAt *string `json:"expires_at"`
	// Proof is null when the proof did not run.
	Proof    *proofOut     `json:"proof"`
	Services askedOut      `json:"services"`
	Limits   *signupLimits `json:"limits,omitempty"`
	Mail     string        `json:"mail,omitempty"`
	Message  string        `json:"message_for_person,omitempty"`
	Next     []string      `json:"next"`
}

// proofOut is the proof that the gateway adds a credential: the status of
// one call made directly, and of the same call through OneCLI.
type proofOut struct {
	Direct        int `json:"direct"`
	ThroughOneCLI int `json:"through_onecli"`
}

// askedOut are the services the agent asked for: the ones the server
// took, and the names its catalogue lacks with the closest it has.
type askedOut struct {
	Asked   []string     `json:"asked"`
	Unknown []unknownOut `json:"unknown"`
}

type unknownOut struct {
	Name    string   `json:"name"`
	Closest []string `json:"closest"`
}

// signupLimits says what an unclaimed account can do.
type signupLimits struct {
	Hosts []string `json:"hosts"`
	Note  string   `json:"note"`
}

// signedInResult is what `onecli signup` prints on a machine that is
// signed in another way: nothing was made.
type signedInResult struct {
	Status  string   `json:"status"`
	Message string   `json:"message"`
	Next    []string `json:"next"`
}

var signedInView = output.Message(func(r signedInResult, st output.Style) string {
	return st.Success(r.Message) + "\n"
})

var signupView = output.Message(func(r signupResult, st output.Style) string {
	var b strings.Builder
	if r.Status == api.SignupClaimed {
		b.WriteString(st.Success("This machine's OneCLI account is claimed") + "\n")
	} else {
		b.WriteString(st.Success("This machine has a OneCLI account that waits for your person to claim it") + "\n")
	}
	var rows [][2]string
	if r.ClaimURL != "" {
		rows = append(rows, [2]string{"Claim link", r.ClaimURL}, [2]string{"Code", r.Code})
	}
	if r.ExpiresAt != nil {
		rows = append(rows, [2]string{"Ends", *r.ExpiresAt})
	}
	if r.Proof != nil {
		rows = append(rows, [2]string{"Proof", fmt.Sprintf("%s answered %d directly and %d through OneCLI", proofURL, r.Proof.Direct, r.Proof.ThroughOneCLI)})
	}
	if len(r.Services.Asked) > 0 {
		rows = append(rows, [2]string{"Asked", strings.Join(r.Services.Asked, ", ")})
	}
	for _, u := range r.Services.Unknown {
		hint := "not in the catalogue"
		if len(u.Closest) > 0 {
			hint += ", closest: " + strings.Join(u.Closest, ", ")
		}
		rows = append(rows, [2]string{"Unknown", u.Name + " (" + hint + ")"})
	}
	if r.Mail != "" {
		rows = append(rows, [2]string{"Mail", r.Mail})
	}
	writeAligned(&b, rows, st)
	if r.Limits != nil {
		b.WriteString("\n" + st.Dim(r.Limits.Note) + "\n")
	}
	if r.Message != "" {
		b.WriteString("\n" + st.Bold("Send your person this:") + "\n" + r.Message + "\n")
	}
	b.WriteString("\n" + st.Dim("Next: "+strings.Join(r.Next, ", ")) + "\n")
	return b.String()
})

// signupOptions are `onecli signup`.
type signupOptions struct {
	f *Factory

	Computer string
	Services []string
	Email    string
	Name     string
	UseOnly  bool
	Wait     bool
	New      bool
	NoProof  bool
	DryRun   bool
}

func newSignupCmd(f *Factory) *cobra.Command {
	o := &signupOptions{f: f}
	cmd := &cobra.Command{
		Use:   "signup",
		Short: "Start alone: an account your person claims later",
		Long: `Make a OneCLI account for this machine with no person here: no email, no
password, no browser. It is unclaimed: an account of its own with one
vault and the Test key, which lasts 7 days. Your person claims it with
the link this prints, signing in or signing up the normal way, and what
you asked for is listed for them to connect.

--computer says whose computer this is, and is required:
  agent    this computer is yours: it becomes a machine on one vault of
           your person's. It stores an auth key (auth-key) that only
           starts agent sessions, and has no end date: it stops by itself
           after 90 days unused
  person   this computer is your person's: it becomes one of their
           devices. It stores a device key (device-key) that manages as
           them too, unless you add --use-only

The key goes in ~/.onecli/credentials (mode 0600), or in the folder
ONECLI_CREDENTIALS_DIR names, and is never printed.
It only starts agent sessions until the claim. Your person may choose
the other kind on the claim page: then the next command collects the
key of that kind by itself, and the old one stops working.

It then proves the setup: one call to the Test key's host directly, which
answers 401, and the same call through OneCLI, which answers 200.

The answer holds the claim link, the code the claim page shows, and
message_for_person: a message ready to send. The link is for your
person and nobody else.

Before the claim only 'onecli exec' works, and only the Test key's host
is reached: any other call is answered by OneCLI with claim_required.
'onecli connect' and 'onecli run' wait for the claim.

--services takes app ids of the catalogue, or hosts. A name the catalogue
lacks never fails the sign-up: it comes back under unknown with the
closest names. --email lets only a sign-in with that address claim, and
OneCLI sends it one mail. Pass only an address your person gave you.

Run again, it shows the account and changes nothing. With --services or
--email it changes what was asked, and --computer may be left out. --new
deletes the unclaimed account and starts over. On a machine that is
signed in, it makes nothing.

With your person here, 'onecli login' signs in at once instead.`,
		Example: `  onecli signup --computer agent
  onecli signup --computer agent --services github,linear
  onecli signup --computer person --services github --email ada@example.com
  onecli signup --services gmail
  onecli signup --computer agent --new --services github`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseEmpty(cmd, "computer", "services", "email", "name"); err != nil {
				return err
			}
			return o.run(cmd.Context())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.Computer, "computer", "", "Whose `computer` this is: agent (yours, a machine) or person (theirs, a device)")
	fl.StringSliceVar(&o.Services, "services", nil, "The `services` you need, comma-separated: app ids of the catalogue or hosts")
	fl.StringVar(&o.Email, "email", "", "Your person's `address`: only it can claim, and it gets one mail")
	fl.BoolVar(&o.UseOnly, "use-only", false, "With --computer person: after the claim this device only starts agent sessions")
	fl.StringVar(&o.Name, "name", "", "This machine's `name` on the claim page (unset: its hostname)")
	fl.BoolVar(&o.Wait, "wait", false, "Then wait for the first change, as 'onecli wait' does")
	fl.BoolVar(&o.New, "new", false, "Delete the unclaimed account this machine has, and start over")
	fl.BoolVar(&o.NoProof, "no-proof", false, "Do not run the proof")
	addDryRunFlag(cmd, &o.DryRun)
	return cmd
}

// errComputer is the refusal of a sign-up that does not say whose
// computer this is, with what each answer means.
var errComputer = validationErr("say whose computer this is: --computer agent (this computer is yours, it becomes a machine on one vault) " +
	"or --computer person (this computer is your person's, it becomes their device)")

// check refuses input the server would refuse, before any call.
func (o *signupOptions) check() error {
	switch o.Computer {
	case "", api.ComputerPerson, api.ComputerAgent:
	default:
		return errComputer
	}
	if o.UseOnly && o.Computer == api.ComputerAgent {
		return validationErr("--use-only goes with --computer person only: a machine only starts agent sessions already")
	}
	if err := checkSessionName(o.Name); err != nil {
		return err
	}
	if len(o.Services) > maxAskedServices {
		return validationErr(fmt.Sprintf("--services takes at most %d names", maxAskedServices))
	}
	for _, name := range o.Services {
		if name == "" || len(name) > maxAskedName || validate.NoControlChars(name) != nil {
			return validationErr(fmt.Sprintf("invalid service: give an app id of the catalogue or a host, of 1 to %d characters", maxAskedName))
		}
	}
	if o.Email != "" && (!strings.Contains(o.Email, "@") || len(o.Email) > 254 || validate.NoControlChars(o.Email) != nil) {
		return validationErr("invalid email: give the address your person signs in with")
	}
	return nil
}

func (o *signupOptions) run(ctx context.Context) error {
	f := o.f
	if err := o.check(); err != nil {
		return err
	}
	h, mine := f.signupHere()
	if !mine {
		// A run that was handed a key and lost it is not a machine with no
		// sign-in: nothing is made for it. Nor is anything made for a named
		// folder that could not keep it.
		if config.EnvKeysLost() != "" || errors.Is(f.storedSignIn().err, config.ErrCredentialsDir) {
			return f.notSignedIn()
		}
		if msg := f.signedInAnotherWay(); msg != "" {
			return f.Printer().Print(signedInResult{Status: "signed_in", Message: msg, Next: []string{"onecli whoami"}}, signedInView)
		}
		return o.create(ctx, false)
	}
	h.preview = o.DryRun
	look, err := h.look(ctx)
	switch {
	case api.IsStatus(err, http.StatusUnauthorized):
		// The key works nowhere: the account was deleted from here with
		// --new by another command, or it ended.
		return o.create(ctx, false)
	case err != nil:
		return ownerFail(err)
	case look == nil:
		return f.Printer().Print(signedInResult{Status: "signed_in",
			Message: "this machine is signed in: its account was claimed. Nothing was made", Next: []string{"onecli whoami"}}, signedInView)
	case look.out.Status == signupExpired:
		return o.create(ctx, false)
	}
	asks := len(o.Services) > 0 || o.Email != ""
	switch {
	case look.out.claimed() && (o.New || asks || o.Name != "" || o.UseOnly || !o.sameComputer(h)):
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
			msg:    "this machine's account was claimed already: nothing about the sign-up can change now",
			action: "see 'onecli status'. Your person connects services in the dashboard. To start over as another account, run 'onecli logout' first"}
	case o.New:
		// Refused before the delete: a sign-up that cannot be made must
		// not end the account this machine has.
		if o.Computer == "" {
			return errComputer
		}
		if o.DryRun {
			return o.create(ctx, true)
		}
		if err := api.New(h.rec.API, h.key).DeleteSignup(ctx); err != nil {
			return ownerFail(err)
		}
		return o.create(ctx, false)
	case o.Name != "" || o.UseOnly || !o.sameComputer(h):
		return validationErr("--computer, --name and --use-only are set when the account is made: add --new to delete this one and start over")
	case asks:
		return o.change(ctx, h)
	}
	if o.DryRun {
		return f.Printer().DryRun("Would show the account this machine signed up for, and change nothing", map[string]any{"api": h.rec.API})
	}
	return o.finish(ctx, h, look, signupResult{Services: askedOut{Unknown: []unknownOut{}}})
}

// sameComputer reports whether --computer, when given, names this
// sign-up's kind: the one it was made with, or the one of the key held
// here, which a claim that chose the other kind changes. Setup run again
// passes the first one.
func (o *signupOptions) sameComputer(h *signupHere) bool {
	return o.Computer == "" || o.Computer == h.rec.Computer || o.Computer == h.computer()
}

// signedInAnotherWay says how this machine is signed in when it is, and
// not by a sign-up of its own: with a key in the environment, or with a
// stored sign-in, whichever API that one is for. "" when it is not. A
// sign-up would replace what is stored, so none is made over it.
func (f *Factory) signedInAnotherWay() string {
	switch st := f.storedSignIn(); {
	case !f.SignIn().Empty():
		return "this machine is signed in already. Nothing was made"
	case st.err != nil:
		return "this machine holds a stored sign-in that could not be read (" + st.err.Error() + "). Nothing was made"
	case !st.in.Empty():
		return "this machine holds a sign-in for " + output.Clean(st.host) + ". Nothing was made"
	}
	return ""
}

// errNoAgentSignups is the failure of a sign-up at a OneCLI with no such
// route: a server older than agent sign-ups.
func errNoAgentSignups(host string) error {
	return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
		msg:    "the OneCLI at " + output.Clean(host) + " is older than agent sign-ups and has none",
		action: "ask your person to update it, or sign in with them: 'onecli login'"}
}

// create makes the unclaimed account, stores its key and its record, runs
// the proof and prints the answer. replaces says an account this machine
// has is deleted first, for the dry run's words.
func (o *signupOptions) create(ctx context.Context, replaces bool) error {
	f := o.f
	if o.Computer == "" {
		return errComputer
	}
	host := f.APIHost()
	client := api.New(host, "")
	// Before the call: a folder that cannot be found is said now, not
	// after the server made a key nobody can store.
	store, err := auth.Default()
	if err != nil {
		return err
	}
	in := api.NewSignup{Computer: o.Computer, Name: o.Name, Kind: f.agentKind(""), Services: o.Services, Email: o.Email, UseOnly: o.UseOnly}
	if in.Name == "" {
		in.Name = machineName()
	}
	if o.DryRun {
		detail := map[string]any{"api": host, "request": map[string]any{"method": "POST", "path": "/v2/signups", "body": in}}
		if replaces {
			detail["first"] = map[string]any{"method": "DELETE", "path": "/v2/signups/me"}
			return f.Printer().DryRun("Would delete this machine's unclaimed account, sign up again and store the new key", detail)
		}
		return f.Printer().DryRun("Would sign this machine up for an unclaimed account and store its key", detail)
	}
	got, err := client.SignUp(ctx, in)
	switch {
	case api.IsStatus(err, http.StatusNotFound):
		return errNoAgentSignups(host)
	case api.IsStatus(err, http.StatusTooManyRequests):
		e, _ := errors.AsType[*api.APIError](err)
		return &cliError{code: exitcode.CodeRateLimited, exit: exitcode.Error, msg: e.Message, cause: e,
			action: waitAction(e.RetryAfter, "wait") + ", then run 'onecli signup' again. With your person here, 'onecli login' signs in without the wait"}
	case err != nil:
		return ownerFail(err)
	}
	h, err := o.store(ctx, store, host, got)
	if err != nil {
		// A key nobody holds must not stay live for a week.
		if o.validKey(got.Key) {
			_ = api.New(host, got.Key).DeleteSignup(ctx)
		}
		return err
	}
	res := signupResult{Mail: got.Mail, Services: askedOut{Unknown: unknownOuts(got.UnknownServices)}}
	if !o.NoProof {
		if res.Proof, err = f.prove(ctx, h.key); err != nil {
			f.Printer().Warn("the proof did not run (" + err.Error() + "). The account is made. Run it yourself: onecli exec -- curl -s " + proofURL)
		}
	}
	look := &signupLook{out: h.read(got.Signup)}
	return o.finish(ctx, h, look, res)
}

// validKey reports whether key has the shape of the key a sign-up for
// this computer is handed: a device key for a person's, an auth key for
// the agent's own.
func (o *signupOptions) validKey(key string) bool {
	if o.Computer == api.ComputerAgent {
		return validate.AuthKey(key) == nil
	}
	return validate.DeviceKey(key) == nil
}

// store checks what the server handed over and stores it: the key (with
// its device, for a person's computer) as a sign-in stores them, with the sign-up's record, in
// one step. The sign-in this run read at its start is replaced: it is
// none, or this machine's earlier sign-up, which is over. The vault saved
// as its default goes in that step too, and the sessions its commands
// shared go after it. A sign-in another command stored since is not
// replaced: the sign-up fails, and the caller deletes its account. So it
// does when the files cannot be written, and then none of them stays.
func (o *signupOptions) store(ctx context.Context, store *auth.Store, host string, got api.CreatedSignup) (*signupHere, error) {
	f := o.f
	tokenID := sessionstore.TokenID(got.Key)
	var ends time.Time
	endErr := errors.New("no end")
	if got.ExpiresAt != nil {
		ends, endErr = time.Parse(time.RFC3339, *got.ExpiresAt)
	}
	if !o.validKey(got.Key) || tokenID == "" || got.Identity.ID == "" ||
		validate.URL(got.ClaimURL) != nil || got.Code == "" || endErr != nil {
		return nil, errors.New("the server's answer was not a sign-up that is safe to store, so nothing was saved")
	}
	in := auth.SignInOf(got.Key)
	if in.DeviceKey != "" {
		in.DeviceID = got.Identity.ID
	}
	rec := auth.Signup{API: host, TokenID: tokenID, Computer: o.Computer, ClaimURL: got.ClaimURL, Code: got.Code, ExpiresAt: ends, VaultID: got.VaultID}
	was := f.storedSignIn()
	// The vault an earlier sign-in saved as the default is none of this
	// account's. It has one vault, which a command finds by itself. The
	// default is removed in the step that stores the sign-in: later, it
	// could be one a command saved for a sign-in stored after this one.
	// A sign-up kept in a folder of its own replaced no sign-in of the
	// person's: their default stays, and is not used here.
	var vaultErr error
	err := store.StoreSignup(was.in, in, host, rec, func() {
		if !config.CredentialsDirNamed() {
			vaultErr = config.UnsetConfigValue("vault")
		}
	})
	if errors.Is(err, auth.ErrSignInChanged) {
		return nil, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict, cause: err,
			msg:    "another sign-in was stored on this machine while this sign-up ran, so the new account was not kept",
			action: "see how this machine is signed in now: 'onecli whoami'"}
	}
	if err != nil {
		return nil, &cliError{code: exitcode.CodeError, exit: exitcode.Error, cause: err,
			msg:    "the sign-up could not be stored (" + err.Error() + "), so the account was not kept",
			action: "make the credentials folder (" + store.Dir() + ") writable by you, then run 'onecli signup' again"}
	}
	if vaultErr != nil {
		f.Printer().Warn("the vault saved for an earlier sign-in could not be removed (" + vaultErr.Error() +
			"). Remove it yourself: onecli vaults use --unset")
	}
	if !was.in.Empty() {
		f.endStoredSessions(ctx, sessionEnders(was.in, was.host))
	}
	return &signupHere{f: f, store: store, key: got.Key, rec: rec}, nil
}

// change sends what --services and --email ask of an unclaimed account.
func (o *signupOptions) change(ctx context.Context, h *signupHere) error {
	change := api.SignupChange{Services: o.Services, Email: o.Email}
	if o.DryRun {
		return o.f.Printer().DryRun("Would change what this machine's unclaimed account asks for",
			map[string]any{"api": h.rec.API, "request": map[string]any{"method": "PATCH", "path": "/v2/signups/me", "body": change}})
	}
	got, err := api.New(h.rec.API, h.key).ChangeSignup(ctx, change)
	if err != nil {
		return ownerFail(err)
	}
	look := &signupLook{out: h.read(got.Signup)}
	return o.finish(ctx, h, look, signupResult{Mail: got.Mail, Services: askedOut{Unknown: unknownOuts(got.UnknownServices)}})
}

// finish fills res from how the sign-up stands, waits for a change with
// --wait, says the reminder and prints the answer.
func (o *signupOptions) finish(ctx context.Context, h *signupHere, look *signupLook, res signupResult) error {
	f := o.f
	h.tell(look, true)
	if o.Wait && !look.out.settled() {
		// The person needs the message now, while this waits. It goes to
		// stderr: stdout keeps the one final answer.
		f.Printer().Stderr(messageForPerson(look.out, h.rec))
		var err error
		if look, err = h.waitForChange(ctx, waitDefault); err != nil {
			return err
		}
		if len(look.changes) > 0 {
			h.tell(look, true)
		}
	}
	out := look.out
	res.Status, res.ExpiresAt = out.Status, out.ExpiresAt
	res.Services.Asked = mapRows(out.Services, func(sv signupServiceOut) string { return sv.Name })
	res.Next = []string{"onecli status"}
	if !out.claimed() {
		res.ClaimURL, res.Code, res.Message = out.ClaimURL, out.Code, messageForPerson(out, h.rec)
		res.Limits = &signupLimits{Hosts: []string{testKeyHost},
			Note: "Until the claim only 'onecli exec' works and only " + testKeyHost + " is reached, under an hourly limit. " +
				"Every other call is answered by OneCLI with claim_required. This sign-in lives on this machine."}
		res.Next = []string{"onecli wait", "onecli status"}
	}
	return f.Printer().Print(res, signupView)
}

// unknownOuts are the asked names the catalogue lacks, never null.
func unknownOuts(unknown []api.UnknownService) []unknownOut {
	out := make([]unknownOut, len(unknown))
	for i, u := range unknown {
		out[i] = unknownOut{Name: u.Name, Closest: append([]string{}, u.Closest...)}
	}
	return out
}

// messageForPerson is the message an agent sends its person, ready to
// send: what it asks for, the claim link, until when, and the code the
// page must show. The link ends its line, so no full stop is taken for
// part of it.
func messageForPerson(s signupOut, rec auth.Signup) string {
	names := mapRows(s.Services, signupServiceOut.label)
	use, approve := "your apps and keys for you without holding them", "approve me"
	if len(names) > 0 {
		use, approve = listWords(names)+" for you without holding your keys", "approve me and connect them"
	}
	return "I set up OneCLI so I can use " + use + ". Open this link to " + approve +
		". It takes about a minute and works until " + endDay(rec.ExpiresAt) + ":\n" + rec.ClaimURL +
		"\nThe page should show the code " + rec.Code + "."
}

// listWords joins names as a sentence lists them: a, b and c.
func listWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// prove shows that the gateway adds a credential the agent never holds:
// it makes one call to proofURL directly, and the same call through the
// gateway with the session the commands of key share on its one vault. It
// starts that session, so the first 'onecli exec' finds it ready. The
// numbers are the status codes the two calls got.
func (f *Factory) prove(ctx context.Context, key string) (*proofOut, error) {
	src, err := f.newSessionSource(key, sessionstore.Implicit)
	if err != nil {
		return nil, err
	}
	vault, _, err := f.onlyVault(ctx, api.New(src.api, key))
	if err != nil {
		return nil, err
	}
	src.vaultID, src.vaultName = vault.ID, vault.Name
	sess, err := src.Session(ctx)
	if err != nil {
		return nil, err
	}
	through := gatewayClient(sess, src.api)
	direct := &http.Client{Transport: api.Transport(), Timeout: proofTimeout}
	var proof proofOut
	var directErr, throughErr error
	var wg sync.WaitGroup
	wg.Go(func() { proof.Direct, directErr = statusOf(ctx, direct) })
	proof.ThroughOneCLI, throughErr = statusOf(ctx, through)
	wg.Wait()
	if err := errors.Join(directErr, throughErr); err != nil {
		return nil, err
	}
	return &proof, nil
}

// statusOf is the status client gets from proofURL.
func statusOf(ctx context.Context, client *http.Client) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proofURL, http.NoBody)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// gatewayClient is a client whose calls go through the gateway as sess,
// trusting the gateway's certificate on top of the system's. apiHost is
// the API the session came from (see localGatewayAddress).
func gatewayClient(sess sessionstore.Session, apiHost string) *http.Client {
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	roots.AppendCertsFromPEM([]byte(sess.CAPEM))
	tr := api.Transport()
	tr.Proxy = http.ProxyURL(&url.URL{Scheme: sess.Gateway.Scheme, User: url.UserPassword(gatewayUser, sess.Token),
		Host: localGatewayAddress(sess.Gateway.Address, "", apiHost)})
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr, Timeout: proofTimeout}
}
