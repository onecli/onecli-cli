package sessionenv

import (
	"encoding/pem"
	"errors"
	"testing"
	"time"
)

// Only the roots the store's own readers would trust for a server go in
// the bundle, each once and in the store's order.
func TestStoreRootsPEM(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later := now.AddDate(1, 0, 0)
	root := func(name string) storeRoot { return storeRoot{der: []byte(name), notAfter: later} }
	limited := func(name string, usages ...string) storeRoot {
		return storeRoot{der: []byte(name), notAfter: later, limited: true, usages: usages}
	}
	expired := root("expired")
	expired.notAfter = now.Add(-time.Second)
	roots := []storeRoot{
		root("public"), expired, root("company"), root("public"), root("distrusted"),
		limited("servers", "1.3.6.1.5.5.7.3.4", "1.3.6.1.5.5.7.3.1"),
		limited("mail", "1.3.6.1.5.5.7.3.4"),
		limited("any", "2.5.29.37.0"),
		limited("nothing"),
	}
	data := storeRootsPEM(roots, []storeRoot{root("distrusted")}, now)
	var got []string
	for {
		var b *pem.Block
		if b, data = pem.Decode(data); b == nil {
			break
		}
		got = append(got, string(b.Bytes))
	}
	want := []string{"public", "company", "servers", "any"}
	if len(got) != len(want) {
		t.Fatalf("roots = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("roots = %q, want %q", got, want)
		}
	}
	if len(storeRootsPEM(nil, nil, now)) != 0 {
		t.Error("an empty store gave roots")
	}
}

// Files that hold no roots never fall through to the store.
func TestReadSystemCAsUsesOnlyTheFilesWhenThereAreAny(t *testing.T) {
	withRoots(t, "/no/such/file")
	if _, err := ReadSystemCAs(); !errors.Is(err, ErrNoSystemRoots) {
		t.Fatalf("err = %v, want ErrNoSystemRoots", err)
	}
}
