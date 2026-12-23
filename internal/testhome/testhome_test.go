package testhome

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The marks see each kind of change a test could make in a home: an entry
// made in a watched folder, a new sandbox profile, and the audit's app
// bundle written again where one already is.
func TestMarksSeeAChange(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"Library/LaunchAgents", ".onecli", ".cache", ".codex", "Library/Caches/onecli"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		"Library/LaunchAgents/onecli-audit-probe.plist",
		".onecli/enforce-wrap.sb",
		".cache/onecli-audit-probe",
		".codex/onecli-audit-probe",
		"Library/Caches/onecli/OnecliAuditNoop.app",
		".gitconfig",
	} {
		before := Marks(home)
		// A folder's time has a coarse clock on some systems: a write in the
		// same tick as the one before leaves it unchanged.
		time.Sleep(20 * time.Millisecond)
		if err := os.WriteFile(filepath.Join(home, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if Marks(home) == before {
			t.Errorf("writing %s did not change the marks", f)
		}
	}

	// A bundle that is there already, written again with the same bytes:
	// no folder gains an entry and no content changes.
	bundle := filepath.Join(home, "Library/Caches/onecli/OnecliAuditNoop.app/Contents")
	if err := os.Remove(filepath.Join(home, "Library/Caches/onecli/OnecliAuditNoop.app")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundle, "MacOS"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Info.plist", "MacOS/noop"} {
		if err := os.WriteFile(filepath.Join(bundle, f), []byte("same"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"Info.plist", "MacOS/noop"} {
		before := Marks(home)
		time.Sleep(20 * time.Millisecond) // a file's time has a coarse clock on some systems
		if err := os.WriteFile(filepath.Join(bundle, f), []byte("same"), 0o600); err != nil {
			t.Fatal(err)
		}
		if Marks(home) == before {
			t.Errorf("writing %s again in a bundle that was there did not change the marks", f)
		}
	}
}

// move leaves no variable pointing at the real home, keeps go's caches,
// and close reports a real home that changed.
func TestMoveAndClose(t *testing.T) {
	fakeReal := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fakeReal, ".onecli"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{
		"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
		"CODEX_HOME", "APPDATA", "LOCALAPPDATA", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL",
		"GOMODCACHE", "GOCACHE", "GOPATH", "GOENV",
	} {
		t.Setenv(k, os.Getenv(k)) // put back when the test ends
	}
	modCache := filepath.Join(t.TempDir(), "mod")
	t.Setenv("GOMODCACHE", modCache)
	Set(t, fakeReal)
	// move runs the go command, which in a home it has not seen starts a
	// process that goes on writing its telemetry counters there after it
	// returns, while this test's folders are removed. With telemetry off
	// in this home it collects nothing (go.dev/doc/telemetry).
	if goBin, err := exec.LookPath("go"); err == nil {
		if out, err := exec.Command(goBin, "telemetry", "off").CombinedOutput(); err != nil {
			t.Fatalf("go telemetry off: %v: %s", err, out)
		}
	}

	g, err := move()
	if err != nil {
		t.Fatal(err)
	}
	if g.Real() != fakeReal {
		t.Fatalf("Real() = %q, want %q", g.Real(), fakeReal)
	}
	home, err := os.UserHomeDir()
	if err != nil || home != g.Temp() {
		t.Fatalf("the home is %q (%v), want the throwaway %q", home, err, g.Temp())
	}
	for _, read := range []func() (string, error){os.UserCacheDir, os.UserConfigDir} {
		dir, err := read()
		if err != nil || !strings.HasPrefix(dir, g.Temp()) {
			t.Fatalf("%q (%v) is not under the throwaway home", dir, err)
		}
	}
	if got := os.Getenv("GOMODCACHE"); got != modCache {
		t.Fatalf("GOMODCACHE = %q, want it kept at %q", got, modCache)
	}

	if err := os.WriteFile(filepath.Join(fakeReal, ".onecli", "enforce-wrap.sb"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = g.close()
	if err == nil || !strings.Contains(err.Error(), "REAL home folder") {
		t.Fatalf("close did not report the changed home: %v", err)
	}
	if _, err := os.Stat(g.Temp()); err == nil {
		t.Fatal("close left the throwaway home behind")
	}
}

// Set moves every folder a program finds from the home, and puts each
// variable back when the test ends.
func TestSet(t *testing.T) {
	names := []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"}
	before := map[string]string{}
	for _, k := range names {
		before[k] = os.Getenv(k)
	}
	t.Run("in the test", func(t *testing.T) {
		home := t.TempDir()
		Set(t, home)
		for _, k := range names {
			if v := os.Getenv(k); !strings.HasPrefix(v, home) {
				t.Errorf("%s = %q, not inside %s", k, v, home)
			}
		}
		if got, err := os.UserHomeDir(); err != nil || got != home {
			t.Errorf("the home is %q (%v), want %q", got, err, home)
		}
	})
	for _, k := range names {
		if got := os.Getenv(k); got != before[k] {
			t.Errorf("%s = %q after the test, want %q", k, got, before[k])
		}
	}
}
