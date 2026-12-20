package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// No text of this repository has an em dash or an en dash: not a help
// text, a message, a golden file, a script, the README, the skill, nor a
// comment. A colon, a comma or two sentences say it. The skills under
// .agents are other people's text, and the changelog is written at
// release.
func TestNoTextHasAnEmOrEnDash(t *testing.T) {
	root := filepath.Join("..", "..")
	skip := map[string]bool{".git": true, ".agents": true, ".claude": true, "dist": true, "CHANGELOG.md": true, "LICENSE": true}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skip[d.Name()] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.ContainsAny(line, "\u2014\u2013") {
				t.Errorf("%s:%d has an em or en dash: %s", strings.TrimPrefix(path, root+string(filepath.Separator)), i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The hint the Hermes plugin adds to a failed tool call sends the agent to
// the gateway's answer, and names what that answer carries.
func TestHermesHintNamesWhatTheGatewayAnswers(t *testing.T) {
	for _, want := range []string{"its url", "onecli skill's errors.md"} {
		if !strings.Contains(hermesPluginHandler, want) {
			t.Errorf("the Hermes hint lacks %q", want)
		}
	}
}

// Every onecli line in a code block of the README and of the skill is a
// command line this build takes, as the examples of the help are.
func TestEveryDocumentedCommandParses(t *testing.T) {
	for _, doc := range []string{"README.md", filepath.Join("skills", "onecli", "SKILL.md")} {
		data, err := os.ReadFile(filepath.Join("..", "..", doc))
		if err != nil {
			t.Fatal(err)
		}
		inBlock := false
		text := continuedRE.ReplaceAllString(string(data), "")
		for n, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inBlock = !inBlock
				continue
			}
			args, ok := exampleArgs(line)
			if !inBlock || !ok || len(args) == 0 {
				continue
			}
			root := NewRootCmd(ownerHarness(t).factory())
			cmd, rest, err := root.Find(args)
			if err == nil && !cmd.DisableFlagParsing {
				if err = cmd.ParseFlags(rest); err == nil {
					err = cmd.ValidateArgs(cmd.Flags().Args())
				}
			}
			if err != nil {
				t.Errorf("%s, line %d %q: %v", doc, n+1, strings.TrimSpace(line), err)
			}
		}
	}
}

// The repo skill can still be added by hand. It must describe the CLI an
// agent actually has, even though the automatic skill is the API's page.
func TestRepoSkillSaysHowConnectChoosesAndHowToRecover(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "skills", "onecli", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"With a sign-in here, plain `connect` starts a session with it. Nobody is\n  asked.",
		"With no sign-in and no token it starts nothing",
		"run `onecli request <app>` and send your\n  person the one line it prints",
		"whoever manages your session",
		"`onecli connect --from-env` or `--token -`",
		"`onecli disconnect` takes proxy",
		// As the served page says: a manager's plain connect would start a
		// session with its person's sign-in and point their new shells at it.
		"**A manager never connects itself.**",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the repo skill is missing %q", want)
		}
	}
	if strings.Contains(text, "onecli attach") {
		t.Error("the repo skill still names onecli attach")
	}
}
