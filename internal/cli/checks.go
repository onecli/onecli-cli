package cli

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// The checks on what a person or an agent types, run before any call, so a
// bad value fails with VALIDATION_ERROR and is never sent.

// labelRE is a short label the server takes, such as a provider or a kind.
var labelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// checkLabel refuses a label the server would not take. what names it in
// the error ("provider", "kind").
func checkLabel(what, label string) error {
	if label != "" && !labelRE.MatchString(label) {
		return validationErr("invalid " + what + ": use 1 to 32 lowercase letters, digits, dots, underscores or hyphens, starting with a letter or digit")
	}
	return nil
}

// checkID refuses an id that could not name one resource in a URL path.
func checkID(id string) error {
	if validate.ResourceID(id) != nil || strings.ContainsAny(id, "/\\") || len(id) > 64 {
		return validationErr("invalid resource id")
	}
	return nil
}

// textLength is the length of s as the server counts it, in UTF-16 code
// units (a JavaScript string's length): a character outside the Basic
// Multilingual Plane, such as most emoji, counts two. Every limit on a
// name or a text the server sets is checked with it.
func textLength(s string) int { return len(utf16.Encode([]rune(s))) }

// invisible are the characters besides the control ones the server takes
// in no session's or new device's name: each is drawn as nothing, or turns
// the text around it, so two names could look the same. The list is the
// server's own, and no longer.
var invisible = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x00AD, Hi: 0x00AD, Stride: 1}, // soft hyphen
		{Lo: 0x061C, Hi: 0x061C, Stride: 1}, // Arabic letter mark
		{Lo: 0x180E, Hi: 0x180E, Stride: 1}, // Mongolian vowel separator
		{Lo: 0x200B, Hi: 0x200F, Stride: 1}, // zero-width characters, direction marks
		{Lo: 0x2028, Hi: 0x202E, Stride: 1}, // line and paragraph separators, direction overrides
		{Lo: 0x2060, Hi: 0x2069, Stride: 1}, // word joiner, direction isolates
		{Lo: 0xFEFF, Hi: 0xFEFF, Stride: 1}, // byte order mark
		{Lo: 0xFFF9, Hi: 0xFFFB, Stride: 1}, // interlinear annotation marks
	},
	LatinOffset: 1,
}

// checkSessionName checks an agent session's name with the server's rule:
// optional, at most 64 characters, no control or invisible character.
func checkSessionName(name string) error {
	if name == "" {
		return nil
	}
	if strings.TrimSpace(name) == "" {
		return validationErr("invalid name: must not contain only whitespace")
	}
	if textLength(name) > 64 {
		return validationErr("invalid name: at most 64 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(invisible, r) {
			return validationErr("invalid name: at most 64 characters, and no control or invisible character")
		}
	}
	return nil
}

// checkName checks a vault's or a service's name early, with the server's
// rule: 1 to 255 characters and no control character.
func checkName(name string) error {
	if name == "" || textLength(name) > 255 {
		return validationErr("invalid name: use 1 to 255 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return validationErr("invalid name: use 1 to 255 characters, and no control character")
		}
	}
	return nil
}
