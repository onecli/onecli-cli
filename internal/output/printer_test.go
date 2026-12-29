package output

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	Column{Title: "Count", Key: "count"},
	Column{Title: "On", Key: "on"},
	Column{Title: "Hosts", Key: "hosts"},
	Column{Title: "Last used", Key: "last_used", Time: true},
).Empty("Nothing yet.")

// printer returns a printer over buffers, with the terminal flags given.
func printer(mode Mode, fields []string, outTTY, errTTY bool) (*Printer, *bytes.Buffer, *bytes.Buffer) {
	s, out, errBuf := buffers("")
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
			"NAME        ID   COUNT  ON   HOSTS         LAST USED\n" +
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

// A link keeps its & in all the JSON a command writes: an agent may copy
// it out of the text as it stands, and \u0026 is not part of a link.
func TestJSONKeepsALinkAsItIs(t *testing.T) {
	const link = "https://app.example.com/v/v1?add=gmail&session=s1"
	for _, tt := range []struct {
		name   string
		mode   Mode
		fields []string
		tty    bool
	}{
		{"to a pipe", ModeAuto, nil, false},
		{"--json at a terminal", ModeJSON, nil, true},
		{"--fields", ModeAuto, []string{"name"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, out, errBuf := printer(tt.mode, tt.fields, tt.tty, tt.tty)
			if err := p.Print(row{Name: link}, nil); err != nil {
				t.Fatal(err)
			}
			p.Error("NOT_FOUND", "gone", link)
			if !strings.Contains(out.String(), link) || !strings.Contains(errBuf.String(), link) {
				t.Errorf("the link changed:\nstdout %s\nstderr %s", out, errBuf)
			}
		})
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
		t.Run(fmt.Sprintf("mode %d, stderr a terminal %v", tt.mode, tt.errTT), func(t *testing.T) {
			p, _, errBuf := printer(tt.mode, nil, true, tt.errTT)
			p.Error("NOT_FOUND", "gone", "")
			var e ErrorResponse
			if err := json.Unmarshal(errBuf.Bytes(), &e); err != nil || e.Code != "NOT_FOUND" || e.Error != "gone" {
				t.Errorf("mode %v errTTY %v: %q", tt.mode, tt.errTT, errBuf)
			}
			if strings.Contains(errBuf.String(), "action") {
				t.Error("an empty action was written")
			}
		})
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

func TestParseFields(t *testing.T) {
	if got := ParseFields(" id, name ,,"); strings.Join(got, "|") != "id|name" {
		t.Errorf("got %v", got)
	}
	if got := ParseFields(" , "); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

const escape = "\x1b]0;pwned\x07\x1b[2J"
