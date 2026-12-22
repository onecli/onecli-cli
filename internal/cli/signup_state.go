package cli

// How a sign-up made with `onecli signup` stands, and what the commands
// say about it until a person claims it. The agent forgets: a new turn or
// a sub-agent has no memory of the claim link. So a command asks the
// server first, says one line on stderr when there is news or half an
// hour passed, and takes over the person's device and vault once it finds
// the account claimed.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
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

// The states of a sign-up the CLI adds to the API's own (unclaimed,
// claimed): what it reads from the answer, and from its own record.
const (
	// signupOpened: unclaimed, and the claim link was opened.
	signupOpened = "opened"
	// signupExpired: unclaimed at its end. The server deleted the account
	// and knows nothing of the key, so only the record says it.
	signupExpired = "expired"
)

const (
	// remindEvery is how often a command that is not about the sign-up
	// says the account is unclaimed: often enough for an agent that
	// forgot, and not on every command.
	remindEvery = 30 * time.Minute
	// endsSoon is how long before its end an unclaimed account says so.
	endsSoon = 24 * time.Hour
	// reminderTimeout bounds the question a command asks before its own
	// work: a slow answer never holds the command up for long.
	reminderTimeout = 5 * time.Second
)

// signupOut is a sign-up as `status`, `whoami` and `wait` show it.
// ClaimURL and Code are for the agent's person: only `status` carries
// them. ClaimedBy and Email are masked addresses.
type signupOut struct {
	// Status is unclaimed, opened, claimed or expired.
	Status   string `json:"status"`
	ClaimURL string `json:"claim_url,omitempty"`
	Code     string `json:"code,omitempty"`
	// ExpiresAt is the end of an unclaimed account, null once claimed.
	ExpiresAt *string `json:"expires_at"`
	// EndsSoon says the account ends within a day.
	EndsSoon  bool    `json:"ends_soon"`
	ClaimedAt *string `json:"claimed_at"`
	ClaimedBy *string `json:"claimed_by"`
	// Manages says this machine manages, not only starts agent sessions.
	Manages  bool               `json:"manages"`
	VaultID  string             `json:"vault_id"`
	Email    *string            `json:"email"`
	Services []signupServiceOut `json:"services"`
	// Reminder is the line a command says on stderr until the claim.
	Reminder string `json:"reminder,omitempty"`
}

// signupServiceOut is one asked service: connected, or still asked.
type signupServiceOut struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	State string `json:"state"`
}

// label is what a person calls the service (Gmail), for words to them.
// A server that sends none leaves the name.
func (s signupServiceOut) label() string {
	if s.Label != "" {
		return output.Clean(s.Label)
	}
	return output.Clean(s.Name)
}

// labelOf is what a person calls the asked service name: its label in
// services, or the name itself.
func labelOf(services []signupServiceOut, name string) string {
	for _, sv := range services {
		if sv.Name == name {
			return sv.label()
		}
	}
	return name
}

// claimed reports whether a person claimed the account.
func (s signupOut) claimed() bool { return s.Status == api.SignupClaimed }

// endsSoonChange is the change that says the end is near.
const endsSoonChange = "ends_soon"

// said is the state as the record remembers it was told: the status, and
// that the end is near.
func (s signupOut) said() string {
	if s.EndsSoon {
		return s.Status + " " + endsSoonChange
	}
	return s.Status
}

// connected are the names of the asked services that are connected.
func (s signupOut) connected() []string {
	var names []string
	for _, sv := range s.Services {
		if sv.State == api.SignupServiceConnected {
			names = append(names, sv.Name)
		}
	}
	return names
}

// settled reports that nothing more can change: the account ended, or it
// is claimed and every asked service is connected.
func (s signupOut) settled() bool {
	return s.Status == signupExpired || (s.claimed() && len(s.connected()) == len(s.Services))
}

// withoutLink is the sign-up for a command that does not show the claim
// link: every command but `status` and `signup`.
func (s signupOut) withoutLink() *signupOut {
	s.ClaimURL, s.Code = "", ""
	return &s
}

// endDay is a day as a person reads it in a sentence: 22 Dec.
func endDay(t time.Time) string { return t.Local().Format("2 Jan") }

// line is the one line that says how the account stands. It never holds
// the claim link: a command's stderr ends up in logs, some of them public.
func (s signupOut) line(end time.Time, computer string) string {
	ends := "It ends on " + endDay(end)
	if s.EndsSoon {
		ends = "It ends in less than a day, on " + endDay(end)
	}
	switch s.Status {
	case api.SignupUnclaimed:
		return "onecli: this OneCLI account waits for your person to claim it. " + ends + ". 'onecli status' shows the claim link to give them"
	case signupOpened:
		return "onecli: your person opened the claim link and has not claimed this OneCLI account yet. " + ends + ". 'onecli status' shows the link"
	case signupExpired:
		return "onecli: nobody claimed this OneCLI account by " + endDay(end) + ", so it ended. Run 'onecli signup --computer " + computer + "' to start again"
	case api.SignupClaimed:
		who := "Your person"
		if s.ClaimedBy != nil {
			who = output.Clean(*s.ClaimedBy)
		}
		can := "only starts agent sessions there"
		if s.Manages {
			can = "manages it and starts agent sessions"
		}
		return "onecli: " + who + " claimed this OneCLI account. This machine now " + can + ", on vault " + output.Clean(s.VaultID) + ". See 'onecli status'"
	}
	return "onecli: this OneCLI account is " + output.Clean(s.Status) + ". See 'onecli status'"
}

// text is the sign-up as a person reads it under a command's details.
func (s *signupOut) text(st output.Style) string {
	if s == nil {
		return ""
	}
	var rows [][2]string
	account := output.Clean(s.Status)
	switch {
	case s.claimed() && s.ClaimedBy != nil:
		account += " by " + output.Clean(*s.ClaimedBy)
	case s.ExpiresAt != nil && s.EndsSoon:
		account += ", ends in less than a day (" + output.Clean(*s.ExpiresAt) + ")"
	case s.ExpiresAt != nil:
		account += ", ends " + output.Clean(*s.ExpiresAt)
	}
	rows = append(rows, [2]string{"Account", account})
	if s.claimed() {
		can := "starts agent sessions only (use only)"
		if s.Manages {
			can = "manages and starts agent sessions"
		}
		rows = append(rows, [2]string{"This machine", can})
	}
	if s.ClaimURL != "" {
		rows = append(rows, [2]string{"Claim link", st.Cyan(output.Clean(s.ClaimURL))}, [2]string{"Code", output.Clean(s.Code)})
	}
	if s.Email != nil {
		rows = append(rows, [2]string{"Only for", output.Clean(*s.Email)})
	}
	for _, sv := range s.Services {
		state := "waiting for your person"
		if sv.State == api.SignupServiceConnected {
			state = st.Green("connected")
		}
		rows = append(rows, [2]string{"Asked", output.Clean(sv.Name) + ": " + state})
	}
	var b strings.Builder
	writeAligned(&b, rows, st)
	return b.String()
}

// signupHere is the sign-up this machine made, with the key it was made
// for and the record kept of it.
type signupHere struct {
	f     *Factory
	store *auth.Store
	key   string
	rec   auth.Signup
	// preview marks a dry run: a look changes nothing, so it never
	// collects a replaced key (the old one would stop working) and never
	// stores a claim.
	preview bool
}

// computer is whose computer the key held here makes this: an auth key
// is a machine's, a device key a person's device. The key says it, so a
// record written before the choice was stored needs no guess.
func (h *signupHere) computer() string {
	if validate.AuthKey(h.key) == nil {
		return api.ComputerAgent
	}
	return api.ComputerPerson
}

// signupHere is the sign-up the key of this run made here, when there is
// one: the stored record is that key's (a device key, or a machine's
// auth key), made at the API in use.
func (f *Factory) signupHere() (*signupHere, bool) {
	in := f.SignIn()
	key := in.DeviceKey
	if key == "" {
		key = in.AuthKey
	}
	if key == "" {
		return nil, false
	}
	store, err := auth.Default()
	if err != nil {
		return nil, false
	}
	rec, ok := store.ReadSignup()
	if !ok || rec.TokenID != sessionstore.TokenID(key) || !sameAPI(rec.API, f.APIHost()) {
		return nil, false
	}
	return &signupHere{f: f, store: store, key: key, rec: rec}, true
}

// signupLook is one look at the sign-up: how it stands now, and what
// changed since the agent was last told. A change is the new state
// (opened, claimed, expired), ends_soon, or connected:<service>.
type signupLook struct {
	out     signupOut
	changes []string
}

// look asks the server how the sign-up stands. Finding it claimed, it
// takes over what the claim changed (see learnClaim). Past its end with a
// key the server no longer knows, the account ended: the record says so.
// A nil look with no error means there is no sign-up to show any more.
func (h *signupHere) look(ctx context.Context) (*signupLook, error) {
	// Another command may have collected this sign-up's new key since
	// this one read the store (wait asks again and again): the key held
	// here works no more, and the stored one is sent in its place.
	if _, ok := h.store.ReadSignup(); ok {
		if _, err := h.storedReplacement(); err != nil {
			return nil, err
		}
	}
	client := api.New(h.rec.API, h.key)
	s, err := client.Signup(ctx)
	if api.IsStatus(err, http.StatusUnauthorized) {
		// The key was refused: another command may be collecting its
		// replacement right now. Once it stored it, ask again with it.
		adopted, rerr := h.waitedReplacement(ctx)
		if rerr != nil {
			return nil, rerr
		}
		if adopted {
			client = api.New(h.rec.API, h.key)
			s, err = client.Signup(ctx)
		}
	}
	if err == nil && s.ReplaceKey && !h.preview {
		if err = h.replaceKey(ctx); err == nil {
			client = api.New(h.rec.API, h.key)
			s, err = client.Signup(ctx)
		}
	}
	pastEnd := !h.rec.Claimed && !time.Now().Before(h.rec.ExpiresAt)
	if pastEnd && api.IsStatus(err, http.StatusNotFound) {
		// The server has no sign-up for this key: it kept a claimed one
		// for a while and then only the device, or it takes no sign-ups
		// any more, and says so to every key. An unclaimed account's key
		// ends with it, so whether the key still works says which.
		var self api.Self
		if self, err = client.Self(ctx); err == nil {
			return nil, h.learnOldClaim(ctx, self.Identity.ID)
		}
	}
	var out signupOut
	switch {
	case pastEnd && api.IsStatus(err, http.StatusUnauthorized):
		out = signupOut{Status: signupExpired, ExpiresAt: new(h.rec.ExpiresAt.UTC().Format(time.RFC3339)),
			VaultID: h.rec.VaultID, Services: []signupServiceOut{}}
	case h.rec.Claimed && api.IsStatus(err, http.StatusNotFound):
		// The server keeps a claimed sign-up for a while, then only the
		// device: this is a sign-in like any other now.
		return nil, h.store.ForgetSignup(h.rec.TokenID)
	case err != nil:
		return nil, err
	default:
		out = h.read(s)
		// A dry run stores nothing: the next command learns the claim.
		if out.claimed() && !h.rec.Claimed && !h.preview {
			if err := h.learnClaim(ctx, s); err != nil {
				h.f.Printer().Warn("this account was claimed, and that could not be stored here (" + err.Error() +
					"): the next command tries again")
			}
		}
	}
	look := &signupLook{out: out}
	// The state and the warning are two pieces of news: either can change
	// while the other stays as it was told.
	told, toldSoon := strings.CutSuffix(h.rec.Said, " "+endsSoonChange)
	if out.Status != told {
		look.changes = append(look.changes, out.Status)
	}
	if out.EndsSoon && !toldSoon {
		look.changes = append(look.changes, endsSoonChange)
	}
	for _, name := range out.connected() {
		if !slices.Contains(h.rec.Connected, name) {
			look.changes = append(look.changes, "connected:"+name)
		}
	}
	return look, nil
}

// read is the server's answer as the commands show it, with the link and
// the code of the record. A state this CLI does not know is kept as it is.
func (h *signupHere) read(s api.Signup) signupOut {
	out := signupOut{Status: s.Status, ExpiresAt: s.ExpiresAt, ClaimedAt: s.ClaimedAt, ClaimedBy: s.ClaimedBy,
		Manages: s.Manages, VaultID: s.VaultID, Email: s.Email,
		Services: mapRows(s.Services, func(sv api.SignupService) signupServiceOut { return signupServiceOut(sv) })}
	if s.Status != api.SignupUnclaimed {
		return out
	}
	out.ClaimURL, out.Code = h.rec.ClaimURL, h.rec.Code
	if s.OpenedAt != nil {
		out.Status = signupOpened
	}
	out.EndsSoon = time.Until(h.rec.ExpiresAt) <= endsSoon
	return out
}

// replaceKey collects the key of the kind the person chose at the claim
// (see api.Signup.ReplaceKey) and stores it in place of the one held: a
// device key in device-key, an auth key in auth-key. The old key stops
// working once the server answered, so a key that cannot be stored is
// said loud: nothing else can collect it again. The shared sessions of
// the old key are forgotten with it.
func (h *signupHere) replaceKey(ctx context.Context) error {
	// Collecting the key and storing it are one step across commands: a
	// command that waited here finds the key another one stored, and goes
	// on with it instead of the old one, which works no more.
	release, err := h.store.LockSignupKey(ctx)
	if err != nil {
		return err
	}
	defer release()
	if adopted, err := h.storedReplacement(); adopted || err != nil {
		return err
	}
	key, err := api.New(h.rec.API, h.key).ReplaceSignupKey(ctx)
	if err != nil {
		return err
	}
	tokenID := sessionstore.TokenID(key)
	if (validate.DeviceKey(key) != nil && validate.AuthKey(key) != nil) || tokenID == "" {
		return errors.New("the server's new key is not one that is safe to store, so nothing was saved")
	}
	if err := h.store.ReplaceSignupKey(h.rec.TokenID, h.key, key, tokenID); err != nil {
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error, cause: err,
			msg:    "your person chose another kind for this computer, and its new key could not be stored (" + err.Error() + ")",
			action: "make the credentials folder (" + h.store.Dir() + ") writable by you, then ask your person to claim again with 'onecli signup --new'"}
	}
	if dir, err := config.CredentialsDir(); err == nil {
		_ = sessionstore.NewStore(dir).Forget(ctx, sessionstore.Key{API: h.rec.API, TokenID: h.rec.TokenID, Vault: h.rec.VaultID})
	}
	h.f.Printer().Stderr("onecli: your person made this computer " + kindWords(key) + ". Its new key is stored, and the old one no longer works")
	h.key, h.rec.TokenID = key, tokenID
	h.f.useSignIn(auth.SignInOf(key))
	return nil
}

// waitedReplacement is storedReplacement once no other command is
// collecting this sign-up's new key.
func (h *signupHere) waitedReplacement(ctx context.Context) (bool, error) {
	release, err := h.store.LockSignupKey(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	return h.storedReplacement()
}

// storedReplacement takes the key another command stored in place of the
// one held here, when it did: the record is kept under the new key's id.
// It adopts that key only when the record stored is this sign-up's (the
// same claim link, made at the same API) and the sign-in stored is at
// that API: a key stored by a logout and another sign-up meanwhile is
// someone else's, and the answer is auth.ErrSignInChanged, with nothing
// sent and nothing written.
func (h *signupHere) storedReplacement() (bool, error) {
	rec, ok := h.store.ReadSignup()
	if ok && rec.TokenID == h.rec.TokenID && rec.API == h.rec.API && rec.ClaimURL == h.rec.ClaimURL {
		return false, nil
	}
	if !ok || rec.API != h.rec.API || rec.ClaimURL != h.rec.ClaimURL {
		return false, auth.ErrSignInChanged
	}
	in, apiHost, err := h.store.Read()
	if err != nil {
		return false, auth.ErrSignInChanged
	}
	key := in.DeviceKey
	if key == "" {
		key = in.AuthKey
	}
	if key == "" || sessionstore.TokenID(key) != rec.TokenID || (apiHost != "" && apiHost != h.rec.API) {
		return false, auth.ErrSignInChanged
	}
	h.key, h.rec = key, rec
	h.f.useSignIn(auth.SignInOf(key))
	return true, nil
}

// kindWords says what a key makes this computer, for a sentence.
func kindWords(key string) string {
	if validate.AuthKey(key) == nil {
		return "a machine on one vault"
	}
	return "one of their devices"
}

// learnClaim takes over what a claim changed. The key is the one this
// machine has, and from the claim on it belongs to a device of the person
// who claimed, in their organization, with another vault:
//
//   - the stored device id becomes that device's, so a later sign-in
//     keeps it one device,
//   - the claimed vault becomes the vault the sign-in's commands use: the
//     person may have several, and none of them is the old one. A sign-up
//     kept in a folder of its own saves none, since the default is the
//     person's own: it is told to name the vault,
//   - the shared session of the unclaimed vault is forgotten, with what
//     was remembered for it. That vault was deleted with its account, and
//     a command would go on extending a session nobody can use.
//
// The record is marked last: a step that failed is done again by the
// next command, and each step can be done twice. The vault is saved in
// the step that marks it, which runs only while this sign-up is the one
// stored: a sign-in another command stored since keeps the vault saved
// for it.
func (h *signupHere) learnClaim(ctx context.Context, s api.Signup) error {
	if err := h.leaveUnclaimedVault(ctx, s.Identity.ID); err != nil {
		return err
	}
	var vaultErr error
	named := config.CredentialsDirNamed()
	err := h.store.UpdateSignup(h.rec.TokenID, func(r *auth.Signup) {
		if !named {
			vaultErr = config.SetConfigValue("vault", s.VaultID)
		}
		if vaultErr == nil {
			r.Claimed, r.VaultID = true, s.VaultID
		}
	})
	if err = errors.Join(vaultErr, err); err != nil {
		return err
	}
	// A machine is on one vault, which its commands find by themselves.
	if named && h.computer() == api.ComputerPerson {
		h.f.Printer().Stderr("onecli: set " + vaultEnvVar + "=" + output.Clean(s.VaultID) + " to go on using the claimed vault: " +
			"a sign-in in the folder " + config.CredentialsDirVar + " names has no default vault")
	}
	h.rec.Claimed, h.rec.VaultID = true, s.VaultID
	return nil
}

// leaveUnclaimedVault stores that this machine's key belongs to the
// device deviceID now, and forgets the shared session of the unclaimed
// account's vault. Another command may hold the stored sessions while it
// starts one: they are waited for only until ctx ends.
func (h *signupHere) leaveUnclaimedVault(ctx context.Context, deviceID string) error {
	dir, err := config.CredentialsDir()
	if err != nil {
		return err
	}
	old := sessionstore.Key{API: h.rec.API, TokenID: h.rec.TokenID, Vault: h.rec.VaultID}
	return errors.Join(h.store.MoveDevice(h.key, deviceID), sessionstore.NewStore(dir).Forget(ctx, old))
}

// learnOldClaim is learnClaim for a claim the server has no sign-up of
// any more: the key still works after the account's end, as the device
// deviceID. The server no longer says which vault was claimed, so the
// sign-in's commands pick one as any sign-in does, and the record goes:
// this is a sign-in like any other now.
func (h *signupHere) learnOldClaim(ctx context.Context, deviceID string) error {
	if err := h.leaveUnclaimedVault(ctx, deviceID); err != nil {
		return err
	}
	return h.store.ForgetSignup(h.rec.TokenID)
}

// tell says the reminder line on stderr and records what the agent was
// told. A command about the sign-up itself (full) always says it until
// the claim. Any other says it when the state changed, and at most every
// remindEvery otherwise. The claim is news once, from whichever command
// finds it. Only a full command shows which services are connected, so
// only it records them as told.
func (h *signupHere) tell(look *signupLook, full bool) {
	line := look.out.line(h.rec.ExpiresAt, h.computer())
	if !look.out.claimed() {
		look.out.Reminder = line
	}
	said := look.out.said()
	news := said != h.rec.Said
	if news || (!look.out.claimed() && (full || time.Since(h.rec.SaidAt) >= remindEvery)) {
		h.f.Printer().Stderr(line)
	} else if !full || slices.Equal(look.out.connected(), h.rec.Connected) {
		return
	}
	h.rec.Said, h.rec.SaidAt = said, time.Now()
	if full {
		h.rec.Connected = look.out.connected()
	}
	told := h.rec
	// A record that cannot be written costs one more reminder, never the
	// command. What is connected is written only by the command that
	// showed it: the list another command stored since this one read the
	// record is not put back to the one read here.
	_ = h.store.UpdateSignup(told.TokenID, func(r *auth.Signup) {
		r.Said, r.SaidAt = told.Said, told.SaidAt
		if full {
			r.Connected = told.Connected
		}
	})
}

// remindsItself are the commands the reminder is not said before: the
// ones that show the sign-up in full themselves, the ones that change the
// sign-in, and the ones that never call OneCLI.
var remindsItself = []string{"signup", "wait", "request", "status", "whoami", "login", "logout", "config", "version", "update", "help"}

// remindOfSignup runs before a command: with an unclaimed sign-up here it
// asks how it stands and says so (see tell). Once the claim was told
// there is nothing left to ask. No failure here fails the command.
func (f *Factory) remindOfSignup(cmd *cobra.Command) {
	if slices.Contains(remindsItself, topCommand(cmd).Name()) {
		return
	}
	h, ok := f.signupHere()
	if !ok || (h.rec.Claimed && h.rec.Said == api.SignupClaimed) {
		return
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), reminderTimeout)
	defer cancel()
	if look, err := h.look(ctx); err == nil && look != nil {
		h.tell(look, false)
	}
}

// signupInFull is the sign-up of this machine for `status` and `whoami`,
// with its reminder said, or nil with none. An account that ended is an
// error: its key works nowhere, so a command that needs the key has
// nothing else to show. A question the server did not answer is left
// out: the command's own call says what is wrong.
func (f *Factory) signupInFull(ctx context.Context) (*signupOut, error) {
	h, ok := f.signupHere()
	if !ok {
		return nil, nil
	}
	look, err := h.look(ctx)
	if err != nil || look == nil {
		return nil, nil
	}
	h.tell(look, true)
	if look.out.Status == signupExpired {
		return nil, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			msg:    "nobody claimed this OneCLI account by " + endDay(h.rec.ExpiresAt) + ", so it ended and its key no longer works",
			action: "run 'onecli signup --computer " + h.computer() + "' to start again"}
	}
	return &look.out, nil
}

// claimRequired refuses command while the account of this machine's
// sign-up is unclaimed. `connect` and `run` send all of an agent's calls
// through the gateway, its calls to its own model too, and before the
// claim the gateway sends none of them on.
func (f *Factory) claimRequired(command string) error {
	h, ok := f.signupHere()
	if !ok || h.rec.Claimed {
		return nil
	}
	return &cliError{code: exitcode.CodeClaimRequired, exit: exitcode.Forbidden,
		msg: "'onecli " + command + "' sends all of an agent's calls through OneCLI, and this account reaches only the Test key's host (" +
			testKeyHost + ") until your person claims it",
		action: "run one command at a time with 'onecli exec -- <command>', which works before the claim. 'onecli status' shows the claim link to give your person"}
}
