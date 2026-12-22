package ownerfs

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	me       = "S-1-5-21-1-2-3-1001"
	other    = "S-1-5-21-1-2-3-1002"
	users    = "S-1-5-32-545"
	everyone = "S-1-1-0"

	full     = 0x1f01ff
	modify   = 0x1301bf
	readExec = 0x1200a9
)

func TestOutsiders(t *testing.T) {
	mine := []accessEntry{{kindAllow, full, me}, {kindAllow, full, sidSystem}, {kindAllow, full, sidAdministrators}}
	with := func(e ...accessEntry) []accessEntry { return append(slices.Clone(mine), e...) }
	cases := []struct {
		name string
		list accessList
		// write and any are who is refused when others may read, and when
		// they may do nothing.
		write, any []string
		bad        bool
	}{
		{name: "the user, Windows and its administrators", list: accessList{owner: me, entries: mine}},
		{name: "owned by the administrators", list: accessList{owner: sidAdministrators, entries: mine}},
		{name: "an empty list lets nobody in", list: accessList{owner: me}},
		{name: "users can read", list: accessList{owner: me, entries: with(accessEntry{kindAllow, readExec, users})}, any: []string{users}},
		{name: "users can change files", list: accessList{owner: me, entries: with(accessEntry{kindAllow, modify, users})}, write: []string{users}, any: []string{users}},
		{name: "one account named twice", list: accessList{owner: me, entries: with(accessEntry{kindAllow, modify, other}, accessEntry{kindAllow, full, other})}, write: []string{other}, any: []string{other}},
		{name: "a conditional entry counts", list: accessList{owner: me, entries: with(accessEntry{kindAllowConditional, full, everyone})}, write: []string{everyone}, any: []string{everyone}},
		{name: "a deny does not make up for an allow", list: accessList{owner: me, entries: with(accessEntry{kindDeny, full, users}, accessEntry{kindAllow, modify, users})}, write: []string{users}, any: []string{users}},
		{name: "a deny alone is fine", list: accessList{owner: me, entries: with(accessEntry{kind: kindDeny, mask: full})}},
		{name: "whoever makes a file in it", list: accessList{owner: me, entries: with(accessEntry{kindAllow, full, sidCreatorOwner}, accessEntry{kindAllow, full, sidOwnerRights})}},
		{name: "another owner", list: accessList{owner: other, entries: mine}, bad: true},
		{name: "no owner", list: accessList{entries: mine}, bad: true},
		{name: "no list", list: accessList{owner: me, none: true}, bad: true},
		{name: "an entry of an unknown kind", list: accessList{owner: me, entries: with(accessEntry{kind: 5, mask: readExec})}, bad: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for allowed, want := range map[uint32][]string{readRights: tc.write, 0: tc.any} {
				got, err := tc.list.outsiders(me, allowed)
				if (err != nil) != tc.bad || !slices.Equal(got, want) {
					t.Errorf("allowed %#x: %v, %v, want %v", allowed, got, err, want)
				}
			}
		})
	}
}

// Every right that can change a folder, the files in it or its access list
// is refused on its own, and so is one Windows may add later.
func TestEachRightToWriteIsRefused(t *testing.T) {
	for name, mask := range map[string]uint32{
		"add a file": 0x2, "add a folder": 0x4, "write extended attributes": 0x10, "delete a child": 0x40,
		"write attributes": 0x100, "delete": 0x10000, "change the list": 0x40000, "take ownership": 0x80000,
		"generic all": 0x10000000, "generic write": 0x40000000, "not known": 0x200,
	} {
		list := accessList{owner: me, entries: []accessEntry{{kindAllow, readExec | mask, users}}}
		if got, err := list.outsiders(me, readRights); err != nil || len(got) != 1 {
			t.Errorf("%s: %v, %v, want a refusal", name, got, err)
		}
	}
	for _, mask := range []uint32{readExec, 0x80000000, 0x20000000} {
		list := accessList{owner: me, entries: []accessEntry{{kindAllow, mask, users}}}
		if got, err := list.outsiders(me, readRights); err != nil || len(got) != 0 {
			t.Errorf("%#x: %v, %v, want it let through", mask, got, err)
		}
	}
}

// With the user's own account not known, an entry with no account is not
// taken for theirs.
func TestAnUnknownUserIsNotTrusted(t *testing.T) {
	list := accessList{owner: sidSystem, entries: []accessEntry{{kindAllow, full, ""}}}
	if got, err := list.outsiders("", readRights); err != nil || len(got) != 1 {
		t.Fatalf("%v, %v, want a refusal", got, err)
	}
}

func TestWritersErrorNamesTheFolderAndTheFix(t *testing.T) {
	got := writersError(`C:\one cli`, []string{users, other}, []string{`BUILTIN\Users`, `PC\guest`}).Error()
	for _, want := range []string{
		`C:\one cli can be changed by BUILTIN\Users and PC\guest`,
		`icacls "C:\one cli" /inheritance:d`,
		`icacls "C:\one cli" /remove:g "*` + users + `" "*` + other + `"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
}

func TestOwnerOnlySDDL(t *testing.T) {
	if got, want := ownerOnlySDDL(me, true), "O:"+me+"D:P(A;OICI;FA;;;"+me+")(A;OICI;FA;;;S-1-5-18)(A;OICI;FA;;;S-1-5-32-544)"; got != want {
		t.Errorf("folder: %s, want %s", got, want)
	}
	if got, want := ownerOnlySDDL(me, false), "O:"+me+"D:P(A;;FA;;;"+me+")(A;;FA;;;S-1-5-18)(A;;FA;;;S-1-5-32-544)"; got != want {
		t.Errorf("file: %s, want %s", got, want)
	}
}

func TestRetry(t *testing.T) {
	errBusy, errOther := errors.New("busy"), errors.New("other")
	busy := func(err error) bool { return errors.Is(err, errBusy) }
	waits := make([]time.Duration, 3)
	cases := []struct {
		name  string
		fails []error
		want  error
		calls int
	}{
		{"works at once", nil, nil, 1},
		{"works after two tries", []error{errBusy, errBusy}, nil, 3},
		{"stays busy", []error{errBusy, errBusy, errBusy, errBusy, errBusy}, errBusy, 4},
		{"another error is not tried again", []error{errOther}, errOther, 1},
		{"another error after a busy one", []error{errBusy, errOther}, errOther, 2},
	}
	for _, tc := range cases {
		calls := 0
		err := retry(waits, busy, func() error {
			calls++
			if calls <= len(tc.fails) {
				return tc.fails[calls-1]
			}
			return nil
		})
		if !errors.Is(err, tc.want) || calls != tc.calls {
			t.Errorf("%s: %v after %d calls, want %v after %d", tc.name, err, calls, tc.want, tc.calls)
		}
	}
	var total time.Duration
	for _, w := range renameWaits {
		total += w
	}
	if total > 2*time.Second {
		t.Errorf("a file that stays open holds a command up for %s", total)
	}
}
