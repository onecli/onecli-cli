package skill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func TestSyncIsDueOnceADayAndWhenVersionOrAPIChanges(t *testing.T) {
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
		t.Fatal("claimed a sync before a day went by")
	}
	c.add(time.Second)
	if !s.ClaimSync() {
		t.Fatal("did not claim a sync a day later")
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
	if !st.Tried.Equal(c.now) || !st.Synced.Equal(before.Synced) || st.Hash != before.Hash {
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
	sum := sha256.Sum256([]byte("# OneCLI for agents\n"))
	if st.Version != s.Version || st.APIHost != s.APIHost || !st.Tried.Equal(c.now) || !st.Synced.Equal(c.now) || st.Hash != hex.EncodeToString(sum[:]) {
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

func TestSyncRefusesAPageThatIsNotPlainText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, page string }{
		{"empty", ""}, {"only whitespace", " \t\n"},
		{"not UTF-8", "\xff"}, {"too large", strings.Repeat("x", maxPageBytes+1)},
		{"NUL", "one\x00two"}, {"escape", "one\x1b[0m"}, {"carriage return", "one\rtwo"},
		{"DEL", "one\x7ftwo"}, {"C1 control", "one\u0085two"},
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
			if !st.Tried.Equal(c.now) || !st.Synced.IsZero() || st.Hash != "" {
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
		if err := checkPage(page); err != nil {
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
