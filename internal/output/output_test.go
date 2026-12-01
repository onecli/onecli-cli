package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type row struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Count    int      `json:"count"`
	On       bool     `json:"on"`
	Hosts    []string `json:"hosts"`
	LastUsed *string  `json:"last_used"`
}

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

var rows = []row{
	{ID: "v1", Name: "Production", Count: 3, On: true, Hosts: []string{"a.com", "b.com"}, LastUsed: new("2026-12-01T11:55:00Z")},
	{ID: "v22", Name: "Dev", Count: 0, Hosts: nil},
}

var rowsTable = Table(
	Column{Title: "Name", Key: "name"},
	Column{Title: "Id", Key: "id"},
	Column{Title: "Items", Key: "count"},
	Column{Title: "On", Key: "on"},
	Column{Title: "Hosts", Key: "hosts"},
	Column{Title: "Last used", Key: "last_used", Time: true},
).Empty("Nothing yet.")

// printer returns a printer over buffers, with the terminal flags given.
func printer(mode Mode, fields []string, outTTY, errTTY bool) (*Printer, *bytes.Buffer, *bytes.Buffer) {
	s, out, errBuf := Buffers("")
	s.SetTerminal(false, outTTY, errTTY)
	p := NewPrinter(s, mode, fields)
	p.SetClock(func() time.Time { return now })
	return p, out, errBuf
}

// The output contract: a terminal reads a table, anything else JSON;
// --json forces JSON, --json=false forces text, --fields implies JSON.
func TestPrintMatrix(t *testing.T) {
	tests := []struct {
		name   string
		mode   Mode
		fields []string
		tty    bool
		want   string
	}{
		{"terminal reads a table", ModeAuto, nil, true,
			"NAME        ID   ITEMS  ON   HOSTS         LAST USED\n" +
				"Production  v1   3      yes  a.com, b.com  5m ago\n" +
				"Dev         v22  0      no   -             -\n"},
		{"pipe reads compact JSON", ModeAuto, nil, false,
			`[{"id":"v1","name":"Production","count":3,"on":true,"hosts":["a.com","b.com"],"last_used":"2026-12-01T11:55:00Z"},{"id":"v22","name":"Dev","count":0,"on":false,"hosts":null,"last_used":null}]` + "\n"},
		{"--json at a terminal is indented", ModeJSON, nil, true, ""},
		{"--json=false to a pipe is tab-separated", ModeText, nil, false,
			"Production\tv1\t3\tyes\ta.com, b.com\t5m ago\nDev\tv22\t0\tno\t-\t-\n"},
		{"--fields keeps keys in order", ModeAuto, []string{"name", "id"}, true, ""},
		{"--fields to a pipe", ModeAuto, []string{"name", "missing", "id"}, false,
			`[{"name":"Production","id":"v1"},{"name":"Dev","id":"v22"}]` + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, out, _ := printer(tt.mode, tt.fields, tt.tty, tt.tty)
			if err := p.Print(rows, rowsTable); err != nil {
				t.Fatal(err)
			}
			switch tt.name {
			case "--json at a terminal is indented":
				var back []row
				if err := json.Unmarshal(out.Bytes(), &back); err != nil || !strings.Contains(out.String(), "\n  {\n    \"id\": \"v1\"") {
					t.Fatalf("not indented JSON: %s", out)
				}
			case "--fields keeps keys in order":
				if !strings.HasPrefix(out.String(), "[\n  {\n    \"name\": \"Production\",\n    \"id\": \"v1\"\n  }") {
					t.Fatalf("got %s", out)
				}
			default:
				if out.String() != tt.want {
					t.Errorf("got\n%q\nwant\n%q", out.String(), tt.want)
				}
			}
		})
	}
}

func TestFieldsOnAnObjectAndAScalar(t *testing.T) {
	p, out, _ := printer(ModeAuto, []string{"id"}, false, false)
	if err := p.Print(rows[0], nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != `{"id":"v1"}`+"\n" {
		t.Errorf("object: %s", out)
	}
	out.Reset()
	if err := p.Print("plain", nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != `"plain"`+"\n" {
		t.Errorf("scalar: %s", out)
	}
}

func TestEmptyListSaysWhatToDo(t *testing.T) {
	p, out, _ := printer(ModeAuto, nil, true, true)
	if err := p.Print([]row{}, rowsTable); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Nothing yet.\n" {
		t.Errorf("got %q", out)
	}
	p, out, _ = printer(ModeAuto, nil, false, false)
	_ = p.Print([]row{}, rowsTable)
	if out.String() != "[]\n" {
		t.Errorf("an empty list is not [] in JSON: %q", out)
	}
}

func TestDetailView(t *testing.T) {
	p, out, _ := printer(ModeAuto, nil, true, true)
	view := Detail(
		Column{Title: "Name", Key: "name"},
		Column{Title: "Last used", Key: "last_used", Time: true},
		Column{Title: "Nested", Key: "inner.value"},
	).Footer(func(_ any, _ Style) string { return "Next: onecli go\n" })
	v := map[string]any{"name": "Prod", "last_used": "2026-11-28T12:00:00Z", "inner": map[string]any{"value": 7}}
	if err := p.Print(v, view); err != nil {
		t.Fatal(err)
	}
	want := "Name       Prod\nLast used  3d ago\nNested     7\n\nNext: onecli go\n"
	if out.String() != want {
		t.Errorf("got\n%q\nwant\n%q", out.String(), want)
	}
}

func TestMessageViewTypeMismatchIsAnError(t *testing.T) {
	p, _, _ := printer(ModeText, nil, true, true)
	view := Message(func(r row, _ Style) string { return r.Name })
	if err := p.Print("not a row", view); err == nil {
		t.Fatal("a message view printed a value of another type")
	}
}

// Colour only on a terminal that allows it.
func TestColourRules(t *testing.T) {
	for _, tt := range []struct {
		tty, allowed, want bool
	}{{true, true, true}, {true, false, false}, {false, true, false}} {
		s, _, _ := Buffers("")
		s.SetTerminal(false, tt.tty, tt.tty)
		s.SetColor(tt.allowed)
		got := strings.Contains(s.OutStyle().Green("x"), "\x1b[")
		if got != tt.want {
			t.Errorf("tty=%v allowed=%v: colour=%v", tt.tty, tt.allowed, got)
		}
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

// Errors: a person reads the message and the next step; a program reads
// one JSON object.
func TestErrorShapes(t *testing.T) {
	p, _, errBuf := printer(ModeAuto, nil, true, true)
	p.Error("NOT_FOUND", "no vault is named \"x\"", "onecli vaults list")
	if errBuf.String() != "✗ no vault is named \"x\"\n  Next: onecli vaults list\n" {
		t.Errorf("text: %q", errBuf)
	}
	for _, tt := range []struct {
		mode  Mode
		errTT bool
	}{{ModeAuto, false}, {ModeJSON, true}} {
		p, _, errBuf := printer(tt.mode, nil, true, tt.errTT)
		p.Error("NOT_FOUND", "gone", "")
		var e ErrorResponse
		if err := json.Unmarshal(errBuf.Bytes(), &e); err != nil || e.Code != "NOT_FOUND" || e.Error != "gone" {
			t.Errorf("mode %v errTTY %v: %q", tt.mode, tt.errTT, errBuf)
		}
		if strings.Contains(errBuf.String(), "action") {
			t.Error("an empty action was written")
		}
	}
}

func TestWarn(t *testing.T) {
	p, _, errBuf := printer(ModeAuto, nil, true, true)
	p.Warn("careful")
	if errBuf.String() != "! careful\n" {
		t.Errorf("text: %q", errBuf)
	}
	p, _, errBuf = printer(ModeAuto, nil, false, false)
	p.Warn("careful")
	if errBuf.String() != "onecli: warning: careful\n" {
		t.Errorf("pipe: %q", errBuf)
	}
}

func TestDryRun(t *testing.T) {
	p, out, _ := printer(ModeAuto, nil, false, false)
	if err := p.DryRun("Would delete", map[string]string{"path": "/v2/x"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != `{"dry_run":true,"description":"Would delete","payload":{"path":"/v2/x"}}`+"\n" {
		t.Errorf("json: %s", out)
	}
	p, out, _ = printer(ModeAuto, nil, true, true)
	_ = p.DryRun("Would delete", map[string]string{"path": "/v2/x"})
	if !strings.HasPrefix(out.String(), "Dry run: Would delete. Nothing was changed.\n  {\n    \"path\": \"/v2/x\"\n  }\n") {
		t.Errorf("text: %q", out)
	}
}

func TestValues(t *testing.T) {
	p, out, _ := printer(ModeAuto, nil, false, false)
	if err := p.Values(rows, "name"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Production\nDev\n" {
		t.Errorf("list: %q", out)
	}
	out.Reset()
	_ = p.Values(rows[0], "hosts")
	if out.String() != `["a.com","b.com"]`+"\n" {
		t.Errorf("non-string: %q", out)
	}
	out.Reset()
	_ = p.Values(rows[1], "last_used")
	if out.String() != "null\n" {
		t.Errorf("null: %q", out)
	}
	if err := p.Values(rows[0], "nope"); err == nil {
		t.Error("a missing key on one object is not an error")
	}
}

func TestParseFields(t *testing.T) {
	if got := ParseFields(" id, name ,,"); strings.Join(got, "|") != "id|name" {
		t.Errorf("got %v", got)
	}
	if got := ParseFields(" , "); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestAgo(t *testing.T) {
	tests := map[string]string{
		"2026-12-01T11:59:30Z": "just now",
		"2026-12-01T12:00:30Z": "in a moment",
		"2026-12-01T11:15:00Z": "45m ago",
		"2026-12-01T12:14:00Z": "in 14m",
		"2026-12-01T09:00:00Z": "3h ago",
		"2026-11-29T12:00:00Z": "2d ago",
		"2026-10-01T12:00:00Z": "2026-10-01",
		"not a time":           "not a time",
	}
	for in, want := range tests {
		if got := Ago(in, now); got != want {
			t.Errorf("Ago(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestConfirm(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "maybe\n": false} {
		s, _, errBuf := Buffers(in)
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
	s, _, _ := Buffers("  first  \r\nsecond\n")
	line, err := s.ReadLine()
	if err != nil || line != "first" {
		t.Fatalf("got %q, %v", line, err)
	}
	rest, _ := s.ReadLine()
	if rest != "second" {
		t.Errorf("the rest of stdin was taken: next line %q", rest)
	}
	s, _, _ = Buffers(strings.Repeat("a", MaxSecretBytes+1))
	if _, err := s.ReadLine(); err == nil {
		t.Error("a line past the bound was taken")
	}
}

func TestReadSecret(t *testing.T) {
	// From a pipe: all of it, spaces kept, the final line ending dropped.
	s, _, errBuf := Buffers("  multi\nline value \r\n")
	v, err := s.ReadSecret("Value: ")
	if err != nil || v != "  multi\nline value " {
		t.Fatalf("got %q, %v", v, err)
	}
	if errBuf.Len() != 0 {
		t.Error("a prompt was shown with no terminal")
	}
	s, _, _ = Buffers(strings.Repeat("a", MaxSecretBytes+1))
	if _, err := s.ReadSecret("Value: "); err == nil {
		t.Error("a value past the bound was taken")
	}

	// From a terminal: the hidden reader, after the prompt on stderr.
	s, out, errBuf := Buffers("")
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

func TestCanPrompt(t *testing.T) {
	s, _, _ := Buffers("")
	for _, tt := range []struct{ in, errTTY, want bool }{{true, true, true}, {true, false, false}, {false, true, false}} {
		s.SetTerminal(tt.in, false, tt.errTTY)
		if s.CanPrompt() != tt.want {
			t.Errorf("in=%v err=%v: CanPrompt=%v", tt.in, tt.errTTY, !tt.want)
		}
	}
}

const escape = "\x1b]0;pwned\x07\x1b[2J"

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
