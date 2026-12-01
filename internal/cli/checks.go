package cli

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/onecli/onecli-cli/v4/internal/validate"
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

// checkIDs checks every id given.
func checkIDs(ids ...string) error {
	for _, id := range ids {
		if err := checkID(id); err != nil {
			return err
		}
	}
	return nil
}

// validName checks an agent's or a token's name: optional, at most 64
// characters, no quote, backslash or control character.
func validName(name string) error {
	if name == "" {
		return nil
	}
	if strings.TrimSpace(name) == "" {
		return validationErr("invalid name: must not contain only whitespace")
	}
	if len([]rune(name)) > 64 {
		return validationErr("invalid name: at most 64 characters")
	}
	if strings.ContainsAny(name, "\"\\\t\n\r") {
		return validationErr("invalid name: it cannot hold a quote, a backslash or a control character")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return validationErr("invalid name: no control characters")
		}
	}
	return nil
}

// checkVaultName applies the server's rule early: 1 to 255 characters and
// no control character.
func checkVaultName(name string) error {
	if name == "" || len([]rune(name)) > 255 {
		return validationErr("invalid name: use 1 to 255 characters")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return validationErr("invalid name: no control characters")
		}
	}
	return nil
}
