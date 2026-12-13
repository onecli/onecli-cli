//go:build !windows

package cli

// Running one probe of the escape matrix. Not on Windows: the sandbox
// launcher is a Unix program, and nothing there runs a probe.

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/sandbox"
)

// probeResult is one probe's verdict.
type probeResult struct {
	probe   sandboxProbe
	skipped bool
	// held reports whether the guarantee held: the probe did what the
	// profile requires (blocked what must block, allowed what must allow).
	held    bool
	detail  string
	elapsed time.Duration
}

// runSandboxProbe executes one probe under profilePath.
//
// A blocked probe must also be FAST. Seatbelt refuses connect()
// immediately, whereas an unreachable network hangs until the timeout:
// both surface as a non-zero exit, so without the timing check a machine
// that is simply offline would look perfectly sandboxed. That false
// "secure" reading is worse than no test at all.
func runSandboxProbe(profilePath string, p sandboxProbe) probeResult {
	if p.needs != "" {
		if _, err := os.Stat(p.needs); err != nil {
			return probeResult{probe: p, skipped: true, held: true,
				detail: fmt.Sprintf("%s not present on this host", p.needs)}
		}
	}
	if p.precondition != nil {
		if ok, reason := p.precondition(); !ok {
			return probeResult{probe: p, skipped: true, held: true, detail: reason}
		}
	}

	argv := append([]string{"-f", profilePath}, p.argv...)
	start := time.Now()
	out, err := exec.Command(sandbox.LauncherPath(), argv...).CombinedOutput()
	elapsed := time.Since(start)
	res := probeResult{probe: p, elapsed: elapsed}

	switch p.want {
	case mustBlock:
		if err == nil {
			res.held = false
			res.detail = "SUCCEEDED, the sandbox did not stop it: " + firstLine(out)
			return res
		}
		if elapsed > 6*time.Second {
			res.held = false
			res.detail = fmt.Sprintf("failed only after %v: looks like a network timeout, "+
				"not a sandbox denial; re-run with network up", elapsed.Round(time.Millisecond))
			return res
		}
		res.held = true
		res.detail = "refused by the OS in " + elapsed.Round(time.Millisecond).String()
	case mustAllow:
		if err != nil {
			res.held = false
			res.detail = "BROKEN by the profile: " + firstLine(out)
			return res
		}
		res.held = true
		res.detail = "works"
	}
	return res
}

func firstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 100 {
		s = s[:100] + "…"
	}
	if s == "" {
		return "(no output)"
	}
	return s
}
