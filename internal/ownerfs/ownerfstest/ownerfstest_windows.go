// Package ownerfstest checks who has access to a file a test made. It does
// not use ownerfs, which is what it is there to check.
package ownerfstest

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CheckMode fails the test when an account besides the user has access to
// path (see CheckOwnerOnly). Windows keeps no mode, so mode is what the
// file has on other systems.
func CheckMode(t testing.TB, path string, _ os.FileMode) {
	t.Helper()
	if err := CheckOwnerOnly(path); err != nil {
		t.Error(err)
	}
}

// CheckOwnerOnly returns an error unless path is there and its access list
// lets in no account but this user, Windows itself and its administrators.
func CheckOwnerOnly(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	insiders := []string{user.User.Sid.String(), "S-1-5-18", "S-1-5-32-544"}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("reading the access list of %s: %w", path, err)
	}
	defer runtime.KeepAlive(sd) // the list points into it
	list, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("reading the access list of %s: %w", path, err)
	}
	if list == nil {
		return fmt.Errorf("%s has no access list, which lets everyone in", path)
	}
	for i := range uint32(list.AceCount) {
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &entry); err != nil {
			return fmt.Errorf("reading the access list of %s: %w", path, err)
		}
		account := (*windows.SID)(unsafe.Pointer(&entry.SidStart)).String()
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !slices.Contains(insiders, account) {
			return fmt.Errorf("%s has an entry for %s", path, account)
		}
	}
	return nil
}
