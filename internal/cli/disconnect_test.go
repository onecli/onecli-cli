package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

const routeEndSelf = "DELETE /v2/agent-sessions/me"

// disconnect ends the session with its own token, with no person's key,
// then removes agent.env and the profile line.
func TestDisconnect(t *testing.T) {
	cases := []struct {
		name      string
		localOnly bool
		del       http.HandlerFunc
		ended     bool
		unknown   bool
		keepsEnv  bool
		wantCall  bool
	}{
		{name: "ends the session", ended: true, wantCall: true},
		{name: "ended already", ended: true, wantCall: true,
			del: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "session_over", "This agent session has ended or run out.")
			}},
		// Only session_over says the session is over. Any other refusal of
		// the token says the server does not know it (another server, a
		// proxy in between): what is here is removed, as the person asked,
		// and the session is not called ended.
		{name: "a token the server does not know", ended: false, unknown: true, wantCall: true,
			del: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			}},
		{name: "a 401 with no OneCLI code", ended: false, unknown: true, wantCall: true,
			del: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(401)
				_, _ = w.Write([]byte("<html>401 Authorization Required</html>"))
			}},
		{name: "a 404", ended: false, unknown: true, wantCall: true,
			del: func(w http.ResponseWriter, _ *http.Request) { notFound(w) }},
		{name: "local only", localOnly: true, ended: false},
		{name: "a failure keeps agent.env", wantCall: true, keepsEnv: true,
			del: func(w http.ResponseWriter, _ *http.Request) { writeV2Error(w, 503, "unavailable", "Try again later.") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, dir := sessionHome(t)
			writeEnvFile(t, dir)
			envPath := filepath.Join(dir, sessionenv.FileName)
			if _, err := sessionenv.EnsureProfileLine(filepath.Join(home, ".profile"), envPath); err != nil {
				t.Fatal(err)
			}
			h := newHarness(t)
			// A person's key, when one is stored, is never used for this.
			h.key = testKey
			if tc.del != nil {
				h.api.on(routeEndSelf, tc.del)
			}
			args := []string{"disconnect"}
			if tc.localOnly {
				args = append(args, "--local-only")
			}
			code := h.run(args...)
			dels := h.api.callsTo(routeEndSelf)
			if tc.wantCall != (len(dels) == 1) {
				t.Fatalf("end calls = %+v", dels)
			}
			if len(dels) == 1 && dels[0].Auth != "Bearer "+testToken {
				t.Fatalf("the end was sent with %q, want the session's own token", dels[0].Auth)
			}
			_, statErr := os.Stat(envPath)
			if tc.keepsEnv {
				if code == 0 || !strings.Contains(h.stderr.String(), exitcode.CodeUnavailable) {
					t.Fatalf("exit %d, stderr %s", code, h.stderr)
				}
				if statErr != nil {
					t.Fatal("agent.env deleted though the session still lives")
				}
				return
			}
			if code != 0 {
				t.Fatalf("exit %d: %s", code, h.stderr)
			}
			if !os.IsNotExist(statErr) {
				t.Fatal("agent.env still there")
			}
			res := h.object()
			if res["session_id"] != "ses_1" || res["ended"] != tc.ended || res["agent_env_deleted"] != true || res["profile_updated"] != true {
				t.Fatalf("result = %v", res)
			}
			reason, _ := res["reason"].(string)
			if tc.unknown != strings.Contains(reason, "does not know this token, so OneCLI cannot tell that the agent session ended") {
				t.Fatalf("reason = %q", reason)
			}
			if tc.unknown && !strings.Contains(res["next"].(string), "onecli sessions end") {
				t.Fatalf("next = %v", res["next"])
			}
			h.mustNotContain(testToken)
		})
	}
}

func TestDisconnectNothing(t *testing.T) {
	sessionHome(t)
	newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "disconnect")
}

// The session of this place is the one agent.env holds. With another
// session's token in the shell (an older one, or one set by hand),
// disconnect still ends the file's session, with the file's token at the
// file's API, since the file is what it deletes. The shell's session is
// ended too, and each is reported by its own id.
func TestDisconnectWithAnotherSessionsTokenInTheShell(t *testing.T) {
	const older = "oc_agent_test_OLDER789"
	cases := []struct {
		name string
		// olderEnd is what the server answers the older token's end.
		olderEnd    http.HandlerFunc
		shellEnded  bool
		shellReason string
	}{
		{name: "the shell's session is live", shellEnded: true,
			olderEnd: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }},
		{name: "the shell's session is over", shellEnded: true, shellReason: "the session had ended already",
			olderEnd: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "session_over", "This agent session has ended or run out.")
			}},
		{name: "the shell's session cannot be ended", shellEnded: false, shellReason: "Try again later.",
			olderEnd: func(w http.ResponseWriter, _ *http.Request) { writeV2Error(w, 503, "unavailable", "Try again later.") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			h := newHarness(t)
			if _, err := sessionenv.Write(dir, sessionenv.Settings{
				SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: h.api.sessionSrv.URL,
				Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
				BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
			}); err != nil {
				t.Fatal(err)
			}
			t.Setenv(sessionenv.TokenVar, older)
			h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+older {
					writeV2Error(w, 401, "unauthenticated", "Not signed in.")
					return
				}
				writeJSON(w, 200, map[string]any{"id": "ses_older", "name": "older", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
					"expiresAt": nil, "gateway": map[string]any{"address": "gw.example.com:10255", "scheme": "http"}})
			})
			h.api.on(routeEndSelf, func(w http.ResponseWriter, r *http.Request) {
				switch r.Header.Get("Authorization") {
				case "Bearer " + testToken:
					w.WriteHeader(204)
				case "Bearer " + older:
					tc.olderEnd(w, r)
				default:
					writeV2Error(w, 401, "unauthenticated", "Not signed in.")
				}
			})
			// The exit code speaks for both: 1 when the shell's session
			// was not ended, with the answer still printed.
			wantExit := 0
			if !tc.shellEnded {
				wantExit = exitcode.Error
			}
			if code := h.run("disconnect"); code != wantExit {
				t.Fatalf("exit %d, want %d: %s", code, wantExit, h.stderr)
			}
			dels := h.api.callsTo(routeEndSelf)
			if len(dels) != 2 || dels[0].Auth != "Bearer "+testToken || dels[1].Auth != "Bearer "+older {
				t.Fatalf("end calls = %+v, want the file's session first, then the shell's", dels)
			}
			res := h.object()
			if res["session_id"] != "ses_1" || res["ended"] != true || res["agent_env_deleted"] != true {
				t.Fatalf("result = %v", res)
			}
			shell, _ := res["shell_session"].(map[string]any)
			if shell["session_id"] != "ses_older" || shell["ended"] != tc.shellEnded {
				t.Fatalf("shell_session = %v", shell)
			}
			if reason, _ := shell["reason"].(string); !strings.Contains(reason, tc.shellReason) || (tc.shellReason == "") != (reason == "") {
				t.Fatalf("shell_session reason = %q", reason)
			}
			if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
				t.Fatal("agent.env still there")
			}
			if !strings.Contains(res["next"].(string), "ONECLI_AGENT_TOKEN is still set") {
				t.Fatalf("next = %v", res["next"])
			}
			h.mustNotContain(testToken, older)
		})
	}
}

// With no token in agent.env, the shell's is all there is: it is the
// session ended, as before.
func TestDisconnectWithOnlyAShellToken(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("disconnect")
	dels := h.api.callsTo(routeEndSelf)
	if len(dels) != 1 || dels[0].Auth != "Bearer "+testToken {
		t.Fatalf("end calls = %+v", dels)
	}
	if res := h.object(); res["ended"] != true || res["shell_session"] != nil {
		t.Fatalf("result = %v", res)
	}
}
