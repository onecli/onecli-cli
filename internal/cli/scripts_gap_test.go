//go:build !windows

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// oldOnecli stands in for a release from before agent sessions, answering
// as 3.9.0 does: `help sessions` fails, everything else succeeds.
const oldOnecli = "#!/bin/sh\n[ \"$1\" = help ] && [ \"$2\" = sessions ] && exit 1\necho \"onecli 3.9.0\"\nexit 0\n"

// scriptHome is a HOME and a PATH whose curl is a stand-in that serves the
// files of dir by their last path segment, and fails for any other.
func scriptHome(t *testing.T, serve map[string][]byte) (home string, env []string) {
	t.Helper()
	if _, err := os.Stat("/usr/local/bin/onecli"); err == nil {
		t.Skip("an onecli in /usr/local/bin would be taken by the scripts on this machine")
	}
	home, bin, files := t.TempDir(), t.TempDir(), t.TempDir()
	for name, data := range serve {
		if err := os.WriteFile(filepath.Join(files, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	curl := `#!/bin/sh
out=""; url=""; code=""
while [ $# -gt 0 ]; do case "$1" in -o) out="$2"; shift ;; -w) code=1; shift ;; -*) ;; *) url="$1" ;; esac; shift; done
f="` + files + `/${url##*/}"
[ -f "$f" ] || { [ -n "$code" ] && printf 404; exit 22; }
if [ -n "$out" ]; then cp "$f" "$out"; else cat "$f"; fi
[ -n "$code" ] && printf 200
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curl), 0o700); err != nil { //nolint:gosec // a script the test runs
		t.Fatal(err)
	}
	return home, []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "SHELL=/bin/sh"}
}

// installerOf is the installer start.sh downloads, as one that puts stub in
// ~/.local/bin as onecli.
func installerOf(stub string) []byte {
	return []byte("mkdir -p \"$HOME/.local/bin\" && cat > \"$HOME/.local/bin/onecli\" <<'STUB'\n" + stub + "STUB\nchmod +x \"$HOME/.local/bin/onecli\"\n")
}

func runScript(t *testing.T, env []string, name string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join("..", "..", "scripts", name)}, args...)...) //nolint:gosec // the repository's own script
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// Between the merge of the scripts and the release they need, the newest
// release has no sessions command. start.sh then says that, with the
// version it found, and to run it again: not only that the install failed.
func TestStartSaysTheReleaseIsStillBeingPublished(t *testing.T) {
	_, env := scriptHome(t, map[string][]byte{"install": installerOf(oldOnecli)})
	out, err := runScript(t, env, "start.sh", "--no-open", "--no-agent")
	if err == nil {
		t.Fatalf("the setup went on with an onecli that has no sessions command:\n%s", out)
	}
	want := "the newest release is onecli 3.9.0, and this setup needs a newer one that is still being published. Run this again in a few minutes."
	if !strings.Contains(out, want) {
		t.Fatalf("output:\n%s\nwant: %s", out, want)
	}
}

// An installer that leaves nothing that runs is still told apart.
func TestStartSaysWhenTheInstalledOnecliDoesNotRun(t *testing.T) {
	_, env := scriptHome(t, map[string][]byte{"install": []byte("true\n")})
	out, err := runScript(t, env, "start.sh", "--no-open", "--no-agent")
	if err == nil || !strings.Contains(out, "the onecli just installed does not run on this machine") ||
		strings.Contains(out, "still being published") {
		t.Fatalf("err %v, output:\n%s", err, out)
	}
}

// install.sh names no command the onecli it installed does not have.
func TestInstallNamesNoCommandAnOldOnecliLacks(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "onecli", Mode: 0o755, Size: int64(len(oldOnecli))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(oldOnecli)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		t.Skip("no release for this machine")
	}
	name := fmt.Sprintf("onecli_3.9.0_%s_%s.tar.gz", runtime.GOOS, arch)
	sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive.Bytes()), name)
	// install.sh installs to /usr/local/bin when it can write there, as
	// a CI runner's user can. This test must leave nothing outside its own
	// folders and must run everywhere, so it names the folder.
	_, env := scriptHome(t, map[string][]byte{name: archive.Bytes(), "checksums.txt": []byte(sums)})
	into := t.TempDir()
	out, err := runScript(t, append(env, "ONECLI_VERSION=3.9.0", "ONECLI_INSTALL_DIR="+into), "install.sh")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(into, "onecli")); err != nil {
		t.Fatalf("nothing was installed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "onecli 3.9.0 is from before agent sessions") {
		t.Fatalf("output:\n%s", out)
	}
	for _, absent := range []string{"onecli connect", "onecli services", "still be publishing"} {
		if strings.Contains(out, absent) {
			t.Fatalf("output names %q:\n%s", absent, out)
		}
	}
}
