package cli

// The detached forwarder helpers of `onecli run`. run execs the agent in
// place (same PID), so a loopback forwarder (internal/localproxy) that must
// outlive this process image is forked FIRST as a detached copy of this
// binary holding the pre-bound listener as FD 3. It watches its parent PID
// (which becomes the agent after exec) and exits when the agent does. What
// it needs comes through the environment, never argv: argv shows in `ps`.
//
// Two helpers use this:
//
//   - enforce (`run --enforce`): the agent's OS sandbox takes a bare
//     localhost port with no credential support, so this forwarder takes
//     no password and adds the gateway proxy credential itself.
//   - session (`run` with a person's sign-in, run_session.go): the
//     agent's proxy points here with a per-run password, and the forwarder
//     adds the token of the run's agent session. It moves the session's
//     end forward while the agent lives and ends it when the agent exits.
//     It also makes the session's own calls for the agent's onecli
//     commands (run_session_calls.go).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

const (
	enforceForwarderFlag = "__enforce-forwarder"
	sessionForwarderFlag = "__session-forwarder"
	parentPollTime       = 2 * time.Second
	// maxForwarderSettings bounds what a helper reads on standard input.
	maxForwarderSettings = 1 << 20
)

// forwarderSettings is what `onecli run` hands a helper. It holds what
// the agent must not get: a session's token, the forwarder's password,
// a key of the sign-in. So it goes down the helper's standard input, read
// once and closed, and never in its environment or its arguments: any
// process of the same user can read those of another (sysctl
// KERN_PROCARGS2 on macOS, /proc/<pid>/environ on Linux), from inside the
// sandbox too.
type forwarderSettings struct {
	// ProxyURL is the gateway proxy URL, with its credentials, the
	// enforce forwarder sends everything to.
	ProxyURL string `json:"proxy_url,omitempty"`
	// RunHandle is the handle of a signed-in run, for the enforce
	// forwarder, which is the only address its sandbox can reach.
	RunHandle string `json:"run_handle,omitempty"`
	// Password is what the session forwarder asks of its callers.
	Password string `json:"password,omitempty"`
	// Key is the key that started the session forwarder's session, which
	// it keeps the session alive with: an auth key, or an API key.
	Key string `json:"key,omitempty"`
	// Session is the session the session forwarder keeps alive.
	Session *forwarderSession `json:"session,omitempty"`
}

// secrets lists the values of s no other process may read.
func (s forwarderSettings) secrets() []string {
	out := []string{s.Password, s.Key}
	if u, err := url.Parse(s.ProxyURL); err == nil && u.User != nil {
		pw, _ := u.User.Password()
		out = append(out, pw)
	}
	if s.Session != nil {
		out = append(out, s.Session.Secret, s.Session.Session.Token)
	}
	return slices.DeleteFunc(out, func(v string) bool { return v == "" })
}

// readForwarderSettings reads a helper's settings from in, once.
func readForwarderSettings(in io.Reader) (forwarderSettings, error) {
	var s forwarderSettings
	data, err := io.ReadAll(io.LimitReader(in, maxForwarderSettings))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, errors.New("the forwarder was started without its settings")
	}
	return s, nil
}

// helperEnv is the environment of a helper: this process's, without any
// variable that holds a key, and without any whose value holds a session
// token (a proxy URL from agent.env carries one) or one of secrets. What
// the helper needs of those it gets in its settings.
func helperEnv(environ, secrets []string) []string {
	environ = config.WithoutKeys(environ)
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		_, value, _ := strings.Cut(kv, "=")
		if strings.Contains(value, sessionenv.TokenPrefix) ||
			slices.ContainsFunc(secrets, func(s string) bool { return strings.Contains(value, s) }) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// forwarderCommand is the detached copy of this binary (self) that runs
// as the helper named by flag, and the settings to write to its standard
// input. Nothing of the settings is in its arguments or environment.
func forwarderCommand(self, flag string, settings forwarderSettings, environ []string) (*exec.Cmd, []byte, error) {
	data, err := json.Marshal(settings)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(self, flag, "--parent-pid", strconv.Itoa(os.Getpid()))
	cmd.Env = helperEnv(environ, settings.secrets())
	// A helper says on the command's stderr, once, what the command's own
	// client cannot: the sign-in stopped working for the vault, the session
	// ended, the gateway blocks this address.
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = detachedSysProcAttr()
	return cmd, data, nil
}

// sessionForwarderServer is the server a run's session helper serves:
// it asks for the run's password, passes on only its own user name and
// one that says something of its calls (sessionenv.ProxyName), and
// answers the run's own calls itself.
func sessionForwarderServer(src *sessionSource, password, secret string) *localproxy.Server {
	return &localproxy.Server{Upstream: src.Upstream, Refused: src.Refused, Accepted: src.Accepted, Password: password,
		Users: sessionenv.IsProxyName, Local: newSessionCalls(src, secret)}
}

// spawnForwarder binds a loopback listener, forks a detached copy of this
// binary as the helper named by flag (the listener as FD 3, its settings
// on standard input), and returns the bound port. Must be called BEFORE
// syscall.Exec.
func spawnForwarder(flag string, settings forwarderSettings) (uint16, error) {
	ln, err := localproxy.Listen()
	if err != nil {
		return 0, err
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	lnFile, err := ln.File()
	if err != nil {
		_ = ln.Close()
		return 0, fmt.Errorf("duplicating listener fd: %w", err)
	}
	// The child holds its dup; the parent's copies close so the exec'd
	// agent does not inherit a stray listener.
	defer func() {
		_ = lnFile.Close()
		_ = ln.Close()
	}()

	self, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("resolving own binary: %w", err)
	}
	cmd, data, err := forwarderCommand(self, flag, settings, os.Environ())
	if err != nil {
		return 0, err
	}
	cmd.ExtraFiles = []*os.File{lnFile} // becomes FD 3 in the child
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, fmt.Errorf("starting forwarder: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting forwarder: %w", err)
	}
	_, werr := stdin.Write(data)
	if cerr := stdin.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = cmd.Process.Kill()
		return 0, fmt.Errorf("handing the forwarder its settings: %w", werr)
	}
	// Detach fully: the forwarder outlives this process image.
	_ = cmd.Process.Release()
	return port, nil
}

// parseForwarderArgs recognizes a hidden helper invocation: its flag and
// the parent PID to watch.
func parseForwarderArgs(argv []string) (flag string, parentPID int, ok bool) {
	if len(argv) != 3 || (argv[0] != enforceForwarderFlag && argv[0] != sessionForwarderFlag) || argv[1] != "--parent-pid" {
		return "", 0, false
	}
	pid, err := strconv.Atoi(argv[2])
	if err != nil {
		return "", 0, false
	}
	return argv[0], pid, true
}

// forwarderFailed says on the command's stderr that the helper could not
// start. Without it the command still starts, its proxy an address
// nothing listens on: every call it makes is refused, its own included,
// and nothing says why. err holds no secret (see forwarderSettings).
func forwarderFailed(err error) {
	fmt.Fprintf(os.Stderr, "onecli: this run's proxy could not start, so no call of the command will go through: %v\n", err)
}

// runForwarder is a helper's entrypoint.
func runForwarder(version, flag string, parentPID int) {
	settings, err := readForwarderSettings(os.Stdin)
	_ = os.Stdin.Close()
	if err != nil {
		forwarderFailed(err)
		return
	}
	var srv *localproxy.Server
	onExit := func() {}
	switch flag {
	case enforceForwarderFlag:
		up, err := enforceUpstream(settings.ProxyURL)
		if err != nil {
			return
		}
		srv = &localproxy.Server{Upstream: func(context.Context) (localproxy.Upstream, error) { return up, nil }}
		if handle := settings.RunHandle; runHandleRE.MatchString(handle) {
			// Behind it is the run's session forwarder, which says these.
			srv.Local = relaySessionCalls(handle)
		} else {
			notices := &gatewayNotices{w: os.Stderr}
			srv.Refused, srv.Throttled, srv.ClaimRequired = notices.Refused, notices.Throttled, notices.ClaimRequired
		}
	case sessionForwarderFlag:
		src, password, secret, err := sessionForwarder(NewFactory(version), settings)
		if err != nil {
			forwarderFailed(err)
			return
		}
		srv = sessionForwarderServer(src, password, secret)
		notices := &gatewayNotices{w: os.Stderr}
		srv.Throttled, srv.ClaimRequired = notices.Throttled, notices.ClaimRequired
		go src.keepAlive()
		onExit = func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			src.end(ctx)
		}
	default:
		return
	}
	serveInheritedListener(parentPID, srv, onExit)
}

// serveInheritedListener serves FD 3 with srv until the parent (the agent)
// exits, or this helper is told to stop. onExit runs once before it goes.
func serveInheritedListener(parentPID int, srv *localproxy.Server, onExit func()) {
	lnFile := os.NewFile(3, "onecli-forwarder-listener")
	if lnFile == nil {
		return
	}
	ln, err := net.FileListener(lnFile)
	if err != nil {
		return
	}
	defer func() { _ = ln.Close() }()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		tick := time.NewTicker(parentPollTime)
		defer tick.Stop()
		for {
			select {
			case <-stop:
			case <-tick.C:
				if processAliveByPID(parentPID) {
					continue
				}
			}
			onExit()
			os.Exit(0)
		}
	}()
	_ = srv.Serve(ln)
}

// spawnEnforceForwarder starts the enforce helper for the gateway proxy
// URL. Unlike best-effort helpers, a failure here is returned: --enforce
// promises enforcement, and a missing forwarder would mean the sandbox has
// no route to the gateway.
//
// runHandle is the handle of a signed-in run, or "". With one, the
// forwarder also passes the session's own calls on to the session
// forwarder behind it, which decides what it serves.
func spawnEnforceForwarder(gatewayProxyURL, runHandle string) (uint16, error) {
	if _, err := enforceUpstream(gatewayProxyURL); err != nil {
		return 0, err
	}
	return spawnForwarder(enforceForwarderFlag, forwarderSettings{ProxyURL: gatewayProxyURL, RunHandle: runHandle})
}

// enforcedRunHandle is a signed-in run's handle as the sandboxed agent
// uses it: at the enforce forwarder on port, the one address it can
// reach, with the same secret. "" stays "".
func enforcedRunHandle(handle string, port uint16) string {
	if !runHandleRE.MatchString(handle) {
		return ""
	}
	return runHandle(port, handle[strings.LastIndexByte(handle, '/')+1:])
}

// enforceUpstream turns a gateway proxy URL (http://x:oc_agent_...@host:port)
// into the upstream the enforce forwarder sends everything to.
func enforceUpstream(raw string) (localproxy.Upstream, error) {
	if raw == "" {
		return localproxy.Upstream{}, errors.New("no gateway proxy URL in the resolved environment")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return localproxy.Upstream{}, fmt.Errorf("parsing gateway proxy URL: %w", err)
	}
	if u.Host == "" || u.User == nil {
		return localproxy.Upstream{}, errors.New("gateway proxy URL carries no host or credentials")
	}
	host := u.Host
	if u.Port() == "" {
		port := "80"
		if u.Scheme == "https" {
			port = "443"
		}
		host = net.JoinHostPort(u.Hostname(), port)
	}
	pass, _ := u.User.Password()
	return localproxy.Gateway(u.Scheme, host, u.User.Username(), pass)
}
