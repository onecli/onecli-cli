//go:build windows

package cli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// TestMainArgsHelper is not a test: started by the ones below, it writes
// the arguments it got, or starts a child of its own and waits.
func TestMainArgsHelper(t *testing.T) {
	switch os.Getenv("ONECLI_TEST_HELPER") {
	case "args":
		i := slices.Index(os.Args, "--")
		b, _ := json.Marshal(os.Args[i+1:])
		_ = os.WriteFile(os.Getenv("ONECLI_TEST_OUT"), b, 0o600)
	case "sleep":
		_ = os.WriteFile(os.Getenv("ONECLI_TEST_OUT"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
	case "parent":
		child := os.Getenv("ONECLI_TEST_CHILD")
		cmd, err := childCommand(child, []string{child, "-test.run=TestMainArgsHelper"})
		if err != nil {
			t.Fatal(err)
		}
		cmd.Env = append(os.Environ(), "ONECLI_TEST_HELPER=sleep")
		if _, err := startChild(cmd); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
	}
}

// Hostile text passed to an npm-style .cmd file never runs. Behind node,
// which is what npm's files start, it also arrives as the same text. A Go
// program reads a doubled quote by an older rule and splits there, so for
// it only "nothing ran" is checked.
func TestCmdFileArgumentsDoNotRun(t *testing.T) {
	t.Run("go", func(t *testing.T) {
		cmdFileArguments(t, "\""+os.Args[0]+"\" -test.run=TestMainArgsHelper -- %*", false)
	})
	t.Run("node", func(t *testing.T) {
		node, err := exec.LookPath("node")
		if err != nil {
			if os.Getenv("CI") != "" {
				t.Fatal("no node here")
			}
			t.Skip("no node here")
		}
		script := filepath.Join(t.TempDir(), "args.js")
		js := `require("fs").writeFileSync(process.env.ONECLI_TEST_OUT, JSON.stringify(process.argv.slice(2)))`
		if err := os.WriteFile(script, []byte(js), 0o600); err != nil {
			t.Fatal(err)
		}
		cmdFileArguments(t, "\""+node+"\" \""+script+"\" %*", true)
	})
}

func cmdFileArguments(t *testing.T, line string, same bool) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "a dir & more")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	out, marker := filepath.Join(dir, "args.json"), filepath.Join(dir, "ran")
	shim := filepath.Join(dir, "tool.cmd")
	// The last line is how npm's shims pass their arguments on.
	body := "@ECHO off\r\nSETLOCAL\r\n" + line + "\r\n"
	if err := os.WriteFile(shim, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	run := `echo x>"` + marker + `"`
	want := []string{
		"plain", "two words", "", `say "hi"`, `C:\end\`, "%PATH%", "%ONECLI_TEST_HELPER%", "!PATH!", "^caret^", "100%",
		"&" + run, "|" + run, `"&` + run, `"&` + run + `&"`, `\"&` + run, `" & ` + run + ` & rem "`, "(x) > y < z",
	}
	cmd, err := childCommand(shim, append([]string{"tool"}, want...))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "ONECLI_TEST_HELPER=args", "ONECLI_TEST_OUT="+out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("text in an argument ran as a command")
	}
	var got []string
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if same && !slices.Equal(got, want) {
		t.Errorf("arguments changed:\n got %q\nwant %q", got, want)
	}
}

// Windows starts tool.cmd for a name with a dot or a space after it too, so
// text in an argument must not run for those either.
func TestCmdFileNamesWindowsReadsAsTheSame(t *testing.T) {
	dir := t.TempDir()
	shim, marker := filepath.Join(dir, "tool.cmd"), filepath.Join(dir, "ran")
	if err := os.WriteFile(shim, []byte("@echo off\r\nif \"%~2\"==\"last\" exit /b 7\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, end := range []string{"", ".", " ", ". ."} {
		binary, err := exec.LookPath(shim + end)
		if err != nil {
			t.Fatalf("%q: %v", end, err)
		}
		cmd, err := childCommand(binary, []string{"tool", `"&echo x>` + marker + `&rem "`, "last"})
		if err != nil {
			t.Fatalf("%q: %v", end, err)
		}
		out, err := cmd.CombinedOutput()
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 7 {
			t.Errorf("%q: %v, want the file's own exit code 7\n%s", end, err, out)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("%q: text in an argument ran as a command", end)
		}
	}
}

// When onecli is killed, the command it runs ends too, and so does the
// program a .cmd file starts.
func TestChildEndsWithItsParent(t *testing.T) {
	t.Run("a program", func(t *testing.T) { childEndsWithItsParent(t, os.Args[0]) })
	t.Run("behind a .cmd file", func(t *testing.T) {
		shim := filepath.Join(t.TempDir(), "tool.cmd")
		if err := os.WriteFile(shim, []byte("@\""+os.Args[0]+"\" %*\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		childEndsWithItsParent(t, shim)
	})
}

func childEndsWithItsParent(t *testing.T, binary string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "pid")
	parent := exec.Command(os.Args[0], "-test.run=TestMainArgsHelper")
	parent.Env = append(os.Environ(), "ONECLI_TEST_HELPER=parent", "ONECLI_TEST_CHILD="+binary, "ONECLI_TEST_OUT="+out)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	for end := time.Now().Add(20 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		b, _ := os.ReadFile(out)
		pid, _ = strconv.Atoi(string(b))
	}
	if pid == 0 {
		_ = parent.Process.Kill()
		t.Fatal("the child did not start")
	}
	child, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	_ = parent.Process.Kill()
	_ = parent.Wait()
	done := make(chan struct{})
	go func() { _, _ = child.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = child.Kill()
		t.Fatal("the child outlived its parent")
	}
}
