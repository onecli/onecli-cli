package update

import (
	"cmp"
	"errors"
	"regexp"
	"strconv"
)

// Version is a release number, major.minor.patch, as the release tags carry
// it (v3.6.0).
type Version struct {
	Major, Minor, Patch int
}

// ErrBadVersion is a version that is not major.minor.patch.
var ErrBadVersion = errors.New("not a version like 3.6.0")

// versionRE is major.minor.patch with an optional leading v. Each number has
// at most nine digits, so it always fits an int.
var versionRE = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// ParseVersion reads "3.6.0" or "v3.6.0". Anything else, a build from source
// ("dev") or a pre-release suffix included, is ErrBadVersion.
func ParseVersion(s string) (Version, error) {
	m := versionRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, ErrBadVersion
	}
	var n [3]int
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1]) // the pattern allows only digits
	}
	return Version{Major: n[0], Minor: n[1], Patch: n[2]}, nil
}

// Compare returns -1, 0 or +1 as v is older than, the same as or newer than w.
func (v Version) Compare(w Version) int {
	if c := cmp.Compare(v.Major, w.Major); c != 0 {
		return c
	}
	if c := cmp.Compare(v.Minor, w.Minor); c != 0 {
		return c
	}
	return cmp.Compare(v.Patch, w.Patch)
}

// String is the version without the v: 3.6.0.
func (v Version) String() string {
	return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
}

// tag is the release's git tag: v3.6.0.
func (v Version) tag() string { return "v" + v.String() }

// MarshalText writes the version as 3.6.0.
func (v Version) MarshalText() ([]byte, error) { return []byte(v.String()), nil }

// UnmarshalText reads a version written by MarshalText.
func (v *Version) UnmarshalText(b []byte) error {
	parsed, err := ParseVersion(string(b))
	if err != nil {
		return err
	}
	*v = parsed
	return nil
}
