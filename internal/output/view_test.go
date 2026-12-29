package output

import (
	"strings"
	"testing"
)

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

// A table's footer follows the rows a person reads, after a blank line.
// An empty list, a footer with nothing to say and text to a pipe have none.
func TestTableFooter(t *testing.T) {
	footed := rowsTable.Footer(func(v any, _ Style) string {
		if rows, _ := v.([]row); len(rows) > 1 {
			return ""
		}
		return "Next: onecli go\n"
	})
	one := []row{{ID: "1", Name: "Prod"}}
	for _, tc := range []struct {
		name   string
		rows   []row
		outTTY bool
		footer bool
	}{
		{"rows at a terminal", one, true, true},
		{"a footer with nothing to say", append(one, one...), true, false},
		{"an empty list", []row{}, true, false},
		{"text to a pipe", one, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, out, _ := printer(ModeText, nil, tc.outTTY, true)
			if err := p.Print(tc.rows, footed); err != nil {
				t.Fatal(err)
			}
			if got := strings.HasSuffix(out.String(), "\n\nNext: onecli go\n"); got != tc.footer {
				t.Errorf("footer shown: %v, want %v:\n%q", got, tc.footer, out.String())
			}
			if strings.Count(out.String(), "Next:") > 1 {
				t.Errorf("the footer is there twice:\n%q", out.String())
			}
		})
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
