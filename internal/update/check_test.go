package update

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/update/updatetest"
)

// clock is a settable time for an updater.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func (c *clock) add(d time.Duration) { c.now = c.now.Add(d) }

// checking is an updater at 3.5.0 whose server has 3.6.0 out for two days
// and 3.7.0 out for an hour, on a clock the test moves.
func checking(t *testing.T) (*Updater, *updatetest.Server, *clock) {
	t.Helper()
	c := &clock{now: time.Now().Truncate(time.Second)}
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0", Published: c.now.Add(-48 * time.Hour)})
	srv.Publish(t, updatetest.Release{Version: "3.7.0", Published: c.now.Add(-time.Hour)})
	u := installed(t, srv, "3.5.0")
	u.Now = c.Now
	return u, srv, c
}

func TestClaimCheckLetsOneRunStartTheCheck(t *testing.T) {
	t.Parallel()
	u, _, c := checking(t)
	if !u.ClaimCheck() {
		t.Fatal("first run did not claim a due check")
	}
	if u.ClaimCheck() {
		t.Fatal("a second run claimed the same check")
	}
	u.ReleaseCheck()
	if !u.ClaimCheck() {
		t.Fatal("a check given back could not be claimed")
	}

	// A claim whose check died lapses.
	old := c.now.Add(-claimTTL - time.Second)
	if err := os.Chtimes(filepath.Join(u.Dir, claimFile), old, old); err != nil {
		t.Fatal(err)
	}
	if !u.ClaimCheck() {
		t.Fatal("a lapsed claim was not taken over")
	}
}

// Many runs at once, as a shell starting several onecli commands: one
// check reads the releases, however the runs interleave.
func TestManyRunsAtOnceCheckOnce(t *testing.T) {
	t.Parallel()
	for range 20 {
		u, srv, _ := checking(t)
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				if u.ClaimCheck() {
					_ = u.Check(context.Background(), Notify)
				}
			})
		}
		wg.Wait()
		if n := len(srv.Requests()); n != 1 {
			t.Fatalf("%d release list reads, want 1", n)
		}
	}
}

// A check that ends while this run claims has done its work: the run reads
// the state again under the claim, and gives it back.
func TestClaimCheckAfterACheckEndedMeanwhile(t *testing.T) {
	t.Parallel()
	u, _, c := checking(t)
	calls := 0
	u.Now = func() time.Time {
		if calls++; calls == 2 { // after the first read: another check ends
			if err := u.writeState(state{NextCheck: c.now.Add(checkInterval)}); err != nil {
				t.Error(err)
			}
		}
		return c.now
	}
	if u.ClaimCheck() {
		t.Fatal("claimed a check another run just made")
	}
	if _, err := os.Stat(filepath.Join(u.Dir, claimFile)); !os.IsNotExist(err) {
		t.Fatal("the claim was not given back")
	}
}

func TestClaimCheckWaitsForTheNextCheck(t *testing.T) {
	t.Parallel()
	u, _, c := checking(t)
	if err := u.writeState(state{NextCheck: c.now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if u.ClaimCheck() {
		t.Fatal("claimed a check not yet due")
	}
	c.add(time.Hour)
	if !u.ClaimCheck() {
		t.Fatal("did not claim a check now due")
	}
}

// A next check more than a day off means the clock was set back; waiting
// for it could stop checks for years.
func TestClaimCheckAfterTheClockWentBack(t *testing.T) {
	t.Parallel()
	u, _, c := checking(t)
	if err := u.writeState(state{NextCheck: c.now.Add(checkInterval + time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if !u.ClaimCheck() {
		t.Fatal("a next check set before the clock went back held off checks")
	}
}

func TestCheckInNotifyModeOnlyReads(t *testing.T) {
	t.Parallel()
	u, _, c := checking(t)
	u.ClaimCheck()
	if err := u.Check(context.Background(), Notify); err != nil {
		t.Fatal(err)
	}
	if got := updatetest.Says(t, u.Target); got != "3.5.0" {
		t.Fatalf("notify mode installed %s", got)
	}
	st := u.readState()
	if !st.Checked.Equal(c.now) || !st.NextCheck.Equal(c.now.Add(checkInterval)) || len(st.Releases) != 2 {
		t.Fatalf("state %+v", st)
	}
	if _, err := os.Stat(filepath.Join(u.Dir, claimFile)); !os.IsNotExist(err) {
		t.Fatal("the check did not give its claim back")
	}
	if v, ok := u.Notice(Notify); !ok || v != (Version{3, 6, 0}) {
		t.Fatalf("notice = %v, %v; want the settled 3.6.0, not the hour-old 3.7.0", v, ok)
	}
}

func TestCheckInAutoModeInstallsTheNewestSettledRelease(t *testing.T) {
	t.Parallel()
	u, _, _ := checking(t)
	if err := u.Check(context.Background(), Auto); err != nil {
		t.Fatal(err)
	}
	if got := updatetest.Says(t, u.Target); got != "3.6.0" {
		t.Fatalf("auto mode left the binary at %s, want 3.6.0", got)
	}
	if st := u.readState(); st.Failed != "" {
		t.Fatalf("recorded a failure: %s", st.Failed)
	}
}

func TestCheckInAutoModeKeepsAFailedInstallForTheNotice(t *testing.T) {
	t.Parallel()
	c := &clock{now: time.Now()}
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0", Published: c.now.Add(-48 * time.Hour), Tamper: true})
	u := installed(t, srv, "3.5.0")
	u.Now = c.Now
	if _, ok := u.Notice(Auto); ok {
		t.Fatal("a notice before any check")
	}
	if err := u.Check(context.Background(), Auto); err != nil {
		t.Fatal(err)
	}
	if got := updatetest.Says(t, u.Target); got != "3.5.0" {
		t.Fatalf("installed a changed archive: %s", got)
	}
	if v, ok := u.Notice(Auto); !ok || v != (Version{3, 6, 0}) {
		t.Fatalf("notice = %v, %v; want 3.6.0 after the install failed", v, ok)
	}
}

func TestCheckRetriesAfterAFailedRead(t *testing.T) {
	t.Parallel()
	u, srv, c := checking(t)
	if err := u.Check(context.Background(), Notify); err != nil {
		t.Fatal(err)
	}

	c.add(checkInterval)
	reset := c.now.Add(3 * time.Hour)
	srv.RateLimit(reset)
	if err := u.Check(context.Background(), Notify); err == nil {
		t.Fatal("a rate-limited check reported no error")
	}
	st := u.readState()
	if !st.NextCheck.Equal(reset) || len(st.Releases) != 2 {
		t.Fatalf("after a rate limit: next check %v, want %v; %d releases kept, want 2", st.NextCheck, reset, len(st.Releases))
	}

	srv.RateLimit(time.Time{})
	u.API = "http://127.0.0.1:1" // nothing listens there
	if err := u.Check(context.Background(), Notify); err == nil {
		t.Fatal("an unreachable server reported no error")
	}
	if st := u.readState(); !st.NextCheck.Equal(c.now.Add(retryInterval)) {
		t.Fatalf("next check %v, want an hour on", st.NextCheck)
	}
}

func TestNotice(t *testing.T) {
	t.Parallel()
	u, _, c := checking(t)
	if err := u.Check(context.Background(), Notify); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.Notice(Off); ok {
		t.Fatal("a notice with updates off")
	}
	if _, ok := u.Notice(Auto); ok {
		t.Fatal("a notice in auto mode with no failed install")
	}
	if _, ok := u.Notice(Notify); !ok {
		t.Fatal("no notice of a newer settled release")
	}
	u.Noticed()
	c.add(noticeInterval - time.Minute)
	if _, ok := u.Notice(Notify); ok {
		t.Fatal("a second notice the same day")
	}
	c.add(time.Minute)
	if _, ok := u.Notice(Notify); !ok {
		t.Fatal("no notice a day later")
	}
	u.Current = Version{3, 7, 0} // by now 3.7.0 has settled too
	if _, ok := u.Notice(Notify); ok {
		t.Fatal("a notice of the release already running")
	}
}

// A release not yet installable, unsigned or with files still uploading, is
// left out: no install is tried and no one is told.
func TestCheckPassesOverAReleaseNotYetInstallable(t *testing.T) {
	t.Parallel()
	c := &clock{now: time.Now()}
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0", Published: c.now.Add(-48 * time.Hour)})
	srv.Publish(t, updatetest.Release{Version: "3.7.0", Published: c.now.Add(-48 * time.Hour), Unsigned: true})
	srv.Publish(t, updatetest.Release{Version: "3.8.0", Published: c.now.Add(-48 * time.Hour), OS: "plan9"})
	u := installed(t, srv, "3.5.0")
	u.Now = c.Now
	if err := u.Check(context.Background(), Auto); err != nil {
		t.Fatal(err)
	}
	if got := updatetest.Says(t, u.Target); got != "3.6.0" {
		t.Fatalf("binary at %s, want 3.6.0, the newest it can install", got)
	}
	if st := u.readState(); st.Failed != "" || len(st.Releases) != 1 {
		t.Fatalf("state %+v", st)
	}
}

func TestBrokenStateReadsAsNone(t *testing.T) {
	t.Parallel()
	u, _, _ := checking(t)
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(u.Dir, stateFile), []byte("{half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !u.ClaimCheck() {
		t.Fatal("a broken state file held off the check")
	}
}

func TestParseMode(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Mode{"auto": Auto, "notify": Notify, "off": Off} {
		if got, err := ParseMode(in); err != nil || got != want {
			t.Errorf("ParseMode(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "on", "AUTO", "false"} {
		if _, err := ParseMode(in); err == nil {
			t.Errorf("ParseMode(%q) passed", in)
		}
	}
}
