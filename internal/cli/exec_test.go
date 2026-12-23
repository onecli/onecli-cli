package cli

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// ---- held settings ----

// ---- exec ----

func TestExecSetsTheProxyForTheCommandOnly(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	if err := os.WriteFile(filepath.Join(dir, sessionenv.CAFileName), []byte(testPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	t.Setenv("HTTPS_PROXY", "http://corp-proxy:3128")
	t.Setenv(config.APIKeyVar, testKey)
	h.ok("exec", "--", "env")
	env := h.stdout.String()
	if strings.Contains(env, config.APIKeyVar) || strings.Contains(env, testKey) {
		t.Error("the command got the person's key")
	}
	if got := unnamed(t, envLookup(strings.Split(env, "\n"), "HTTPS_PROXY")); got != "http://x:"+testToken+"@gw.example.com:10255" {
		t.Errorf("the command's proxy is not the gateway's")
	}
	for _, want := range []string{
		"SSL_CERT_FILE=", "NODE_EXTRA_CA_CERTS=", "ONECLI_AGENT_TOKEN=" + testToken,
	} {
		if !strings.Contains(env, want) {
			t.Errorf("child env lacks %q", want)
		}
	}
	if strings.Contains(env, "corp-proxy") {
		t.Error("the inherited proxy shadows the gateway")
	}
	if os.Getenv("HTTPS_PROXY") != "http://corp-proxy:3128" {
		t.Error("exec changed its own environment")
	}
}

// Flags after the command belong to the command.
func TestExecPassesFlagsAndTheExitCode(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	if code := h.run("exec", "--no-ca", "sh", "-c", "echo $0 $1; exit 7", "--json", "x"); code != 7 {
		t.Fatalf("exit %d, want the command's 7: %s", code, h.stderr)
	}
	if h.stdout.String() != "--json x\n" {
		t.Fatalf("the command's flags were taken by onecli: %q", h.stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("onecli wrote over the command's exit: %q", h.stderr)
	}
}

func TestExecRefusals(t *testing.T) {
	t.Run("no command", func(t *testing.T) {
		sessionHome(t)
		newHarness(t).fails(exitcode.CodeValidation, exitcode.Error, "exec", "--")
	})
	t.Run("unknown command", func(t *testing.T) {
		sessionHome(t)
		newHarness(t).fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "no-such-binary-onecli")
	})
	t.Run("not connected", func(t *testing.T) {
		sessionHome(t)
		newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "exec", "true")
	})
	t.Run("dry run runs nothing and prints no secret", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		marker := filepath.Join(t.TempDir(), "ran")
		h.ok("exec", "--dry-run", "touch", marker)
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("dry run ran the command")
		}
		if strings.Contains(h.stdout.String(), testToken) {
			t.Fatal("dry run printed the token")
		}
	})
}

// proxyVarNames are the proxy variables a command gets, each a variable of
// its own. On Windows the names in small letters are the same variables as
// the ones in capitals.
func proxyVarNames() []string {
	names := []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"}
	if runtime.GOOS == "windows" {
		return names[:2]
	}
	return names
}

// ---- exec --service-id ----

// saidBy is what the user name of a proxy URL says, and its password.
func saidBy(t *testing.T, proxyURL string) (sessionenv.ProxyName, string) {
	t.Helper()
	u, err := url.Parse(proxyURL)
	if err != nil || u.User == nil {
		t.Fatalf("%q is not a proxy URL with a user name", proxyURL)
	}
	name, _ := sessionenv.ParseProxyName(u.User.Username())
	password, _ := u.User.Password()
	return name, password
}

// unnamed is proxyURL with the plain user name in place of one that says
// something of a command's calls: the proxy as agent.env holds it.
func unnamed(t *testing.T, proxyURL string) string {
	t.Helper()
	u, err := url.Parse(proxyURL)
	if err != nil || u.User == nil {
		t.Fatalf("%q is not a proxy URL with a user name", proxyURL)
	}
	if !sessionenv.IsProxyName(u.User.Username()) {
		return proxyURL
	}
	password, _ := u.User.Password()
	u.User = url.UserPassword(sessionenv.ProxyUser, password)
	return u.String()
}

// saidToGateway is what the user name of a Proxy-Authorization the
// gateway got says, and its password.
func saidToGateway(t *testing.T, auth any) (sessionenv.ProxyName, string) {
	t.Helper()
	raw, _ := auth.(string)
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "Basic "))
	user, password, ok := strings.Cut(string(decoded), ":")
	if err != nil || !ok {
		t.Fatalf("the gateway got Proxy-Authorization %q", raw)
	}
	name, _ := sessionenv.ParseProxyName(user)
	return name, password
}

// execSays runs `onecli exec --no-ca <args>` with a session's token, for
// a command that prints its environment, and returns what its proxy
// variables say: every one the same, with the token, at the gateway.
func execSays(t *testing.T, args ...string) sessionenv.ProxyName {
	t.Helper()
	h := newHarness(t)
	h.ok(append([]string{"exec", "--no-ca"}, args...)...)
	env := strings.Split(h.stdout.String(), "\n")
	first := envLookup(env, "HTTPS_PROXY")
	name, token := saidBy(t, first)
	if token != testToken || !strings.HasSuffix(first, "@gw.example.com:10255") {
		t.Fatalf("%v: the proxy is %q", args, strings.ReplaceAll(first, testToken, "<token>"))
	}
	for _, k := range proxyVarNames() {
		if !slices.Contains(env, k+"="+first) {
			t.Errorf("%v: child env lacks %s as HTTPS_PROXY has it", args, k)
		}
	}
	return name
}

// The proxy variables of a command run with --service-id: every one
// carries the service's proxy user name, so every call the command makes
// names the service.
func TestExecServiceIDNamesTheServiceForEveryCall(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("exec", "--no-ca", "--service-id", "svc_2", "--", "env")
	if said, _ := saidBy(t, envLookup(strings.Split(h.stdout.String(), "\n"), "HTTPS_PROXY")); said.ServiceID != "svc_2" {
		t.Errorf("the proxy names the service %q", said.ServiceID)
	}
	if len(h.api.callsTo("GET /v2/agent-sessions/me/services")) == 0 {
		t.Fatal("the service was not looked for among the session's services")
	}
}

// ---- the run and the command ----

// Every call of a command says a run id, new for each run, and the
// command line as a person would type it, with the service's word first
// when --service-id names one.
func TestExecSaysTheRunAndTheCommandForEveryCall(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	first := execSays(t, "--", "env")
	if first.Command != "env" || len(first.Run) != 22 || first.ServiceID != "" {
		t.Fatalf("the command says %+v", first)
	}
	if again := execSays(t, "--", "env"); again.Run == first.Run || again.Command != "env" {
		t.Errorf("a second run says %+v after %+v", again, first)
	}
	quoted := execSays(t, "--service-id", "svc_2", "--", "env", "A=it's a b", "B=")
	if want := `env 'A=it'\''s a b' B=`; quoted.Command != want || quoted.ServiceID != "svc_2" || !sessionenv.ValidRunID(quoted.Run) {
		t.Errorf("the command says %+v, want the command %s", quoted, want)
	}
}

// A value of the command line that looks like a credential is never said:
// the name words carry *** in its place, and the command itself still
// gets the value.
func TestExecMasksCredentialsInTheCommandItSays(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("exec", "--no-ca", "--", "env", "API_TOKEN="+canary, "X=https://name:"+canary+"@example.com/x")
	out := h.stdout.String()
	if !strings.Contains(out, "API_TOKEN="+canary+"\n") {
		t.Fatalf("the command did not get its own value:\n%s", strings.ReplaceAll(out, canary, "<secret>"))
	}
	proxy := envLookup(strings.Split(out, "\n"), "HTTPS_PROXY")
	said, _ := saidBy(t, proxy)
	if want := `env 'API_TOKEN=***' 'X=https://name:***@example.com/x'`; said.Command != want || said.Run == "" {
		t.Fatalf("the command says %q, want %q", strings.ReplaceAll(said.Command, canary, "<secret>"), want)
	}
	if strings.Contains(h.stderr.String(), canary) {
		t.Fatal("stderr shows the secret")
	}
	// A secret that alone makes the line too long is masked first, so the
	// command is still said.
	long := strings.Repeat("a", sessionenv.MaxCommandBytes)
	if said := execSays(t, "--", "env", "API_TOKEN="+long); said.Command != `env 'API_TOKEN=***'` {
		t.Errorf("a long secret: the command says a command of %d bytes", len(said.Command))
	}
}

// In the address form the two headers carry the masked command line too.
func TestExecInTheAddressFormMasksCredentialsInTheCommandHeader(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	var seen atomic.Value
	gw := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen.Store(r.Header.Clone()) }))
	t.Cleanup(gw.Close)
	h := newHarness(t)
	h.detect = addressWay
	h.api.on("GET /v2/agent-sessions/me", session(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, sessionapi.Self{
			ID: "ses_1", Name: "linux-ab12", Vault: sessionapi.IDName{ID: "vlt_1", Name: "Team"},
			Gateway: sessionapi.Gateway{Address: strings.TrimPrefix(gw.URL, "http://"), Scheme: "http"},
		})
	}))
	h.ok("exec", "--", "curl", "-s", "-u", "name:"+canary, "-H", "X-Api-Key: "+canary, "http://api.example.com/own")
	got, _ := seen.Load().(http.Header)
	if got == nil || len(got.Get(localproxy.RunHeader)) != 22 {
		t.Fatalf("the gateway got the run %q", got.Get(localproxy.RunHeader))
	}
	command, ok := sessionenv.DecodeCommand(got.Get(localproxy.CommandHeader))
	if want := `curl -s -u 'name:***' -H 'X-Api-Key: ***' http://api.example.com/own`; !ok || command != want {
		t.Fatalf("the gateway got the command %q, want %q", strings.ReplaceAll(command, canary, "<secret>"), want)
	}
	// The command's own request is its own: it carries what it was given.
	if got.Get("X-Api-Key") != canary {
		t.Error("the command's own header did not reach the gateway as it was sent")
	}
	if strings.Contains(h.stderr.String(), canary) {
		t.Fatal("stderr shows the secret")
	}
}

// A command line over 512 bytes is not said, and its run is not either:
// the calls say the service alone, or nothing.
func TestExecSaysNeitherForACommandLineOver512Bytes(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	fits := "A=" + strings.Repeat("a", sessionenv.MaxCommandBytes-len("env A="))
	if said := execSays(t, "--", "env", fits); said.Command != "env "+fits || said.Run == "" {
		t.Errorf("a command line of 512 bytes says a command of %d bytes", len(said.Command))
	}
	if said := execSays(t, "--", "env", fits+"a"); said != (sessionenv.ProxyName{}) {
		t.Errorf("a command line of 513 bytes says a command of %d bytes", len(said.Command))
	}
	if said := execSays(t, "--service-id", "svc_2", "--", "env", fits+"a"); said != (sessionenv.ProxyName{ServiceID: "svc_2"}) {
		t.Errorf("a command line of 513 bytes says the service %q and a command of %d bytes", said.ServiceID, len(said.Command))
	}
	// Bytes, not characters.
	if said := execSays(t, "--", "env", "A="+strings.Repeat("é", 254)); said != (sessionenv.ProxyName{}) {
		t.Errorf("a command line of 514 bytes says a command of %d bytes", len(said.Command))
	}
}

// An exec inside an exec keeps the outer run and command, and the outer
// service unless it names one. Proxy settings that are not an exec's of
// this session say nothing.
func TestExecInsideAnExecKeepsTheOuterRunAndCommand(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	outer := sessionenv.ProxyName{ServiceID: "svc_1", Run: "AAAAAAAAAAAAAAAAAAAAAA", Command: "make deploy"}
	t.Setenv("HTTPS_PROXY", "http://"+outer.String()+":"+testToken+"@gw.example.com:10255")
	if said := execSays(t, "--", "env"); said != outer {
		t.Errorf("inside an exec the command says %+v, want %+v", said, outer)
	}
	want := sessionenv.ProxyName{ServiceID: "svc_2", Run: outer.Run, Command: outer.Command}
	if said := execSays(t, "--service-id", "svc_2", "--", "env"); said != want {
		t.Errorf("inside an exec the command says %+v, want %+v", said, want)
	}
	t.Setenv("HTTPS_PROXY", "http://"+outer.String()+":oc_agent_another@gw.example.com:10255")
	if said := execSays(t, "--", "env"); said.Command != "env" || said.Run == outer.Run || said.ServiceID != "" {
		t.Errorf("with another session's proxy the command says %+v", said)
	}
}

// A dry run prints the command as before, and no run.
func TestExecDryRunSaysNoRun(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("exec", "--dry-run", "--service-id", "svc_2", "--", "true")
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["service_id"] != "svc_2" || payload["run"] != nil || payload["command"] != nil {
		t.Errorf("payload %v", payload)
	}
}

func TestExecServiceIDRefusals(t *testing.T) {
	t.Run("an id the gateway could not read is never sent", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		for _, id := range []string{"svc.1", "../svc_1", "svc 1", strings.Repeat("a", 129)} {
			h := newHarness(t)
			h.fails(exitcode.CodeValidation, exitcode.Error, "exec", "--service-id", id, "--", "true")
			if calls := h.api.allCalls(); len(calls) != 0 {
				t.Fatalf("%q: calls were made: %v", id, calls)
			}
			if strings.Contains(h.stderr.String(), id) {
				t.Fatalf("%q: the error repeats what was typed", id)
			}
		}
	})
	t.Run("a service the session cannot use runs nothing", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		marker := filepath.Join(t.TempDir(), "ran")
		res := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "--no-ca", "--service-id", "svc_9", "--", "touch", marker)
		if !strings.Contains(res.Action, "onecli services") {
			t.Fatalf("action %q does not point at the list", res.Action)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("the command ran")
		}
	})
	t.Run("a dry run names the service and looks for nothing", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		h.ok("exec", "--dry-run", "--service-id", "svc_9", "--", "true")
		payload, _ := h.object()["payload"].(map[string]any)
		if payload["service_id"] != "svc_9" {
			t.Fatalf("payload %v", payload)
		}
		if n := len(h.api.callsTo("GET /v2/agent-sessions/me/services")); n != 0 {
			t.Fatalf("a dry run listed the services %d times", n)
		}
		if strings.Contains(h.stdout.String(), testToken) {
			t.Fatal("dry run printed the token")
		}
	})
	t.Run("without --service-id a dry run names none", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		h.ok("exec", "--dry-run", "--", "true")
		payload, _ := h.object()["payload"].(map[string]any)
		if _, ok := payload["service_id"]; ok {
			t.Fatalf("payload %v has a service", payload)
		}
	})
}

// A name set twice reads as the command gets it: exec.Cmd keeps the last.
func TestEnvLookupReadsTheValueTheCommandGets(t *testing.T) {
	env := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_COUNTS=9", "GIT_CONFIG_COUNT=2"}
	if got := envLookup(env, "GIT_CONFIG_COUNT"); got != "2" {
		t.Fatalf("envLookup = %q, want 2", got)
	}
	if got := envLookup(env, "ONECLI_GIT_CONFIG_AT"); got != "" {
		t.Fatalf("envLookup of an unset name = %q, want none", got)
	}
}

func TestOneNameEach(t *testing.T) {
	got := oneNameEach([]string{"Path=a", "https_proxy=one", "HTTPS_PROXY=two", `=C:=C:\x`, "HTTP_PROXY=one", "http_proxy=two", "Path=b", `=D:=D:\y`})
	want := []string{"Path=b", "HTTPS_PROXY=two", `=C:=C:\x`, "HTTP_PROXY=two", `=D:=D:\y`}
	if !slices.Equal(got, want) {
		t.Fatalf("env = %q, want %q", got, want)
	}
}

// ---- the gateway certificate's folder ----

// ---- the certificate bundle ----

// addressWay makes exec's probe find the proxy blocked here.
func addressWay(context.Context, localproxy.Upstream, string) localproxy.Way {
	return localproxy.WayAddress
}

func TestExecInTheAddressFormGivesTheCommandTheForwarderAndARunCA(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	h.detect = addressWay
	h.ok("exec", "--", "sh", "-c",
		`env; printf 'MODES=%s %s\n' "$(stat -c %a "$(dirname "$SSL_CERT_FILE")" 2>/dev/null || stat -f %Lp "$(dirname "$SSL_CERT_FILE")")" `+
			`"$(stat -c %a "$SSL_CERT_FILE" 2>/dev/null || stat -f %Lp "$SSL_CERT_FILE")"`)
	env := strings.Split(h.stdout.String(), "\n")
	proxy, bundle := envLookup(env, "HTTPS_PROXY"), envLookup(env, "SSL_CERT_FILE")
	if !strings.HasPrefix(proxy, "http://"+localproxy.Username+":") || !strings.Contains(proxy, "@127.0.0.1:") {
		t.Errorf("the command's proxy is %q, want the forwarder", proxy)
	}
	if strings.Contains(h.stdout.String(), testToken) {
		t.Error("the command got the session token")
	}
	if envLookup(env, "CURL_CA_BUNDLE") != bundle || bundle == "" {
		t.Errorf("the command does not trust the run's CA through every variable: %q", bundle)
	}
	if got := envLookup(env, "MODES"); got != "700 600" && runtime.GOOS != "windows" { // no modes there
		t.Errorf("the run's CA folder and file modes are %q, want 700 600", got)
	}
	if _, err := os.Stat(filepath.Dir(bundle)); !os.IsNotExist(err) {
		t.Errorf("the run's CA folder is left after the command: %v", err)
	}
	if got := strings.TrimSpace(h.stderr.String()); got != addressFormNote {
		t.Errorf("stderr %q, want the one note", got)
	}
}

func TestExecDryRunSaysWhichWay(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	for want, detect := range map[string]func(context.Context, localproxy.Upstream, string) localproxy.Way{
		`"way":"proxy"`: nil, `"way":"address"`: addressWay,
	} {
		h := newHarness(t)
		h.detect = detect
		h.ok("exec", "--dry-run", "--json", "--", "true")
		if !strings.Contains(h.stdout.String(), want) {
			t.Errorf("dry run %s lacks %s", h.stdout, want)
		}
	}
}

// A session held only as ONECLI_AGENT_TOKEN: in the address form the
// command gets no token, and its own onecli commands reach the session at
// the forwarder's handle, which calls with the token.
func TestExecInTheAddressFormGivesATokenSessionsHandle(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.detect = addressWay
	h.ok("exec", "--", "sh", "-c",
		`env; curl -s --noproxy '*' "$`+runSessionVar+`/v2/agent-sessions/me"`)
	out := h.stdout.String()
	env := strings.Split(out, "\n")
	if strings.Contains(out, testToken) || envLookup(env, sessionenv.TokenVar) != "" {
		t.Fatal("the command got the session token")
	}
	if !runHandleRE.MatchString(envLookup(env, runSessionVar)) {
		t.Fatalf("the command has no session handle: %q", envLookup(env, runSessionVar))
	}
	if !strings.Contains(out, `"ses_1"`) {
		t.Fatalf("the handle did not answer for the session:\n%s", out)
	}
	calls := h.api.callsTo("GET /v2/agent-sessions/me")
	if len(calls) == 0 || calls[len(calls)-1].Auth != "Bearer "+testToken {
		t.Fatalf("calls %+v", calls)
	}
}

// In the address form the forwarder says what exec says on each request,
// in headers: the service, the run and the command. A nested `onecli
// exec` inside a token session's command reaches this forwarder by a
// proxy user name that says something (namedProxyEnv): its requests keep
// the run and the command of the outer exec, and carry the service it
// names in place of the outer one. The command's own requests keep the
// user name onecli.
func TestExecInTheAddressFormSaysTheServiceTheRunAndTheCommand(t *testing.T) {
	nestedRun := sessionenv.ProxyName{Run: "BBBBBBBBBBBBBBBBBBBBBB", Command: "gh pr list"}
	for _, tc := range []struct {
		name       string
		flags      []string
		nested     sessionenv.ProxyName
		own, inner string
	}{
		{name: "a nested service", nested: sessionenv.ProxyName{ServiceID: "svc_2"}, inner: "svc_2"},
		{name: "a nested run and command", nested: nestedRun},
		{name: "a nested service, run and command",
			nested: sessionenv.ProxyName{ServiceID: "svc_2", Run: nestedRun.Run, Command: nestedRun.Command}, inner: "svc_2"},
		{name: "for a service with a nested run and command", flags: []string{"--service-id", "svc_1"}, nested: nestedRun,
			own: "svc_1", inner: "svc_1"},
		{name: "for a service with a nested service", flags: []string{"--service-id", "svc_1"},
			nested: sessionenv.ProxyName{ServiceID: "svc_2"}, own: "svc_1", inner: "svc_2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			var mu sync.Mutex
			var seen []http.Header
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seen = append(seen, r.Header.Clone())
				mu.Unlock()
				_, _ = io.WriteString(w, "from "+r.URL.Path)
			}))
			t.Cleanup(gw.Close)
			h := newHarness(t)
			h.detect = addressWay
			h.api.on("GET /v2/agent-sessions/me", session(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, sessionapi.Self{
					ID: "ses_1", Name: "linux-ab12", Vault: sessionapi.IDName{ID: "vlt_1", Name: "Team"},
					Gateway: sessionapi.Gateway{Address: strings.TrimPrefix(gw.URL, "http://"), Scheme: "http"},
				})
			}))
			script := `curl -s -w ' %{http_code}\n' http://api.example.com/own; ` +
				`HTTPS_PROXY=$(printf %s "$HTTPS_PROXY" | sed 's#//` + localproxy.Username + `:#//` + tc.nested.String() + `:#'); ` +
				`curl -s -w ' %{http_code}\n' -x "$HTTPS_PROXY" http://api.example.com/nested`
			h.ok(append(append([]string{"exec"}, tc.flags...), "--", "sh", "-c", script)...)
			if out := h.stdout.String(); out != "from /r/api.example.com/own 200\nfrom /r/api.example.com/nested 200\n" {
				t.Fatalf("the command got:\n%s", out)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 2 {
				t.Fatalf("the gateway got %v", seen)
			}
			command := sessionenv.EncodeCommand(sessionenv.CommandLine([]string{"sh", "-c", script}))
			for i, service := range []string{tc.own, tc.inner} {
				if got := seen[i].Get(localproxy.ServiceIDHeader); got != service {
					t.Errorf("request %d said the service %q, want %q", i, got, service)
				}
				if got := seen[i].Get(localproxy.CommandHeader); got != command {
					t.Errorf("request %d said another command than the one exec ran", i)
				}
				if got := seen[i].Get(localproxy.RunHeader); len(got) != 22 || got != seen[0].Get(localproxy.RunHeader) || got == nestedRun.Run {
					t.Errorf("request %d said the run %q, and the first %q", i, got, seen[0].Get(localproxy.RunHeader))
				}
				if seen[i].Get("Authorization") != "Bearer "+testToken {
					t.Errorf("the gateway got Authorization %q", seen[i].Get("Authorization"))
				}
			}
		})
	}
}

// In the address form a command line over 512 bytes sends neither header.
func TestExecInTheAddressFormSaysNeitherForALongCommandLine(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	var seen atomic.Value
	gw := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen.Store(r.Header.Clone()) }))
	t.Cleanup(gw.Close)
	h := newHarness(t)
	h.detect = addressWay
	h.api.on("GET /v2/agent-sessions/me", session(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, sessionapi.Self{
			ID: "ses_1", Name: "linux-ab12", Vault: sessionapi.IDName{ID: "vlt_1", Name: "Team"},
			Gateway: sessionapi.Gateway{Address: strings.TrimPrefix(gw.URL, "http://"), Scheme: "http"},
		})
	}))
	h.ok("exec", "--", "curl", "-s", "-H", "X-Long: "+strings.Repeat("a", sessionenv.MaxCommandBytes), "http://api.example.com/own")
	got, _ := seen.Load().(http.Header)
	if got == nil || len(got.Values(localproxy.RunHeader)) != 0 || len(got.Values(localproxy.CommandHeader)) != 0 {
		t.Fatalf("the gateway got %v", got)
	}
}
