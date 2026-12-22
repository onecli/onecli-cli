package cli

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
	"github.com/onecli/onecli-cli/v3/internal/testnet"
)

// realHome is the home folder the tests were started in. Every test runs
// in a throwaway one, tempHome (see TestMain), and nothing may write here.
var realHome, tempHome string

// TestMain makes every test of this package fail closed: no test can
// reach a server that is not on this machine (see testnet.LoopbackOnly).
// The one client it does not cover is the run forwarder's, which builds
// its own transport and is only ever given a stand-in's address here.
//
// It also runs every test in a throwaway home. The sandbox tests write a
// profile, plant probe files and build an app bundle under the home
// folder, and they once did that in the developer's own. The run fails
// when the real home is not as it was found (see testhome.Marks).
func TestMain(m *testing.M) {
	if err := testnet.LoopbackOnly(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	home, err := testhome.Move()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	realHome, tempHome = home.Real(), home.Temp()
	code := m.Run()
	if err := home.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// The guard itself: the home, the cache folder and the config folder a
// test resolves are never the real ones.
func TestTestsCannotResolveTheRealHome(t *testing.T) {
	if realHome == "" {
		t.Fatal("TestMain recorded no real home")
	}
	for name, read := range map[string]func() (string, error){
		"home": os.UserHomeDir, "cache": os.UserCacheDir, "config": os.UserConfigDir,
	} {
		dir, err := read()
		if err != nil {
			t.Fatalf("%s folder: %v", name, err)
		}
		if runtime.GOOS == "windows" && strings.HasPrefix(dir, tempHome) {
			continue // the temp folder, and so the throwaway home, is inside the real one there
		}
		if dir == realHome || strings.HasPrefix(dir, realHome+string(os.PathSeparator)) {
			t.Errorf("the %s folder is %s, inside the real home", name, dir)
		}
	}
	// Every variable a tool reads a home from points into the throwaway
	// one. One left out would send that tool to the real home.
	for _, name := range []string{
		"HOME", "USERPROFILE",
		"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
		"CODEX_HOME", "APPDATA", "LOCALAPPDATA",
	} {
		value := os.Getenv(name)
		if value != tempHome && !strings.HasPrefix(value, tempHome+string(os.PathSeparator)) {
			t.Errorf("%s is %q, not inside the throwaway home %s", name, value, tempHome)
		}
	}
	// git writes --global there when it is set, whatever HOME says.
	if value, set := os.LookupEnv("GIT_CONFIG_GLOBAL"); set {
		t.Errorf("GIT_CONFIG_GLOBAL is set (%q)", value)
	}
}

// The guard itself: a client made as the CLI makes them cannot leave
// this machine.
func TestTestsCannotReachAnotherMachine(t *testing.T) {
	f := NewFactory("test")
	t.Setenv("ONECLI_API_HOST", "https://api.onecli.sh")
	_, err := f.SessionAPI().Me(t.Context(), testToken)
	if err == nil || !strings.Contains(err.Error(), testnet.Refusal) {
		t.Fatalf("a call to the hosted API was not refused by the guard: %v", err)
	}
}
