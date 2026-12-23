package sessionenv

import (
	"bytes"
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SystemCAPaths is empty: Windows keeps its roots in a store, not a file
// (see readStoreRoots). The Unix paths must not be tried: they would name
// folders under C:\ that any user of the computer can make. A test sets it
// to read a file in place of the store.
var SystemCAPaths []string

// ErrNoSystemRoots means no system root certificates were found. A bundle
// is never written without them: one with the gateway's certificate alone
// would break every client that replaces its roots with it.
var ErrNoSystemRoots = errors.New("no system root certificates found in the Windows certificate store " +
	"(Trusted Root Certification Authorities): run certmgr.msc to see it, " +
	"and ask whoever manages this computer if it is empty")

var procCertGetEnhancedKeyUsage = windows.NewLazySystemDLL("crypt32.dll").NewProc("CertGetEnhancedKeyUsage")

// readStoreRoots reads the roots this user trusts for servers, a company's
// own included: ROOT also shows what the computer and its group policy
// trust. The store is only read, never changed.
func readStoreRoots() ([]byte, error) {
	roots, err := readStore("ROOT")
	if err != nil {
		return nil, err
	}
	// A certificate here is refused even when it is in ROOT too.
	distrusted, err := readStore("Disallowed")
	if err != nil {
		return nil, err
	}
	data := storeRootsPEM(roots, distrusted, time.Now())
	if len(data) == 0 {
		return nil, ErrNoSystemRoots
	}
	return data, nil
}

// readStore copies out every certificate of this user's store name.
func readStore(name string) ([]storeRoot, error) {
	name16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	store, err := windows.CertOpenSystemStore(0, name16)
	if err != nil {
		return nil, fmt.Errorf("opening the Windows certificate store %s: %w", name, err)
	}
	defer func() { _ = windows.CertCloseStore(store, 0) }()
	var out []storeRoot
	var c *windows.CertContext
	for {
		// Each call frees the certificate it is given.
		c, err = windows.CertEnumCertificatesInStore(store, c)
		if c == nil {
			break
		}
		r := storeRoot{
			der:      bytes.Clone(unsafe.Slice(c.EncodedCert, c.Length)),
			notAfter: time.Unix(0, c.CertInfo.NotAfter.Nanoseconds()),
		}
		r.usages, r.limited = certUsages(c)
		out = append(out, r)
	}
	// The end of the store is an error too.
	if err != nil && !isNotFound(err) && !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("reading the Windows certificate store %s: %w", name, err)
	}
	return out, nil
}

// certUsages are the usages c is for, by its own list and by the one
// Windows keeps with it. limited is false when neither exists: c is for
// any. When they cannot be read, c is taken as for none.
func certUsages(c *windows.CertContext) (usages []string, limited bool) {
	var size uint32
	ok, _, _ := procCertGetEnhancedKeyUsage.Call(uintptr(unsafe.Pointer(c)), 0, 0, uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size < uint32(unsafe.Sizeof(windows.CertEnhKeyUsage{})) {
		return nil, true
	}
	// In words, so the struct at its start is aligned.
	buf := make([]uint64, (size+7)/8)
	list := (*windows.CertEnhKeyUsage)(unsafe.Pointer(&buf[0]))
	ok, _, err := procCertGetEnhancedKeyUsage.Call(uintptr(unsafe.Pointer(c)), 0,
		uintptr(unsafe.Pointer(list)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return nil, true
	}
	if list.Length == 0 {
		// An empty list is for any usage with this error, for none without.
		return nil, !isNotFound(err)
	}
	for _, p := range unsafe.Slice(list.UsageIdentifiers, list.Length) {
		usages = append(usages, windows.BytePtrToString(p))
	}
	return usages, true
}

func isNotFound(err error) bool {
	return errors.Is(err, windows.Errno(windows.CRYPT_E_NOT_FOUND))
}
