package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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

// An agent meets a kept call with no person to ask how it works. So the
// repo skill says what a write and a read get when they are sent again,
// how a read is sent anew, and how a command of several calls gets
// through. TestTheHoldNoticeIsDocumented pins the rest of that section,
// and TestEveryTextTeachesTheSameWayThroughAnApproval the recipe.
func TestRepoSkillSaysEveryWayAKeptCallGoes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "skills", "onecli", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(data)), " ")
	for _, want := range []string{
		"A call that changes something (every method but GET and HEAD) is told its answer once",
		"Sent after that, it is a new call and a new approval, and approving it does the thing a second time.",
		"A read (GET or HEAD) that the service answered with no error gets that same kept answer every time you send it again in those 15 minutes",
		"`onecli approvals wait` says so on stderr, with the time it ends, and its `--json` has `read_again: true`.",
		"To have the read sent anew, run `onecli approvals cancel <approval_id>` first, or send it with the header `X-OneCLI-Replaces: <approval_id>`",
		"Everything else is told once, for a read too",
		"When your person approves the whole command, the next run goes through.",
		"a write whose answer was told is sent as a new call, which asks your person to approve it a second time. So for such a command, ask them to approve the whole command.",
		"run the read's command again with `onecli exec -- <command>` and ask your person to approve the whole command: its calls then go straight to the service, and the answer comes to you whole. Or send the read with the header `X-OneCLI-Keep: false`.",
		"`approval_result_unknown` (403)",
		"`approval_answer_too_large` (403)",
		"`approval_cancelled` (403)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the repo skill is missing %q", want)
		}
	}
}

// The three steps an agent takes when a call needs approval, what one
// approval of a command covers, every tool it has for a call that waits
// and every state of a call: the help of exec and of approvals, the
// README and the repo skill say them in the same words.
func TestEveryTextTeachesTheSameWayThroughAnApproval(t *testing.T) {
	recipe := []string{
		"1. Run the command with `onecli exec -- <command>`.",
		"2. It stops with `approval_pending` and a link. Give your person the link",
		"They approve the call, or the whole command.",
		"3. When they approved, run the same command again. If it stops again, repeat.",
		"One approval of a command covers one run of it: its calls to that service go through without asking.",
		"Approved on a read, it covers reads only: the first change asks again.",
		"15 minutes at most.",
		"Another run, or another command, asks again.",
		"Approved on a read, only that command's waiting reads end: a waiting change of the same command stays waiting for its own answer.",
		"A command line longer than 512 bytes is not told",
	}
	tools := []string{"`onecli approvals`", "`onecli approvals wait <", "`onecli approvals cancel <", "`X-OneCLI-Replaces: <",
		"`X-OneCLI-Keep: false`", "`onecli status`", "`approve_url`"}
	states := []string{"`waiting`", "`sending`", "`answered`", "`command_approved`", "`denied`", "`expired`", "`cancelled`", "`unknown`"}
	todo := []string{
		"Give your person the link",
		"Wait for it",
		"Run the same command again, or `onecli approvals wait <",
		"approved the whole command. Nothing was sent",
		"Do not send it again on your own",
		"Run the command again when your person is there",
		"It may have run",
		"heck before you send it again",
	}
	texts := map[string]string{}
	for _, doc := range []string{"README.md", filepath.Join("skills", "onecli", "SKILL.md")} {
		data, err := os.ReadFile(filepath.Join("..", "..", doc))
		if err != nil {
			t.Fatal(err)
		}
		texts[doc] = string(data)
	}
	for _, args := range [][]string{{"exec", "--help"}, {"approvals", "--help"}} {
		h := newHarness(t)
		h.ok(args...)
		// Help quotes with ' where the README and the skill use `.
		texts["onecli "+strings.Join(args, " ")] = h.stdout.String()
	}
	for name, text := range texts {
		help := strings.HasPrefix(name, "onecli ")
		wants := slices.Clone(recipe)
		if name != "onecli exec --help" {
			wants = slices.Concat(wants, tools, states, todo)
		}
		// One line, with no list marks, table bars or emphasis in between.
		flat := strings.Join(strings.Fields(strings.NewReplacer("|", " ", "*", "").Replace(text)), " ")
		for _, want := range wants {
			if help {
				want = strings.ReplaceAll(want, "`", "'")
				if !strings.Contains(flat, want) {
					want = strings.ReplaceAll(want, "'", "")
				}
			}
			if !strings.Contains(flat, want) {
				t.Errorf("%s is missing %q", name, want)
			}
		}
	}
	if !strings.Contains(texts["onecli exec --help"], "'onecli approvals --help' lists every tool for a call that waits,\nand every state of a call.") {
		t.Error("exec --help does not say where every tool and state is listed")
	}
}

// A call OneCLI cannot keep stops at once under `onecli exec` all the
// same, and only its whole command can be approved: the help of exec and
// of approvals, the README and the repo skill say so in the same words,
// and the two that show exec's line show it as exec writes it.
func TestEveryTextSaysWhatACallThatCannotBeKeptGets(t *testing.T) {
	wants := []string{
		"so your person can only approve the whole command or deny.",
		"A read whose answer is over 1 MiB: ask your person to approve the command.",
		"A clone or fetch is covered whole by one approval of its command.",
	}
	stopsToo := "Under `onecli exec` they stop at once too"
	texts := map[string]string{}
	for _, doc := range []string{"README.md", filepath.Join("skills", "onecli", "SKILL.md")} {
		data, err := os.ReadFile(filepath.Join("..", "..", doc))
		if err != nil {
			t.Fatal(err)
		}
		texts[doc] = string(data)
	}
	for _, args := range [][]string{{"exec", "--help"}, {"approvals", "--help"}} {
		h := newHarness(t)
		h.ok(args...)
		// Help quotes with ' where the README and the skill use `.
		texts["onecli "+strings.Join(args, " ")] = strings.ReplaceAll(h.stdout.String(), "'", "`")
	}
	for name, text := range texts {
		flat := strings.Join(strings.Fields(text), " ")
		for _, want := range wants {
			if !strings.Contains(flat, want) {
				t.Errorf("%s is missing %q", name, want)
			}
		}
		// exec's own help says it of itself: "stops the same way".
		if name != "onecli exec --help" && !strings.Contains(flat, stopsToo) {
			t.Errorf("%s is missing %q", name, stopsToo)
		}
	}
	if !strings.Contains(texts["README.md"], "\n"+commandOnlyLine+strings.Replace(heldLinkLine, testApproveLink, "https://app.example.com/approve/...", 1)) {
		t.Error("the README does not show the line of a call that could not be kept as exec writes it")
	}
	h := newHarness(t)
	h.ok("approvals", "list", "--help")
	for _, want := range []string{
		"command_only says OneCLI could not keep the call, and nothing waits for\nit: it stopped at once, and nothing of it is stored.",
		"Your person approves\nthe whole command, or denies. When they approved, run the same command\nagain.",
		"Such a row says kept too, and it has no answer to collect.",
	} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Errorf("approvals list --help is missing %q", want)
		}
	}
}
