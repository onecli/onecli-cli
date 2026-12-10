package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

func TestHermesPlaceholderEnv(t *testing.T) {
	items := []sessionapi.Service{
		{Name: "Stripe", Hosts: []string{"api.stripe.com"}},
		{Name: "Anthropic", Hosts: []string{"api.anthropic.com"}},
		{Name: "OpenRouter", Hosts: []string{"openrouter.ai"}},
	}

	t.Run("only the vault's providers get a placeholder", func(t *testing.T) {
		env, _ := hermesPlaceholderEnv([]string{"HOME=/h"}, items)
		if v, ok := envValue(env, "ANTHROPIC_API_KEY"); !ok || v != anthropicKeyPlaceholder {
			t.Errorf("ANTHROPIC_API_KEY = %q, %v", v, ok)
		}
		if _, ok := envValue(env, "OPENROUTER_API_KEY"); !ok {
			t.Error("OPENROUTER_API_KEY is not set")
		}
		if v, ok := envValue(env, "OPENAI_API_KEY"); ok {
			t.Errorf("OPENAI_API_KEY = %q: the vault holds no OpenAI key", v)
		}
	})

	t.Run("a key already in the environment is kept", func(t *testing.T) {
		env, _ := hermesPlaceholderEnv([]string{"ANTHROPIC_API_KEY=sk-ant-real"}, items)
		if v, _ := envValue(env, "ANTHROPIC_API_KEY"); v != "sk-ant-real" {
			t.Errorf("ANTHROPIC_API_KEY = %q, want the one already set", v)
		}
	})

	t.Run("a vault with no model provider sets nothing", func(t *testing.T) {
		env, dropped := hermesPlaceholderEnv([]string{"HOME=/h", "GEMINI_API_KEY=real"}, items[:1])
		if len(env) != 2 || len(dropped) != 0 {
			t.Errorf("env = %v, dropped = %v, want both unchanged", env, dropped)
		}
	})

	t.Run("a leftover key for a provider the vault lacks is not passed on", func(t *testing.T) {
		env, dropped := hermesPlaceholderEnv([]string{"HOME=/h", "GEMINI_API_KEY=real", "XAI_API_KEY="}, items)
		if v, ok := envValue(env, "GEMINI_API_KEY"); ok {
			t.Errorf("GEMINI_API_KEY = %q is still set", v)
		}
		if len(dropped) != 1 || dropped[0] != "GEMINI_API_KEY" {
			t.Errorf("dropped = %v, want [GEMINI_API_KEY]", dropped)
		}
	})

	t.Run("a second key name for a held provider blocks the placeholder", func(t *testing.T) {
		env, _ := hermesPlaceholderEnv([]string{"ANTHROPIC_TOKEN=tok"}, items)
		if v, ok := envValue(env, "ANTHROPIC_API_KEY"); ok {
			t.Errorf("ANTHROPIC_API_KEY = %q, want none next to ANTHROPIC_TOKEN", v)
		}
	})
}

func TestHermesUsesBackground(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{nil, true},
		{[]string{"chat", "-q", "hi"}, true},
		{[]string{"-q", "hi"}, true},
		{[]string{"cron", "list"}, true},
		{[]string{"gateway", "stop"}, false},
		{[]string{"gateway", "run"}, false},
		{[]string{"model"}, false},
		{[]string{"--version"}, false},
	} {
		if got := hermesUsesBackground(tc.args); got != tc.want {
			t.Errorf("hermesUsesBackground(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestHermesBackgroundPID(t *testing.T) {
	dir := t.TempDir()
	if got := hermesBackgroundPID(dir); got != 0 {
		t.Errorf("no file: pid = %d, want 0", got)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "gateway.pid"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"pid": 4242, "kind": "hermes-gateway", "argv": ["gateway", "run"]}`)
	if got := hermesBackgroundPID(dir); got != 4242 {
		t.Errorf("pid = %d, want 4242", got)
	}
	write("not json")
	if got := hermesBackgroundPID(dir); got != 0 {
		t.Errorf("unreadable file: pid = %d, want 0", got)
	}
	if got := hermesBackgroundPID(""); got != 0 {
		t.Errorf("no folder: pid = %d, want 0", got)
	}
}

func TestHermesHome(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := hermesHome(env(nil), "/home/dana"); got != filepath.Join("/home/dana", ".hermes") {
		t.Errorf("default = %q", got)
	}
	if got := hermesHome(env(map[string]string{"HERMES_HOME": "/srv/hermes"}), "/home/dana"); got != "/srv/hermes" {
		t.Errorf("HERMES_HOME = %q", got)
	}
	if got := hermesHome(env(nil), ""); got != "" {
		t.Errorf("no home = %q, want empty", got)
	}
}

func TestHermesBackgroundCheck(t *testing.T) {
	const proxy = "http://x:aoc_1@gateway.onecli.sh:443"
	alive := func(int) bool { return true }
	dead := func(int) bool { return false }
	envIs := func(v string, known bool) func(int, string) (string, bool) {
		return func(int, string) (string, bool) { return v, known }
	}
	for _, tc := range []struct {
		name  string
		pid   int
		alive func(int) bool
		envOf func(int, string) (string, bool)
		want  hermesBackgroundState
	}{
		{"no pid file", 0, alive, envIs("", true), hermesBackgroundNone},
		{"a stale pid file", 7, dead, envIs("", true), hermesBackgroundNone},
		{"started through this gateway", 7, alive, envIs(proxy, true), hermesBackgroundNone},
		{"started with no proxy", 7, alive, envIs("", true), hermesBackgroundSkips},
		{"started with an older credential", 7, alive, envIs("http://x:aoc_0@gateway.onecli.sh:443", true), hermesBackgroundSkips},
		{"environment cannot be read", 7, alive, envIs("", false), hermesBackgroundUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hermesBackgroundCheck(tc.pid, tc.alive, tc.envOf, proxy); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestPsEnvValue(t *testing.T) {
	for _, tc := range []struct {
		name, out, want string
		known           bool
	}{
		{"the variable is set", "python3 -m hermes PATH=/bin HTTPS_PROXY=http://g:1 HOME=/h", "http://g:1", true},
		{"an environment without it", "python3 -m hermes PATH=/bin HOME=/h", "", true},
		{"no environment shown", "/bin/sleep 300", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, known := psEnvValue(tc.out, "HTTPS_PROXY")
			if got != tc.want || known != tc.known {
				t.Errorf("got %q, %v; want %q, %v", got, known, tc.want, tc.known)
			}
		})
	}
}

func TestCheckHermesBackground(t *testing.T) {
	// This test process stands in for Hermes' background process: it is
	// alive, and it was not started with the proxy asked for here.
	dir := t.TempDir()
	body := `{"pid": ` + strconv.Itoa(os.Getpid()) + `}`
	if err := os.WriteFile(filepath.Join(dir, "gateway.pid"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		if k == "HERMES_HOME" {
			return dir
		}
		return ""
	}
	env := []string{"HTTPS_PROXY=http://x:never-this-one@gateway.invalid:443"}
	var warned []string
	warn := func(s string) { warned = append(warned, s) }

	if err := checkHermesBackground(warn, []string{"gateway", "stop"}, getenv, "", env); err != nil {
		t.Errorf("'hermes gateway stop' must never be refused: %v", err)
	}

	err := checkHermesBackground(warn, []string{"chat"}, getenv, "", env)
	if err == nil {
		// A system that hides the environment warns, and lets Hermes start.
		if len(warned) != 1 || !strings.Contains(warned[0], "hermes gateway stop") {
			t.Fatalf("no error and no warning naming the fix: %v", warned)
		}
		return
	}
	var ce *cliError
	if !errors.As(err, &ce) {
		t.Fatalf("error type = %T", err)
	}
	if !strings.Contains(ce.msg, "skip OneCLI") || !strings.Contains(ce.action, "hermes gateway stop") {
		t.Errorf("msg = %q, action = %q", ce.msg, ce.action)
	}
}

func TestHermesLacksManagedLayer(t *testing.T) {
	dir := t.TempDir()
	if hermesLacksManagedLayer(dir) {
		t.Error("an install we cannot see must not be called old")
	}
	src := filepath.Join(dir, "hermes-agent", "hermes_cli")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if !hermesLacksManagedLayer(dir) {
		t.Error("source without managed_scope.py should be reported")
	}
	if err := os.WriteFile(filepath.Join(src, "managed_scope.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if hermesLacksManagedLayer(dir) {
		t.Error("source with managed_scope.py should not be reported")
	}
}

// A signed-in run has no proxy address a container can reach: say so, and say
// nothing when the tools run locally or the container has an address.
func TestHermesDockerUnroutedWarnsOnlyWithoutAnAddress(t *testing.T) {
	if msg := hermesDockerUnrouted(" Docker ", ""); !strings.Contains(msg, "will NOT go through") || !strings.Contains(msg, "onecli connect") {
		t.Fatalf("docker with no address: got %q", msg)
	}
	for _, c := range [][2]string{{"docker", "http://x:y@gateway.example:10255"}, {"local", ""}, {"", ""}} {
		if msg := hermesDockerUnrouted(c[0], c[1]); msg != "" {
			t.Fatalf("backend %q, address %q: want no warning, got %q", c[0], c[1], msg)
		}
	}
}

// Only the local proxy of a run that is over counts as ended: a gateway
// address, another program's proxy, or a run still listening does not.
func TestEndedRunProxy(t *testing.T) {
	up := func(string) bool { return true }
	down := func(string) bool { return false }
	own := "http://" + localproxy.Username + ":secret@127.0.0.1:51234"
	if !endedRunProxy(own, down) {
		t.Fatal("a run's local proxy with nothing listening should count as ended")
	}
	for name, c := range map[string]struct {
		raw       string
		listening func(string) bool
	}{
		"run still alive":   {own, up},
		"the gateway":       {"https://x:oc_session_abc@gateway.example:443", down},
		"another local":     {"http://someone:pw@127.0.0.1:8080", down},
		"no credentials":    {"http://127.0.0.1:51234", down},
		"not loopback":      {"http://" + localproxy.Username + ":secret@10.0.0.5:51234", down},
		"no proxy at all":   {"", down},
		"not a URL":         {"::::", down},
		"loopback, no port": {"http://" + localproxy.Username + ":secret@127.0.0.1", down},
	} {
		if endedRunProxy(c.raw, c.listening) {
			t.Errorf("%s: should not count as an ended run's proxy", name)
		}
	}
}
