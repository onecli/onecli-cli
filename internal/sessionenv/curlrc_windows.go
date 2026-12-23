package sessionenv

import "golang.org/x/sys/windows"

// plainPath is a name for the existing file or folder path that curl opens
// whichever way it was built: some builds read their config as UTF-8 and
// some in the computer's own character set. A path with other than plain
// ASCII letters becomes its short name (C:\Users\JRGEN~1). Where the disk
// keeps no short names it stays as it is, in UTF-8.
func plainPath(path string) string {
	if isASCII(path) {
		return path
	}
	long, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(long, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		return path
	}
	if short := windows.UTF16ToString(buf[:n]); isASCII(short) {
		return short
	}
	return path
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
