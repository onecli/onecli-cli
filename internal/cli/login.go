package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/onecli/onecli-cli/v3/internal/vaultsession"
	"github.com/spf13/cobra"
)

// loginResult is what a sign-in prints, as in 3.2.
type loginResult struct {
	Status    string `json:"status"`
	Email     string `json:"email,omitempty"`
	Name      string `json:"name,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	// UseOnly says the key can only use vaults (login --use-only).
	UseOnly bool `json:"use_only,omitempty"`
	// PreviousKeyRevoked says the key this terminal held before, one
	// onecli login made, was revoked (see retireKey).
	PreviousKeyRevoked bool `json:"previous_key_revoked,omitempty"`
}

var loginView = output.Message(func(r loginResult, st output.Style) string {
	who := r.Email
	if r.Name != "" {
		who = r.Name + " (" + r.Email + ")"
	}
	text := st.Success("Signed in as "+who) + "\n"
	if r.ExpiresAt != "" {
		text += st.Dim("The key for this terminal expires "+r.ExpiresAt+".") + "\n"
	}
	if r.UseOnly {
		text += st.Dim("This key can only use vaults: it runs commands through them, and manages nothing.") + "\n"
	}
	if r.PreviousKeyRevoked {
		text += st.Dim("The key this terminal had before is revoked.") + "\n"
	}
	return text
})

// statusOK is the answer of a command that has nothing else to say.
type statusOK struct {
	Status string `json:"status"`
}

// loginTimeout is how long a browser sign-in is waited for by default.
const loginTimeout = 5 * time.Minute

// loginOptions are `onecli login`.
type loginOptions struct {
	f *Factory

	APIKey  string
	keySet  bool
	NoOpen  bool
	Timeout time.Duration
	DryRun  bool
	Quiet   string
	// Kind is which agent signs in, from --kind or guessed (claude, ...).
	Kind string
	// UseOnly asks for a key that can only use vaults.
	UseOnly bool
}

func newLoginCmd(f *Factory) *cobra.Command {
	o := &loginOptions{f: f}
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in with your browser",
		Long: `Sign in to manage your vaults, items, agents and keys. It shows a code,
then opens the dashboard in your browser a few seconds later: check that
the page shows the same code. Once you confirm there, the server makes an
API key for this terminal and hands it over once. The key is stored in
~/.onecli/credentials/api-key (mode 0600). ONECLI_API_KEY, when set, is
used instead.

With --api-key, it stores a key you already have instead. Give - to read
it from standard input, so it is not in your shell history.

The browser sign-in says which agent signs in (--kind, else guessed from
the environment), so the dashboard can name the key: "Dana's Claude".

With --use-only, the key you approve can only use vaults: run commands
through them ('onecli exec --vault <vault> -- ...'), and manage nothing.

Signing in again removes the vault sessions saved on this machine, and
revokes the key stored before if onecli login made it, so this computer
holds one login key. A key made in the dashboard is left as it is.`,
		Example: `  onecli login
  onecli login --use-only
  onecli login --no-open
  onecli login --no-open --kind codex
  printf '%s' "$ONECLI_KEY" | onecli login --api-key -`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.keySet = cmd.Flags().Changed("api-key")
			return o.run(cmd.Context())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.APIKey, "api-key", "", "Store this API `key` instead; - reads it from standard input")
	fl.BoolVar(&o.NoOpen, "no-open", false, "Print the sign-in link without opening a browser")
	fl.DurationVar(&o.Timeout, "timeout", loginTimeout, "How long to wait for the browser sign-in")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show what would happen, without signing in")
	fl.BoolVar(&o.UseOnly, "use-only", false, "Ask for a key that can only use vaults, not manage them")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent signs in: claude, codex, cursor, hermes, opencode, openclaw (unset: guessed)")
	addQuietFlag(cmd, &o.Quiet)
	return cmd
}

func (o *loginOptions) run(ctx context.Context) error {
	f := o.f
	key := o.APIKey
	if o.keySet {
		if o.NoOpen {
			return validationErr("--no-open cannot be used with --api-key")
		}
		if o.Kind != "" {
			return validationErr("--kind cannot be used with --api-key: it names the key a browser sign-in makes")
		}
		if o.UseOnly {
			return validationErr("--use-only cannot be used with --api-key: it asks for the key a browser sign-in makes")
		}
		switch key {
		case "-":
			var err error
			if key, err = f.readKey(); err != nil {
				return err
			}
		case "":
		default:
			f.Printer().Warn("a key given on the command line shows in ps and your shell history. Use: --api-key - (reads standard input).")
		}
		if validate.APIKey(key) != nil {
			return validationErr("invalid API key: a OneCLI key starts with oc_")
		}
	} else if o.Timeout <= 0 {
		return validationErr("--timeout must be positive")
	}
	host := f.APIHost()
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	kind := ""
	if key == "" {
		kind = f.agentKind(o.Kind)
	}
	if o.DryRun {
		return f.Printer().DryRun("Would sign in and store a verified API key", map[string]any{"browser": key == "", "api": host, "kind": kind, "use_only": o.UseOnly})
	}
	var res loginResult
	var err error
	if key != "" {
		res, err = f.storeVerifiedKey(ctx, host, key, "")
	} else {
		res, err = f.loginWithBrowser(ctx, host, !o.NoOpen, o.Timeout, api.CLIAuthStart{Kind: kind, UseOnly: o.UseOnly})
	}
	if err != nil {
		return err
	}
	return f.print(res, loginView, o.Quiet)
}

// loginWithBrowser runs the browser sign-in and stores the key it gets.
func (f *Factory) loginWithBrowser(ctx context.Context, host string, open bool, timeout time.Duration, start api.CLIAuthStart) (loginResult, error) {
	b := &browserLogin{
		start:    start,
		client:   api.New(host, ""),
		notify:   f.Printer().Stderr,
		interval: 2 * time.Second,
		timeout:  timeout,
		sleep:    f.Sleep,
	}
	if open {
		b.open = f.OpenBrowser
		if f.personWatches() {
			b.live = overwriteLine(f.Streams.Err)
		}
	}
	key, err := b.run(ctx)
	if err != nil {
		return loginResult{}, err
	}
	res, err := f.storeVerifiedKey(ctx, host, key, b.expiresAt)
	if err != nil {
		return res, err
	}
	// Said only when the server says so: an older server ignores
	// --use-only and makes a key that can manage.
	res.UseOnly = slices.Equal(b.permissions, []string{"use"})
	if start.UseOnly && !res.UseOnly {
		f.Printer().Stderr("Warning: this server does not make use-only keys yet, so the key it made can manage too. " +
			"Revoke it in the dashboard (Settings > API keys) if you do not want that.")
	}
	return res, nil
}

// storeVerifiedKey checks key against the API, then stores it. The vault
// sessions saved for the key it replaces go with it, and so does that key
// when onecli login made it (retireKey).
func (f *Factory) storeVerifiedKey(ctx context.Context, host, key, expiresAt string) (loginResult, error) {
	me, err := api.New(host, key).WhoAmI(ctx)
	if err != nil {
		if api.IsStatus(err, http.StatusUnauthorized) {
			// ERROR, as in 3.2: signing in again would not help.
			return loginResult{}, &cliError{code: exitcode.CodeError, exit: exitcode.Error,
				msg: "invalid API key: the server rejected this key", action: makeKeyAction}
		}
		return loginResult{}, fmt.Errorf("could not check the API key: %w", err)
	}
	store, err := auth.Default()
	if err != nil {
		return loginResult{}, err
	}
	// None stored, or a file that cannot be read: nothing to retire.
	old, _ := store.Stored()
	if err := store.Save(key); err != nil {
		return loginResult{}, err
	}
	if err := clearVaultSessions(); err != nil {
		return loginResult{}, err
	}
	res := loginResult{Status: "ok", Email: me.User.Email, ExpiresAt: expiresAt}
	if me.User.Name != nil {
		res.Name = *me.User.Name
	}
	if old != "" && old != key {
		res.PreviousKeyRevoked = f.retireKey(ctx, host, old)
	}
	return res, nil
}

// retireKey revokes the key a new sign-in replaced on this computer, with
// that key, after the new one is stored. The server revokes it only when
// onecli login made it, so the computer holds one login key and shows once
// in Agents. Any other key may be in use somewhere else: the server
// refuses it (409) and it is left as it is, like a key it no longer takes
// (401, 403) or a server that cannot do this yet (404). It reports whether
// the key was revoked. Any other failure is a warning: the sign-in itself
// worked.
func (f *Factory) retireKey(ctx context.Context, host, old string) bool {
	err := api.New(host, old).RevokeOwnKey(ctx)
	switch {
	case err == nil:
		return true
	case api.IsStatus(err, http.StatusConflict), api.IsStatus(err, http.StatusUnauthorized),
		api.IsStatus(err, http.StatusForbidden), api.IsStatus(err, http.StatusNotFound):
		return false
	}
	f.Printer().Warn("could not revoke the key this terminal had before (" + err.Error() +
		"). Revoke it in the dashboard (Settings > API keys).")
	return false
}

// cliAuthClient is the part of the API client the browser sign-in uses.
type cliAuthClient interface {
	StartCLIAuth(ctx context.Context, in api.CLIAuthStart) (*api.CLIAuthSession, error)
	PollCLIAuth(ctx context.Context, code string) (*api.CLIAuthPoll, error)
}

// browserLogin is one browser sign-in: start a session, show or open its
// page, then poll until the person confirms it, it expires, or time runs
// out. It returns the key the server hands out once.
type browserLogin struct {
	client    cliAuthClient
	open      func(url string) error // nil: only print the link
	notify    func(msg string)       // where the link and code are shown (stderr)
	live      func(line string)      // rewrites one line in place for a person watching; nil: notes only
	interval  time.Duration
	timeout   time.Duration
	sleep     func(time.Duration)
	expiresAt string
	// permissions is what the server says the key may do; nil from an
	// older server.
	permissions []string
	start       api.CLIAuthStart // which agent signs in, and whether the key may only use vaults
}

// browserOpenDelay is how long the code stays on screen before the browser
// opens over it. For a person watching, it is counted down a second at a
// time.
const browserOpenDelay = 3 * time.Second

func (b *browserLogin) run(ctx context.Context) (string, error) {
	s, err := b.client.StartCLIAuth(ctx, b.start)
	if err != nil {
		return "", err
	}
	if err := validate.URL(s.AuthURL); err != nil {
		return "", fmt.Errorf("the server sent a bad sign-in link: %w", err)
	}
	if s.Code == "" {
		return "", errors.New("the server sent no sign-in code")
	}
	if err := b.show(ctx, s); err != nil {
		return "", err
	}
	var waited time.Duration
	for {
		p, err := b.client.PollCLIAuth(ctx, s.Code)
		if err != nil {
			return "", err
		}
		switch p.Status {
		case "ok":
			if err := validate.APIKey(p.APIKey); err != nil {
				return "", fmt.Errorf("the server sent a bad key: %w", err)
			}
			b.expiresAt, b.permissions = p.ExpiresAt, p.Permissions
			return p.APIKey, nil
		case "expired":
			return "", &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg: "the sign-in link expired or was already used", action: "run 'onecli login' again"}
		case "pending":
		default:
			return "", fmt.Errorf("unexpected sign-in status %q", p.Status)
		}
		if waited >= b.timeout {
			return "", &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg: "timed out waiting for the browser sign-in", action: "run 'onecli login' again and confirm in the browser"}
		}
		b.sleep(b.interval)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		waited += b.interval
	}
}

// show puts the code in front of the person, then opens the sign-in page.
// The browser waits browserOpenDelay, so the person has read the code
// before the page covers the terminal. For a person watching (live), the
// wait is counted down on one line and the link follows once the browser
// was started; otherwise the whole note is printed first.
func (b *browserLogin) show(ctx context.Context, s *api.CLIAuthSession) error {
	switch {
	case b.open == nil:
		b.notify(signInNote(s.Code, s.AuthURL, false))
		return nil
	case b.live == nil:
		b.notify(signInNote(s.Code, s.AuthURL, true))
		b.sleep(browserOpenDelay)
		if err := ctx.Err(); err != nil {
			return err
		}
		if b.open(s.AuthURL) != nil {
			b.notify("No browser could be opened here. Open the sign-in link above.")
		}
		return nil
	}
	b.notify(codeNote(s.Code) + "\n")
	for left := int(browserOpenDelay / time.Second); left > 0; left-- {
		b.live(fmt.Sprintf("Opening your browser in %ds...", left))
		b.sleep(time.Second)
		if err := ctx.Err(); err != nil {
			b.live("")
			return err
		}
	}
	b.live("")
	label := "Browser opened. If it did not, use this link:"
	if b.open(s.AuthURL) != nil {
		label = "No browser could be opened here. Open this sign-in link:"
	}
	b.notify(label + "\n" + output.Clean(s.AuthURL))
	return nil
}

// overwriteLine returns a function that writes a line over the one it
// wrote before: back to the line's start, the new text, then spaces over
// what is left of the old text and back over them. Only carriage return,
// space and backspace, which every terminal understands: no escape
// sequence that TERM=dumb or the Windows console would print as text.
func overwriteLine(w io.Writer) func(line string) {
	shown := 0
	return func(line string) {
		width := utf8.RuneCountInString(line)
		pad := max(shown-width, 0)
		shown = width
		_, _ = fmt.Fprint(w, "\r"+line+strings.Repeat(" ", pad)+strings.Repeat("\b", pad))
	}
}

// signInNote is what the person reads while the sign-in waits for them.
// The link is last and alone on its line, to copy or to hand on whole.
// opens says a browser is about to be started on the link: otherwise the
// note says to open it.
func signInNote(code, link string, opens bool) string {
	lead, linkLabel := "Open the sign-in link below.", "Sign-in link:"
	if opens {
		lead, linkLabel = "Your browser opens in a moment.", "Browser did not open? Use this link:"
	}
	return fmt.Sprintf("%s %s\n\n%s\n%s", lead, codeNote(code), linkLabel, output.Clean(link))
}

// codeNote asks the person to match the code with the page. The code
// stands alone on its line, written as the approval page writes it: a page
// that shows another code belongs to someone else's terminal.
func codeNote(code string) string {
	return "Check that the page shows this code:\n\n    " + output.Clean(displayCode(code))
}

// displayCode is the short code as a person reads it: two groups of four
// with a dash between, the way the approval page writes it.
func displayCode(code string) string {
	short := shortCode(code)
	if len(short) == 8 {
		return short[:4] + "-" + short[4:]
	}
	return short
}

// shortCode is the part of the code shown to the person, to match with the
// page. The full code stays in the link.
func shortCode(code string) string {
	if len(code) <= 8 {
		return code
	}
	return code[:8]
}

// openBrowser opens url in the system browser. The URL was checked to be
// http(s) and is passed as one argument, never through a shell.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

func newLogoutCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored key and vault sessions",
		Long: `Remove the API key and the saved vault sessions from this machine. The
key itself stays valid until it expires or is revoked: to turn it off for
good, run 'onecli keys revoke <key>' first.`,
		Example: `  onecli logout`,
		Args:    exactArgs(),
		RunE:    func(*cobra.Command, []string) error { return f.logout() },
	}
}

// logout deletes the stored key and the vault sessions. None stored is
// not an error.
func (f *Factory) logout() error {
	store, err := auth.Default()
	if err != nil {
		return err
	}
	if err := store.Delete(); err != nil && !errors.Is(err, auth.ErrAPIKeyNotFound) {
		return err
	}
	if err := clearVaultSessions(); err != nil {
		return err
	}
	return f.Printer().Print(statusOK{Status: "ok"}, output.Message(func(_ statusOK, st output.Style) string {
		return st.Success("Signed out: the key and the vault sessions on this machine were removed") + "\n"
	}))
}

// clearVaultSessions removes the vault sessions saved on this machine.
func clearVaultSessions() error {
	dir, err := config.CredentialsDir()
	if err != nil {
		return err
	}
	return vaultsession.NewStore(dir).Clear()
}

// readKey reads an API key: without echo from a terminal, else one line of
// standard input, so nothing after it is taken from a pipe.
func (f *Factory) readKey() (string, error) {
	if f.Streams.StdinIsTerminal() {
		key, err := f.Streams.ReadSecret("API key (input is hidden): ")
		return strings.TrimSpace(key), err
	}
	return f.Streams.ReadLine()
}

// whoamiResult is the signed-in person and their organization.
type whoamiResult struct {
	ID           string  `json:"id"`
	Email        string  `json:"email"`
	Name         *string `json:"name"`
	Organization *orgOut `json:"organization"`
	API          string  `json:"api"`
}

type orgOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Role string `json:"role"`
}

var whoamiView = output.Detail(
	output.Column{Title: "Email", Key: "email"},
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Organization", Key: "organization.name"},
	output.Column{Title: "Role", Key: "organization.role"},
	output.Column{Title: "API", Key: "api"},
)

func newWhoamiCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who you are signed in as",
		Example: `  onecli whoami
  onecli whoami --fields email`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			me, err := client.WhoAmI(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			res := whoamiResult{ID: me.User.ID, Email: me.User.Email, Name: me.User.Name, API: client.BaseURL()}
			for _, o := range me.Organizations {
				if (me.ActiveOrgID != nil && o.ID == *me.ActiveOrgID) || len(me.Organizations) == 1 {
					res.Organization = &orgOut{ID: o.ID, Name: o.Name, Slug: o.Slug, Role: o.Role}
				}
			}
			return f.Printer().Print(res, whoamiView)
		},
	}
}
