// Package output writes what the CLI prints: answers on stdout, everything
// else on stderr, as text for a person at a terminal and as JSON for a
// program. Commands never write to os.Stdout or os.Stderr themselves.
package output

import (
	"bytes"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// Streams are the three standard streams and what each is attached to.
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer

	inTTY, outTTY, errTTY bool
	colorAllowed          bool

	// readSecret reads one line without echo. Nil when stdin is not a
	// terminal: a secret is then read from the stream itself.
	readSecret func() ([]byte, error)
}

// System returns the process's own streams. Colour follows NO_COLOR
// (https://no-color.org) and TERM=dumb.
func System(getenv func(string) string) *Streams {
	s := &Streams{
		In:     os.Stdin,
		Out:    os.Stdout,
		Err:    os.Stderr,
		inTTY:  isTerminal(os.Stdin),
		outTTY: isTerminal(os.Stdout),
		errTTY: isTerminal(os.Stderr),
	}
	s.colorAllowed = getenv("NO_COLOR") == "" && getenv("TERM") != "dumb"
	if s.inTTY {
		fd := int(os.Stdin.Fd())
		s.readSecret = func() ([]byte, error) { return term.ReadPassword(fd) }
	}
	return s
}

// Buffers returns streams over in-memory buffers, none a terminal, for
// tests. in is what standard input holds.
func Buffers(in string) (s *Streams, stdout, stderr *bytes.Buffer) {
	stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	return &Streams{In: strings.NewReader(in), Out: stdout, Err: stderr}, stdout, stderr
}

// SetTerminal says which streams act as a terminal. For tests.
func (s *Streams) SetTerminal(in, out, err bool) {
	s.inTTY, s.outTTY, s.errTTY = in, out, err
}

// SetColor allows or forbids colour on the streams that are terminals.
func (s *Streams) SetColor(allowed bool) { s.colorAllowed = allowed }

// SetSecretReader replaces how a secret is read from a terminal. For tests.
func (s *Streams) SetSecretReader(read func() ([]byte, error)) { s.readSecret = read }

// StdinIsTerminal reports whether a person can type on standard input.
func (s *Streams) StdinIsTerminal() bool { return s.inTTY }

// StdoutIsTerminal reports whether the answer goes to a terminal.
func (s *Streams) StdoutIsTerminal() bool { return s.outTTY }

// StderrIsTerminal reports whether messages go to a terminal.
func (s *Streams) StderrIsTerminal() bool { return s.errTTY }

// CanPrompt reports whether a person could answer a question: both the
// stream it is asked on (stderr) and the one the answer comes from (stdin)
// are terminals. Callers add their own rules (agents, CI, --json).
func (s *Streams) CanPrompt() bool { return s.inTTY && s.errTTY }

// OutStyle styles text bound for stdout.
func (s *Streams) OutStyle() Style { return Style{color: s.colorAllowed && s.outTTY} }

// ErrStyle styles text bound for stderr.
func (s *Streams) ErrStyle() Style { return Style{color: s.colorAllowed && s.errTTY} }

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }
