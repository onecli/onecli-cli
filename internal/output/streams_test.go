package output

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// buffers returns streams over in-memory buffers, none a terminal. in is
// what standard input holds.
func buffers(in string) (s *Streams, stdout, stderr *bytes.Buffer) {
	stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	return &Streams{In: strings.NewReader(in), Out: stdout, Err: stderr}, stdout, stderr
}

// Colour only on a terminal that allows it.
func TestColourRules(t *testing.T) {
	for _, tt := range []struct {
		tty, allowed, want bool
	}{{true, true, true}, {true, false, false}, {false, true, false}} {
		t.Run(fmt.Sprintf("terminal %v, allowed %v", tt.tty, tt.allowed), func(t *testing.T) {
			s, _, _ := buffers("")
			s.SetTerminal(false, tt.tty, tt.tty)
			s.SetColor(tt.allowed)
			got := strings.Contains(s.OutStyle().Green("x"), "\x1b[")
			if got != tt.want {
				t.Errorf("tty=%v allowed=%v: colour=%v", tt.tty, tt.allowed, got)
			}
		})
	}
	env := map[string]string{"NO_COLOR": "1"}
	if System(func(k string) string { return env[k] }).colorAllowed {
		t.Error("NO_COLOR did not turn colour off")
	}
	env = map[string]string{"TERM": "dumb"}
	if System(func(k string) string { return env[k] }).colorAllowed {
		t.Error("TERM=dumb did not turn colour off")
	}
}

func TestCanPrompt(t *testing.T) {
	s, _, _ := buffers("")
	for _, tt := range []struct{ in, errTTY, want bool }{{true, true, true}, {true, false, false}, {false, true, false}} {
		t.Run(fmt.Sprintf("stdin %v, stderr %v", tt.in, tt.errTTY), func(t *testing.T) {
			s.SetTerminal(tt.in, false, tt.errTTY)
			if s.CanPrompt() != tt.want {
				t.Errorf("in=%v err=%v: CanPrompt=%v", tt.in, tt.errTTY, !tt.want)
			}
		})
	}
}
