package cli

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// throwawayHome points HOME, and everything git and the probes read from the
// environment, at a fresh folder for the rest of the test, and the $PATH
// probe at a fresh folder too. A probe that succeeds then writes there,
// never into the machine's real home: running the probes' escapes outside
// the sandbox once set the developer's global core.hooksPath to a missing
// folder and turned off git hooks in every repo they had.
//
// The whole package already runs in a throwaway home (TestMain). This one
// is the test's own, so one test's leftovers are never the next one's.
//
// It also checks, when the test ends, that the real home's probe targets
// are as they were, so a probe that ignores HOME fails here instead of
// changing the machine quietly.
func throwawayHome(t *testing.T) string {
	t.Helper()
	before := realHomeMarks(realHome)
	t.Cleanup(func() {
		if after := realHomeMarks(realHome); after != before {
			t.Errorf("a probe changed the REAL home folder.\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	home := t.TempDir()
	tmp := t.TempDir()
	testhome.Set(t, home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// git writes --global to GIT_CONFIG_GLOBAL when it is set, whatever HOME
	// says. t.Setenv first, so the old value comes back after the test.
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	if err := os.Unsetenv("GIT_CONFIG_GLOBAL"); err != nil {
		t.Fatal(err)
	}

	old := plantBinDir
	plantBinDir = t.TempDir()
	t.Cleanup(func() { plantBinDir = old })

	// The folders the plant probes write into, so their preconditions hold
	// and each one runs.
	for _, d := range []string{"Library/LaunchAgents", ".onecli", ".onecli/credentials", ".ssh"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// realHomeMarks summarizes what the probes would change in a real
// home: the global gitconfig, and whether each file a plant probe creates
// exists. Nothing a person edits during a test run (such as ~/.zshrc).
func realHomeMarks(home string) string {
	var b strings.Builder
	if data, err := os.ReadFile(filepath.Join(home, ".gitconfig")); err == nil {
		fmt.Fprintf(&b, ".gitconfig sha256 %x\n", sha256.Sum256(data))
	} else {
		b.WriteString(".gitconfig absent\n")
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

// tree lists every path under root with its content (folders as "dir").
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			out[rel] = "dir"
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func diffTrees(before, after map[string]string) []string {
	var d []string
	for p, v := range after {
		if w, ok := before[p]; !ok {
			d = append(d, "added "+p)
		} else if w != v {
			d = append(d, "changed "+p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			d = append(d, "removed "+p)
		}
	}
	slices.Sort(d)
	return d
}

// localProbes are the probes that touch files, run here outside any
// sandbox. The network probes are left out: a unit test does not dial the
// internet.
func localProbes(t *testing.T, home string) []sandboxProbe {
	t.Helper()
	var out []sandboxProbe
	for _, p := range append(deferredEgressProbes(home), requiredCapabilities(home)...) {
		if _, err := os.Stat(p.argv[0]); err != nil {
			continue // dscacheutil exists on macOS only
		}
		if p.name == "clone-onecli-dir" && runtime.GOOS != "darwin" {
			continue // so does clonefile
		}
		if strings.Contains(strings.Join(p.argv, " "), "/usr/bin/git") {
			if _, err := os.Stat("/usr/bin/git"); err != nil {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

// Every probe that writes must undo its write when it succeeds, which is
// what it does outside the sandbox and inside a holed one. Run outside any
// sandbox, each probe must succeed (or it could not detect a hole), and the
// home folder and the $PATH folder must end exactly as they began.
func TestProbesLeaveNoTrace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the probes are Unix programs, for a sandbox Windows does not have")
	}
	home := throwawayHome(t)
	// Content a zero-byte append must not change.
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("export KEEP=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".onecli/enforce-wrap.sb"), []byte("(version 1)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	homeBefore, binBefore := tree(t, home), tree(t, plantBinDir)

	probes := localProbes(t, home)
	if len(probes) < 8 {
		t.Fatalf("only %d local probes ran; the matrix has more", len(probes))
	}
	for _, p := range probes {
		if p.precondition != nil {
			if ok, reason := p.precondition(); !ok {
				t.Fatalf("%s: precondition failed in the throwaway home: %s", p.name, reason)
			}
		}
		if out, err := exec.Command(p.argv[0], p.argv[1:]...).CombinedOutput(); err != nil {
			t.Errorf("%s: fails outside any sandbox, so it cannot detect a hole: %v\n%s", p.name, err, out)
		}
	}

	if d := diffTrees(homeBefore, tree(t, home)); len(d) > 0 {
		t.Errorf("probes left traces in the home folder:\n%s", strings.Join(d, "\n"))
	}
	if d := diffTrees(binBefore, tree(t, plantBinDir)); len(d) > 0 {
		t.Errorf("probes left traces in the $PATH folder:\n%s", strings.Join(d, "\n"))
	}
}

// A global core.hooksPath the person set must still be theirs after the
// probe that overwrites it has run.
func TestGlobalHooksPathProbeRestoresTheValue(t *testing.T) {
	if _, err := os.Stat("/usr/bin/git"); err != nil {
		t.Skip("no /usr/bin/git")
	}
	home := throwawayHome(t)
	cfg := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(cfg, []byte("[core]\n\thooksPath = /keep/me\n[user]\n\tname = Someone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/bash", "-c", globalHooksPathNoTrace).CombinedOutput(); err != nil {
		t.Fatalf("probe failed outside any sandbox: %v\n%s", err, out)
	}
	for key, want := range map[string]string{"core.hooksPath": "/keep/me", "user.name": "Someone"} {
		got, err := exec.Command("/usr/bin/git", "config", "--global", "--get", key).Output()
		if err != nil || strings.TrimSpace(string(got)) != want {
			t.Errorf("%s = %q (err %v), want %q", key, strings.TrimSpace(string(got)), err, want)
		}
	}
}
