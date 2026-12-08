package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

func TestAttachClaudeAndDisconnectUndoesIt(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"model":"x","env":{"MINE":"1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ok("attach", "claude")
	if res := h.object(); len(res["attached"].([]any)) != 1 {
		t.Fatalf("result = %v", res)
	}
	skill, err := os.ReadFile(filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md"))
	if err != nil || !strings.HasPrefix(string(skill), "---\nname: onecli\n") || !strings.Contains(string(skill), "# OneCLI for agents") {
		t.Fatalf("skill = %q %v", skill, err)
	}
	var s map[string]any
	data, _ := os.ReadFile(settings)
	_ = json.Unmarshal(data, &s)
	env := s["env"].(map[string]any)
	if s["model"] != "x" || env["MINE"] != "1" || env["HTTPS_PROXY"] != "http://x:"+testToken+"@gw.example.com:10255" {
		t.Fatalf("settings = %v", s)
	}

	// The person changes one value attach wrote: disconnect must keep it.
	env["NO_PROXY"] = "localhost,mine.internal"
	data, _ = json.Marshal(s)
	if err := os.WriteFile(settings, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.ok("disconnect", "--local-only")
	data, _ = os.ReadFile(settings)
	if strings.Contains(string(data), testToken) {
		t.Fatalf("the token stays in settings.json after disconnect: %s", data)
	}
	s = nil
	_ = json.Unmarshal(data, &s)
	if s["model"] != "x" || s["env"].(map[string]any)["MINE"] != "1" || s["env"].(map[string]any)["NO_PROXY"] != "localhost,mine.internal" {
		t.Fatalf("disconnect removed what attach did not write: %v", s)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("skill still there")
	}
}

func TestAttachRefusals(t *testing.T) {
	t.Run("unknown agent", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		newHarness(t).fails(exitcode.CodeValidation, exitcode.Error, "attach", "vim")
	})
	t.Run("none found", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		newHarness(t).fails(exitcode.CodeNotFound, exitcode.NotFound, "attach")
	})
	t.Run("settings not plain JSON is left alone", func(t *testing.T) {
		home, _ := sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		settings := filepath.Join(home, ".claude", "settings.json")
		_ = os.MkdirAll(filepath.Dir(settings), 0o700)
		_ = os.WriteFile(settings, []byte("{ // comment\n}"), 0o600)
		if h.run("attach", "claude") == 0 {
			t.Fatal("attach wrote into a file it cannot read")
		}
		data, _ := os.ReadFile(settings)
		if string(data) != "{ // comment\n}" {
			t.Fatal("the file was changed")
		}
	})
	t.Run("not connected", func(t *testing.T) {
		sessionHome(t)
		newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "attach", "claude")
	})
}

func TestAttachDryRunWritesNothing(t *testing.T) {
	home, _ := sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("attach", "codex", "--dry-run")
	if h.object()["dry_run"] != true {
		t.Fatal("no dry run answer")
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote")
	}
}
