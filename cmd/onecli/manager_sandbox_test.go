package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/pkg/exitcode"
)

const sandboxWire = `{"id":"dsb_1","state":"connected","agentId":"agt_1","agentName":"demo-sandbox","vaultId":"vlt_1","provider":"boat","createdAt":"created","endsAt":"ends","futureField":"drop"}`

var sandboxWant = map[string]any{"sandbox_id": "dsb_1", "state": "connected", "agent_id": "agt_1", "agent_name": "demo-sandbox", "vault_id": "vlt_1", "provider": "boat", "created_at": "created", "ends_at": "ends"}

func TestManagerSandboxCreate(t *testing.T) {
	for _, status := range []int{201, 200} {
		calls := 0
		managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != "POST" || r.URL.Path != "/v2/demo-sandbox" {
				t.Errorf("request %s %s", r.Method, r.URL)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(sandboxWire))
		})
		_, stdout, stderr, err := runOnboarding(t, "manager", "sandbox", "create")
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeOut(t, stdout); !reflect.DeepEqual(got, sandboxWant) || calls != 1 {
			t.Fatalf("status %d: got %v calls=%d", status, got, calls)
		}
		if strings.Contains(stdout.String()+stderr.String(), "oc_manager") {
			t.Fatal("login key printed")
		}
	}
}

func TestManagerSandboxStatus(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v2/demo-sandbox" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(sandboxWire))
	})
	_, stdout, _, err := runOnboarding(t, "manager", "sandbox", "status")
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeOut(t, stdout); !reflect.DeepEqual(got, sandboxWant) {
		t.Fatalf("got %v", got)
	}
	_, quiet, _, err := runOnboarding(t, "manager", "sandbox", "status", "--quiet", "state")
	if err != nil || quiet.String() != "connected\n" {
		t.Fatalf("quiet %q err=%v", quiet, err)
	}
	_, filtered, _, err := runOnboarding(t, "manager", "sandbox", "status", "--fields", "sandbox_id,ends_at")
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeOut(t, filtered); !reflect.DeepEqual(got, map[string]any{"sandbox_id": "dsb_1", "ends_at": "ends"}) {
		t.Fatalf("filtered %v", got)
	}
}

func TestManagerSandboxStatusFailedWithoutAgent(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"dsb_1","state":"failed","agentId":null,"agentName":null,"vaultId":"vlt_1","provider":"boat","createdAt":"c","endsAt":"e"}`))
	})
	_, stdout, _, err := runOnboarding(t, "manager", "sandbox", "status")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeOut(t, stdout)
	if v, ok := got["agent_id"]; !ok || v != nil || got["state"] != "failed" {
		t.Fatalf("got %v", got)
	}
}

func TestManagerSandboxExec(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
		exit int
	}{
		{[]string{"--", "echo one && echo two"}, "echo one && echo two", 0},
		{[]string{"--", "curl", "-s", "https://api.example.com/me"}, "curl -s https://api.example.com/me", 0},
		{[]string{"--", "ls", "--dry-run", "--fields", "x"}, "ls --dry-run --fields x", 0},
		{[]string{"--", "exit 7"}, "exit 7", 7},
		{[]string{"--", strings.Repeat("é", 4000)}, strings.Repeat("é", 4000), 0},
	} {
		calls := 0
		managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != "POST" || r.URL.Path != "/v2/demo-sandbox/exec" || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("request %s %s", r.Method, r.URL)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body) != 1 || body["command"] != tc.want {
				t.Errorf("body %v, want command %q", body, tc.want)
			}
			writeAgentJSON(w, 200, map[string]any{"exitCode": tc.exit, "stdout": "out\n", "stderr": "err\n", "truncated": true, "futureField": "drop"})
		})
		_, stdout, _, err := runOnboarding(t, append([]string{"manager", "sandbox", "exec"}, tc.args...)...)
		// A command that failed still prints its result; the error only
		// carries its exit code out of the CLI.
		var es *exitStatus
		if tc.exit == 0 && err != nil {
			t.Fatal(err)
		}
		if tc.exit != 0 && (!errors.As(err, &es) || es.code != tc.exit) {
			t.Fatalf("err = %v, want exit status %d", err, tc.exit)
		}
		want := map[string]any{"exit_code": float64(tc.exit), "stdout": "out\n", "stderr": "err\n", "truncated": true}
		if got := decodeOut(t, stdout); !reflect.DeepEqual(got, want) || calls != 1 {
			t.Fatalf("%.40v: got %v calls=%d", tc.args, got, calls)
		}
	}
}

func TestManagerSandboxExecShaping(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAgentJSON(w, 200, map[string]any{"exitCode": 0, "stdout": "hi\n", "stderr": "", "truncated": false})
	})
	_, stdout, _, err := runOnboarding(t, "manager", "sandbox", "exec", "--fields", "exit_code,truncated", "--", "echo", "hi")
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeOut(t, stdout); !reflect.DeepEqual(got, map[string]any{"exit_code": float64(0), "truncated": false}) {
		t.Fatalf("got %v", got)
	}
	_, quiet, _, err := runOnboarding(t, "manager", "sandbox", "exec", "--quiet", "stdout", "--", "echo", "hi")
	if err != nil || quiet.String() != "hi\n\n" {
		t.Fatalf("quiet %q err=%v", quiet, err)
	}
}

// The CLI process itself ends with the command's exit code, with the
// result on stdout and nothing on stderr.
func TestManagerSandboxExecExitCodePassThrough(t *testing.T) {
	for _, code := range []int{0, 1, 3, 42, 127} {
		managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeAgentJSON(w, 200, map[string]any{"exitCode": code, "stdout": "o", "stderr": "e", "truncated": false})
		})
		cmd := exec.Command(os.Args[0], "-test.run=^TestManagerCLIProcess$", "--", "manager", "sandbox", "exec", "--", "sh", "-c", "exit")
		cmd.Env = append(os.Environ(), "ONECLI_TEST_MANAGER_PROCESS=1", "ONECLI_API_KEY=oc_manager")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		got := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			got = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		var res map[string]any
		if jerr := json.Unmarshal(stdout.Bytes(), &res); jerr != nil {
			t.Fatalf("stdout is not JSON: %s (stderr %s)", &stdout, &stderr)
		}
		if got != code || res["exit_code"] != float64(code) || res["stdout"] != "o" || res["stderr"] != "e" || stderr.Len() != 0 {
			t.Fatalf("exit=%d want %d stdout=%s stderr=%s", got, code, &stdout, &stderr)
		}
	}
}

// A refused call is told apart from a failed command: stdout is empty and
// stderr holds the error.
func TestManagerSandboxExecRefusalProcess(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeV2Error(w, 404, "not_found", "Not found.")
	})
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagerCLIProcess$", "--", "manager", "sandbox", "exec", "--", "true")
	cmd.Env = append(os.Environ(), "ONECLI_TEST_MANAGER_PROCESS=1", "ONECLI_API_KEY=oc_manager")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != exitcode.NotFound {
		t.Fatalf("err=%v stderr=%s", err, &stderr)
	}
	var res map[string]any
	if err := json.Unmarshal(stderr.Bytes(), &res); err != nil {
		t.Fatalf("stderr is not JSON: %s", &stderr)
	}
	if stdout.Len() != 0 || res["code"] != codeSandboxNone || !strings.Contains(res["action"].(string), "onecli manager sandbox create") {
		t.Fatalf("stdout=%s stderr=%s", &stdout, &stderr)
	}
	if strings.Contains(stderr.String(), "oc_manager") {
		t.Fatal("login key printed")
	}
}

func TestManagerSandboxDelete(t *testing.T) {
	calls := 0
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "DELETE" || r.URL.Path != "/v2/demo-sandbox" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		w.WriteHeader(204)
	})
	_, stdout, _, err := runOnboarding(t, "manager", "sandbox", "delete")
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeOut(t, stdout); !reflect.DeepEqual(got, map[string]any{"deleted": true}) || calls != 1 {
		t.Fatalf("got %v calls=%d", got, calls)
	}
}

func TestManagerSandboxDryRunAndLengthCheck(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") })
	for _, tc := range []struct{ cmd, method string }{{"create", "POST"}, {"delete", "DELETE"}} {
		_, stdout, _, err := runOnboarding(t, "manager", "sandbox", tc.cmd, "--dry-run")
		if err != nil {
			t.Fatal(err)
		}
		res := decodeOut(t, stdout)
		payload, _ := res["payload"].(map[string]any)
		if res["dry_run"] != true || payload["method"] != tc.method || payload["path"] != "/v2/demo-sandbox" {
			t.Fatalf("%s: %v", tc.cmd, res)
		}
	}
	for _, args := range [][]string{
		{"manager", "sandbox", "exec"},
		{"manager", "sandbox", "exec", "--"},
		{"manager", "sandbox", "exec", "--", "  "},
		{"manager", "sandbox", "exec", "--", strings.Repeat("a", 4001)},
		{"manager", "sandbox", "exec", "--", strings.Repeat("é", 4001)},
		{"manager", "sandbox", "exec", "--", strings.Repeat("a", 2000), strings.Repeat("a", 2000)},
		{"manager", "sandbox", "exec", "--", "a\x00b"},
	} {
		_, stdout, _, err := runOnboarding(t, args...)
		wantAgentErr(t, err, exitcode.CodeValidation, exitcode.Error)
		if stdout.Len() != 0 {
			t.Fatal("output on a refused command")
		}
	}
}

func TestManagerSandboxRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, cmd   string
		status      int
		code, issue string
		wantCode    string
		wantExit    int
		wantMsg     string
		wantAction  []string
	}{
		{"not offered", "create", 404, "not_found", "", codeSandboxNotOffered, exitcode.NotFound, "this OneCLI does not offer a demo sandbox", []string{"onecli manager tokens create --vault <id>"}},
		{"limit", "create", 409, "conflict", "demo_sandbox_limit", codeSandboxLimit, exitcode.Conflict, "Server words.", []string{"free demo sandbox was used up", "onecli manager tokens create --vault <id>"}},
		{"other conflict", "create", 409, "conflict", "", exitcode.CodeConflict, exitcode.Conflict, "Server words.", []string{"manager sandbox status"}},
		{"full", "create", 503, "unavailable", "demo_sandbox_full", codeSandboxFull, exitcode.Error, "Server words.", []string{"try again in a few minutes", "onecli manager tokens create"}},
		{"not configured", "create", 503, "unavailable", "demo_sandbox_not_configured", codeSandboxNotConfigured, exitcode.Error, "Server words.", []string{"retrying will not help", "onecli manager tokens create"}},
		{"provider", "create", 503, "unavailable", "demo_sandbox_provider", codeSandboxProvider, exitcode.Error, "Server words.", []string{"try again in a minute"}},
		{"provider on exec", "exec", 503, "unavailable", "demo_sandbox_provider", codeSandboxProvider, exitcode.Error, "Server words.", []string{"try again in a minute"}},
		{"other unavailable", "create", 503, "unavailable", "", codeUnavailable, exitcode.Error, "Server words.", []string{"try again"}},
		{"unauthorized", "create", 401, "unauthenticated", "", exitcode.CodeAuthRequired, exitcode.AuthRequired, "Server words.", []string{"onecli login"}},
		{"forbidden", "create", 403, "forbidden", "", exitcode.CodeForbidden, exitcode.Forbidden, "Server words.", nil},
		{"none live: status", "status", 404, "not_found", "", codeSandboxNone, exitcode.NotFound, "no live demo sandbox", []string{"onecli manager sandbox create"}},
		{"none live: exec", "exec", 404, "not_found", "", codeSandboxNone, exitcode.NotFound, "no live demo sandbox", []string{"onecli manager sandbox create"}},
		{"none live: delete", "delete", 404, "not_found", "", codeSandboxNone, exitcode.NotFound, "no live demo sandbox", []string{"onecli manager sandbox create"}},
		{"bad command", "exec", 422, "validation_failed", "", exitcode.CodeValidation, exitcode.Error, "Server words.", []string{"4000 characters"}},
		{"rate limit", "exec", 429, "rate_limited", "", codeRateLimited, exitcode.Error, "Server words.", []string{"wait a minute", "30 calls a minute"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.issue == "" {
					writeV2Error(w, tc.status, tc.code, "Server words.")
					return
				}
				writeV2Error(w, tc.status, tc.code, "Server words.", map[string]string{"field": "", "issue": tc.issue, "message": "Detail."})
			})
			args := []string{"manager", "sandbox", tc.cmd}
			if tc.cmd == "exec" {
				args = append(args, "--", "true")
			}
			_, stdout, _, err := runOnboarding(t, args...)
			ae := wantAgentErr(t, err, tc.wantCode, tc.wantExit)
			for _, want := range tc.wantAction {
				if !strings.Contains(ae.action, want) {
					t.Fatalf("action %q lacks %q", ae.action, want)
				}
			}
			if !strings.Contains(ae.msg, tc.wantMsg) || stdout.Len() != 0 {
				t.Fatalf("msg=%q stdout=%s", ae.msg, stdout)
			}
			if strings.Contains(ae.msg+ae.action, "oc_manager") {
				t.Fatal("login key in the error")
			}
		})
	}
}

func TestManagerSandboxRateLimitRetryAfter(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		writeV2Error(w, 429, "rate_limited", "Too many.")
	})
	_, _, _, err := runOnboarding(t, "manager", "sandbox", "exec", "--", "true")
	wantErrAction(t, err, codeRateLimited, exitcode.Error, "wait 17 seconds")
}

// A route that is missing answers 404 without the /v2 error shape.
func TestManagerSandboxCreateRouteMissing(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	_, _, _, err := runOnboarding(t, "manager", "sandbox", "create")
	wantErrAction(t, err, codeSandboxNotOffered, exitcode.NotFound, "onecli manager tokens create --vault <id>")
}

func TestManagerSandboxRequiresLogin(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") })
	loadPersonKey = func() string { return "" }
	for _, args := range [][]string{
		{"manager", "sandbox", "create"},
		{"manager", "sandbox", "create", "--dry-run"},
		{"manager", "sandbox", "status"},
		{"manager", "sandbox", "exec", "--", "true"},
		{"manager", "sandbox", "delete"},
		{"manager", "sandbox", "delete", "--dry-run"},
	} {
		_, _, _, err := runOnboarding(t, args...)
		wantErrAction(t, err, exitcode.CodeAuthRequired, exitcode.AuthRequired, "onecli login")
	}
}

func TestManagerSandboxTimeouts(t *testing.T) {
	if sandboxCreateTimeout != 120*time.Second {
		t.Fatalf("create timeout %s", sandboxCreateTimeout)
	}
	if sandboxExecTimeout < 75*time.Second {
		t.Fatalf("exec timeout %s is not comfortably above the server's 60s", sandboxExecTimeout)
	}
}

// Help must never steer the manager's own machine into connecting.
func TestManagerSandboxHelpText(t *testing.T) {
	entries := kongLeafEntries(t)
	for _, name := range []string{"manager sandbox create", "manager sandbox status", "manager sandbox exec", "manager sandbox delete"} {
		found := false
		for k := range entries {
			if strings.HasPrefix(k, name) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing from the command tree", name)
		}
	}
	if !strings.Contains(actionOwnSandbox, "inside that sandbox") || strings.Contains(actionOwnSandbox, "onecli connect") {
		t.Fatalf("action must point at the person's sandbox, not this machine: %s", actionOwnSandbox)
	}
}
