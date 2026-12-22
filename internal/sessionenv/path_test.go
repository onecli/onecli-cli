package sessionenv

import "testing"

// The rule for each system is tested on every system.
func TestSafePath(t *testing.T) {
	cases := []struct {
		path          string
		unix, windows bool
	}{
		{"/home/dana/.config/onecli", true, true},
		{`C:\Users\dana\.config\onecli`, false, true},
		{`c:/Users/dana`, false, true},
		{`C:\Users\Dana Levi דנה\.config\onecli`, false, true},
		{`C:\Users\RUNNER~1\Temp`, false, true},
		{`C:\Users\José (work) & co\x`, false, true},
		{`\\server\share\Dana Levi`, false, true},
		{"", false, false},
		{`C:\it's`, false, false},
		{`C:\a"b`, false, false},
		{"C:\\a`b", false, false},
		// PowerShell takes the curly quotes for plain ones.
		{"C:\\a\u2018b", false, false},
		{"C:\\a\u2019b", false, false},
		{"C:\\a\u201ab", false, false},
		{"C:\\a\u201bb", false, false},
		{"C:\\a\u201cb", false, false},
		{"C:\\a\u201db", false, false},
		{"C:\\a\u201eb", false, false},
		{"C:\\a\nb", false, false},
		{"C:\\a\rb", false, false},
		{"C:\\a\x00b", false, false},
		{"C:\\a\x7fb", false, false},
		{"C:\\a\u0085b", false, false},
		{"C:\\a\u2028b", false, false},
		{"C:\\a\u202eb", false, false},
		{"C:\\a\xffb", false, false},
		{`C:\a:hidden`, false, false},
		{`1:\a`, false, false},
		{`C:\a|b`, false, false},
		{"/opt/one cli", false, true},
		{"/opt/a\n", false, false},
	}
	for _, tc := range cases {
		if got := safeUnixPath(tc.path); got != tc.unix {
			t.Errorf("safeUnixPath(%q) = %v, want %v", tc.path, got, tc.unix)
		}
		if got := safeWindowsPath(tc.path); got != tc.windows {
			t.Errorf("safeWindowsPath(%q) = %v, want %v", tc.path, got, tc.windows)
		}
	}
}
