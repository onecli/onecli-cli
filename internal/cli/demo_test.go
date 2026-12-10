package cli

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

const demoWire = `{"id":"dsb_1","state":"connected","sessionId":"ses_1","sessionName":"demo-sandbox","vaultId":"vlt_1","provider":"boat","createdAt":"created","endsAt":"ends","futureField":"drop"}`

var demoWant = map[string]any{"sandbox_id": "dsb_1", "state": "connected", "session_id": "ses_1", "session_name": "demo-sandbox",
	"vault_id": "vlt_1", "provider": "boat", "created_at": "created", "ends_at": "ends"}

func TestDemoStartAndStatus(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		route  string
		status int
	}{
		{[]string{"demo", "start"}, "POST /v2/demo-sandbox", 201},
		{[]string{"demo", "start"}, "POST /v2/demo-sandbox", 200},
		{[]string{"demo", "status"}, "GET /v2/demo-sandbox", 200},
	} {
		t.Run(fmt.Sprint(strings.Join(tc.args, " "), " ", tc.status), func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on(tc.route, bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(demoWire))
			}))
			h.ok(tc.args...)
			if got := h.object(); !reflect.DeepEqual(got, demoWant) || len(h.api.callsTo(tc.route)) != 1 {
				t.Fatalf("%v %d: got %v", tc.args, tc.status, got)
			}
			// Waiting is said to a person only: a program reads one answer.
			if h.stderr.Len() != 0 {
				t.Fatalf("stderr = %s", h.stderr)
			}
			h.mustNotContain(testKey)
			h.ok(append(tc.args, "--fields", "sandbox_id,ends_at")...)
			if got := h.object(); !reflect.DeepEqual(got, map[string]any{"sandbox_id": "dsb_1", "ends_at": "ends"}) {
				t.Fatalf("fields: %v", got)
			}
		})
	}
}

func TestDemoStartAtATerminal(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.ok("demo", "start")
	out := h.stdout.String()
	for _, want := range []string{"Sandbox", "dsb_1", "demo-sandbox", "boat", "onecli demo open", "onecli demo run -- <command>", "onecli demo end"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(h.stderr.String(), "Starting your demo sandbox") {
		t.Fatalf("stderr = %s", h.stderr)
	}
}

func TestDemoRun(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
		exit int
	}{
		{[]string{"--", "echo one && echo two"}, "echo one && echo two", 0},
		{[]string{"--", "curl", "-s", "https://api.example.com/me"}, "curl -s https://api.example.com/me", 0},
		{[]string{"curl", "-s", "https://api.example.com/me"}, "curl -s https://api.example.com/me", 0},
		// After the command, flags are the command's own.
		{[]string{"--", "ls", "--dry-run", "--fields", "x"}, "ls --dry-run --fields x", 0},
		{[]string{"ls", "--json"}, "ls --json", 0},
		{[]string{"--", "exit 7"}, "exit 7", 7},
		// 124: the server stopped a command that ran past its 45 seconds.
		{[]string{"--", "sleep 99"}, "sleep 99", 124},
		{[]string{"--", strings.Repeat("é", 4000)}, strings.Repeat("é", 4000), 0},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on("POST /v2/demo-sandbox/exec", bearer(testKey, func(w http.ResponseWriter, r *http.Request) {
				// A command is never sent twice, so it carries no key to replay.
				if r.Header.Get("Idempotency-Key") != "" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("headers %v", r.Header)
				}
				writeJSON(w, 200, map[string]any{"exitCode": tc.exit, "stdout": "out\n", "stderr": "err\n", "truncated": true, "futureField": "drop"})
			}))
			code := h.run(append([]string{"demo", "run"}, tc.args...)...)
			calls := h.api.callsTo("POST /v2/demo-sandbox/exec")
			if code != tc.exit || len(calls) != 1 || len(calls[0].Body) != 1 || calls[0].Body["command"] != tc.want {
				t.Fatalf("%.40v: exit %d, calls %+v", tc.args, code, calls)
			}
			// The result is on stdout whatever the exit code; stderr is empty.
			want := map[string]any{"exit_code": float64(tc.exit), "stdout": "out\n", "stderr": "err\n", "truncated": true}
			if got := h.object(); !reflect.DeepEqual(got, want) || h.stderr.Len() != 0 {
				t.Fatalf("%.40v: got %v, stderr %s", tc.args, got, h.stderr)
			}
		})
	}
}

func TestDemoRunFields(t *testing.T) {
	h := ownerHarness(t)
	h.ok("demo", "run", "--fields", "exit_code,stdout", "--", "echo", "hi")
	if got := h.object(); !reflect.DeepEqual(got, map[string]any{"exit_code": float64(0), "stdout": "ran: echo hi\n"}) {
		t.Fatalf("got %v", got)
	}
}

// At a terminal the output reads as if the command ran here, with no
// escape sequence from the box reaching the terminal.
func TestDemoRunAtATerminal(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.api.on("POST /v2/demo-sandbox/exec", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"exitCode": 3, "stdout": "one\r\ntwo\tcols\n\x1b]52;c;aGk=\x07\x1b[2J", "stderr": "warn\rover\n", "truncated": true})
	}))
	if code := h.run("demo", "run", "--", "make"); code != 3 {
		t.Fatalf("exit %d", code)
	}
	if out := h.stdout.String(); out != "one\ntwo\tcols\n ]52;c;aGk=  [2J" {
		t.Fatalf("stdout = %q", out)
	}
	errOut := h.stderr.String()
	if !strings.HasPrefix(errOut, "warn over\n") || !strings.Contains(errOut, "cut at 64 KB") || strings.ContainsAny(errOut, "\x1b\r") {
		t.Fatalf("stderr = %q", errOut)
	}
}

// demo open hands the link to the browser. The link holds a sign-in
// token, so it is printed, as text or JSON, only when it was not opened:
// with --no-open, or when no browser could be opened.
func TestDemoOpen(t *testing.T) {
	const route = "POST /v2/demo-sandbox/desktop"
	h := ownerHarness(t)
	var keys []string
	h.api.on(route, func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		writeJSON(w, 200, fixDemoDesktop)
	})
	h.ok("demo", "open")
	if got := h.object(); !reflect.DeepEqual(got, map[string]any{"expires_at": fixDemoDesktop.ExpiresAt, "opened": true}) {
		t.Fatalf("got %v", got)
	}
	if !reflect.DeepEqual(h.opened, []string{fixDemoDesktop.URL}) || len(h.api.callsTo(route)) != 1 {
		t.Fatalf("opened %v, calls %d", h.opened, len(h.api.callsTo(route)))
	}
	// A link is never replayed: no Idempotency-Key goes with the call.
	if len(keys) != 1 || keys[0] != "" {
		t.Fatalf("Idempotency-Key = %q", keys)
	}
	h.mustNotContain(testKey, "DESKTOPTOKEN")

	linkOut := map[string]any{"desktop_url": fixDemoDesktop.URL, "expires_at": fixDemoDesktop.ExpiresAt, "opened": false}
	h.ok("demo", "open", "--no-open")
	if got := h.object(); !reflect.DeepEqual(got, linkOut) || len(h.opened) != 1 {
		t.Fatalf("--no-open: %v, opened %v", got, h.opened)
	}

	h.openErr = errors.New("no browser")
	h.ok("demo", "open")
	if got := h.object(); !reflect.DeepEqual(got, linkOut) {
		t.Fatalf("no browser: %v", got)
	}
	h.terminal().ok("demo", "open")
	if out := h.stdout.String(); !strings.Contains(out, fixDemoDesktop.URL) || !strings.Contains(out, "within 10 minutes") {
		t.Fatalf("no browser at a terminal: %s", out)
	}
	h.openErr = nil

	h.ok("demo", "open")
	if out := h.stdout.String(); !strings.Contains(out, "Opened your demo sandbox's desktop in your browser") || !strings.Contains(out, "onecli demo open --no-open") {
		t.Fatalf("opened at a terminal: %s", out)
	}
	h.mustNotContain("DESKTOPTOKEN")
	h.ok("demo", "open", "--no-open")
	if out := h.stdout.String(); !strings.Contains(out, fixDemoDesktop.URL) || h.stderr.Len() != 0 {
		t.Fatalf("--no-open at a terminal: %s, stderr %s", out, h.stderr)
	}
	if n := len(h.opened); n != 2 {
		t.Fatalf("opened %d times, want 2", n)
	}
}

// Only an https link reaches the system's opener, and a refused link is
// never repeated: it holds a sign-in token.
func TestDemoOpenRefusesALinkThatIsNotHTTPS(t *testing.T) {
	for _, link := range []string{
		"http://box.on.boat.dev/stream.html#token=CANARY",
		"file:///etc/passwd#CANARY",
		"javascript:alert('CANARY')",
		"-a Calculator CANARY",
		"https://box.on.boat.dev/\x1b]52;c;CANARY\a",
		"https://",
		"",
	} {
		t.Run(link, func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on("POST /v2/demo-sandbox/desktop", func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, api.DemoSandboxDesktop{URL: link, ExpiresAt: "2026-12-01T10:10:00Z"})
			})
			h.fails(exitcode.CodeError, exitcode.Error, "demo", "open")
			if len(h.opened) != 0 || h.stdout.Len() != 0 {
				t.Fatalf("opened %v, stdout %s", h.opened, h.stdout)
			}
			h.mustNotContain("CANARY")
		})
	}
}

// demo end ends at once, at a terminal or not: nothing is asked.
func TestDemoEnd(t *testing.T) {
	h := ownerHarness(t)
	h.ok("demo", "end")
	if got := h.object(); !reflect.DeepEqual(got, map[string]any{"deleted": true}) || len(h.api.callsTo("DELETE /v2/demo-sandbox")) != 1 {
		t.Fatalf("got %v", got)
	}
	h.terminal().ok("demo", "end")
	if !strings.Contains(h.stdout.String(), "Ended your demo sandbox") || h.stderr.Len() != 0 || len(h.api.callsTo("DELETE /v2/demo-sandbox")) != 2 {
		t.Fatalf("stdout %s, stderr %s", h.stdout, h.stderr)
	}
}

func TestDemoDryRunAndCommandChecks(t *testing.T) {
	h := ownerHarness(t)
	for _, tc := range []struct{ cmd, method, path string }{
		{"start", "POST", "/v2/demo-sandbox"},
		{"open", "POST", "/v2/demo-sandbox/desktop"},
		{"end", "DELETE", "/v2/demo-sandbox"},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			h.ok("demo", tc.cmd, "--dry-run")
			res := h.object()
			payload, _ := res["payload"].(map[string]any)
			if res["dry_run"] != true || payload["method"] != tc.method || payload["path"] != tc.path {
				t.Fatalf("%s: %v", tc.cmd, res)
			}
		})
	}
	if len(h.opened) != 0 {
		t.Fatalf("a dry run opened %v", h.opened)
	}
	// The command is never repeated in an error: it may hold a secret.
	const canary = "sk-live-CANARY"
	for _, args := range [][]string{
		{"demo", "run"},
		{"demo", "run", "--"},
		{"demo", "run", "--", "  "},
		{"demo", "run", "--", canary + strings.Repeat("a", 4001)},
		{"demo", "run", "--", canary + strings.Repeat("é", 4001)},
		{"demo", "run", "--", canary + strings.Repeat("a", 2000), strings.Repeat("a", 2000)},
		{"demo", "run", "--", canary + "a\x00b"},
	} {
		h.fails(exitcode.CodeValidation, exitcode.Error, args...)
		if h.stdout.Len() != 0 {
			t.Fatal("output on a refused command")
		}
		h.mustNotContain(canary)
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("%d calls", n)
	}
}

func TestDemoRefusals(t *testing.T) {
	ownTokens := "'onecli sessions create --vault <vault> --services all'"
	for _, tc := range []struct {
		name, cmd  string
		status     int
		code       string
		issue      string
		wantCode   string
		wantExit   int
		wantMsg    string
		wantAction []string
	}{
		{"not offered", "start", 404, "not_found", "", codeDemoNotOffered, exitcode.NotFound, "this OneCLI does not offer a demo sandbox", []string{ownTokens, "inside that sandbox"}},
		{"limit", "start", 409, "conflict", "demo_sandbox_limit", codeDemoLimit, exitcode.Conflict, "Server words.", []string{"free demo sandbox was used up", ownTokens}},
		{"starting", "start", 409, "conflict", "demo_sandbox_starting", codeDemoStarting, exitcode.Conflict, "Server words.", []string{"wait 10 seconds", "onecli demo start"}},
		{"no vault", "start", 409, "conflict", "demo_sandbox_no_vault", codeDemoNoVault, exitcode.Conflict, "Server words.", []string{"no vault that only they use", ownTokens}},
		{"other conflict", "start", 409, "conflict", "", exitcode.CodeConflict, exitcode.Conflict, "Server words.", []string{"demo status"}},
		{"full", "start", 503, "unavailable", "demo_sandbox_full", codeDemoFull, exitcode.Error, "Server words.", []string{"try again in a few minutes", ownTokens}},
		{"not configured", "start", 503, "unavailable", "demo_sandbox_not_configured", codeDemoNotConfigured, exitcode.Error, "Server words.", []string{"retrying will not help", ownTokens}},
		{"provider", "start", 503, "unavailable", "demo_sandbox_provider", codeDemoProvider, exitcode.Error, "Server words.", []string{"try again in a minute"}},
		{"provider on run", "run", 503, "unavailable", "demo_sandbox_provider", codeDemoProvider, exitcode.Error, "Server words.", []string{"may have run", "try again in a minute"}},
		{"other unavailable", "start", 503, "unavailable", "", exitcode.CodeUnavailable, exitcode.Error, "Server words.", []string{"try again"}},
		{"unauthorized", "start", 401, "unauthenticated", "", exitcode.CodeAuthRequired, exitcode.AuthRequired, "Server words.", []string{"onecli login"}},
		{"forbidden", "start", 403, "forbidden", "", exitcode.CodeForbidden, exitcode.Forbidden, "Server words.", nil},
		{"none running: status", "status", 404, "not_found", "", codeNoDemo, exitcode.NotFound, "no running demo sandbox", []string{"onecli demo start"}},
		{"none running: run", "run", 404, "not_found", "", codeNoDemo, exitcode.NotFound, "no running demo sandbox", []string{"onecli demo start"}},
		{"none running: end", "end", 404, "not_found", "", codeNoDemo, exitcode.NotFound, "no running demo sandbox", []string{"onecli demo start"}},
		{"bad command", "run", 422, "validation_failed", "", exitcode.CodeValidation, exitcode.Error, "Server words.", []string{"4000 characters"}},
		{"rate limit: run", "run", 429, "rate_limited", "", exitcode.CodeRateLimited, exitcode.Error, "Server words.", []string{"wait a minute", "30 commands a minute"}},
		{"rate limit: start", "start", 429, "rate_limited", "", exitcode.CodeRateLimited, exitcode.Error, "Server words.", []string{"wait a few minutes", "5 calls in 10 minutes"}},
		{"none running: open", "open", 404, "not_found", "", codeNoDemo, exitcode.NotFound, "no running demo sandbox", []string{"onecli demo start"}},
		{"provider on open", "open", 503, "unavailable", "demo_sandbox_provider", codeDemoProvider, exitcode.Error, "Server words.", []string{"desktop did not answer", "onecli demo open"}},
		{"rate limit: open", "open", 429, "rate_limited", "", exitcode.CodeRateLimited, exitcode.Error, "Server words.", []string{"wait a minute", "10 links a minute"}},
		{"rate limit: status", "status", 429, "rate_limited", "", exitcode.CodeRateLimited, exitcode.Error, "Server words.", []string{"wait a minute, then try again"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			handler := func(w http.ResponseWriter, _ *http.Request) {
				if tc.issue == "" {
					writeV2Error(w, tc.status, tc.code, "Server words.")
					return
				}
				writeV2Error(w, tc.status, tc.code, "Server words.", map[string]string{"field": "", "issue": tc.issue, "message": "Detail."})
			}
			args := []string{"demo", tc.cmd}
			switch tc.cmd {
			case "run":
				h.api.on("POST /v2/demo-sandbox/exec", handler)
				args = append(args, "--", "true")
			case "start":
				h.api.on("POST /v2/demo-sandbox", handler)
			case "status":
				h.api.on("GET /v2/demo-sandbox", handler)
			case "open":
				h.api.on("POST /v2/demo-sandbox/desktop", handler)
			case "end":
				h.api.on("DELETE /v2/demo-sandbox", handler)
			}
			e := h.fails(tc.wantCode, tc.wantExit, args...)
			for _, want := range tc.wantAction {
				if !strings.Contains(e.Action, want) {
					t.Fatalf("action %q lacks %q", e.Action, want)
				}
			}
			if !strings.Contains(e.Error, tc.wantMsg) || h.stdout.Len() != 0 {
				t.Fatalf("msg=%q stdout=%s", e.Error, h.stdout)
			}
			h.mustNotContain(testKey)
		})
	}
}

func TestDemoRateLimitRetryAfter(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("POST /v2/demo-sandbox/exec", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "17")
		writeV2Error(w, 429, "rate_limited", "Too many.")
	})
	if e := h.fails(exitcode.CodeRateLimited, exitcode.Error, "demo", "run", "--", "true"); !strings.HasPrefix(e.Action, "wait 17 seconds, then try again") {
		t.Fatalf("action = %q", e.Action)
	}
}

// A OneCLI without demo sandboxes has no such route: a bare 404.
func TestDemoStartRouteMissing(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("POST /v2/demo-sandbox", http.NotFound)
	h.fails(codeDemoNotOffered, exitcode.NotFound, "demo", "start")
}

// The demo is a preview: it is listed as one with the commands that manage, its
// help reads like every other command's, and its words never steer the
// machine that holds the person's key into connecting itself.
func TestDemoIsAListedPreview(t *testing.T) {
	h := newHarness(t)
	h.ok("--help")
	if !strings.Contains(h.stdout.String(), "demo        Try OneCLI in a free hosted demo sandbox (preview)") {
		t.Fatalf("demo is not listed as a preview:\n%s", h.stdout)
	}
	root := NewRootCmd(h.factory())
	demo, _, err := root.Find([]string{"demo"})
	if err != nil || demo.Name() != "demo" || demo.Hidden || demo.GroupID != groupManage {
		t.Fatalf("demo: %v", err)
	}
	for _, c := range append(demo.Commands(), demo) {
		if c.Short == "" || strings.HasSuffix(c.Short, ".") || c.Example == "" {
			t.Errorf("%s: short %q, example %q", c.CommandPath(), c.Short, c.Example)
		}
		lines := strings.Split(renderHelp(c, h.streams.OutStyle()), "\n")
		for i, line := range lines {
			if (i == 0 || lines[i-1] != "Usage:") && len([]rune(line)) > helpWidth {
				t.Errorf("%s: line over %d columns: %q", c.CommandPath(), helpWidth, line)
			}
		}
	}
	if !strings.Contains(actionOwnSandbox, "inside that sandbox") || !strings.Contains(actionOwnSandbox, "'ONECLI_API_HOST=<api> onecli connect --token -'") {
		t.Fatalf("the way on must be the person's own sandbox, not this machine: %s", actionOwnSandbox)
	}
}
