package ownerfs

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The rules for a Windows access list, apart from the calls that read one,
// so they are tested on every system.

// accessList is the owner and the access list of a folder or a file.
type accessList struct {
	owner string
	// none is true when there is no list at all, which lets everyone in.
	// That is not an empty list, which lets nobody in.
	none    bool
	entries []accessEntry
}

// accessEntry is one entry of an access list. Whether it applies to the
// folder itself or only to what is made in it does not matter here: the
// files in the folder need the same protection.
type accessEntry struct {
	kind uint8
	mask uint32
	sid  string
}

// The kinds of entry, as Windows numbers them. The conditional ones hold a
// test after the account: an entry that may let someone in counts as one
// that does.
const (
	kindAllow                 = 0
	kindDeny                  = 1
	kindDenyObject            = 6
	kindAllowConditional      = 9
	kindDenyConditional       = 10
	kindDenyObjectConditional = 12
)

const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	// sidCreatorOwner stands for whoever makes a file in the folder, and
	// sidOwnerRights for the owner, which is checked on its own.
	sidCreatorOwner = "S-1-3-0"
	sidOwnerRights  = "S-1-3-4"
)

// readRights are the rights that change nothing: read data, read extended
// attributes, execute or enter, read attributes, read the access list,
// wait on it, and the generic read and execute. Any other right counts as
// one to write, so a right not known here is refused.
const readRights = 0x1 | 0x8 | 0x20 | 0x80 | 0x20000 | 0x100000 | 0x80000000 | 0x20000000

// errNoList is for a file or a folder anyone can do anything with.
var errNoList = errors.New("it has no access list, so everyone can change it")

// foreignOwnerError is for one that belongs to the account sid, which the
// check does not trust.
type foreignOwnerError struct{ sid string }

func (e foreignOwnerError) Error() string { return "it belongs to " + e.sid }

// trusted reports whether sid may write: the user, Windows itself and its
// administrators, who can take any file over anyway.
func trusted(sid, user string) bool {
	return sid == sidSystem || sid == sidAdministrators || (user != "" && sid == user)
}

// outsiders are the accounts, besides the ones user trusts, that the list
// gives a right outside of allowed. The error is for a list that cannot be
// judged, or that is wrong as a whole.
func (l accessList) outsiders(user string, allowed uint32) ([]string, error) {
	if l.owner == "" {
		return nil, errors.New("its owner is not known")
	}
	// The owner can always change the list.
	if !trusted(l.owner, user) {
		return nil, foreignOwnerError{l.owner}
	}
	if l.none {
		return nil, errNoList
	}
	var out []string
	for _, e := range l.entries {
		switch e.kind {
		case kindDeny, kindDenyObject, kindDenyConditional, kindDenyObjectConditional:
			// It only takes rights away. What it takes is not worked out: an
			// entry that allows too much is refused all the same.
			continue
		case kindAllow, kindAllowConditional:
		default:
			return nil, fmt.Errorf("its access list has an entry of kind %d, which onecli does not know", e.kind)
		}
		if e.mask&^allowed == 0 || trusted(e.sid, user) || e.sid == sidCreatorOwner || e.sid == sidOwnerRights {
			continue
		}
		if !slices.Contains(out, e.sid) {
			out = append(out, e.sid)
		}
	}
	return out, nil
}

// writersError is the refusal of dir, which the accounts sids can write.
// names are the same accounts as a person knows them.
func writersError(dir string, sids, names []string) error {
	quoted := make([]string, len(sids))
	for i, sid := range sids {
		quoted[i] = `"*` + sid + `"`
	}
	return fmt.Errorf(`%s can be changed by %s, not only by you: run icacls "%s" /inheritance:d and then icacls "%s" /remove:g %s, or pick another directory`,
		dir, strings.Join(names, " and "), dir, dir, strings.Join(quoted, " "))
}

// ownerOnlySDDL is an access list, in the text form Windows reads, that
// lets in user, Windows itself and its administrators, and takes nothing
// from the folder above. For a folder, what is made in it gets the same.
func ownerOnlySDDL(user string, folder bool) string {
	inherit := ""
	if folder {
		inherit = "OICI"
	}
	var b strings.Builder
	b.WriteString("O:" + user + "D:P")
	for _, sid := range []string{user, sidSystem, sidAdministrators} {
		b.WriteString("(A;" + inherit + ";FA;;;" + sid + ")")
	}
	return b.String()
}
