package output

import (
	"testing"
)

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
