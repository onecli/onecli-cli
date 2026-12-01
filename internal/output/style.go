package output

import (
	"fmt"
	"time"
)

// Style adds colour to text bound for a terminal. Its zero value adds none.
type Style struct{ color bool }

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

func (s Style) wrap(code, text string) string {
	if !s.color || text == "" {
		return text
	}
	return code + text + ansiReset
}

// Bold is for headings.
func (s Style) Bold(text string) string { return s.wrap(ansiBold, text) }

// Dim is for what matters least: empty values, hints.
func (s Style) Dim(text string) string { return s.wrap(ansiDim, text) }

// Cyan is for commands to type.
func (s Style) Cyan(text string) string { return s.wrap(ansiCyan, text) }

// Green is for what worked.
func (s Style) Green(text string) string { return s.wrap(ansiGreen, text) }

// Yellow is for warnings.
func (s Style) Yellow(text string) string { return s.wrap(ansiYellow, text) }

// Red is for failures.
func (s Style) Red(text string) string { return s.wrap(ansiRed, text) }

// Success marks a line that reports a change that worked.
func (s Style) Success(text string) string { return s.Green("✓") + " " + text }

// Failure marks a line that reports an error.
func (s Style) Failure(text string) string { return s.Red("✗") + " " + text }

// Warning marks a line that reports a warning.
func (s Style) Warning(text string) string { return s.Yellow("!") + " " + text }

// Ago says how long ago (or how far ahead) an RFC 3339 time is, the way
// people read it: "5m ago", "in 14m", "3d ago". Past a month it gives the
// date. A value that is not a time is returned as it is.
func Ago(value string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	d := now.Sub(t)
	future := d < 0
	if future {
		d = -d
	}
	var span string
	switch {
	case d < time.Minute:
		if future {
			return "in a moment"
		}
		return "just now"
	case d < time.Hour:
		span = fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		span = fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 30*24*time.Hour:
		span = fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	default:
		return t.In(now.Location()).Format("2006-01-02")
	}
	if future {
		return "in " + span
	}
	return span + " ago"
}
