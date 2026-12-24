package skill

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/filelock"
)

type clock struct{ now time.Time }

func (c *clock) Now() time.Time      { return c.now }
func (c *clock) add(d time.Duration) { c.now = c.now.Add(d) }

func syncing(t *testing.T) (*Syncer, *clock) {
	t.Helper()
	c := &clock{now: time.Now().Truncate(time.Second)}
	s := &Syncer{
		Version: "3.5.0", APIHost: "https://api.example.com", Dir: t.TempDir(), Home: t.TempDir(),
		Agents: []Agent{{Name: "Claude Code", Dir: ".claude"}, {Name: "jcode", Dir: ".jcode"}},
		Fetch:  func(context.Context) (string, error) { return "# OneCLI for agents\n", nil }, Now: c.Now,
	}
	return s, c
}

func agentDir(t *testing.T, s *Syncer, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(s.Home, dir), 0o700); err != nil {
		t.Fatal(err)
	}
}

// filePath is the file called name beside the skill file of the agent
// whose skills folder is in dir, under home.
func filePath(home, dir, name string) string {
	return filepath.Join(filepath.Dir(Path(home, dir)), name)
}

func TestClaimSyncLetsOneRunStartTheSync(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	if !s.ClaimSync() {
		t.Fatal("first run did not claim a due sync")
	}
	if s.ClaimSync() {
		t.Fatal("a second run claimed the same sync")
	}
	s.ReleaseSync()
	if !s.ClaimSync() {
		t.Fatal("a sync given back could not be claimed")
	}
	old := c.now.Add(-claimTTL - time.Second)
	if err := os.Chtimes(filepath.Join(s.Dir, claimFile), old, old); err != nil {
		t.Fatal(err)
	}
	if !s.ClaimSync() {
		t.Fatal("a lapsed claim was not taken over")
	}
}

func TestManyRunsAtOnceSyncOnce(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	agentDir(t, s, ".jcode")
	var reads atomic.Int32
	s.Fetch = func(context.Context) (string, error) {
		reads.Add(1)
		return "the page", nil
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if s.ClaimSync() {
				if err := s.Sync(t.Context()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d page reads, want 1", n)
	}
}

func TestClaimSyncAfterASyncEndedMeanwhile(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	calls := 0
	s.Now = func() time.Time {
		if calls++; calls == 2 { // after the first read: another sync ends
			if err := s.writeStamp(stamp{Version: s.Version, APIHost: s.APIHost, Tried: c.now, Synced: c.now}); err != nil {
				t.Error(err)
			}
		}
		return c.now
	}
	if s.ClaimSync() {
		t.Fatal("claimed a sync another run just made")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, claimFile)); !os.IsNotExist(err) {
		t.Fatal("the claim was not given back")
	}
}

func TestSyncIsDueOnceAnHourAndWhenVersionOrAPIChanges(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.ClaimSync() {
		t.Fatal("claimed a sync just made")
	}
	c.add(syncInterval - time.Second)
	if s.ClaimSync() {
		t.Fatal("claimed a sync before an hour went by")
	}
	c.add(time.Second)
	if !s.ClaimSync() {
		t.Fatal("did not claim a sync an hour later")
	}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Version = "3.6.0"
	if !s.ClaimSync() {
		t.Fatal("a changed version did not make a sync due")
	}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.APIHost = "https://selfhost.example.com"
	if !s.ClaimSync() {
		t.Fatal("a changed API did not make a sync due")
	}
}

func TestFailedSyncIsTriedInAnHour(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := s.readStamp()
	c.add(syncInterval)
	s.Fetch = func(context.Context) (string, error) { return "", errors.New("no network") }
	if err := s.Sync(t.Context()); err == nil {
		t.Fatal("a failed fetch succeeded")
	}
	st := s.readStamp()
	if !st.Tried.Equal(c.now) || !st.Synced.Equal(before.Synced) {
		t.Fatalf("stamp after a failed fetch: %+v", st)
	}
	if s.ClaimSync() {
		t.Fatal("claimed a sync just failed")
	}
	c.add(retryInterval - time.Second)
	if s.ClaimSync() {
		t.Fatal("claimed a failed sync before an hour went by")
	}
	c.add(time.Second)
	if !s.ClaimSync() {
		t.Fatal("did not claim a failed sync an hour later")
	}
}

func TestSyncAfterTheClockWentBack(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.add(-time.Hour)
	if !s.ClaimSync() {
		t.Fatal("a last try in the future held off syncs")
	}
}

func TestSyncWritesOnlyTheSkillOfAgentsFound(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	path := Path(s.Home, ".jcode")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != Document("# OneCLI for agents\n") {
		t.Fatalf("skill = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("made the config folder of an agent not found")
	}
	st := s.readStamp()
	if st.Version != s.Version || st.APIHost != s.APIHost || !st.Tried.Equal(c.now) || !st.Synced.Equal(c.now) {
		t.Fatalf("stamp: %+v", st)
	}
	if got := s.Notice(); !reflect.DeepEqual(got, []string{"jcode"}) {
		t.Fatalf("notice %v, want jcode", got)
	}
	s.Noticed()
	if got := s.Notice(); len(got) != 0 {
		t.Fatalf("a second notice: %v", got)
	}
	// A page read again with the same text changes nothing, file time
	// included, and has nothing to tell a person.
	old := c.now.Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Fatalf("a file with the same text was written again: %v, %v", fi, err)
	}
	if got := s.Notice(); len(got) != 0 {
		t.Fatalf("a notice when nothing was written: %v", got)
	}
	// A new page updates the file this CLI wrote.
	s.Fetch = func(context.Context) (string, error) { return "the new page", nil }
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != Document("the new page") {
		t.Fatalf("the updated skill: %q, %v", data, err)
	}
	if got := s.Notice(); !reflect.DeepEqual(got, []string{"jcode"}) {
		t.Fatalf("notice of a file written again: %v", got)
	}
}

// Codex keeps its config in ~/.codex and reads skills from ~/.agents, so
// either folder shows it is here, and the skill goes where it is read.
func TestSyncFindsAnAgentByItsOwnConfigFolder(t *testing.T) {
	t.Parallel()
	for _, found := range []string{".codex", ".agents"} {
		s, _ := syncing(t)
		s.Agents = []Agent{{Name: "Codex", Dir: ".agents", Found: ".codex"}, {Name: "jcode", Dir: ".jcode"}}
		agentDir(t, s, found)
		if err := s.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(Path(s.Home, ".agents"))
		if err != nil || string(data) != Document("# OneCLI for agents\n") {
			t.Fatalf("with %s: skill = %q, %v", found, data, err)
		}
		if _, err := os.Stat(filepath.Join(s.Home, ".codex", "skills")); !os.IsNotExist(err) {
			t.Fatalf("with %s: wrote into the config folder Codex does not read skills from", found)
		}
		if _, err := os.Stat(filepath.Join(s.Home, ".jcode")); !os.IsNotExist(err) {
			t.Fatalf("with %s: made the folder of an agent not found", found)
		}
		if got := s.Notice(); !reflect.DeepEqual(got, []string{"Codex"}) {
			t.Fatalf("with %s: notice %v, want Codex", found, got)
		}
	}
}

func TestNoticeKeepsEveryAgentWrittenSinceLastNotice(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The first sync wrote jcode. Another sync later finds Claude too:
	// it wrote only Claude, but the notice must name both.
	c.add(syncInterval)
	agentDir(t, s, ".claude")
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.Notice(); !reflect.DeepEqual(got, []string{"Claude Code", "jcode"}) {
		t.Fatalf("notice %v, want both agents", got)
	}
	s.Noticed()
	if got := s.Notice(); len(got) != 0 {
		t.Fatalf("a second notice: %v", got)
	}
}

func TestSomeoneElsesSkillStays(t *testing.T) {
	t.Parallel()
	// The skill this repo holds for agents that use the CLI: a person may
	// install it by hand, and it starts as the CLI's own file does.
	repoSkill, err := os.ReadFile(filepath.Join("..", "..", "skills", "onecli", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(repoSkill), "---\nname: onecli\n") || !strings.HasPrefix(Document(""), "---\nname: onecli\n") {
		t.Fatal("the repo's skill and the CLI's no longer start alike: this test proves nothing")
	}
	for _, doc := range []string{"# my skill", "---\nname: other\n---\nmy skill", "", "---\nname: onecli-gateway\n",
		string(repoSkill), Document("an older page, put here by hand")} {
		t.Run(doc, func(t *testing.T) {
			t.Parallel()
			s, c := syncing(t)
			path := Path(s.Home, ".jcode")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			// It stays through a first sync, and through one with a new page.
			for _, page := range []string{"# OneCLI for agents\n", "the new page"} {
				s.Fetch = func(context.Context) (string, error) { return page, nil }
				if err := s.Sync(t.Context()); err != nil {
					t.Fatal(err)
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != doc {
					t.Fatalf("someone else's skill changed: %q, %v", data, err)
				}
				if got := s.Notice(); len(got) != 0 {
					t.Fatalf("a notice of a file not written: %v", got)
				}
				c.add(syncInterval)
			}
		})
	}
}

// The CLI's own file is the one that still has the bytes it wrote. One a
// person changed since is theirs, and so is every file once the stamp that
// records the CLI's writes is gone: it then cannot tell, and never
// overwrites.
func TestASkillTheCLIWroteIsItsOwnOnlyWhileUnchanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, s *Syncer, path string) string
	}{
		{"a person edited it", func(t *testing.T, _ *Syncer, path string) string {
			edited := Document("# OneCLI for agents\n") + "\nMy own note.\n"
			if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
				t.Fatal(err)
			}
			return edited
		}},
		{"the stamp is gone", func(t *testing.T, s *Syncer, _ string) string {
			if err := os.Remove(filepath.Join(s.Dir, stampFile)); err != nil {
				t.Fatal(err)
			}
			return Document("# OneCLI for agents\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, c := syncing(t)
			agentDir(t, s, ".jcode")
			if err := s.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			path := Path(s.Home, ".jcode")
			want := tc.change(t, s, path)
			s.Fetch = func(context.Context) (string, error) { return "the new page", nil }
			c.add(syncInterval)
			if err := s.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != want {
				t.Fatalf("a file that is no longer the CLI's own was overwritten: %q, %v", data, err)
			}
		})
	}
}

// A person who deletes the file gets the CLI's again.
func TestADeletedSkillIsWrittenAgain(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	path := Path(s.Home, ".jcode")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != Document("# OneCLI for agents\n") {
		t.Fatalf("the deleted skill: %q, %v", data, err)
	}
}

// The page changes with the API, which is deployed without a release of
// this CLI, and an agent follows the copy it finds here. Read once a day,
// that copy could be a day behind what the gateway answers.
func TestTheSkillIsReadAgainAnHourLater(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.add(time.Hour)
	if !s.ClaimSync() {
		t.Fatal("an hour after a sync the page is not read again: an agent's copy lags the gateway by more")
	}
}

// leaving is a sync whose agents Claude Code and jcode are both here,
// and the step that reads the page again an hour later.
func leaving(t *testing.T) (*Syncer, *clock, func()) {
	t.Helper()
	s, c := syncing(t)
	agentDir(t, s, ".claude")
	agentDir(t, s, ".jcode")
	return s, c, func() {
		t.Helper()
		c.add(syncInterval)
		if err := s.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// A skill file that is someone else's is never brought up to date, and
// nothing in it says so: the agent follows it as it stands. A person is
// told which agents have one, once, and again when the page changed and
// the file lacks that too, but never twice in a day.
func TestAPersonIsToldOfASkillTheSyncLeaves(t *testing.T) {
	t.Parallel()
	s, c, again := leaving(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told of files the CLI wrote: %v", got)
	}
	// A person, or an agent, changes one. The next sync leaves it.
	path := Path(s.Home, ".claude")
	edited := Document("# OneCLI for agents\n") + "\nMy own note.\n"
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	again()
	claude := []Agent{{Name: "Claude Code", Dir: ".claude"}}
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, claude) {
		t.Fatalf("told of %v, want Claude Code", got)
	}
	// Asking is not telling: it stays to be told until it was shown.
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, claude) {
		t.Fatalf("a notice nobody was shown is gone: %v", got)
	}
	s.SkippedNoticed()

	// The same page read again, for days: there is nothing new to tell.
	for range 50 {
		again()
		if got := s.SkippedNotice(); len(got) != 0 {
			t.Fatalf("told again with no new page: %v", got)
		}
	}

	// A new page, which the file lacks too: told again, though not within
	// a day of the last time.
	s.SkippedNoticed()
	s.Fetch = func(context.Context) (string, error) { return "the new page", nil }
	again()
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told twice in a day: %v", got)
	}
	c.add(skippedNoticeInterval)
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, claude) {
		t.Fatalf("not told of a new page the file lacks: %v", got)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != edited {
		t.Fatalf("the file that was left changed: %q, %v", data, err)
	}

	// Deleting the file hands it back. It is no longer told of, also
	// before the sync that writes it again.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told of a file that was deleted: %v", got)
	}
	again()
	if data, err := os.ReadFile(path); err != nil || string(data) != Document("the new page") {
		t.Fatalf("the file handed back: %q, %v", data, err)
	}
	c.add(skippedNoticeInterval)
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told of a file the CLI writes again: %v", got)
	}
}

// What was never the CLI's is left the same way: a OneCLI skill put there
// by hand, and every file once the stamp that records the CLI's writes is
// gone. Without a notice the second leaves every agent on this computer
// with the skill of that day, for good.
func TestAPersonIsToldOfEverySkillThatIsNotTheCLIs(t *testing.T) {
	t.Parallel()
	both := []Agent{{Name: "Claude Code", Dir: ".claude"}, {Name: "jcode", Dir: ".jcode"}}
	t.Run("put there by hand", func(t *testing.T) {
		t.Parallel()
		s, _, again := leaving(t)
		path := Path(s.Home, ".jcode")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(Document("an older page, put here by hand")), 0o600); err != nil {
			t.Fatal(err)
		}
		again()
		if got := s.SkippedNotice(); !reflect.DeepEqual(got, both[1:]) {
			t.Fatalf("told of %v, want jcode", got)
		}
	})
	t.Run("the stamp is gone", func(t *testing.T) {
		t.Parallel()
		s, _, again := leaving(t)
		again()
		if err := os.Remove(filepath.Join(s.Dir, stampFile)); err != nil {
			t.Fatal(err)
		}
		again()
		if got := s.SkippedNotice(); !reflect.DeepEqual(got, both) {
			t.Fatalf("told of %v, want both agents, in the order of Agents", got)
		}
	})
}

// A last notice dated after now means the clock went back: it reads as
// never told, so it cannot hold the notice off until that day comes.
func TestASkippedNoticeFromTheFutureDoesNotHoldItOff(t *testing.T) {
	t.Parallel()
	s, c, again := leaving(t)
	again()
	if err := os.WriteFile(Path(s.Home, ".claude"), []byte("my own skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	again()
	c.add(30 * 24 * time.Hour)
	s.SkippedNoticed()
	c.add(-30 * 24 * time.Hour)
	if got := s.SkippedNotice(); len(got) != 1 {
		t.Fatalf("a notice dated a month ahead held it off: %v", got)
	}
}

// A failed read keeps what the last sync found: the file it left is still
// to be told, and once told, a read that fails is nothing new to tell.
func TestAFailedSyncKeepsWhatWasLeft(t *testing.T) {
	t.Parallel()
	s, c, again := leaving(t)
	again()
	if err := os.WriteFile(Path(s.Home, ".claude"), []byte("my own skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	again()
	s.Fetch = func(context.Context) (string, error) { return "", errors.New("no network") }
	fails := func() {
		t.Helper()
		c.add(retryInterval)
		if err := s.Sync(t.Context()); err == nil {
			t.Fatal("a failed fetch succeeded")
		}
	}
	fails()
	if got := s.SkippedNotice(); len(got) != 1 {
		t.Fatalf("the notice was lost: %v", got)
	}
	s.SkippedNoticed()
	c.add(skippedNoticeInterval)
	fails()
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("a read that failed was told as something new: %v", got)
	}
}

// A run with no sync due syncs nothing, and still looks whose file the
// skill of the agent it starts is. One changed since the last sync is
// never brought up to date again, and the agent is about to start on it:
// a person is told at that run, not after the next sync.
func TestARunFindsASkillChangedSinceTheLastSync(t *testing.T) {
	t.Parallel()
	s, c, again := leaving(t)
	reads := 0
	s.Fetch = func(context.Context) (string, error) { reads++; return "# OneCLI for agents\n", nil }
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	claude := Agent{Name: "Claude Code", Dir: ".claude"}
	path := Path(s.Home, ".claude")
	start := func() {
		t.Helper()
		c.add(time.Minute)
		if got, err := s.Ensure(t.Context(), claude); err != nil || got != path || reads != 1 {
			t.Fatalf("path %q, %v, %d reads: a run with no sync due reads nothing", got, err, reads)
		}
	}
	start()
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told of a file the CLI wrote: %v", got)
	}
	if err := os.WriteFile(path, []byte("my own skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	start()
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, []Agent{claude}) {
		t.Fatalf("told of %v, want Claude Code, whose skill is not kept up to date from now on", got)
	}
	s.SkippedNoticed()

	// The next run, and the sync that finds the same file, have nothing
	// new to tell.
	start()
	again()
	c.add(skippedNoticeInterval)
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told twice of one change: %v", got)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "my own skill" {
		t.Fatalf("the file that was left changed: %q, %v", data, err)
	}
}

// What a run finds joins what the last sync left, in the order of Agents,
// as a sync records them: the sync after it finds the same agents, and so
// nothing new to tell.
func TestWhatARunFindsJoinsWhatTheLastSyncLeft(t *testing.T) {
	t.Parallel()
	s, c, again := leaving(t)
	again()
	claude, jcode := Agent{Name: "Claude Code", Dir: ".claude"}, Agent{Name: "jcode", Dir: ".jcode"}
	if err := os.WriteFile(Path(s.Home, ".jcode"), []byte("my own skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	again()
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, []Agent{jcode}) {
		t.Fatalf("told of %v, want jcode", got)
	}
	s.SkippedNoticed()

	// A day later the first agent's skill is changed too, and a run starts
	// that agent before the next sync.
	c.add(skippedNoticeInterval)
	again()
	if err := os.WriteFile(Path(s.Home, ".claude"), []byte("mine too"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute)
	if _, err := s.Ensure(t.Context(), claude); err != nil {
		t.Fatal(err)
	}
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, []Agent{claude, jcode}) {
		t.Fatalf("told of %v, want both agents", got)
	}
	s.SkippedNoticed()
	again()
	c.add(skippedNoticeInterval)
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("the sync after the run told of the same files again: %v", got)
	}
}

// With no sync yet that looked at the files (its read failed), the stamp
// knows no file as the CLI's own. A run records nothing then: the sync
// that reads the page records every file it leaves, and a person is told
// of them once.
func TestARunLeavesFilesNoSyncLookedAtToTheSync(t *testing.T) {
	t.Parallel()
	s, c, again := leaving(t)
	claude := Agent{Name: "Claude Code", Dir: ".claude"}
	path := Path(s.Home, ".claude")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("my own skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	page := s.Fetch
	s.Fetch = func(context.Context) (string, error) { return "", errors.New("no network") }
	if err := s.Sync(t.Context()); err == nil {
		t.Fatal("a failed fetch succeeded")
	}
	c.add(time.Minute)
	if got, err := s.Ensure(t.Context(), claude); err != nil || got != path {
		t.Fatalf("path %q, %v", got, err)
	}
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told of %v before any sync looked at the files", got)
	}
	s.Fetch = page
	again()
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, []Agent{claude}) {
		t.Fatalf("told of %v, want Claude Code", got)
	}
	s.SkippedNoticed()
	again()
	c.add(skippedNoticeInterval)
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told twice of one file: %v", got)
	}
}

// A run whose own sync fails did not get to the files either. It still
// finds a skill changed since the last sync that did, and its next run,
// with no sync due, has nothing more to tell.
func TestARunWhoseSyncFailsStillFindsAChangedSkill(t *testing.T) {
	t.Parallel()
	s, c, _ := leaving(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	claude := Agent{Name: "Claude Code", Dir: ".claude"}
	path := Path(s.Home, ".claude")
	if err := os.WriteFile(path, []byte("my own skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Fetch = func(context.Context) (string, error) { return "", errors.New("no network") }
	c.add(syncInterval)
	if got, err := s.Ensure(t.Context(), claude); err == nil || got != path {
		t.Fatalf("path %q, %v: want the skill that is there, and the error of the sync", got, err)
	}
	if got := s.SkippedNotice(); !reflect.DeepEqual(got, []Agent{claude}) {
		t.Fatalf("told of %v, want Claude Code", got)
	}
	s.SkippedNoticed()
	c.add(time.Minute)
	if _, err := s.Ensure(t.Context(), claude); err != nil {
		t.Fatal(err)
	}
	c.add(skippedNoticeInterval)
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told twice of one change: %v", got)
	}
}

// A sync writes a file before the stamp that makes the file its own, both
// under the lock on the skill files. A run that looks meanwhile sees a
// file the stamp does not know. It is not someone else's: the run looks
// again under the lock, and records nothing when its time runs out first.
func TestARunDoesNotTakeAFileASyncIsWritingForSomeoneElses(t *testing.T) {
	t.Parallel()
	s, c, _ := leaving(t)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.add(time.Minute)
	claude := Agent{Name: "Claude Code", Dir: ".claude"}
	path := Path(s.Home, ".claude")

	// Another sync holds the lock: it wrote the new page, and not yet its
	// stamp.
	unlock, err := filelock.Acquire(filepath.Join(s.Dir, filesLock))
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(unlock)
	defer release()
	doc := []byte(Document("the new page"))
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if got, err := s.Ensure(ctx, claude); err != nil || got != path {
		t.Fatalf("path %q, %v: the run still starts its agent", got, err)
	}
	st := s.readStamp()
	if len(st.Skipped) != 0 {
		t.Fatalf("a file a sync is writing was recorded as someone else's: %v", st.Skipped)
	}

	// That sync writes its stamp and ends. The next run finds the CLI's
	// own file.
	st.Files[ownKey(claude, filepath.Base(skillFile))] = hashOf(doc)
	if err := s.writeStamp(st); err != nil {
		t.Fatal(err)
	}
	release()
	if _, err := s.Ensure(t.Context(), claude); err != nil {
		t.Fatal(err)
	}
	if got := s.SkippedNotice(); len(got) != 0 {
		t.Fatalf("told of the CLI's own file: %v", got)
	}
}

func TestSyncRefusesAPageThatIsNotPlainText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, page string }{
		{"empty", ""}, {"only whitespace", " \t\n"},
		{"not UTF-8", "\xff"}, {"too large", strings.Repeat("x", maxPageBytes+1)},
		{"NUL", "one\x00two"}, {"escape", "one\x1b[0m"}, {"carriage return", "one\rtwo"},
		{"DEL", "one\x7ftwo"}, {"C1 control", "one\u0085two"},
		{"zero-width space", "one\u200btwo"}, {"direction override", "one\u202etwo"},
		{"tag character", "one\U000E0041two"}, {"byte order mark", "\ufeffone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, c := syncing(t)
			agentDir(t, s, ".jcode")
			s.Fetch = func(context.Context) (string, error) { return tc.page, nil }
			if err := s.Sync(t.Context()); err == nil {
				t.Fatal("a page that is not plain text was accepted")
			}
			if _, err := os.Stat(Path(s.Home, ".jcode")); !os.IsNotExist(err) {
				t.Fatal("a refused page was written")
			}
			st := s.readStamp()
			if !st.Tried.Equal(c.now) || !st.Synced.IsZero() {
				t.Fatalf("stamp after a refused page: %+v", st)
			}
			if s.ClaimSync() {
				t.Fatal("a refused page was tried again at once")
			}
		})
	}
}

func TestSkillAllowsNewlineTabAndUTF8(t *testing.T) {
	t.Parallel()
	for _, page := range []string{"# APIs\n\tCall an API.\n", "A person's café: 日本語", strings.Repeat("x", maxPageBytes)} {
		if err := checkText("the page", page); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAWriteThatFailsDoesNotLoseOtherAgents(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".claude")
	agentDir(t, s, ".jcode")
	// A folder where the skill file would be cannot be written over.
	if err := os.MkdirAll(Path(s.Home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(t.Context()); err == nil {
		t.Fatal("a failed write succeeded")
	}
	st := s.readStamp()
	if !st.Tried.Equal(c.now) || !st.Synced.IsZero() {
		t.Fatalf("stamp after a failed write: %+v", st)
	}
	if got := s.Notice(); !reflect.DeepEqual(got, []string{"jcode"}) {
		t.Fatalf("notice after one failed write: %v", got)
	}
}

func TestStampKeepsNoSecretFromAnAPIURL(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	s.APIHost = "https://user:secret@api.example.com/?token=secret#secret"
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, stampFile))
	if err != nil || strings.Contains(string(data), "secret") || s.readStamp().APIHost != "https://api.example.com" {
		t.Fatalf("stamp keeps something from the URL it must not: %q, %v", data, err)
	}
}

func TestNoAPIClaimsNothing(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	for _, host := range []string{"", ":bad", "relative"} {
		s.APIHost = host
		if s.ClaimSync() {
			t.Fatalf("a sync was claimed with no API (%q)", host)
		}
	}
}

func TestParseMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []Mode{Auto, Off} {
		if got, err := ParseMode(string(mode)); err != nil || got != mode {
			t.Fatalf("ParseMode(%q) = %q, %v", mode, got, err)
		}
	}
	for _, mode := range []string{"", "notify", "sometimes"} {
		if _, err := ParseMode(mode); !errors.Is(err, ErrBadMode) {
			t.Fatalf("ParseMode(%q) = %v, want ErrBadMode", mode, err)
		}
	}
}

// serving makes s read each of files from an API that has them, and none
// that it lacks.
func serving(s *Syncer, files map[string]string) {
	s.FetchFile = func(_ context.Context, name string) (string, error) {
		text, ok := files[name]
		if !ok {
			return "", ErrNoFile
		}
		return text, nil
	}
}

func allFiles(text string) map[string]string {
	files := map[string]string{}
	for _, name := range Files {
		files[name] = text + " " + name + "\n"
	}
	return files
}

func TestSyncWritesTheFilesBesideThePage(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	serving(s, allFiles("v1"))
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range Files {
		data, err := os.ReadFile(filePath(s.Home, ".jcode", name))
		if err != nil || string(data) != "v1 "+name+"\n" {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(Path(s.Home, ".jcode")))
	if err != nil || len(entries) != len(Files)+1 {
		t.Fatalf("the skill folder holds %v, %v: want the page and its %d files", entries, err, len(Files))
	}
	if _, err := os.Stat(filepath.Join(s.Home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("made the config folder of an agent not found")
	}
	// Every file written is kept in the stamp as this CLI's own.
	own := s.readStamp().Files
	if len(own) != len(Files)+1 {
		t.Fatalf("the stamp keeps %d files, want the page and its %d: %v", len(own), len(Files), own)
	}
	first := own[".jcode/skills/onecli/errors.md"]
	if first != hashOf([]byte("v1 errors.md\n")) {
		t.Fatalf("the stamp's hash of errors.md: %q", first)
	}
	s.Noticed()

	// One file changes: it alone is written again, and a person is told.
	files := allFiles("v1")
	files["errors.md"] = "v2 errors.md\n"
	serving(s, files)
	old := c.now.Add(-time.Hour)
	for _, name := range append([]string{"SKILL.md"}, Files...) {
		if err := os.Chtimes(filePath(s.Home, ".jcode", name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{"SKILL.md"}, Files...) {
		fi, err := os.Stat(filePath(s.Home, ".jcode", name))
		if err != nil {
			t.Fatal(err)
		}
		if written := !fi.ModTime().Equal(old); written != (name == "errors.md") {
			t.Fatalf("%s written again: %v", name, written)
		}
	}
	if got := s.readStamp().Files[".jcode/skills/onecli/errors.md"]; got != hashOf([]byte("v2 errors.md\n")) {
		t.Fatalf("the stamp's hash did not change with the file: %q", got)
	}
	if got := s.Notice(); !reflect.DeepEqual(got, []string{"jcode"}) {
		t.Fatalf("notice %v, want jcode", got)
	}
}

// An API older than the files answers each with ErrNoFile: the skill is
// the page alone, as before, and a file kept from a newer API goes.
func TestAnAPIWithNoFilesLeavesThePageAlone(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	serving(s, allFiles("v1"))
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	serving(s, map[string]string{"run.md": "only this\n"})
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(Path(s.Home, ".jcode")))
	if err != nil || len(entries) != 2 {
		t.Fatalf("the skill folder holds %v, %v: want SKILL.md and run.md", entries, err)
	}
	serving(s, nil)
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(filepath.Dir(Path(s.Home, ".jcode")))
	if err != nil || len(entries) != 1 || entries[0].Name() != "SKILL.md" {
		t.Fatalf("the skill folder holds %v, %v: want SKILL.md alone", entries, err)
	}
	st := s.readStamp()
	if len(st.Files) != 1 || st.Files[".jcode/skills/onecli/SKILL.md"] == "" || !st.Synced.Equal(c.now) {
		t.Fatalf("stamp of a page with no files: %+v", st)
	}
}

// A file beside this CLI's own page that someone changed is theirs from
// then on: it is not written again, and not removed when the API drops it.
// The files still this CLI's own follow the API.
func TestAFileChangedByHandStaysAsItIs(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	serving(s, allFiles("v1"))
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	mine := filePath(s.Home, ".jcode", "run.md")
	if err := os.WriteFile(mine, []byte("my own notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	serving(s, allFiles("v2"))
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(mine); err != nil || string(data) != "my own notes" {
		t.Fatalf("a file changed by hand was written over: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filePath(s.Home, ".jcode", "errors.md")); err != nil || string(data) != "v2 errors.md\n" {
		t.Fatalf("a file still this CLI's own was not written again: %q, %v", data, err)
	}

	serving(s, nil)
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(mine))
	if err != nil || len(entries) != 2 {
		t.Fatalf("the skill folder holds %v, %v: want SKILL.md and the file changed by hand", entries, err)
	}
	if data, err := os.ReadFile(mine); err != nil || string(data) != "my own notes" {
		t.Fatalf("a file changed by hand was removed: %q, %v", data, err)
	}
}

// A skill file with exactly the page's text that this CLI never wrote is
// still someone else's, and gets no files beside it.
func TestASkillInstalledByHandGetsNoFiles(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	path := Path(s.Home, ".jcode")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(Document("# OneCLI for agents\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	serving(s, allFiles("v1"))
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("their folder holds %v, %v", entries, err)
	}
	if own := s.readStamp().Files; len(own) != 0 {
		t.Fatalf("the stamp claims files it did not write: %v", own)
	}
}

// A file that cannot be read, or that is not plain text, fails the whole
// sync: nothing of the skill is written, and it is tried again in an hour.
// The files are read at once, and the first that fails stops the others.
func TestAFileThatFailsWritesNothing(t *testing.T) {
	t.Parallel()
	for name, fetch := range map[string]func(context.Context, string) (string, error){
		"unreachable": func(_ context.Context, name string) (string, error) {
			if name == "writes.md" {
				return "", errors.New("no route")
			}
			return "fine\n", nil
		},
		"not text": func(_ context.Context, name string) (string, error) {
			if name == "writes.md" {
				return "hidden\x1b[8m text", nil
			}
			return "fine\n", nil
		},
		// The others would wait for the whole sync's time.
		"while the others are slow": func(ctx context.Context, name string) (string, error) {
			if name == "writes.md" {
				return "", errors.New("no route")
			}
			<-ctx.Done()
			return "", ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := syncing(t)
			agentDir(t, s, ".jcode")
			s.FetchFile = fetch
			start := time.Now()
			if err := s.Sync(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "writes.md") {
				t.Fatalf("sync: %v, want a failure that names writes.md", err)
			}
			if took := time.Since(start); took > syncTimeout/2 {
				t.Fatalf("the failed read did not stop the others: the sync took %v", took)
			}
			if _, err := os.Stat(filepath.Join(s.Home, ".jcode", "skills")); !os.IsNotExist(err) {
				t.Fatal("part of the skill was written")
			}
			st := s.readStamp()
			if !st.Tried.Equal(c.now) || !st.Synced.IsZero() {
				t.Fatalf("stamp: %+v", st)
			}
			c.add(retryInterval)
			if !s.ClaimSync() {
				t.Fatal("a failed sync was not due again after an hour")
			}
			s.ReleaseSync()
		})
	}
}

// A skill file someone else put there keeps its whole folder: no file is
// written beside it, and none of theirs is removed.
func TestSomeoneElsesSkillFolderGetsNoFiles(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	path := Path(s.Home, ".jcode")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"SKILL.md": "# my skill", "run.md": "my own notes"} {
		if err := os.WriteFile(filePath(s.Home, ".jcode", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	serving(s, allFiles("v1"))
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 2 {
		t.Fatalf("their folder holds %v, %v", entries, err)
	}
	if data, err := os.ReadFile(filePath(s.Home, ".jcode", "run.md")); err != nil || string(data) != "my own notes" {
		t.Fatalf("their file changed: %q, %v", data, err)
	}
	if got := s.Notice(); len(got) != 0 {
		t.Fatalf("a notice of files not written: %v", got)
	}
}

// The names written are this CLI's, each a plain file name in the skill's
// own folder.
func TestFilesAreFixedPlainNames(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, name := range Files {
		if name != filepath.Base(name) || !strings.HasSuffix(name, ".md") || strings.ContainsAny(name, `/\ `) || name == "SKILL.md" || seen[name] {
			t.Errorf("file name %q", name)
		}
		seen[name] = true
	}
}

// For an agent that takes no hook, the description is the only thing that
// makes it load the skill. It is valid front matter, it names the moments
// the skill is for, and it orders no agent about.
func TestTheDescriptionSaysWhenToLoadTheSkill(t *testing.T) {
	t.Parallel()
	doc := Document("# OneCLI for agents\n")
	head, page, found := strings.Cut(strings.TrimPrefix(doc, "---\n"), "\n---\n\n")
	if !strings.HasPrefix(doc, "---\nname: onecli\n") || !found || page != "# OneCLI for agents\n" {
		t.Fatalf("front matter: %q", doc)
	}
	lines := strings.Split(head, "\n")
	if lines[0] != "name: onecli" || lines[1] != "description: >-" {
		t.Fatalf("front matter keys: %q", lines)
	}
	for _, line := range lines[2:] {
		if !strings.HasPrefix(line, "  ") || strings.Contains(line, ": ") && !strings.HasPrefix(line, "  OneCLI: ") {
			t.Errorf("a description line that is not folded text: %q", line)
		}
	}
	text := strings.Join(strings.Fields(strings.Join(lines[2:], " ")), " ")
	for _, want := range []string{"before you call an outside API or service", "a key, a token or a sign-in is missing", "401", "refused or held", "what you can use"} {
		if !strings.Contains(text, want) {
			t.Errorf("the description lacks %q: %s", want, text)
		}
	}
	for _, gone := range []string{"MUST", "hook", "onecli-gateway", "Do NOT"} {
		if strings.Contains(text, gone) {
			t.Errorf("the description holds %q: %s", gone, text)
		}
	}
	// Agents cut a long description short.
	if len(text) > 400 {
		t.Errorf("the description is %d characters", len(text))
	}
}

// A run makes sure the agent it starts has the skill, and reads nothing
// when it has it and no sync is due.
func TestEnsureSyncsOnlyWhenTheSkillIsMissingOrASyncIsDue(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	reads := 0
	s.Fetch = func(context.Context) (string, error) { reads++; return "# OneCLI for agents\n", nil }
	serving(s, allFiles("v1"))

	// An agent that never ran has no config folder yet: a run makes it.
	path, err := s.Ensure(t.Context(), Agent{Name: "jcode", Dir: ".jcode"})
	if err != nil || path != Path(s.Home, ".jcode") || reads != 1 {
		t.Fatalf("path %q, %v, %d reads", path, err, reads)
	}
	if _, err := os.Stat(filePath(s.Home, ".jcode", "run.md")); err != nil {
		t.Fatal("the files are not beside the skill")
	}
	if _, err := os.Stat(filepath.Join(s.Home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("made the config folder of an agent nobody started")
	}
	if _, err := s.Ensure(t.Context(), Agent{Name: "jcode", Dir: ".jcode"}); err != nil || reads != 1 {
		t.Fatalf("a second run read the page again: %v, %d reads", err, reads)
	}
	// Another agent's first run: its skill is missing, so it syncs.
	if path, err := s.Ensure(t.Context(), Agent{Name: "Claude Code", Dir: ".claude"}); err != nil || path != Path(s.Home, ".claude") || reads != 2 {
		t.Fatalf("path %q, %v, %d reads", path, err, reads)
	}
	// A day later a sync is due: the run does it.
	c.add(syncInterval)
	if _, err := s.Ensure(t.Context(), Agent{Name: "jcode", Dir: ".jcode"}); err != nil || reads != 3 {
		t.Fatalf("a due sync: %v, %d reads", err, reads)
	}
	// An agent the CLI does not list is synced for this run alone.
	if path, err := s.Ensure(t.Context(), Agent{Name: "other", Dir: ".other"}); err != nil || path != Path(s.Home, ".other") {
		t.Fatalf("path %q, %v", path, err)
	}
	if len(s.Agents) != 2 {
		t.Fatalf("the syncer's agents changed: %v", s.Agents)
	}
}

// Someone else's skill file at the path is still what the agent reads.
func TestEnsureLeavesSomeoneElsesSkill(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	path := Path(s.Home, ".jcode")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# my skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.Ensure(t.Context(), Agent{Name: "jcode", Dir: ".jcode"})
	if err != nil || got != path {
		t.Fatalf("path %q, %v", got, err)
	}
	if data, _ := os.ReadFile(path); string(data) != "# my skill" {
		t.Fatalf("their skill changed: %q", data)
	}
}

// Syncs at once (a run's and the background one, in two processes) take
// turns to write: each sees what the one before it wrote as this CLI's
// own. Every file on disk is in the stamp, so the next sync still updates
// it.
func TestSyncsAtOnceKeepEveryFileTheyWrite(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".claude")
	agentDir(t, s, ".jcode")
	var wg sync.WaitGroup
	for i := range 8 {
		one := *s
		version := "v" + strconv.Itoa(i)
		one.Fetch = func(context.Context) (string, error) { return "# " + version + "\n", nil }
		serving(&one, allFiles(version))
		wg.Go(func() {
			if err := one.sync(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	own := s.readStamp().Files
	for _, dir := range []string{".claude", ".jcode"} {
		for _, name := range append([]string{"SKILL.md"}, Files...) {
			data, err := os.ReadFile(filePath(s.Home, dir, name))
			if key := dir + "/skills/onecli/" + name; err != nil || own[key] != hashOf(data) {
				t.Errorf("%s is not in the stamp as this CLI's own: %v", key, err)
			}
		}
	}
	serving(s, allFiles("next"))
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".claude", ".jcode"} {
		if data, err := os.ReadFile(Path(s.Home, dir)); err != nil || string(data) != Document("# OneCLI for agents\n") {
			t.Errorf("%s was not updated after syncs at once: %q, %v", dir, data, err)
		}
	}
}

// A sync waits for the lock on the skill files only within its time, so a
// run starts its agent on time even while another sync holds the files.
func TestASyncWaitsForTheFilesOnlyWithinItsTime(t *testing.T) {
	t.Parallel()
	s, _ := syncing(t)
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := filelock.Acquire(filepath.Join(s.Dir, filesLock))
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(t.Context(), 2*fileWorkTime)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.Ensure(ctx, Agent{Name: "jcode", Dir: ".jcode"})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ensure: %v, want its time to run out", err)
		}
	case <-time.After(10 * fileWorkTime):
		t.Fatal("the sync waited for the lock past its time")
	}
	if _, err := os.Stat(Path(s.Home, ".jcode")); !os.IsNotExist(err) {
		t.Fatal("a skill file was written without the lock")
	}
}

// The reads stop before the sync's time is up, so a sync whose reads ran
// out of time still keeps its try, and the next run does not wait again.
func TestAReadThatRunsOutOfTimeStillKeepsTheTry(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	s.Fetch = func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*fileWorkTime)
	defer cancel()
	if err := s.sync(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("sync: %v, want the reads' time to run out", err)
	}
	if st := s.readStamp(); !st.Tried.Equal(c.now) || !st.Synced.IsZero() {
		t.Fatalf("stamp after reads that ran out of time: %+v", st)
	}
}

// A page is never newer than the files it names: they are written first,
// so a sync that stops half way leaves the page it had.
func TestAPageIsWrittenAfterItsFiles(t *testing.T) {
	t.Parallel()
	s, c := syncing(t)
	agentDir(t, s, ".jcode")
	serving(s, allFiles("v1"))
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	// writes.md cannot be written again: a folder stands in its place.
	writes := filePath(s.Home, ".jcode", "writes.md")
	if err := os.Remove(writes); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(writes, 0o700); err != nil {
		t.Fatal(err)
	}
	s.Fetch = func(context.Context) (string, error) { return "# v2\n", nil }
	serving(s, allFiles("v2"))
	c.add(syncInterval)
	if err := s.Sync(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "jcode: ") {
		t.Fatalf("sync: %v, want the failure of jcode's skill", err)
	}
	if data, _ := os.ReadFile(Path(s.Home, ".jcode")); string(data) != Document("# OneCLI for agents\n") {
		t.Fatalf("the page changed before its files: %q", data)
	}
	if data, _ := os.ReadFile(filePath(s.Home, ".jcode", "placeholders.md")); string(data) != "v2 placeholders.md\n" {
		t.Fatalf("a file before the one that failed: %q", data)
	}
}
