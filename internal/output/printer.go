package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Mode is how answers are written.
type Mode int

const (
	// ModeAuto writes text to a terminal and JSON to anything else.
	ModeAuto Mode = iota
	// ModeJSON always writes JSON (--json, --fields).
	ModeJSON
	// ModeText always writes text (--json=false).
	ModeText
)

// Printer writes a command's answer to stdout and its messages to stderr.
type Printer struct {
	streams *Streams
	mode    Mode
	fields  []string
	now     func() time.Time
}

// NewPrinter returns a printer for s. fields, when set, keeps only those
// keys of the answer and implies JSON.
func NewPrinter(s *Streams, mode Mode, fields []string) *Printer {
	if len(fields) > 0 {
		mode = ModeJSON
	}
	return &Printer{streams: s, mode: mode, fields: fields, now: time.Now}
}

// SetClock replaces the clock relative times are read against. For tests.
func (p *Printer) SetClock(now func() time.Time) { p.now = now }

// Streams are the streams this printer writes to.
func (p *Printer) Streams() *Streams { return p.streams }

// JSON reports whether answers are written as JSON.
func (p *Printer) JSON() bool {
	switch p.mode {
	case ModeJSON:
		return true
	case ModeText:
		return false
	default:
		return !p.streams.StdoutIsTerminal()
	}
}

// ForcedJSON reports whether JSON was asked for (--json or --fields), not
// just picked because stdout is not a terminal.
func (p *Printer) ForcedJSON() bool { return p.mode == ModeJSON }

// errorsAsJSON reports whether errors are written as JSON: when JSON was
// asked for, or when no person reads stderr.
func (p *Printer) errorsAsJSON() bool {
	switch p.mode {
	case ModeJSON:
		return true
	case ModeText:
		return false
	default:
		return !p.streams.StderrIsTerminal()
	}
}

// Print writes one answer: v as JSON, or as view says it reads as text.
// A nil view writes indented JSON in text mode too.
func (p *Printer) Print(v any, view View) error {
	if p.JSON() || view == nil {
		return p.writeJSON(v)
	}
	text, err := view.text(p, v)
	if err != nil {
		return err
	}
	if text == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, err = io.WriteString(p.streams.Out, text)
	return err
}

// DryRunResponse is the JSON shape of a --dry-run answer.
type DryRunResponse struct {
	DryRun      bool   `json:"dry_run"`
	Description string `json:"description"`
	Payload     any    `json:"payload"`
}

// DryRun writes what a command would do, without doing it.
func (p *Printer) DryRun(description string, payload any) error {
	return p.Print(DryRunResponse{DryRun: true, Description: description, Payload: payload},
		Message(func(r DryRunResponse, st Style) string {
			var b strings.Builder
			b.WriteString(st.Bold("Dry run:") + " " + r.Description + ". Nothing was changed.\n")
			if r.Payload != nil {
				data, err := encodeJSON(r.Payload, true)
				if err == nil {
					for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
						b.WriteString("  " + line + "\n")
					}
				}
			}
			return b.String()
		}))
}

// Stderr writes one plain line to stderr: progress and notes for a person.
func (p *Printer) Stderr(line string) {
	_, _ = fmt.Fprintln(p.streams.Err, line)
}

// Warn writes one warning line to stderr.
func (p *Printer) Warn(msg string) {
	if p.errorsAsJSON() {
		p.Stderr("onecli: warning: " + Clean(msg))
		return
	}
	p.Stderr(p.streams.ErrStyle().Warning(Clean(msg)))
}

// ErrorResponse is the JSON shape of an error, written to stderr.
type ErrorResponse struct {
	Error  string `json:"error"`
	Code   string `json:"code"`
	Action string `json:"action,omitempty"`
}

// Error writes an error to stderr: one JSON object for a program, or the
// message and what to do next for a person.
func (p *Printer) Error(code, msg, action string) {
	if p.errorsAsJSON() {
		data, err := encodeJSON(ErrorResponse{Error: msg, Code: code, Action: action}, false)
		if err == nil {
			_, _ = p.streams.Err.Write(data)
			return
		}
	}
	st := p.streams.ErrStyle()
	p.Stderr(st.Failure(Clean(msg)))
	if action != "" {
		p.Stderr("  " + st.Dim("Next:") + " " + Clean(action))
	}
}

func (p *Printer) writeJSON(v any) error {
	pretty := p.streams.StdoutIsTerminal()
	data, err := encodeJSON(v, pretty)
	if err != nil {
		return fmt.Errorf("encoding the answer: %w", err)
	}
	if len(p.fields) > 0 {
		if data, err = keepFields(data, p.fields, pretty); err != nil {
			return fmt.Errorf("applying --fields: %w", err)
		}
	}
	_, err = p.streams.Out.Write(data)
	return err
}

// encodeJSON encodes v with a trailing newline. HTML characters stay as
// they are: URLs with & must read as they are.
func encodeJSON(v any, pretty bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// keepFields keeps only the named keys, in the order named, of an object
// or of each object in a list. Other values pass through.
func keepFields(data []byte, fields []string, pretty bool) ([]byte, error) {
	var list []json.RawMessage
	if json.Unmarshal(data, &list) == nil {
		out := make([]json.RawMessage, 0, len(list))
		for _, item := range list {
			kept, err := keepObjectFields(item, fields)
			if err != nil {
				return nil, err
			}
			out = append(out, kept)
		}
		return encodeJSON(out, pretty)
	}
	kept, err := keepObjectFields(data, fields)
	if err != nil {
		return nil, err
	}
	return encodeJSON(kept, pretty)
}

func keepObjectFields(data json.RawMessage, fields []string) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) != nil {
		return data, nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	n := 0
	for _, f := range fields {
		v, ok := obj[f]
		if !ok {
			continue
		}
		if n > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(f)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(v)
		n++
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// ParseFields splits a --fields value into its names.
func ParseFields(value string) []string {
	var fields []string
	for _, f := range strings.Split(value, ",") {
		if f = strings.TrimSpace(f); f != "" {
			fields = append(fields, f)
		}
	}
	return fields
}

// Values writes the bare values of one key, one per line: of the answer,
// or of each item of a list. Strings print unquoted. It is how the 3.x
// --quiet <key> flag still works.
func (p *Printer) Values(v any, key string) error {
	data, err := decode(v)
	if err != nil {
		return err
	}
	items, ok := data.([]any)
	if !ok {
		items = []any{data}
	}
	var b strings.Builder
	found := false
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		val, ok := obj[key]
		if !ok {
			continue
		}
		found = true
		switch x := val.(type) {
		case string:
			if p.streams.StdoutIsTerminal() {
				x = Clean(x)
			}
			b.WriteString(x)
		case nil:
			b.WriteString("null")
		default:
			enc, err := json.Marshal(x)
			if err != nil {
				return err
			}
			b.Write(enc)
		}
		b.WriteString("\n")
	}
	if !found && len(items) == 1 {
		return fmt.Errorf("the answer has no field %q", key)
	}
	_, err = io.WriteString(p.streams.Out, b.String())
	return err
}
