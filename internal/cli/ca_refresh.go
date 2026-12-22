package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/claim"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/spf13/cobra"
)

// caRefreshArg runs this binary as the background refresh of the gateway's
// certificates. Main handles it before the command tree, so it never shows
// in help. The API of an agent.env that names none follows it (see
// startCARefresh).
const caRefreshArg = "__ca-refresh"

const (
	// caRefreshInterval is how often the certificates are read again.
	caRefreshInterval = 24 * time.Hour
	// caRetryInterval is how soon a failed refresh runs again.
	caRetryInterval = time.Hour
	// caRefreshTimeout bounds a whole background refresh.
	caRefreshTimeout = time.Minute
	// caClaimTTL is how long a claimed refresh may run before another run
	// takes it over: longer than caRefreshTimeout.
	caClaimTTL = 5 * time.Minute
)

// startCARefresh starts the background refresh of the gateway's
// certificates when one is due and a session is held here, as a detached
// `onecli __ca-refresh <api>`, so no command waits on the network. It comes
// before the command: a run becomes the agent, and so has no after. It runs
// in CI too: an agent's sandbox often looks like CI, and its session must
// outlive a change of the gateway's certificate all the same.
//
// The refresh is told the API to use for an agent.env that names none. It
// cannot work it out again, since the keys of this command's environment,
// which decide it, are not in the environment it starts with
// (config.TakeKeysFromEnv).
func (f *Factory) startCARefresh(cmd *cobra.Command) {
	if completes(cmd) {
		return
	}
	s, err := newCASchedule()
	if err != nil || !s.due() {
		return
	}
	unnamedAPI := ""
	if dir, err := sessionenv.Dir(); err == nil {
		// An API that is not safe to call may hold a password, and a
		// process's arguments can be read by others here.
		if api := f.fileSessionAPI(dir).BaseURL(); refreshesFrom(api) {
			unnamedAPI = api
		}
	}
	if len(heldCAs(unnamedAPI)) == 0 || !s.claim() {
		return
	}
	if f.StartDetached(caRefreshArg, unnamedAPI) != nil {
		s.release()
	}
}

// runCARefresh is the background refresh this binary runs as
// `onecli __ca-refresh <api>`, started by startCARefresh (see heldCAs for
// unnamedAPI). It prints nothing.
func runCARefresh(unnamedAPI string) {
	s, err := newCASchedule()
	if err != nil {
		return
	}
	defer s.release()
	ctx, cancel := context.WithTimeout(context.Background(), caRefreshTimeout)
	defer cancel()
	_ = s.record(refreshCAs(ctx, heldCAs(unnamedAPI)) == nil)
}

// refreshesFrom reports whether the certificates may be read from api: a
// plain URL, over https or on this computer. Over plain http to another
// host they can be swapped on the way, and a background run cannot show
// the warning fetchCA does.
func refreshesFrom(api string) bool {
	return config.ValidateAPIHost(api) == nil && !sessionapi.PlainRemoteHTTP(api)
}

// heldCA is a list of the gateway's certificates that a session here holds.
type heldCA struct {
	api, token, pem string
	// replace puts another list in its place, unless what is held changed
	// since pem was read.
	replace func(ctx context.Context, pem string) error
}

// heldCAs are the lists a refresh covers: the files beside agent.env, which
// belong to the session agent.env holds whatever token this process acts
// with, and those of the stored sessions that are still live. The token
// goes to the API agent.env names. unnamedAPI is only for a file that names
// none: a connect since it was worked out writes a file that does.
func heldCAs(unnamedAPI string) []heldCA {
	var held []heldCA
	if dir, err := sessionenv.Dir(); err == nil && sessionenv.PrivateDir(dir) {
		token, api := sessionenv.Held(dir)
		if api == "" {
			api = unnamedAPI
		}
		if token != "" && refreshesFrom(api) {
			pem := readCA(dir)
			held = append(held, heldCA{api, token, pem, func(ctx context.Context, fresh string) error {
				return replaceCA(ctx, dir, token, pem, fresh)
			}})
		}
	}
	dir, err := config.CredentialsDir()
	if err != nil {
		return held
	}
	store := sessionstore.NewStore(dir)
	for _, sess := range store.All() {
		if refreshesFrom(sess.API) {
			held = append(held, heldCA{sess.API, sess.Token, sess.CAPEM, func(ctx context.Context, fresh string) error {
				return store.ReplaceCA(ctx, sess.Key, sess.Token, sess.CAPEM, fresh)
			}})
		}
	}
	return held
}

// refreshCAs refreshes every list of held, all at once, so an API that does
// not answer takes no time from the others.
func refreshCAs(ctx context.Context, held []heldCA) error {
	errs := make([]error, len(held))
	var wg sync.WaitGroup
	for i, h := range held {
		wg.Go(func() { errs[i] = h.refresh(ctx) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// refresh replaces the list with the one its API serves now. It writes
// nothing when they are the same or the read failed. A session that is over
// needs no certificate, so that answer is no failure to try again soon.
func (h heldCA) refresh(ctx context.Context) error {
	// A held list that cannot be read has no fingerprint: any is new.
	fingerprint, _ := sessionapi.CAFingerprint([]byte(h.pem))
	fresh, err := sessionapi.New(h.api).SessionCA(ctx, h.token, fingerprint)
	if e, ok := errors.AsType[*sessionapi.Error](err); ok && e.StatusCode == http.StatusUnauthorized && e.Code == sessionOverCode {
		return nil
	}
	if err != nil || fresh.Fingerprint == fingerprint {
		return err
	}
	return h.replace(ctx, fresh.PEM)
}

// caSchedule is when the refresh of one place runs. A place is a folder of
// agent.env and a credentials folder: agents that share a home but not
// those each get their own refresh.
type caSchedule struct {
	// dir is the folder the files are in, and name what they start with.
	dir, name string
	now       func() time.Time
}

// caStamp is what a refresh leaves for the next runs.
type caStamp struct {
	// Tried is when the last refresh ran, and Refreshed when one last
	// succeeded.
	Tried     time.Time `json:"tried_at"`
	Refreshed time.Time `json:"refreshed_at"`
}

func newCASchedule() (caSchedule, error) {
	dir, err := config.UpdateDir()
	if err != nil {
		return caSchedule{}, err
	}
	credentials, err := config.CredentialsDir()
	if err != nil {
		return caSchedule{}, err
	}
	// With no folder for agent.env the place is its credentials alone.
	envDir, _ := sessionenv.Dir()
	place := sha256.Sum256([]byte(envDir + "\n" + credentials))
	return caSchedule{dir: dir, name: "ca-refresh-" + hex.EncodeToString(place[:8]), now: time.Now}, nil
}

func (s caSchedule) stampFile() string { return s.name + ".json" }

func (s caSchedule) claimPath() string { return filepath.Join(s.dir, s.name+".lock") }

// due reports whether a refresh is due: none ran, or the last is a day old,
// or an hour when it failed.
func (s caSchedule) due() bool {
	now, st := s.now(), s.read()
	wait := caRefreshInterval
	if !st.Refreshed.Equal(st.Tried) {
		wait = caRetryInterval
	}
	// A last try in the future means the clock went back.
	return !now.Before(st.Tried.Add(wait)) || st.Tried.After(now)
}

// claim reports whether this run is the one that starts the refresh, which
// gives the claim back when it ends.
func (s caSchedule) claim() bool {
	if !claim.Take(s.claimPath(), s.now(), caClaimTTL) {
		return false
	}
	// Read again under the claim: a refresh that ended since the first read
	// has done this one's work.
	if !s.due() {
		s.release()
		return false
	}
	return true
}

func (s caSchedule) release() { claim.Release(s.claimPath()) }

// record keeps that a refresh ran now, and whether it succeeded.
func (s caSchedule) record(ok bool) error {
	st := s.read()
	st.Tried = s.now()
	if ok {
		st.Refreshed = st.Tried
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return filelock.WriteFile(s.dir, s.stampFile(), data)
}

// read returns the stamp. A missing or unreadable one is that of a place
// where no refresh ran.
func (s caSchedule) read() caStamp {
	data, err := os.ReadFile(filepath.Join(s.dir, s.stampFile()))
	if err != nil {
		return caStamp{}
	}
	var st caStamp
	if json.Unmarshal(data, &st) != nil {
		return caStamp{}
	}
	return st
}
