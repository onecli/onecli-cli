package output

import (
	"encoding/json"
	"strings"
	"unicode"
)

// Clean makes text from the server safe to show in a terminal: a control
// character (an escape sequence starts with one) or a character that
// reorders text on screen is replaced by a space, so a name cannot move the
// cursor, change colours or disguise what is printed. JSON output needs
// none of this: JSON escapes them.
func Clean(s string) string {
	if strings.IndexFunc(s, unsafeRune) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unsafeRune(r) {
			return ' '
		}
		return r
	}, s)
}

func unsafeRune(r rune) bool {
	// Line and paragraph separators end a line in some terminals.
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) ||
		unicode.In(r, unicode.Zl, unicode.Zp)
}

// CleanText is Clean for text of several lines, such as a command's
// output: it keeps line breaks and tabs, and reads a CRLF line end as one
// line break. A lone carriage return, which would let a line be printed
// over, is replaced like any other control character.
func CleanText(s string) string {
	if strings.IndexFunc(s, unsafeTextRune) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unsafeTextRune(r) {
			return ' '
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}

func unsafeTextRune(r rune) bool { return r != '\n' && r != '\t' && unsafeRune(r) }

// cleaned returns a copy of v with every string in it cleaned, by way of
// its JSON, so a text view of any answer shows no server-sent escapes.
func cleaned[T any](v T) (T, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return v, err
	}
	generic, err := decode(json.RawMessage(data))
	if err != nil {
		return v, err
	}
	data, err = json.Marshal(cleanAll(generic))
	if err != nil {
		return v, err
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		return v, err
	}
	return out, nil
}

// cleanAll cleans every string, key and value, of a decoded JSON value.
func cleanAll(v any) any {
	switch x := v.(type) {
	case string:
		return Clean(x)
	case []any:
		for i := range x {
			x[i] = cleanAll(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[Clean(k)] = cleanAll(e)
		}
		return out
	}
	return v
}
