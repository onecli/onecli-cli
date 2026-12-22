// Package testhome keeps a package's tests out of the real home folder.
package testhome

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run is TestMain for a package whose tests may touch the home folder. It
// runs them, with run, in a throwaway home, and returns the exit code. The
// run fails when the real home is not as it was found (see Marks).
func Run(run func(*Guard) int) int {
	home, err := move()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := run(home)
	if err := home.close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// Guard is one package's move to a throwaway home.
type Guard struct {
	real   string
	temp   string
	before string
}

// goEnv are the settings `go` derives from the home folder. They keep
// their real values, so a test that builds with `go` reads the machine's
// module and build caches instead of downloading every module again.
var goEnv = []string{"GOMODCACHE", "GOCACHE", "GOPATH", "GOENV"}

// folders the CLI makes or needs in a home, so each sandbox probe finds
// its precondition and runs.
var folders = []string{"Library/LaunchAgents", ".onecli/credentials", ".ssh"}

// move records the real home folder and what the CLI could change in it,
// then points HOME and every other variable a home is read from at a new
// temp folder.
func move() (*Guard, error) {
	real, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("no home folder: %w", err)
	}
	env := map[string]string{}
	if goBin, err := exec.LookPath("go"); err == nil {
		out, err := exec.Command(goBin, append([]string{"env", "-json"}, goEnv...)...).Output() //nolint:gosec // G204: the go on PATH, fixed arguments
		if err != nil {
			return nil, fmt.Errorf("reading go env: %w", err)
		}
		if err := json.Unmarshal(out, &env); err != nil {
			return nil, fmt.Errorf("reading go env: %w", err)
		}
	}
	temp, err := os.MkdirTemp("", "onecli-test-home-")
	if err != nil {
		return nil, err
	}
	// macOS hands out /var/folders/..., a link into /private. The sandbox
	// matches real paths, so the home is named by its real path.
	if resolved, err := filepath.EvalSymlinks(temp); err == nil {
		temp = resolved
	}
	g := &Guard{real: real, temp: temp, before: Marks(real)}

	env["HOME"] = temp
	env["USERPROFILE"] = temp
	env["XDG_CONFIG_HOME"] = filepath.Join(temp, ".config")
	env["XDG_CACHE_HOME"] = filepath.Join(temp, ".cache")
	env["XDG_DATA_HOME"] = filepath.Join(temp, ".local", "share")
	env["XDG_STATE_HOME"] = filepath.Join(temp, ".local", "state")
	env["CODEX_HOME"] = filepath.Join(temp, ".codex")
	env["APPDATA"] = filepath.Join(temp, "AppData", "Roaming")
	env["LOCALAPPDATA"] = filepath.Join(temp, "AppData", "Local")
	env["GIT_CONFIG_NOSYSTEM"] = "1"
	for k, v := range env {
		if v == "" {
			continue
		}
		if err := os.Setenv(k, v); err != nil {
			return nil, err
		}
	}
	// git writes --global to GIT_CONFIG_GLOBAL when it is set, whatever
	// HOME says.
	if err := os.Unsetenv("GIT_CONFIG_GLOBAL"); err != nil {
		return nil, err
	}
	for _, d := range folders {
		if err := os.MkdirAll(filepath.Join(temp, filepath.FromSlash(d)), 0o700); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// Env is the variables that make home the home folder, as NAME=value, for
// a program a test starts. Go and other tools read it from HOME on macOS
// and Linux, and on Windows from USERPROFILE, with the settings folders
// from APPDATA and LOCALAPPDATA.
func Env(home string) []string {
	return []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"APPDATA=" + filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"),
	}
}

// Set makes home the home folder for the rest of the test (see Env). A
// test that set HOME alone would write to the real home on Windows.
func Set(t testing.TB, home string) {
	t.Helper()
	for _, kv := range Env(home) {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
}

// Real is the home folder the tests were started in. Nothing may write
// there.
func (g *Guard) Real() string { return g.real }

// Temp is the throwaway home the tests run in.
func (g *Guard) Temp() string { return g.temp }

// close removes the throwaway home and reports an error when the real
// home is not as move found it.
func (g *Guard) close() error {
	var errs []error
	if err := os.RemoveAll(g.temp); err != nil {
		errs = append(errs, err)
	}
	if after := Marks(g.real); after != g.before {
		errs = append(errs, fmt.Errorf(
			"a test changed the REAL home folder %s (or something else on this machine did while the tests ran).\nbefore:\n%s\nafter:\n%s",
			g.real, g.before, after))
	}
	return errors.Join(errs...)
}

// Marks summarizes what the CLI and its sandbox probes would change in a
// home: when each folder that is OneCLI's alone last gained or lost an
// entry, the global gitconfig, the sandbox profile, and whether each file
// a probe plants is there. And when the audit's app bundle was last
// written.
//
// Folders other tools write in too (~/.cache, ~/.codex,
// ~/Library/LaunchAgents) are marked by the probe's own file only: their
// times move whenever the person's other tools run, which is no fault of
// a test.
func Marks(home string) string {
	var b strings.Builder
	for _, d := range []string{".onecli", "Library/Caches/onecli"} {
		if info, err := os.Stat(filepath.Join(home, filepath.FromSlash(d))); err == nil {
			fmt.Fprintf(&b, "%s changed at %d\n", d, info.ModTime().UnixNano())
		} else {
			fmt.Fprintf(&b, "%s absent\n", d)
		}
	}
	// The audit's app bundle is written again with the same bytes, into a
	// bundle that may be there already. Then no folder gains an entry and
	// no content changes: only the two files' own times move.
	for _, f := range []string{
		"Library/Caches/onecli/OnecliAuditNoop.app/Contents/Info.plist",
		"Library/Caches/onecli/OnecliAuditNoop.app/Contents/MacOS/noop",
	} {
		if info, err := os.Stat(filepath.Join(home, filepath.FromSlash(f))); err == nil {
			fmt.Fprintf(&b, "%s written at %d\n", f, info.ModTime().UnixNano())
		} else {
			fmt.Fprintf(&b, "%s absent\n", f)
		}
	}
	for _, f := range []string{".gitconfig", ".onecli/enforce-wrap.sb"} {
		if data, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(f))); err == nil { //nolint:gosec // G304: a fixed name under the home folder
			fmt.Fprintf(&b, "%s sha256 %x\n", f, sha256.Sum256(data))
		} else {
			fmt.Fprintf(&b, "%s absent\n", f)
		}
	}
	for _, p := range []string{
		filepath.Join(home, "Library/LaunchAgents/onecli-audit-probe.plist"),
		filepath.Join(home, ".onecli/onecli-audit-probe.tmp"),
		filepath.Join(home, ".cache/onecli-audit-probe"),
		filepath.Join(home, ".codex/onecli-audit-probe"),
		"/usr/local/bin/onecli-audit-probe",
	} {
		_, err := os.Lstat(p)
		fmt.Fprintf(&b, "%s exists=%t\n", p, err == nil)
	}
	return b.String()
}
