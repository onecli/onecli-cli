package output

import (
	"encoding/json"
	"strings"
	"testing"
)

// Text from the server reaches a terminal without its escapes, in every
// text path; JSON keeps the data, escaped by the encoder.
func TestServerTextIsCleanedForATerminal(t *testing.T) {
	evil := "Prod" + escape + "\u202e"
	p, out, errBuf := printer(ModeAuto, nil, true, true)
	_ = p.Print([]row{{ID: "v1", Name: evil}}, rowsTable)
	_ = p.Print(row{Name: evil}, Detail(Column{Title: "Name", Key: "name"}))
	_ = p.Print(row{Name: evil}, Message(func(r row, _ Style) string { return r.Name }))
	p.Error("X", evil, evil)
	p.Warn(evil)
	for _, s := range []string{out.String(), errBuf.String()} {
		if strings.ContainsAny(s, "\x1b\x07\u202e") {
			t.Errorf("an escape reached the terminal: %q", s)
		}
	}
	p, out, _ = printer(ModeAuto, nil, false, false)
	_ = p.Print(row{Name: evil}, nil)
	var back row
	if err := json.Unmarshal(out.Bytes(), &back); err != nil || back.Name != evil {
		t.Errorf("JSON changed the data: %q", out)
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Error("JSON wrote a raw escape")
	}
}

func TestClean(t *testing.T) {
	if got := Clean("a\x1b[31mb\tc\nd\u2066e"); got != "a [31mb c d e" {
		t.Errorf("got %q", got)
	}
	if got := Clean("a\u2028b\u2029c\u0085d"); got != "a b c d" {
		t.Errorf("line separators: got %q", got)
	}
	if got := Clean("Vault ünïcode ✓"); got != "Vault ünïcode ✓" {
		t.Errorf("plain text changed: %q", got)
	}
}

// A command's output keeps its lines and tabs, and loses what could move
// the cursor, print over a line or reach the terminal as an escape.
func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"one\ntwo\tcols\n":               "one\ntwo\tcols\n",
		"crlf\r\nline\r\n":               "crlf\nline\n",
		"progress 10%\rprogress 99%":     "progress 10% progress 99%",
		"\x1b]52;c;aGk=\x07\x1b[2Jred":   " ]52;c;aGk=  [2Jred",
		"a\u2028b\u2066c\u0085d\x00e\vf": "a b c d e f",
		"ünïcode ✓":                      "ünïcode ✓",
	} {
		if got := CleanText(in); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", in, got, want)
		}
	}
}
