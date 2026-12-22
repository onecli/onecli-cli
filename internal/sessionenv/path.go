package sessionenv

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

var unixPathRE = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// safePath reports whether path can be written in agent.env as it is.
func safePath(path string) bool {
	if runtime.GOOS == "windows" {
		return safeWindowsPath(path)
	}
	return safeUnixPath(path)
}

func safeUnixPath(path string) bool { return unixPathRE.MatchString(filepath.ToSlash(path)) }

// safeWindowsPath takes what a home folder on Windows can hold: a drive
// letter, backslashes, spaces and letters of any language. It refuses every
// quote, since the path is written inside quotes and PowerShell ends a text
// at a curly quote too, characters that do not print, and the ones Windows
// itself takes in no name. A colon goes after the drive letter only:
// elsewhere it names a hidden part of a file.
func safeWindowsPath(path string) bool {
	if path == "" || !utf8.ValidString(path) {
		return false
	}
	if len(path) >= 2 && path[1] == ':' && (path[0]|0x20 >= 'a' && path[0]|0x20 <= 'z') {
		path = path[2:]
	}
	return !strings.ContainsFunc(path, func(r rune) bool {
		return !unicode.IsPrint(r) || unicode.Is(unicode.Quotation_Mark, r) || strings.ContainsRune("`:<>|*?", r)
	})
}
