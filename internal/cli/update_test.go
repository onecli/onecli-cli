package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/update"
	"github.com/onecli/onecli-cli/v3/internal/update/updatetest"
)

// releases gives h a onecli 3.5.0 binary whose release server has 3.6.0
// out for two days, and returns the server.
func (h *harness) releases() *updatetest.Server {
	h.t.Helper()
	srv := updatetest.New(h.t)
	srv.Publish(h.t, updatetest.Release{Version: "3.4.0", Published: time.Now().Add(-30 * 24 * time.Hour)})
	srv.Publish(h.t, updatetest.Release{Version: "3.6.0", Published: time.Now().Add(-48 * time.Hour)})
	h.updater = &update.Updater{
		Current: update.Version{Major: 3, Minor: 5}, Target: updatetest.Installed(h.t, "3.5.0"),
		Dir:  filepath.Join(h.t.TempDir(), "update"),
		HTTP: srv.Client(), API: srv.API(), Downloads: srv.Downloads(), Keys: srv.Keys,
		OS: runtime.GOOS, Arch: runtime.GOARCH, UserAgent: "onecli-cli/3.5.0", Now: time.Now,
	}
	return srv
}

// detached records the background checks runs start, instead of starting
// them.
func detached(t *testing.T) *[][]string {
	t.Helper()
	var started [][]string
	saved := startDetached
	startDetached = func(args ...string) error {
		started = append(started, args)
		return nil
	}
	t.Cleanup(func() { startDetached = saved })
	return &started
}

func TestUpdateInstallsTheNewestRelease(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.releases()
	h.ok("update")
	got := h.object()
	if got["status"] != "updated" || got["version"] != "3.6.0" || got["previous"] != "3.5.0" || got["path"] != h.updater.Target {
		t.Fatalf("answer %v", got)
	}
	if v := updatetest.Says(t, h.updater.Target); v != "3.6.0" {
		t.Fatalf("binary says %s", v)
	}
}

func TestUpdateAtATerminal(t *testing.T) {
	agentEnv(t)
	h := newHarness(t).terminal()
	h.releases()
	h.ok("update")
	if got := h.stdout.String(); got != "✓ Updated onecli 3.5.0 → 3.6.0\n" {
		t.Fatalf("stdout %q", got)
	}
}

func TestUpdateWhenCurrent(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.releases()
	h.updater.Current = update.Version{Major: 3, Minor: 6}
	h.ok("update")
	if got := h.object(); got["status"] != "current" || got["version"] != "3.6.0" {
		t.Fatalf("answer %v", got)
	}
	h.updater.Current = update.Version{Major: 3, Minor: 7}
	h.ok("update")
	if got := h.object(); got["status"] != "current" || got["version"] != "3.7.0" {
		t.Fatalf("newer than every release: %v", got)
	}
}

// A release named installs even when it is older: how a person steps back
// from a bad one.
func TestUpdateToANamedOlderRelease(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.releases()
	h.ok("update", "v3.4.0")
	if got := h.object(); got["status"] != "updated" || got["version"] != "3.4.0" {
		t.Fatalf("answer %v", got)
	}
	if v := updatetest.Says(t, h.updater.Target); v != "3.4.0" {
		t.Fatalf("binary says %s", v)
	}
}

func TestUpdateDryRunChangesNothing(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	srv := h.releases()
	h.ok("update", "--dry-run")
	got := h.object()
	payload, _ := got["payload"].(map[string]any)
	if got["dry_run"] != true || payload["version"] != "3.6.0" || payload["previous"] != "3.5.0" {
		t.Fatalf("answer %v", got)
	}
	if v := updatetest.Says(t, h.updater.Target); v != "3.5.0" {
		t.Fatalf("a dry run installed %s", v)
	}
	if slices.ContainsFunc(srv.Requests(), func(p string) bool {
		return strings.HasSuffix(p, ".tar.gz") || strings.HasSuffix(p, ".zip")
	}) {
		t.Fatalf("a dry run downloaded the archive: %v", srv.Requests())
	}
}

func TestUpdateFails(t *testing.T) {
	agentEnv(t)
	for _, tc := range []struct {
		name   string
		args   []string
		setup  func(h *harness, srv *updatetest.Server)
		code   string
		exit   int
		action string
	}{
		{"not a version", []string{"update", "latest"}, nil, exitcode.CodeValidation, exitcode.Error, ""},
		{"not published", []string{"update", "9.9.9"}, nil, exitcode.CodeNotFound, exitcode.NotFound, "github.com/onecli/onecli-cli/releases"},
		{"dry run of a release not published", []string{"update", "9.9.9", "--dry-run"}, nil, exitcode.CodeNotFound, exitcode.NotFound, "github.com/onecli/onecli-cli/releases"},
		{"dry run of an unsigned release", []string{"update", "3.7.0", "--dry-run"}, func(h *harness, srv *updatetest.Server) {
			srv.Publish(h.t, updatetest.Release{Version: "3.7.0", Unsigned: true})
		}, exitcode.CodeError, exitcode.Error, "ONECLI_VERSION=3.7.0 sh"},
		{"unsigned", []string{"update", "3.7.0"}, func(h *harness, srv *updatetest.Server) {
			srv.Publish(h.t, updatetest.Release{Version: "3.7.0", Unsigned: true})
		}, exitcode.CodeError, exitcode.Error, "curl -fsSL https://onecli.sh/cli/install | ONECLI_VERSION=3.7.0 sh"},
		{"tampered", []string{"update", "3.7.0"}, func(h *harness, srv *updatetest.Server) {
			srv.Publish(h.t, updatetest.Release{Version: "3.7.0", Tamper: true})
		}, exitcode.CodeError, exitcode.Error, "nothing was installed"},
		{"rate limited", []string{"update"}, func(_ *harness, srv *updatetest.Server) {
			srv.RateLimit(time.Now().Add(time.Hour))
		}, exitcode.CodeRateLimited, exitcode.Error, "onecli update <version>"},
		{"no network", []string{"update", "3.6.0"}, func(h *harness, _ *updatetest.Server) {
			h.updater.Downloads = "http://127.0.0.1:1" // nothing listens there
		}, exitcode.CodeUnavailable, exitcode.Error, "check the network, then run 'onecli update 3.6.0' again"},
		{"built from source", []string{"update"}, func(h *harness, _ *updatetest.Server) {
			h.updater = nil
		}, exitcode.CodeError, exitcode.Error, "curl -fsSL https://onecli.sh/cli/install | sh"},
		{"folder it cannot write", []string{"update"}, func(h *harness, _ *updatetest.Server) {
			if os.Geteuid() == 0 {
				h.t.Skip("root writes to any folder")
			}
			bin := filepath.Dir(h.updater.Target)
			if err := os.Chmod(bin, 0o555); err != nil {
				h.t.Fatal(err)
			}
			h.t.Cleanup(func() { _ = os.Chmod(bin, 0o755) })
		}, exitcode.CodeForbidden, exitcode.Forbidden, "sudo onecli update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			srv := h.releases()
			if tc.setup != nil {
				tc.setup(h, srv)
			}
			e := h.fails(tc.code, tc.exit, tc.args...)
			if !strings.Contains(e.Action, tc.action) {
				t.Fatalf("action %q, want it to say %q", e.Action, tc.action)
			}
			if h.updater != nil {
				if v := updatetest.Says(t, h.updater.Target); v != "3.5.0" {
					t.Fatalf("a failed update left %s", v)
				}
			}
		})
	}
}

func TestCommandsStartTheBackgroundCheckWhenDue(t *testing.T) {
	agentEnv(t)
	started := detached(t)
	h := newHarness(t)
	h.releases()
	h.ok("version")
	if len(*started) != 1 || len((*started)[0]) != 1 || (*started)[0][0] != updateCheckArg {
		t.Fatalf("started %v, want one %s", *started, updateCheckArg)
	}
	h.ok("version")
	if len(*started) != 1 {
		t.Fatalf("a second run started another check while the first ran: %v", *started)
	}
}

func TestTheBackgroundCheckDoesNotStart(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"updates off", map[string]string{update.ModeVar: "off"}, []string{"version"}},
		{"in CI", map[string]string{"CI": "true"}, []string{"version"}},
		{"onecli update", nil, []string{"update", "--dry-run"}},
		{"shell completion", nil, []string{"completion", "bash"}},
		{"a completion request", nil, []string{"__complete", "vaults", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			started := detached(t)
			h := newHarness(t)
			h.releases()
			h.run(tc.args...)
			if len(*started) != 0 {
				t.Fatalf("started %v", *started)
			}
			if _, err := os.Stat(h.updater.Dir); !os.IsNotExist(err) {
				t.Fatal("wrote update state")
			}
		})
	}
}

func TestUpdatesOffInTheConfig(t *testing.T) {
	agentEnv(t)
	started := detached(t)
	h := newHarness(t)
	h.releases()
	t.Setenv(update.ModeVar, "off") // this run checks for nothing either
	h.ok("config", "set", "update", "off")
	t.Setenv(update.ModeVar, "")
	h.ok("version")
	if len(*started) != 0 {
		t.Fatalf("started %v with updates off in the config", *started)
	}
	t.Setenv(update.ModeVar, "notify")
	h.ok("version")
	if len(*started) != 1 {
		t.Fatalf("ONECLI_UPDATE=notify did not win over the config: %v", *started)
	}
}

func TestConfigRefusesAnUpdateModeThatIsNot(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "config", "set", "update", "sometimes")
	h.ok("config", "get", "update")
	if got := h.object(); got["value"] != "auto" {
		t.Fatalf("default update mode %v", got)
	}
}

// noticeAfterCheck sets up a person in notify mode whose last check saw
// 3.6.0, and returns the harness.
func noticeAfterCheck(t *testing.T) *harness {
	t.Helper()
	agentEnv(t)
	t.Setenv(update.ModeVar, "notify")
	detached(t)
	h := newHarness(t).terminal()
	h.releases()
	if err := h.updater.Check(t.Context(), update.Notify); err != nil {
		t.Fatal(err)
	}
	return h
}

const noticeText = "onecli 3.6.0 is out (you have 3.5.0): run 'onecli update'"

func TestNoticeTellsAPersonOnceADay(t *testing.T) {
	h := noticeAfterCheck(t)
	h.ok("version")
	if !strings.Contains(h.stderr.String(), noticeText) {
		t.Fatalf("stderr %q, want the notice", h.stderr)
	}
	if strings.Contains(h.stdout.String(), "3.6.0") {
		t.Fatalf("the notice went to stdout: %q", h.stdout)
	}
	h.ok("version")
	if strings.Contains(h.stderr.String(), noticeText) {
		t.Fatal("a second notice the same day")
	}
}

func TestNoticeOnlyForAPersonWatching(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		tty  bool
	}{
		{"no terminal", []string{"version"}, nil, false},
		{"JSON asked for", []string{"version", "--json"}, nil, true},
		{"an agent runs it", []string{"version"}, map[string]string{"CLAUDECODE": "1"}, true},
		{"the command failed", []string{"vaults", "get", "nope"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := noticeAfterCheck(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			h.inTTY, h.outTTY, h.errTTY = tc.tty, tc.tty, tc.tty
			h.run(tc.args...)
			if strings.Contains(h.stderr.String(), "is out") {
				t.Fatalf("stderr %q", h.stderr)
			}
		})
	}
}

// In auto mode a person hears of a release only when installing it on its
// own failed.
func TestNoticeInAutoModeAfterAFailedInstall(t *testing.T) {
	agentEnv(t)
	detached(t)
	h := newHarness(t).terminal()
	srv := h.releases()
	if err := h.updater.Check(t.Context(), update.Auto); err != nil {
		t.Fatal(err)
	}
	h.ok("version")
	if strings.Contains(h.stderr.String(), "is out") {
		t.Fatalf("a notice after a good install: %q", h.stderr)
	}

	srv.Publish(t, updatetest.Release{Version: "3.7.0", Published: time.Now().Add(-48 * time.Hour), Tamper: true})
	h.updater.Current = update.Version{Major: 3, Minor: 6}
	if err := h.updater.Check(t.Context(), update.Auto); err != nil {
		t.Fatal(err)
	}
	h.ok("version")
	if !strings.Contains(h.stderr.String(), "onecli 3.7.0 is out") {
		t.Fatalf("stderr %q, want a notice after the install failed", h.stderr)
	}
}
