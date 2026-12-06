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
//   - session (`run` with a person's sign-in, run_session.go): the agent's
//     proxy points here with a per-run password, and the forwarder adds the
//     vault session's credential, renewed through the session cache.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
)

const (
	enforceForwarderFlag = "__enforce-forwarder"
	sessionForwarderFlag = "__session-forwarder"
	// enforceProxyURLEnv carries the gateway proxy URL (with credentials)
	// to the enforce forwarder.
	enforceProxyURLEnv = "ONECLI_ENFORCE_PROXY_URL"
	parentPollTime     = 2 * time.Second
)

// spawnForwarder binds a loopback listener, forks a detached copy of this
// binary as the helper named by flag (the listener as FD 3, env added to
// this process's environment), and returns the bound port. Must be called
// BEFORE syscall.Exec.
func spawnForwarder(flag string, env []string) (uint16, error) {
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
	cmd := exec.Command(self, flag, "--parent-pid", strconv.Itoa(os.Getpid()))
	cmd.Env = append(os.Environ(), env...)
	cmd.ExtraFiles = []*os.File{lnFile} // becomes FD 3 in the child
	if flag == sessionForwarderFlag {
		// The session helper says on the command's stderr, once, when the
		// sign-in stops working for the vault.
		cmd.Stderr = os.Stderr
	}
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting forwarder: %w", err)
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

// runForwarder is a helper's entrypoint.
func runForwarder(version, flag string, parentPID int) {
	var srv *localproxy.Server
	switch flag {
	case enforceForwarderFlag:
		up, err := enforceUpstream(os.Getenv(enforceProxyURLEnv))
		if err != nil {
			return
		}
		srv = &localproxy.Server{Upstream: func(context.Context) (localproxy.Upstream, error) { return up, nil }}
	case sessionForwarderFlag:
		var err error
		if srv, err = sessionForwarderServer(NewFactory(version)); err != nil {
			return
		}
	default:
		return
	}
	serveInheritedListener(parentPID, srv)
}

// serveInheritedListener serves FD 3 with srv until the parent (the agent)
// exits.
func serveInheritedListener(parentPID int, srv *localproxy.Server) {
	lnFile := os.NewFile(3, "onecli-forwarder-listener")
	if lnFile == nil {
		return
	}
	ln, err := net.FileListener(lnFile)
	if err != nil {
		return
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			time.Sleep(parentPollTime)
			if !processAliveByPID(parentPID) {
				os.Exit(0)
			}
		}
	}()
	_ = srv.Serve(ln)
}

// spawnEnforceForwarder starts the enforce helper for the gateway proxy
// URL. Unlike best-effort helpers, a failure here is returned: --enforce
// promises enforcement, and a missing forwarder would mean the sandbox has
// no route to the gateway.
func spawnEnforceForwarder(gatewayProxyURL string) (uint16, error) {
	if _, err := enforceUpstream(gatewayProxyURL); err != nil {
		return 0, err
	}
	return spawnForwarder(enforceForwarderFlag, []string{enforceProxyURLEnv + "=" + gatewayProxyURL})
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
