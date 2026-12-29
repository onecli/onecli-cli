package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/skill"
)

// skills gives h the skill syncer of its version and API. It reads from
// the API of the agents' sessions (SessionAPI), not the person's, so the
// fake checks that too.
func (h *harness) skills() *skill.Syncer {
	h.t.Helper()
	s, err := newSkillSyncer("3.4.0-test", h.api.sessionSrv.URL)
	if err != nil {
		h.t.Fatal(err)
	}
	h.syncer = s
	return s
}

func TestSkillSyncStartsAfterACommandAndNeverWaitsForThePage(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--help"}, {"version", "--help"}, {"not-a-command"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			sessionHome(t)
			h := newHarness(t)
			s := h.skills()
			s.Fetch = func(context.Context) (string, error) {
				t.Fatal("a command waited on the network for the skill")
				return "", nil
			}
			h.run(args...)
			if len(h.detached) != 1 || !slices.Equal(h.detached[0], []string{skillSyncArg, s.APIHost}) {
				t.Fatalf("started %v, want one %s for %s", h.detached, skillSyncArg, s.APIHost)
			}
			if !slices.Equal(h.skillAPIs, []string{h.api.sessionSrv.URL}) {
				t.Fatalf("the sync was asked for %v, want the API of the agents' sessions", h.skillAPIs)
			}
			h.run(args...)
			if len(h.detached) != 1 {
				t.Fatalf("a second run started another sync while the first ran: %v", h.detached)
			}
		})
	}
}

func TestSkillSyncDoesNotStart(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
	}{
		{"skills off", map[string]string{skill.ModeVar: "off"}, []string{"version"}},
		{"in CI", map[string]string{"CI": "true"}, []string{"version"}},
		{"a completion request", nil, []string{"__complete", "vaults", ""}},
		{"no-desc completion request", nil, []string{"__completeNoDesc", "vaults", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			h := newHarness(t)
			s := h.skills()
			h.run(tc.args...)
			if len(h.detached) != 0 {
				t.Fatalf("started %v", h.detached)
			}
			if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
				t.Fatal("wrote skill state")
			}
		})
	}
}

func TestSkillSyncStartsAfterConfigSetAndUsesItsSetting(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	h.skills()
	h.ok("config", "set", "skill", "off")
	h.ok("version")
	if len(h.detached) != 0 {
		t.Fatalf("started %v with skills off in the config", h.detached)
	}
	h.ok("config", "set", "skill", "auto")
	if len(h.detached) != 1 {
		t.Fatalf("config set skill auto did not start the sync: %v", h.detached)
	}
	h.syncer.ReleaseSync()
	t.Setenv(skill.ModeVar, "off")
	h.ok("version")
	if len(h.detached) != 1 {
		t.Fatalf("ONECLI_SKILL=off did not win over the config: %v", h.detached)
	}
}

func TestSkillSyncReleasesAClaimWhenStartingFails(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	s := h.skills()
	f := h.factory()
	f.StartDetached = func(...string) error { return errors.New("cannot start") }
	if code := Run(t.Context(), f, []string{"version"}); code != 0 {
		t.Fatalf("a failed sync start failed a command: %d", code)
	}
	if !s.ClaimSync() {
		t.Fatal("a failed sync start kept its claim")
	}
}

func TestTheSkillIsThePageFromTheSessionsAPIWithNoCredential(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	s := h.skills()
	for _, agent := range supportedAgents {
		if err := os.MkdirAll(filepath.Join(home, agent.spec.baseDir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	calls := h.api.callsTo("GET /v2/skill")
	if len(calls) != 1 || calls[0].Door != doorSession || calls[0].Auth != "" {
		t.Fatalf("the skill fetch: %+v", calls)
	}
	for _, agent := range supportedAgents {
		data, err := os.ReadFile(skill.Path(home, agent.spec.syncedSkillsDir()))
		if err != nil || string(data) != skill.Document("# OneCLI for agents\n") {
			t.Fatalf("%s skill: %q, %v", agent.spec.agentName, data, err)
		}
	}
	if dir, err := config.UpdateDir(); err != nil || dir != s.Dir {
		t.Fatalf("skill stamp is not beside the update state: %q, %v", dir, err)
	}
}

// The folder an agent keeps its config in is not always the one it reads
// skills from. These are the two that differ.
func TestTheSkillGoesWhereEachAgentReadsSkills(t *testing.T) {
	for _, tc := range []struct{ agent, installed, skills string }{
		{"Codex", ".codex", ".agents"},
		{"OpenCode", ".opencode", filepath.Join(".config", "opencode")},
		{"OpenCode", filepath.Join(".config", "opencode"), filepath.Join(".config", "opencode")},
	} {
		t.Run(tc.agent+" in "+tc.installed, func(t *testing.T) {
			home, _ := sessionHome(t)
			h := newHarness(t)
			s := h.skills()
			if err := os.MkdirAll(filepath.Join(home, tc.installed), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := s.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(skill.Path(home, tc.skills)); err != nil {
				t.Fatalf("no skill where %s reads skills: %v", tc.agent, err)
			}
			if got := s.Notice(); !slices.Equal(got, []string{tc.agent}) {
				t.Fatalf("wrote for %v, want only %s", got, tc.agent)
			}
		})
	}
}

func skillNoticeAfterSync(t *testing.T) *harness {
	t.Helper()
	home, _ := sessionHome(t)
	h := newHarness(t).terminal()
	s := h.skills()
	for _, dir := range []string{".claude", ".jcode"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSkillNoticeTellsAPersonOnceAndOnlyOnStderr(t *testing.T) {
	h := skillNoticeAfterSync(t)
	h.ok("version")
	if got := h.stderr.String(); !strings.Contains(got, "onecli wrote its skill for Claude Code, jcode") || strings.Count(got, "\n") != 1 {
		t.Fatalf("stderr %q, want one notice line", got)
	}
	if strings.Contains(h.stdout.String(), "skill") {
		t.Fatalf("the notice went to stdout: %q", h.stdout)
	}
	h.ok("version")
	if strings.Contains(h.stderr.String(), "skill") {
		t.Fatal("a second notice with no file written since the first")
	}
}

// notWatched are the runs that tell no notice: no person watches them, the
// skill is off, or the command failed. A notice they do not tell is not
// used up either.
var notWatched = []struct {
	name string
	args []string
	env  map[string]string
	tty  bool
}{
	{"no terminal", []string{"version"}, nil, false},
	{"JSON asked for", []string{"version", "--json"}, nil, true},
	{"an agent runs it", []string{"version"}, map[string]string{"JCODE_SESSION_ID": "session_a_1"}, true},
	{"in CI", []string{"version"}, map[string]string{"CI": "true"}, true},
	{"off", []string{"version"}, map[string]string{skill.ModeVar: "off"}, true},
	{"the command failed", []string{"vaults", "get", "nope"}, nil, true},
}

func TestSkillNoticeOnlyForAPersonWatching(t *testing.T) {
	for _, tc := range notWatched {
		t.Run(tc.name, func(t *testing.T) {
			h := skillNoticeAfterSync(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			h.inTTY, h.outTTY, h.errTTY = tc.tty, tc.tty, tc.tty
			h.run(tc.args...)
			if strings.Contains(h.stderr.String(), "wrote its skill") || len(h.syncer.Notice()) == 0 {
				t.Fatalf("a notice not meant for this run was shown or lost: %q", h.stderr)
			}
		})
	}
}

// skillChangedByHand is skillNoticeAfterSync with its notice told, then
// Claude Code's skill changed by hand, and no sync since. It returns the
// file's path.
func skillChangedByHand(t *testing.T) (*harness, string) {
	t.Helper()
	h := skillNoticeAfterSync(t)
	h.syncer.Noticed()
	path := skill.Path(h.syncer.Home, ".claude")
	write(t, path, "my own skill")
	return h, path
}

// A skill file that is not the one onecli wrote is never brought up to
// date, and nothing in it says so: an agent follows it as it stands. A
// person is told which agents have one and how to hand the file back, at
// the first command after the change.
func TestAPersonIsToldOfASkillOnecliDoesNotUpdate(t *testing.T) {
	h, path := skillChangedByHand(t)
	h.ok("version")
	got := h.stderr.String()
	for _, want := range []string{
		"onecli does not update the OneCLI skill of Claude Code: onecli did not write what is there now",
		"so an agent may follow an old skill",
		"Delete it, and onecli writes the current one within the hour: " + path,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("stderr %q, want %q", got, want)
		}
	}
	// One line. Its first words end the list of agents at Claude Code:
	// jcode, whose file is the CLI's own, is not named.
	if strings.Count(got, "\n") != 1 {
		t.Fatalf("stderr %q, want one line", got)
	}
	if strings.Contains(h.stdout.String(), "skill") {
		t.Fatalf("the notice went to stdout: %q", h.stdout)
	}
	h.ok("version")
	if strings.Contains(h.stderr.String(), "skill") {
		t.Fatalf("told again at once, with nothing new: %q", h.stderr)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "my own skill" {
		t.Fatalf("the file that was left changed: %q, %v", data, err)
	}
}

func TestASkillOnecliDoesNotUpdateIsToldOnlyToAPersonWatching(t *testing.T) {
	for _, tc := range notWatched {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := skillChangedByHand(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			h.inTTY, h.outTTY, h.errTTY = tc.tty, tc.tty, tc.tty
			h.run(tc.args...)
			if strings.Contains(h.stderr.String(), "does not update") || len(h.syncer.SkippedNotice(t.Context())) == 0 {
				t.Fatalf("a notice not meant for this run was shown or lost: %q", h.stderr)
			}
		})
	}
}

func TestConfigRefusesASkillModeThatIsNot(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "config", "set", "skill", "notify")
	h.ok("config", "get", "skill")
	if got := h.object(); got["value"] != "auto" {
		t.Fatalf("default skill mode %v", got)
	}
}

// The background sync starts without the keys of the command that started
// it, so a stored sign-in counts for it where it did not for the command.
// It reads the page from the API it was told, not from the stored one,
// with no credential.
func TestBackgroundSkillSyncReadsTheAPIOfItsCommand(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Replace(auth.SignIn{APIKey: testKey}, "http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if got := NewFactory("3.5.0").APIHost(); got != "http://127.0.0.1:1" {
		t.Fatalf("with no key in the environment the API is %q, want the stored sign-in's", got)
	}
	if err := os.MkdirAll(filepath.Join(home, ".jcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	runSkillSync("3.5.0", h.api.srv.URL)
	if calls := h.api.callsTo("GET /v2/skill"); len(calls) != 1 || calls[0].Auth != "" || calls[0].Door != doorPerson {
		t.Fatalf("the background skill fetch: %+v", calls)
	}
	if data, err := os.ReadFile(skill.Path(home, ".jcode")); err != nil || string(data) != skill.Document("# OneCLI for agents\n") {
		t.Fatalf("the background sync wrote %q, %v", data, err)
	}
}

func TestBackgroundSkillSyncHonoursOffAndCI(t *testing.T) {
	for _, env := range []map[string]string{{skill.ModeVar: "off"}, {"CI": "true"}} {
		sessionHome(t)
		h := newHarness(t)
		t.Setenv("ONECLI_API_HOST", h.api.srv.URL)
		s := h.skills()
		if !s.ClaimSync() {
			t.Fatal("could not claim sync before background run")
		}
		for k, v := range env {
			t.Setenv(k, v)
		}
		runSkillSync("3.5.0", h.api.srv.URL)
		if calls := h.api.allCalls(); len(calls) != 0 {
			t.Fatalf("a background sync that is off fetched the skill: %+v", calls)
		}
		if !s.ClaimSync() {
			t.Fatal("a background sync that is off kept the claim")
		}
	}
}

// run has no after-command hook in the real binary: it replaces the
// process with the agent. It syncs the skill itself before that, and
// starts no background sync beside it: the two would read the same page.
func TestARunSyncsTheSkillItselfBeforeItBecomesTheAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs 'onecli run', which does not work on Windows yet")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	h.skills()
	f := h.factory()
	f.Exec = func(_ string, _, _ []string) error {
		syncs := slices.ContainsFunc(h.detached, func(args []string) bool { return args[0] == skillSyncArg })
		if !exists(skill.Path(home, otherAgents.Dir)) || syncs {
			t.Fatalf("at process replacement: skill there %v, started %v", exists(skill.Path(home, otherAgents.Dir)), h.detached)
		}
		return nil
	}
	if code := Run(t.Context(), f, []string{"run", "--", "sh", "-c", "true"}); code != 0 {
		t.Fatalf("run: exit %d, %s", code, h.stderr)
	}
}

// The skill a run put under ~/.onecli for an agent this CLI does not know
// is kept new by the sync too, and written again once it is deleted, as
// the notice of a changed one says. ~/.onecli alone, which every person who
// runs onecli has, gets none.
func TestTheSkillOfOtherAgentsIsKeptOnceARunMadeIt(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Join(home, ".onecli"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := h.skills()
	if slices.Contains(s.Agents, otherAgents) {
		t.Fatalf("the sync keeps a skill for other agents no run asked for: %v", s.Agents)
	}
	if _, err := s.Ensure(t.Context(), otherAgents); err != nil {
		t.Fatal(err)
	}

	path := skill.Path(home, otherAgents.Dir)
	syncs := func(page string) {
		t.Helper()
		s := h.skills()
		s.Fetch = func(context.Context) (string, error) { return page, nil }
		if err := s.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(path); string(data) != skill.Document(page) {
			t.Fatalf("the sync did not write the skill a run made: %q", data)
		}
	}
	syncs("# a newer page\n")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	syncs("# a newer page\n")
}

func TestSkillSyncRefusesAnAPIURLThatCouldCarryACredential(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	for _, host := range []string{
		strings.Replace(h.api.srv.URL, "http://", "http://user:secret@", 1),
		h.api.srv.URL + "?token=secret", h.api.srv.URL + "#secret",
	} {
		if _, err := newSkillSyncer("3.5.0", host); err == nil {
			t.Fatal("a skill sync was made for an API URL that is not plain")
		}
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatal("an unsafe API URL was called")
	}
}

// What the page says, every agent here follows until the next sync: it is
// never read where someone on the way could change it. http to this
// computer (the harness's own API) is read, as a local stack is.
func TestSkillSyncSkipsPlainHTTPToAnotherHost(t *testing.T) {
	sessionHome(t)
	for _, host := range []string{"http://onecli.example.com", "http://10.0.0.5:10254"} {
		if _, err := newSkillSyncer("3.5.0", host); !errors.Is(err, errPlainHTTPSkill) {
			t.Fatalf("a skill sync over plain http to %s: %v", host, err)
		}
	}
	for _, host := range []string{"https://api.onecli.sh", "http://localhost:10254", "http://127.0.0.1:10254"} {
		if _, err := newSkillSyncer("3.5.0", host); err != nil {
			t.Fatalf("no skill sync for %s: %v", host, err)
		}
	}
}
