package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// View says how an answer reads as text. The JSON answer is the source:
// views pick keys from it, so text and JSON never disagree.
type View interface {
	text(p *Printer, v any) (string, error)
}

// Column is one value of a Table row or one line of a Detail.
type Column struct {
	// Title heads the column, or labels the line.
	Title string
	// Key is the JSON key, with dots for a nested one ("vault.name").
	Key string
	// Time shows an RFC 3339 time the way people read it ("3h ago").
	Time bool
	// Null is what a null value reads, when it means something: "none
	// (stops after 90 days unused)" for a key with no end. Unset, it
	// reads as any empty value does.
	Null string
}

// TableView shows a list as aligned columns under a header.
type TableView struct {
	columns []Column
	empty   string
	footer  func(v any, st Style) string
}

// Table returns a view of a list with these columns.
func Table(columns ...Column) TableView { return TableView{columns: columns} }

// Empty sets what an empty list says, for example how to make the first.
func (t TableView) Empty(msg string) TableView {
	t.empty = msg
	return t
}

// Footer adds lines after a table a person reads, for example the next
// command. An empty list and text to a pipe have none.
func (t TableView) Footer(fn func(v any, st Style) string) TableView {
	t.footer = fn
	return t
}

func (t TableView) text(p *Printer, v any) (string, error) {
	data, err := decode(v)
	if err != nil {
		return "", err
	}
	rows, ok := data.([]any)
	if !ok {
		return "", fmt.Errorf("a table needs a list, got %T", data)
	}
	st := p.streams.OutStyle()
	if len(rows) == 0 {
		return st.Dim(t.empty), nil
	}
	cells := make([][]string, 0, len(rows))
	for _, row := range rows {
		line := make([]string, len(t.columns))
		for i, c := range t.columns {
			line[i] = p.cell(lookup(row, c.Key), c)
		}
		cells = append(cells, line)
	}
	if !p.streams.StdoutIsTerminal() {
		// Text to a pipe (--json=false): tab-separated, no header, like
		// other tools, so cut and awk read it.
		var b strings.Builder
		for _, line := range cells {
			b.WriteString(strings.Join(line, "\t") + "\n")
		}
		return b.String(), nil
	}
	widths := make([]int, len(t.columns))
	for i, c := range t.columns {
		widths[i] = utf8.RuneCountInString(c.Title)
		for _, line := range cells {
			widths[i] = max(widths[i], utf8.RuneCountInString(line[i]))
		}
	}
	var b strings.Builder
	head := make([]string, len(t.columns))
	for i, c := range t.columns {
		head[i] = pad(strings.ToUpper(c.Title), widths[i], i == len(t.columns)-1)
	}
	b.WriteString(st.Dim(strings.Join(head, "  ")) + "\n")
	for _, line := range cells {
		for i := range line {
			cell := pad(line[i], widths[i], i == len(line)-1)
			if line[i] == emptyCell {
				cell = st.Dim(cell)
			}
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(cell)
		}
		b.WriteString("\n")
	}
	b.WriteString(footerText(t.footer, v, st))
	return b.String(), nil
}

// footerText is what footer adds after the lines of v: a blank line, then
// its text. A view with no footer, or one with nothing to say, adds nothing.
func footerText(footer func(v any, st Style) string, v any, st Style) string {
	if footer == nil {
		return ""
	}
	if extra := footer(v, st); extra != "" {
		return "\n" + extra
	}
	return ""
}

// DetailView shows one object as aligned "label  value" lines.
type DetailView struct {
	columns []Column
	footer  func(v any, st Style) string
}

// Detail returns a view of one object with these lines.
func Detail(lines ...Column) DetailView { return DetailView{columns: lines} }

// Footer adds lines after the details, for example the next command.
func (d DetailView) Footer(fn func(v any, st Style) string) DetailView {
	d.footer = fn
	return d
}

func (d DetailView) text(p *Printer, v any) (string, error) {
	data, err := decode(v)
	if err != nil {
		return "", err
	}
	st := p.streams.OutStyle()
	width := 0
	for _, c := range d.columns {
		width = max(width, utf8.RuneCountInString(c.Title))
	}
	var b strings.Builder
	for _, c := range d.columns {
		value := p.cell(lookup(data, c.Key), c)
		if value == emptyCell {
			value = st.Dim(value)
		}
		b.WriteString(st.Dim(pad(c.Title, width, false)) + "  " + value + "\n")
	}
	b.WriteString(footerText(d.footer, v, st))
	return b.String(), nil
}

type messageView[T any] struct{ fn func(T, Style) string }

// Message returns a view that writes its own text from the answer.
func Message[T any](fn func(T, Style) string) View { return messageView[T]{fn: fn} }

func (m messageView[T]) text(p *Printer, v any) (string, error) {
	t, ok := v.(T)
	if !ok {
		return "", fmt.Errorf("a message view of %T cannot show %T", *new(T), v)
	}
	t, err := cleaned(t)
	if err != nil {
		return "", err
	}
	return m.fn(t, p.streams.OutStyle()), nil
}

// emptyCell stands for a value that is not set.
const emptyCell = "-"

// cell turns one JSON value into the text a person reads.
func (p *Printer) cell(v any, c Column) string {
	switch x := v.(type) {
	case nil:
		if c.Null != "" {
			return c.Null
		}
		return emptyCell
	case string:
		if x == "" {
			return emptyCell
		}
		if c.Time {
			return Ago(x, p.now())
		}
		return Clean(x)
	case bool:
		if x {
			return "yes"
		}
		return "no"
	case json.Number:
		return x.String()
	case []any:
		if len(x) == 0 {
			return emptyCell
		}
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = p.cell(e, Column{})
		}
		return strings.Join(parts, ", ")
	default:
		data, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(data)
	}
}

// decode turns v into the generic shape of its JSON: maps, lists, strings,
// json.Number, bools and nils.
func decode(v any) (any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// lookup reads a dotted key from a decoded object.
func lookup(v any, key string) any {
	for part := range strings.SplitSeq(key, ".") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[part]
	}
	return v
}

func pad(s string, width int, last bool) string {
	if last {
		return s
	}
	if n := utf8.RuneCountInString(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}
