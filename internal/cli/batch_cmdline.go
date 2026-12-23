package cli

import (
	"errors"
	"strings"
)

// batchCmdLine is the cmd.exe command line that runs a .cmd or .bat file
// with args. cmd.exe reads &, | and % in an argument as its own, so text in
// a prompt could run as a command. Every argument is quoted, a quote is
// doubled, and a % is written so that no variable is read (as Rust's
// standard library does since CVE-2024-24576). A line break cannot be
// quoted and is refused.
func batchCmdLine(script string, args []string) (string, error) {
	if strings.ContainsAny(script, "\"%\r\n\x00") {
		return "", errors.New("the path of the .cmd file has a character cmd.exe cannot take safely")
	}
	var b strings.Builder
	b.WriteString(`cmd.exe /e:ON /v:OFF /d /c ""` + script + `"`)
	for _, a := range args {
		if strings.ContainsAny(a, "\r\n\x00") {
			return "", errors.New("a .cmd program cannot take an argument with a line break")
		}
		b.WriteString(` "`)
		slashes := 0
		for _, c := range a {
			switch c {
			case '\\':
				slashes++
			case '"':
				b.WriteString(strings.Repeat(`\`, slashes) + `"`)
				slashes = 0
			case '%':
				b.WriteString("%%cd:~,")
				slashes = 0
			default:
				slashes = 0
			}
			b.WriteRune(c)
		}
		b.WriteString(strings.Repeat(`\`, slashes) + `"`)
	}
	b.WriteString(`"`)
	return b.String(), nil
}
