//go:build windows

package ownerfs

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// EnsureDir makes dir if missing, for this user alone, and refuses an
// existing dir (or a link to one) that belongs to another account, that
// another account can write, or whose access list cannot be read. Windows
// itself and its administrators may write it.
func EnsureDir(dir string) error {
	st, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := makeDirs(dir); err != nil {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
		st, err = os.Stat(dir)
	}
	if err != nil {
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	// A new folder is checked too: a disk that keeps no access lists (FAT)
	// makes it without one and reports no error.
	return checkAccess(dir, readRights)
}

// OnlyOwnerWrites reports whether dir exists and passes the check of
// EnsureDir.
func OnlyOwnerWrites(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir() && checkAccess(dir, readRights) == nil
}

// TightenDir makes dir for this user alone, and tightens one that is there
// and lets another account in. One that belongs to another account is
// refused.
func TightenDir(dir string) error {
	if err := makeDirs(dir); err != nil {
		return err
	}
	user, err := currentUser()
	if err != nil {
		return err
	}
	list, err := readPath(dir)
	if err != nil {
		return err
	}
	out, err := list.outsiders(user, 0)
	if err == nil && len(out) == 0 {
		return nil
	}
	if err != nil && !errors.Is(err, errNoList) {
		return refusal(dir, err)
	}
	sd, err := windows.SecurityDescriptorFromString(ownerOnlySDDL(user, true))
	if err != nil {
		return fmt.Errorf("building the access list for %s: %w", dir, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("building the access list for %s: %w", dir, err)
	}
	// By name, not by handle: this form also takes the entries that came
	// from this folder off the files already in it.
	err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	runtime.KeepAlive(sd)
	if err != nil {
		return fmt.Errorf("setting the access list of %s: %w", dir, err)
	}
	return checkAccess(dir, 0)
}

// MkdirTemp makes a folder with a new name that starts with prefix in the
// system's temporary folder, for this user alone even where that folder is
// shared.
func MkdirTemp(prefix string) (string, error) {
	dir := filepath.Join(os.TempDir(), prefix+rand.Text())
	if err := EnsureDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// CreateNew makes the file path for writing, and fails when anything is
// there, a link too. With a mode that gives group and others nothing it is
// for this user alone from the start. With any other mode it gets the
// access list files in its folder get.
func CreateNew(path string, mode os.FileMode) (*os.File, error) {
	if mode&0o077 != 0 {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	sa, err := ownerOnlyAttributes(false)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, sa, windows.CREATE_NEW,
		// Without the second flag a link here would be written through.
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(h), path)
	// Nothing secret is in the file yet. A disk that keeps no access lists
	// made it without one and reported no error.
	if err := checkHandle(path, h, 0); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return f, nil
}

// CreateTemp makes a file in dir with a new name that starts with prefix,
// for this user alone.
func CreateTemp(dir, prefix string) (*os.File, error) {
	return CreateNew(filepath.Join(dir, prefix+rand.Text()), 0o600)
}

// Rename puts the file from in the place of to, and tries again for about
// a second while another process has either open.
func Rename(from, to string) error {
	return retry(renameWaits, inUse, func() error { return os.Rename(from, to) })
}

// Remove deletes the file path, and tries again as Rename does.
func Remove(path string) error {
	return retry(renameWaits, inUse, func() error { return os.Remove(path) })
}

// inUse reports whether err is one Windows gives for a file that is open
// elsewhere. Replacing an open file gives "access denied", the same as a
// real refusal, so that one is tried again too.
func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

// makeDirs makes dir and each missing folder above it, for this user
// alone. One that is there stays as it is.
func makeDirs(dir string) error {
	st, err := os.Stat(dir)
	if err == nil {
		if !st.IsDir() {
			return fmt.Errorf("%s is not a directory", dir)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := makeDirs(parent); err != nil {
			return err
		}
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	sa, err := ownerOnlyAttributes(true)
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		// Another onecli may have made it since.
		if st, statErr := os.Stat(dir); statErr == nil && st.IsDir() {
			return nil
		}
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return nil
}

// ownerOnlyAttributes are the attributes a file or a folder is made with
// so that it is for this user alone from the start.
func ownerOnlyAttributes(folder bool) (*windows.SecurityAttributes, error) {
	user, err := currentUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(ownerOnlySDDL(user, folder))
	if err != nil {
		return nil, fmt.Errorf("building an access list: %w", err)
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

// currentUser is the account this process runs as.
func currentUser() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("finding the Windows account onecli runs as: %w", err)
	}
	sid := u.User.Sid.String()
	if sid == "" {
		return "", errors.New("finding the Windows account onecli runs as: it has no id")
	}
	return sid, nil
}

// checkAccess refuses path when an account besides this user, Windows
// itself and its administrators has a right on it outside of allowed, or
// when that cannot be told.
func checkAccess(path string, allowed uint32) error {
	h, err := openToRead(path)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return checkHandle(path, h, allowed)
}

func checkHandle(path string, h windows.Handle, allowed uint32) error {
	user, err := currentUser()
	if err != nil {
		return err
	}
	list, err := readHandle(path, h)
	if err != nil {
		return err
	}
	out, err := list.outsiders(user, allowed)
	if err != nil {
		return refusal(path, err)
	}
	if len(out) == 0 {
		return nil
	}
	names := make([]string, len(out))
	for i, sid := range out {
		names[i] = accountName(sid)
	}
	if allowed == 0 {
		return fmt.Errorf("%s is open to %q, not only to you, and its access list could not be tightened", path, names)
	}
	return writersError(path, out, names)
}

// refusal is the error for a folder or a file whose list is wrong as a
// whole or cannot be judged.
func refusal(path string, err error) error {
	if foreign, ok := errors.AsType[foreignOwnerError](err); ok {
		return fmt.Errorf("%s belongs to %s, not to you: pick another directory", path, accountName(foreign.sid))
	}
	return fmt.Errorf("cannot trust %s: %w. Pick another directory", path, err)
}

// accountName is the name of the account sid, or sid when it has none here.
func accountName(sid string) string {
	id, err := windows.StringToSid(sid)
	if err != nil {
		return sid
	}
	name, domain, _, err := id.LookupAccount("")
	if err != nil || name == "" {
		return sid
	}
	if domain == "" {
		return name
	}
	return domain + `\` + name
}

// openToRead opens path, or what it links to, only to read its owner and
// access list.
func openToRead(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, unreadable(path, err)
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		// A folder opens only with this flag.
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, unreadable(path, err)
	}
	return h, nil
}

func unreadable(path string, err error) error {
	return fmt.Errorf("cannot read who has access to %s: %w. Pick another directory", path, err)
}

func readPath(path string) (accessList, error) {
	h, err := openToRead(path)
	if err != nil {
		return accessList{}, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return readHandle(path, h)
}

// readHandle reads the owner and the access list of path, open as h.
func readHandle(path string, h windows.Handle) (accessList, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return accessList{}, unreadable(path, err)
	}
	// owner, dacl and the entries point into sd.
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil {
		return accessList{}, unreadable(path, err)
	}
	if owner == nil {
		return accessList{}, unreadable(path, errors.New("it has no owner"))
	}
	list := accessList{owner: owner.String()}
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || (err == nil && dacl == nil) {
		list.none = true
		return list, nil
	}
	if err != nil {
		return accessList{}, unreadable(path, err)
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return accessList{}, unreadable(path, err)
		}
		e := accessEntry{kind: ace.Header.AceType, mask: uint32(ace.Mask)}
		// Only these kinds hold the account right after the mask.
		if e.kind == kindAllow || e.kind == kindAllowConditional {
			e.sid = (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		}
		list.entries = append(list.entries, e)
	}
	return list, nil
}
