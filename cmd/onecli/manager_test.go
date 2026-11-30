package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/pkg/exitcode"
)

func managerTestServer(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	agentEnv(t)
	orig := loadPersonKey
	loadPersonKey = func() string { return "oc_manager" }
	t.Cleanup(func() { loadPersonKey = orig })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oc_manager" {
			t.Error("missing manager key")
		}
		if r.URL.Path == "/v1/health" {
			writeAgentJSON(w, 200, map[string]any{})
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ONECLI_API_HOST", srv.URL)
}

func TestManagerListsEveryPage(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		path   string
		filter bool
	}{
		{[]string{"manager", "vaults", "list", "--fields", "id"}, "/v2/vaults", false},
		{[]string{"manager", "agents", "list", "--vault", "vlt_1", "--mine", "--fields", "id"}, "/v2/agents", true},
		{[]string{"manager", "tokens", "list", "--vault", "vlt_1", "--fields", "id"}, "/v2/vaults/vlt_1/connect-tokens", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			n := 0
			managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				n++
				if r.Method != "GET" || r.URL.Path != tc.path || r.URL.Query().Get("limit") != "100" {
					t.Errorf("request %s %s", r.Method, r.URL)
				}
				if tc.filter && (r.URL.Query().Get("vault") != "vlt_1" || r.URL.Query().Get("createdBy") != "me") {
					t.Error("filters missing")
				}
				cursor := r.URL.Query().Get("cursor")
				if n == 1 {
					if cursor != "" {
						t.Error("initial cursor")
					}
					writeAgentJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "row_1", "name": "first", "provider": "boat", "createdBy": nil}}, "nextCursor": "next+/="})
					return
				}
				if cursor != "next+/=" {
					t.Errorf("cursor %q", cursor)
				}
				writeAgentJSON(w, 200, map[string]any{"data": []any{map[string]string{"id": "row_2", "name": "second"}}, "nextCursor": nil})
			})
			_, stdout, _, err := runOnboarding(t, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			var rows []map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &rows); err != nil {
				t.Fatal(err)
			}
			if len(rows) != 2 || len(rows[0]) != 1 || rows[1]["id"] != "row_2" || n != 2 {
				t.Fatalf("rows=%v calls=%d", rows, n)
			}
		})
	}
}

func TestManagerTokensCreate(t *testing.T) {
	calls := 0
	token := "oc_connect_test_URLsafe_123"
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v2/vaults/vlt_1/connect-tokens" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["name"] != "helper" || body["provider"] != "boat" || body["expiresInMinutes"] != float64(15) {
			t.Errorf("body %v", body)
		}
		writeAgentJSON(w, 201, map[string]any{"id": "ct_1", "vaultId": "vlt_1", "name": "helper", "provider": "boat", "createdAt": "now", "expiresAt": "later", "connectToken": token})
	})
	_, stdout, stderr, err := runOnboarding(t, "manager", "tokens", "create", "--vault", "vlt_1", "--name", "helper", "--provider", "boat")
	if err != nil {
		t.Fatal(err)
	}
	res := decodeOut(t, stdout)
	if res["connect_token"] != token || res["vault_id"] != "vlt_1" || res["created_at"] != "now" || len(res) != 9 {
		t.Fatalf("create output shape: %v", res)
	}
	if res["connect_command"] != "onecli connect "+token || !strings.HasSuffix(res["install_command"].(string), "/v1/install/connect | sh -s -- "+token) || calls != 1 {
		t.Fatal(res)
	}
	if strings.Contains(stderr.String(), token) {
		t.Fatal("token on stderr")
	}
}

func TestManagerDeletes(t *testing.T) {
	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"manager", "agents", "disconnect", "--id", "agt_1"}, "/v2/agents/agt_1"},
		{[]string{"manager", "tokens", "revoke", "--vault", "vlt_1", "--id", "ct_1"}, "/v2/vaults/vlt_1/connect-tokens/ct_1"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			calls := 0
			managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "DELETE" || r.URL.Path != tc.path {
					t.Errorf("request %s %s", r.Method, r.URL)
				}
				w.WriteHeader(204)
			})
			_, stdout, _, err := runOnboarding(t, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			if decodeOut(t, stdout)["deleted"] != true || calls != 1 {
				t.Fatal("not deleted")
			}
		})
	}
}

func TestManagerDryRunAndBoundaryValidation(t *testing.T) {
	calls := 0
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("unexpected request") })
	for _, args := range [][]string{
		{"manager", "tokens", "create", "--vault", "vlt_1", "--dry-run"},
		{"manager", "tokens", "revoke", "--vault", "vlt_1", "--id", "ct_1", "--dry-run"},
		{"manager", "agents", "disconnect", "--id", "agt_1", "--dry-run"},
		{"connect", "--vault", "vlt_1", "--dry-run"},
	} {
		_, stdout, _, err := runOnboarding(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if decodeOut(t, stdout)["dry_run"] != true {
			t.Fatal("not dry run")
		}
	}
	for _, args := range [][]string{
		{"manager", "tokens", "create", "--vault", "../bad"},
		{"manager", "tokens", "list", "--vault", "a/b"},
		{"manager", "tokens", "revoke", "--vault", "vlt_1", "--id", "a?b"},
		{"manager", "agents", "disconnect", "--id", "a%2fb"},
		{"manager", "agents", "list", "--vault", "bad\x00"},
		{"manager", "tokens", "create", "--vault", "vlt_1", "--provider", "Boat"},
		{"manager", "tokens", "create", "--vault", "vlt_1", "--name", strings.Repeat("a", 65)},
		{"manager", "tokens", "create", "--vault", "vlt_1", "--expires-in", "30s"},
		{"manager", "tokens", "create", "--vault", "vlt_1", "--expires-in", "61m"},
		{"manager", "tokens", "create", "--vault", "vlt_1", "--expires-in", "90s"},
		{"connect", "--vault", "vlt_1", testToken},
		{"connect", testToken, "--provider", "Boat"},
	} {
		_, _, _, err := runOnboarding(t, args...)
		wantAgentErr(t, err, exitcode.CodeValidation, exitcode.Error)
	}
	if calls != 0 {
		t.Fatal("validation made requests")
	}
}

func TestManagerRequiresLoginAndMapsUnauthorized(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeV2Error(w, 401, "unauthenticated", "Sign in again.")
	})
	_, _, _, err := runOnboarding(t, "manager", "vaults", "list")
	wantErrAction(t, err, exitcode.CodeAuthRequired, exitcode.AuthRequired, "onecli login")
	orig := loadPersonKey
	loadPersonKey = func() string { return "" }
	t.Cleanup(func() { loadPersonKey = orig })
	for _, args := range [][]string{{"manager", "vaults", "list"}, {"connect", "--vault", "vlt_1"}} {
		_, _, _, err := runOnboarding(t, args...)
		wantErrAction(t, err, exitcode.CodeAuthRequired, exitcode.AuthRequired, "onecli login")
	}
}

func TestManagerQuiet(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAgentJSON(w, 200, map[string]any{"data": []any{map[string]string{"id": "vlt_1"}, map[string]string{"id": "vlt_2"}}, "nextCursor": nil})
	})
	_, stdout, _, err := runOnboarding(t, "manager", "vaults", "list", "--quiet", "id")
	if err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "vlt_1\nvlt_2\n" {
		t.Fatal(stdout)
	}
}

func TestManagerCLIProcess(t *testing.T) {
	if os.Getenv("ONECLI_TEST_MANAGER_PROCESS") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"onecli"}, os.Args[i+1:]...)
			main()
			os.Exit(0)
		}
	}
	t.Fatal("missing command separator")
}

func TestManagerExitCodes(t *testing.T) {
	for _, tc := range []struct {
		status, exit int
		code         string
	}{
		{401, exitcode.AuthRequired, exitcode.CodeAuthRequired},
		{403, exitcode.Forbidden, exitcode.CodeForbidden},
		{404, exitcode.NotFound, exitcode.CodeNotFound},
		{409, exitcode.Conflict, exitcode.CodeConflict},
		{422, exitcode.Error, exitcode.CodeValidation},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeV2Error(w, tc.status, "refused", "Request refused.")
			})
			cmd := exec.Command(os.Args[0], "-test.run=^TestManagerCLIProcess$", "--", "manager", "vaults", "list")
			cmd.Env = append(os.Environ(), "ONECLI_TEST_MANAGER_PROCESS=1", "ONECLI_API_KEY=oc_manager")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != tc.exit {
				t.Fatalf("err=%v stderr=%s", err, &stderr)
			}
			var res map[string]any
			if err := json.Unmarshal(stderr.Bytes(), &res); err != nil {
				t.Fatalf("stderr is not JSON: %s", &stderr)
			}
			if stdout.Len() != 0 || res["code"] != tc.code {
				t.Fatalf("stdout=%s stderr=%s", &stdout, &stderr)
			}
			if tc.status == 401 && res["action"] != "onecli login" {
				t.Fatal(res)
			}
		})
	}
}

func TestManagerOutputContracts(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wire, want string
	}{
		{"vault", []string{"manager", "vaults", "list"},
			`{"id":"vlt_1","name":"Personal","slug":null,"personal":true,"itemCount":2,"agentCount":3,"createdAt":"created","lastUsedAt":null,"futureField":"drop"}`,
			`{"id":"vlt_1","name":"Personal","slug":null,"personal":true,"item_count":2,"agent_count":3,"created_at":"created","last_used_at":null}`},
		{"agent", []string{"manager", "agents", "list"},
			`{"id":"agt_1","name":"helper","vaultId":"vlt_1","runtime":"linux","provider":"boat","status":"active","createdAt":"created","expiresAt":null,"lastSeenAt":"seen","createdBy":{"via":"key","person":"Person","keyName":"manager","futureField":"drop"},"futureField":"drop"}`,
			`{"id":"agt_1","name":"helper","vault_id":"vlt_1","runtime":"linux","provider":"boat","status":"active","created_at":"created","expires_at":null,"last_seen_at":"seen","created_by":{"via":"key","person":"Person","key_name":"manager"}}`},
		{"unknown creator", []string{"manager", "agents", "list"},
			`{"id":"agt_1","name":"helper","vaultId":"vlt_1","runtime":null,"provider":null,"status":"active","createdAt":"created","expiresAt":null,"lastSeenAt":null,"createdBy":null}`,
			`{"id":"agt_1","name":"helper","vault_id":"vlt_1","runtime":null,"provider":null,"status":"active","created_at":"created","expires_at":null,"last_seen_at":null,"created_by":null}`},
		{"token", []string{"manager", "tokens", "list", "--vault", "vlt_1"},
			`{"id":"ct_1","vaultId":"vlt_1","name":null,"provider":null,"createdAt":"created","expiresAt":"expires","connectToken":"never_list_me","futureField":"drop"}`,
			`{"id":"ct_1","vault_id":"vlt_1","name":null,"provider":null,"created_at":"created","expires_at":"expires"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":[` + tc.wire + `],"nextCursor":null}`))
			})
			_, stdout, _, err := runOnboarding(t, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			var got, want []map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte("["+tc.want+"]"), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s, want %s", stdout, tc.want)
			}
			_, filtered, _, err := runOnboarding(t, append(tc.args, "--fields", "created_at")...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(filtered.String()) != "[\n  {\n    \"created_at\": \"created\"\n  }\n]" {
				t.Fatalf("filtered: %s", filtered)
			}
			_, quiet, _, err := runOnboarding(t, append(tc.args, "--quiet", "created_at")...)
			if err != nil {
				t.Fatal(err)
			}
			if quiet.String() != "created\n" {
				t.Fatalf("quiet: %s", quiet)
			}
		})
	}
}

func TestManagerRejectsUnsafeReturnedToken(t *testing.T) {
	for _, token := range []string{"oc_connect_a-b", "oc_connect_a;id", "oc_connect_a'b"} {
		t.Run(token, func(t *testing.T) {
			managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeAgentJSON(w, 201, map[string]string{"connectToken": token})
			})
			_, stdout, stderr, err := runOnboarding(t, "manager", "tokens", "create", "--vault", "vlt_1")
			if err == nil || stdout.Len() != 0 || strings.Contains(stderr.String(), token) {
				t.Fatalf("unsafe token accepted or printed")
			}
		})
	}
}

func TestManagerRepeatedCursorFails(t *testing.T) {
	managerTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeAgentJSON(w, 200, map[string]any{"data": []any{}, "nextCursor": "same"})
	})
	_, stdout, _, err := runOnboarding(t, "manager", "vaults", "list")
	if err == nil || !strings.Contains(err.Error(), "repeated") || stdout.Len() != 0 {
		t.Fatalf("err=%v stdout=%s", err, stdout)
	}
}
