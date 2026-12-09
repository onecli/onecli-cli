package output

import (
	"errors"
	"strings"
	"testing"
)

func TestConfirm(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "maybe\n": false} {
		s, _, errBuf := buffers(in)
		got, err := s.Confirm("Delete it?")
		if err != nil || got != want {
			t.Errorf("answer %q: %v, %v", in, got, err)
		}
		if !strings.Contains(errBuf.String(), "Delete it? [y/N]") {
			t.Errorf("question: %q", errBuf)
		}
	}
}

// ReadLine takes one line and leaves the rest of stdin alone: an install
// script piped to sh keeps the lines after it.
func TestReadLineTakesOneLine(t *testing.T) {
	s, _, _ := buffers("  first  \r\nsecond\n")
	line, err := s.ReadLine()
	if err != nil || line != "first" {
		t.Fatalf("got %q, %v", line, err)
	}
	rest, _ := s.ReadLine()
	if rest != "second" {
		t.Errorf("the rest of stdin was taken: next line %q", rest)
	}
	s, _, _ = buffers(strings.Repeat("a", MaxSecretBytes+1))
	if _, err := s.ReadLine(); err == nil {
		t.Error("a line past the bound was taken")
	}
}

func TestReadSecret(t *testing.T) {
	// From a pipe: all of it, spaces kept, the final line ending dropped.
	s, _, errBuf := buffers("  multi\nline value \r\n")
	v, err := s.ReadSecret("Value: ")
	if err != nil || v != "  multi\nline value " {
		t.Fatalf("got %q, %v", v, err)
	}
	if errBuf.Len() != 0 {
		t.Error("a prompt was shown with no terminal")
	}
	s, _, _ = buffers(strings.Repeat("a", MaxSecretBytes+1))
	if _, err := s.ReadSecret("Value: "); err == nil {
		t.Error("a value past the bound was taken")
	}

	// From a terminal: the hidden reader, after the prompt on stderr.
	s, out, errBuf := buffers("")
	s.SetTerminal(true, true, true)
	s.SetSecretReader(func() ([]byte, error) { return []byte("typed\n"), nil })
	v, err = s.ReadSecret("Value: ")
	if err != nil || v != "typed" {
		t.Fatalf("got %q, %v", v, err)
	}
	if errBuf.String() != "Value: \n" || out.Len() != 0 {
		t.Errorf("prompt %q, stdout %q", errBuf, out)
	}
	s.SetSecretReader(func() ([]byte, error) { return nil, errors.New("tty gone") })
	if _, err := s.ReadSecret("Value: "); err == nil {
		t.Error("a read error was lost")
	}
}
