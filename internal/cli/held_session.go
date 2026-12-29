package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// sessionAPIHost is where an agent's calls go: ONECLI_API_HOST, then the
// api agent.env names (the one that started its session), then the config
// file, a stored sign-in's api and the hosted default, as a key's calls do
// (personAPIHost). The token is read from agent.env even in a shell that
// never read the file (cron, a service, docker exec), so its api is read
// from there too: a self-hosted session's token is never sent to the
// hosted api. The file's api goes with the file's token only: a token set
// by hand in ONECLI_AGENT_TOKEN that is not the file's is another
// session's, and goes where a key goes, never to the server of a leftover
// agent.env. To connect this place somewhere else, run disconnect first or
// set ONECLI_API_HOST.
func (f *Factory) sessionAPIHost() string {
	if os.Getenv(sessionenv.APIHostVar) == "" {
		if dir, err := sessionenv.Dir(); err == nil {
			if host := sessionenv.APIHost(dir); host != "" && fileTokenInUse(dir) {
				return host
			}
		}
	}
	return f.personAPIHost()
}

// fileTokenInUse reports whether the token agent.env in dir holds is the
// one this process acts with: ONECLI_AGENT_TOKEN is unset, or the same.
func fileTokenInUse(dir string) bool {
	inUse, _ := sessionenv.Token(dir)
	return inUse == sessionenv.HeldToken(dir)
}

// sessionToken resolves this place's session token and the folder of
// agent.env. It fails with AUTH_REQUIRED when there is none.
func (f *Factory) sessionToken() (string, string, error) {
	token, dir, _, err := f.sessionTokenFrom()
	return token, dir, err
}

// sessionTokenFrom is sessionToken that also names where it was read.
func (f *Factory) sessionTokenFrom() (string, string, sessionenv.Source, error) {
	dir, err := sessionenv.Dir()
	if err != nil {
		return "", "", sessionenv.SourceNone, err
	}
	token, src := sessionenv.Token(dir)
	if token == "" {
		return "", dir, src, noToken(dir)
	}
	return token, dir, src, nil
}

// noToken is the error of a place that holds no session token. An
// agent.env with no token in it is said apart from no file at all.
func noToken(dir string) error {
	return notConnected("no agent session: " + noTokenReason(dir))
}

// noTokenReason says why dir holds no session token.
func noTokenReason(dir string) string {
	if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); err == nil {
		return "ONECLI_AGENT_TOKEN is not set and the agent.env here holds no session token"
	}
	return "ONECLI_AGENT_TOKEN is not set and no agent.env was found"
}

// writeCA writes the gateway's certificate next to agent.env, mode 0644,
// and the bundle of system roots plus that certificate beside it, in a dir
// only this user can write (the same rule agent.env follows): commands run
// through the gateway trust these files. With no system roots found it
// fails before anything is traded, rather than write a bundle that holds
// the gateway's certificate alone.
func writeCA(ctx context.Context, dir string, pem []byte) error {
	release, err := lockCA(ctx, dir)
	if err != nil {
		return err
	}
	defer release()
	return writeCALocked(dir, pem)
}

// writeAgentEnv writes agent.env for s with its certificates, as one step
// for a refresh. They are written again here: since writeCA, a refresh for
// the session this one replaces may have put that one's in their place. A
// session that was started is written even when ctx has ended, or nothing
// would hold it.
func writeAgentEnv(ctx context.Context, dir string, pem []byte, s sessionenv.Settings) (string, error) {
	release, err := lockCA(context.WithoutCancel(ctx), dir)
	if err != nil {
		return "", err
	}
	defer release()
	if err := writeCALocked(dir, pem); err != nil {
		return "", err
	}
	return sessionenv.Write(dir, s)
}

// replaceCA is writeCA for the background refresh. It writes only while
// agent.env in dir still holds token and the certificate there is still
// held: a connect or a disconnect since they were read wins.
func replaceCA(ctx context.Context, dir, token, held, fresh string) error {
	release, err := lockCA(ctx, dir)
	if err != nil {
		return err
	}
	defer release()
	if sessionenv.HeldToken(dir) != token || readCA(dir) != held {
		return nil
	}
	return writeCALocked(dir, []byte(fresh))
}

// readCA is the certificate file in dir, or "" when it cannot be read.
func readCA(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, sessionenv.CAFileName))
	if err != nil {
		return ""
	}
	return string(data)
}

// lockCA takes the lock on the certificate files in dir, which it makes
// sure only this user can write, so a connect and a refresh take turns. It
// waits for the lock until ctx ends.
func lockCA(ctx context.Context, dir string) (release func(), err error) {
	if err := sessionenv.EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	release, err = filelock.AcquireContext(ctx, filepath.Join(dir, "gateway-ca.lock"))
	if err != nil {
		return nil, fmt.Errorf("locking the gateway's certificate: %w", err)
	}
	return release, nil
}

// writeCALocked is writeCA for a caller that holds the lock of lockCA.
func writeCALocked(dir string, pem []byte) error {
	if _, err := sessionenv.WriteCABundle(dir, string(pem)); err != nil {
		return err
	}
	return sessionenv.WriteFileFresh(filepath.Join(dir, sessionenv.CAFileName), pem, 0o644)
}

// connectedResult is what connect prints.
type connectedResult struct {
	Connected bool    `json:"connected"`
	SessionID string  `json:"session_id"`
	Name      string  `json:"name"`
	VaultID   string  `json:"vault_id"`
	ExpiresAt *string `json:"expires_at"`
	Gateway   string  `json:"gateway"`
	AgentEnv  string  `json:"agent_env"`
	CAFile    string  `json:"ca_file"`
	// GHWarning says why gh has no login folder of its own. gh works, and
	// jcode may not (see ghConfigFallback).
	GHWarning string `json:"gh_warning,omitempty"`
	// Profiles are the shell login files that now read agent.env: one for
	// each shell here that reads its own (see sessionenv.ProfilePaths).
	// Profile is the first of them, as it was before there could be more.
	Profile  string   `json:"profile,omitempty"`
	Profiles []string `json:"profiles,omitempty"`
	// Settings is the Claude Code settings file when it was written.
	Settings string `json:"settings,omitempty"`
	// SettingsWarning says what failed without losing a session that was
	// already started: agent.env is kept, and this says how to retry.
	SettingsWarning string `json:"settings_warning,omitempty"`
	// AgentLogins are the agents given a stand-in login for a model key
	// the session holds (see giveAgentLogins), and AgentLoginsWarning what
	// failed there. The session is connected either way.
	AgentLogins        []agentLogin `json:"agent_logins,omitempty"`
	AgentLoginsWarning string       `json:"agent_logins_warning,omitempty"`
	Next               string       `json:"next"`
}

// saveSession writes agent.env for a, with the gateway's certificates pem
// beside it, and the profile line. It never writes a poll token: only the
// session's own token, and apiHost, the api that started it. The gateway is
// written as this machine reaches it: a server that runs in Docker may name
// it by a Docker-internal host, which becomes the API's own host (the same
// rule 'onecli run' follows, see localGatewayHost). gateway is the person's
// --gateway, which wins.
func saveSession(ctx context.Context, dir string, pem []byte, apiHost, gateway string, a sessionapi.Session, noProfile bool) (connectedResult, error) {
	a.Gateway.Address = localGatewayAddress(a.Gateway.Address, gateway, apiHost)
	if err := checkServedGateway(a.Gateway.Address); err != nil {
		return connectedResult{}, err
	}
	s := sessionenv.Settings{
		SessionID:  a.ID,
		VaultID:    a.VaultID,
		Token:      a.Token,
		APIHost:    apiHost,
		Scheme:     a.Gateway.Scheme,
		Address:    a.Gateway.Address,
		CAFile:     filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	}
	// The session has started, so a folder that cannot be written must not
	// stop agent.env from holding it: without one gh's placeholder stays in
	// GH_TOKEN.
	ghFolder, ghErr := sessionenv.WriteGHConfig(dir)
	s.GHConfigDir = ghFolder
	envPath, err := writeAgentEnv(ctx, dir, pem, s)
	if err != nil {
		return connectedResult{}, fmt.Errorf("%w; nothing was written", err)
	}
	res := connectedResult{
		Connected: true,
		SessionID: a.ID,
		Name:      a.Name,
		VaultID:   a.VaultID,
		ExpiresAt: a.ExpiresAt,
		Gateway:   a.Gateway.Scheme + "://" + a.Gateway.Address,
		AgentEnv:  envPath,
		CAFile:    s.CAFile,
		Next:      "open a new shell, or run: . " + envPath,
	}
	if ghErr != nil {
		res.GHWarning = ghErr.Error() + ghConfigFallback
	}
	if !noProfile {
		if profiles, err := sessionenv.ProfilePaths(); err == nil {
			for _, profile := range profiles {
				if _, err := sessionenv.EnsureProfileLine(profile, envPath); err == nil {
					res.Profiles = append(res.Profiles, profile)
				}
			}
			if len(res.Profiles) > 0 {
				res.Profile = res.Profiles[0]
			}
		}
	}
	if path := claudeSettingsPath(); path != "" {
		if err := setSettingsEnv(path, s.Pairs()); err != nil {
			res.SettingsWarning = "could not write Claude Code settings at " + path + ": " + err.Error() +
				". The session is connected and agent.env was kept. Fix the file, then run '. " + envPath +
				"' and 'onecli connect --from-env' to try writing the settings again"
		} else {
			res.Settings = path
		}
	}
	return res, nil
}

// sessionAccess is what an agent command calls the session routes with:
// the token this place holds, the forwarder of the run it is inside, or
// the token of a sign-in's session. The token and the client of the API
// that started its session travel together in it: a caller that needs
// one takes both from here, so a session's token is never paired by hand
// with another server.
type sessionAccess struct {
	client *sessionapi.Client
	token  string
	// source says where the token was read; "" with a sign-in.
	source sessionenv.Source
	// session is set with a sign-in.
	session *sessionstore.Session
	// signIn is the sign-in's source of that session, which moves its end
	// forward (see keepAlive).
	signIn *sessionSource
}

// keepAlive moves the end of a sign-in's session forward when it runs
// low, as a run's forwarder does on each call. A command that waits can
// outlast the time its session had left, and a call that waits for
// approval ends with its session. While the session is fresh it calls
// nothing. The token stays the one read at the start: a session started
// in place of one that ended is not the call's, and the old token then
// gets the API's own answer.
//
// The error says why the end could not be moved. The session then lasts
// the time it had, so the caller goes on and says why it may end early.
func (a sessionAccess) keepAlive(ctx context.Context) error {
	if a.signIn == nil {
		return nil
	}
	_, err := a.signIn.Session(ctx)
	return err
}

// sessionAccessFor resolves how an agent command calls the session routes
// (see sessionWayFor). followNow is openSession's, for a command that
// shows the session's services or its state.
func (f *Factory) sessionAccessFor(ctx context.Context, vaultFlag string, followNow bool) (sessionAccess, error) {
	way, err := f.sessionWayFor(vaultFlag)
	if err != nil {
		return sessionAccess{}, err
	}
	if way == waySignIn {
		src, sess, err := f.openSession(ctx, vaultFlag, followNow)
		if err != nil {
			return sessionAccess{}, err
		}
		return sessionAccess{client: sessionapi.New(f.APIHost()), token: sess.Token, session: &sess, signIn: src}, nil
	}
	return f.heldAccess()
}

// heldAccess is sessionAccessFor without the sign-in: the session whose
// token this place holds, or the one of the `onecli run` it is inside.
// Inside a run the token is "": the run's forwarder adds it.
func (f *Factory) heldAccess() (sessionAccess, error) {
	if !sessionenv.ValidToken(os.Getenv(sessionenv.TokenVar)) && f.Getenv(runSessionVar) != "" {
		client, err := f.runSessionClient()
		if err != nil {
			return sessionAccess{}, err
		}
		return sessionAccess{client: client, source: runSessionSource}, nil
	}
	return f.heldSession()
}

// fileSessionAPI is the client of the API of the session agent.env in dir
// holds, for a caller that sends the file's token whatever token this
// process acts with (connect asking about the session it would replace,
// disconnect ending it). With the file's token in use it is the agent's
// own client. With another token in the shell it is the API the file
// names, else the config's: ONECLI_API_HOST then goes with the shell's
// token, not with the file's.
func (f *Factory) fileSessionAPI(dir string) *sessionapi.Client {
	if fileTokenInUse(dir) {
		return f.SessionAPI()
	}
	if host := sessionenv.APIHost(dir); host != "" {
		return sessionapi.New(host)
	}
	return sessionapi.New(f.APIHost())
}

// heldSession is the session whose token this place holds, with the
// client of its own API (see sessionAPIHost), never the one the config
// file names for a person.
func (f *Factory) heldSession() (sessionAccess, error) {
	token, _, src, err := f.sessionTokenFrom()
	if err != nil {
		return sessionAccess{}, err
	}
	return sessionAccess{client: f.SessionAPI(), token: token, source: src}, nil
}
