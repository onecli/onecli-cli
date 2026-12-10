package cli

import (
	"strings"
	"testing"
)

// A limit is counted as the server counts it, in UTF-16 code units: an
// emoji is two, so a name of 32 emoji is at the limit of 64 and one more
// is past it, though both are far under 64 characters.
func TestTextLengthCountsAsTheServerDoes(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want int
	}{
		{name: "ascii", text: "ci-runner", want: 9},
		{name: "a letter with an accent", text: "café", want: 4},
		{name: "an emoji", text: "🚀", want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := textLength(tc.text); got != tc.want {
				t.Fatalf("textLength(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}
	if err := checkIdentityName(strings.Repeat("🚀", 32)); err != nil {
		t.Fatalf("a name of 32 emoji is at the limit: %v", err)
	}
	if err := checkIdentityName(strings.Repeat("🚀", 33)); err == nil {
		t.Fatal("a name of 33 emoji, 66 units, was taken")
	}
	if err := checkDescription(strings.Repeat("🚀", 101)); err == nil {
		t.Fatal("a description of 101 emoji, 202 units, was taken")
	}
}
