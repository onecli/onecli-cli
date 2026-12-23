package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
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
	for _, want := range []string{
		"HTTPS_PROXY=http://x:" + testToken + "@gw.example.com:10255",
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

// The proxy variables of a command run with --service-id: every one
// carries the service's proxy user name, so every call the command makes
// names the service.
func TestExecServiceIDNamesTheServiceForEveryCall(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("exec", "--no-ca", "--service-id", "svc_2", "--", "env")
	env := strings.Split(h.stdout.String(), "\n")
	for _, k := range proxyVarNames() {
		want := k + "=http://service-svc_2:" + testToken + "@gw.example.com:10255"
		if !slices.Contains(env, want) {
			t.Errorf("child env lacks %q", want)
		}
	}
	if len(h.api.callsTo("GET /v2/agent-sessions/me/services")) == 0 {
		t.Fatal("the service was not looked for among the session's services")
	}
}

// ---- exec --hold ----

// The proxy variables of a command run with --hold: every one carries the
// hold word, before the service's when --service-id names one, so the
// gateway holds every call the command makes.
func TestExecHoldNamesHoldForEveryCall(t *testing.T) {
	for user, flags := range map[string][]string{
		"hold":               {"--hold"},
		"hold.service-svc_2": {"--hold", "--service-id", "svc_2"},
	} {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		h.ok(append(append([]string{"exec", "--no-ca"}, flags...), "--", "env")...)
		env := strings.Split(h.stdout.String(), "\n")
		for _, k := range proxyVarNames() {
			want := k + "=http://" + user + ":" + testToken + "@gw.example.com:10255"
			if !slices.Contains(env, want) {
				t.Errorf("%v: child env lacks %q", flags, want)
			}
		}
	}
}

// A dry run says when the command's calls would be held, and only then.
func TestExecHoldDryRun(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	for _, tc := range []struct {
		flags   []string
		hold    any
		service any
	}{
		{flags: nil},
		{flags: []string{"--hold"}, hold: true},
		{flags: []string{"--hold", "--service-id", "svc_2"}, hold: true, service: "svc_2"},
	} {
		h := newHarness(t)
		h.ok(append(append([]string{"exec", "--dry-run"}, tc.flags...), "--", "true")...)
		payload, _ := h.object()["payload"].(map[string]any)
		if payload["hold"] != tc.hold || payload["service_id"] != tc.service {
			t.Errorf("%v: payload %v", tc.flags, payload)
		}
	}
	h := newHarness(t)
	h.terminal()
	h.ok("exec", "--dry-run", "--hold", "--", "true")
	if !strings.Contains(h.stdout.String(), `"hold": true`) {
		t.Errorf("a person is not told the calls are held:\n%s", h.stdout)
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

// In the address form the forwarder says what exec was told on each
// request: the service in its header, and hold as X-OneCLI-Keep: false. A
// nested `onecli exec` inside a token session's command reaches this
// forwarder by a proxy user name that says something (namedProxyEnv):
// its requests carry the service it names in place of the command's, and
// are held when either says so. The command's own requests keep the user
// name onecli.
func TestExecInTheAddressFormSaysTheServiceAndTheHold(t *testing.T) {
	type said struct{ service, keep string }
	for _, tc := range []struct {
		name   string
		flags  []string
		nested sessionenv.ProxyName
		own    said
		inner  said
	}{
		{name: "a nested service", nested: sessionenv.ProxyName{ServiceID: "svc_2"}, inner: said{service: "svc_2"}},
		{name: "a nested hold", nested: sessionenv.ProxyName{Hold: true}, inner: said{keep: "false"}},
		{name: "a nested hold and service", nested: sessionenv.ProxyName{Hold: true, ServiceID: "svc_2"},
			inner: said{service: "svc_2", keep: "false"}},
		{name: "held with a nested service", flags: []string{"--hold"}, nested: sessionenv.ProxyName{ServiceID: "svc_2"},
			own: said{keep: "false"}, inner: said{service: "svc_2", keep: "false"}},
		{name: "held for a service with a nested hold", flags: []string{"--hold", "--service-id", "svc_1"},
			nested: sessionenv.ProxyName{Hold: true},
			own:    said{service: "svc_1", keep: "false"}, inner: said{service: "svc_1", keep: "false"}},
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
			h.ok(append(append([]string{"exec"}, tc.flags...), "--", "sh", "-c",
				`curl -s -w ' %{http_code}\n' http://api.example.com/own; `+
					`HTTPS_PROXY=$(printf %s "$HTTPS_PROXY" | sed 's#//`+localproxy.Username+`:#//`+tc.nested.String()+`:#'); `+
					`curl -s -w ' %{http_code}\n' -x "$HTTPS_PROXY" http://api.example.com/nested`)...)
			if out := h.stdout.String(); out != "from /r/api.example.com/own 200\nfrom /r/api.example.com/nested 200\n" {
				t.Fatalf("the command got:\n%s", out)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != 2 {
				t.Fatalf("the gateway got %v", seen)
			}
			for i, want := range []said{tc.own, tc.inner} {
				got := said{service: seen[i].Get(localproxy.ServiceIDHeader), keep: seen[i].Get(localproxy.KeepHeader)}
				if got != want {
					t.Errorf("request %d said %+v, want %+v", i, got, want)
				}
				if seen[i].Get("Authorization") != "Bearer "+testToken {
					t.Errorf("the gateway got Authorization %q", seen[i].Get("Authorization"))
				}
			}
		})
	}
}
