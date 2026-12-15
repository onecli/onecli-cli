package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The setup scripts take only an onecli that has the commands they use, and
// they ask it with `onecli help <command>`. That must succeed here for
// sessions, and for the signup that start.sh asks of with --signup. It is
// the form that fails on an onecli from before the command: `onecli
// sessions --help` does not, because an onecli that does not know a command
// prints its own help and succeeds.
func TestTheSetupScriptsProbeIsACommandThisOnecliHas(t *testing.T) {
	for _, command := range []string{"sessions", "signup"} {
		h := newHarness(t)
		h.ok("help", command)
		if !strings.Contains(h.stdout.String(), "onecli "+command) {
			t.Fatalf("help %s printed:\n%s", command, h.stdout)
		}
	}
	for file, probes := range map[string][]string{
		"start.sh":  {`"$1" help "$2"`, `has_command "$_bin" sessions`, `has_command "$_bin" signup`},
		"start.ps1": {`@('help', 'sessions')`},
	} {
		text, err := os.ReadFile(filepath.Join("..", "..", "scripts", file))
		if err != nil {
			t.Fatal(err)
		}
		for _, probe := range probes {
			if !strings.Contains(string(text), probe) {
				t.Errorf("%s does not ask with %s", file, probe)
			}
		}
		for _, old := range []string{`sessions --help >`, `@('sessions', '--help')`} {
			if strings.Contains(string(text), old) {
				t.Errorf("%s still asks with %s, which every onecli answers", file, old)
			}
		}
	}
}

// start.sh unsets ONECLI_API_HOST before it starts an agent, so the agent's
// onecli reads the server from the config the setup just wrote. start.ps1
// must not put an earlier value back before then: with the variable at one
// server and -ApiHost at another, the started agent would talk to the
// first. Read as text: Windows does not run here.
func TestStartPs1DropsTheAPIHostBeforeItStartsAnAgent(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "start.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(data), "$env:ONECLI_API_HOST = $api")
	if !ok {
		t.Fatal("start.ps1 no longer sets ONECLI_API_HOST for its own commands")
	}
	setup, _, ok := strings.Cut(rest, "\n& {")
	if !ok {
		t.Fatal("start.ps1 no longer ends with its outer block")
	}
	if !strings.Contains(setup, "Remove-Item Env:ONECLI_API_HOST") {
		t.Fatal("start.ps1 does not drop ONECLI_API_HOST after the sign-in")
	}
	if strings.Contains(setup, "$apiHostBefore") {
		t.Fatal("start.ps1 puts the earlier ONECLI_API_HOST back inside the setup, before an agent starts")
	}
}
