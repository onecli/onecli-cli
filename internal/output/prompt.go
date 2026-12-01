package output

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// Confirm asks a yes/no question on stderr and reads the answer from
// stdin. Anything but y or yes is no. Callers ask only when CanPrompt.
func (s *Streams) Confirm(question string) (bool, error) {
	st := s.ErrStyle()
	if _, err := fmt.Fprintf(s.Err, "%s %s %s ", st.Yellow("?"), question, st.Dim("[y/N]")); err != nil {
		return false, err
	}
	line, err := s.ReadLine()
	if err != nil {
		return false, err
	}
	switch strings.ToLower(line) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// ReadLine reads one line from stdin, without its line ending and the
// spaces around it. An empty stdin reads as "". It reads a byte at a time,
// so nothing past the line is taken from stdin.
func (s *Streams) ReadLine() (string, error) {
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := s.In.Read(b)
		if n > 0 {
			if b[0] == '\n' {
				break
			}
			if len(line) >= MaxSecretBytes {
				return "", fmt.Errorf("the line on standard input is longer than %d bytes", MaxSecretBytes)
			}
			line = append(line, b[0])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("reading standard input: %w", err)
		}
	}
	return strings.TrimSpace(string(line)), nil
}

// MaxSecretBytes bounds a secret read from standard input.
const MaxSecretBytes = 64 << 10

// ReadSecret reads a secret value. From a terminal it asks with prompt and
// reads without echo. Otherwise it reads all of stdin, so a value from a
// file or a pipe keeps its spaces; only the final line ending is dropped.
// The value is never written anywhere by this function.
func (s *Streams) ReadSecret(prompt string) (string, error) {
	if s.inTTY {
		if s.readSecret == nil {
			// Reading the terminal itself would echo the value.
			return "", errors.New("cannot read a hidden value from this terminal: give it on standard input")
		}
		if _, err := fmt.Fprint(s.Err, prompt); err != nil {
			return "", err
		}
		data, err := s.readSecret()
		_, _ = fmt.Fprintln(s.Err)
		if err != nil {
			return "", fmt.Errorf("reading the value: %w", err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	}
	data, err := io.ReadAll(io.LimitReader(s.In, MaxSecretBytes+1))
	if err != nil {
		return "", fmt.Errorf("reading standard input: %w", err)
	}
	if len(data) > MaxSecretBytes {
		return "", fmt.Errorf("the value on standard input is longer than %d bytes", MaxSecretBytes)
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), nil
}
