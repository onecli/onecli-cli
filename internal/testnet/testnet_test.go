package testnet

import (
	"net"
	"strings"
	"testing"
)

// The guard refuses to ask a name server and counts each try. Tests that
// must look no name up rest on this count, so it is tested itself. The
// name is one that can never exist, and it is never sent anywhere.
func TestALookupIsRefusedAndCounted(t *testing.T) {
	if err := LoopbackOnly(); err != nil {
		t.Fatal(err)
	}
	before := Lookups()
	_, err := net.DefaultResolver.LookupHost(t.Context(), "gateway.onecli.invalid")
	if err == nil || !strings.Contains(err.Error(), Refusal) {
		t.Fatalf("the lookup was not refused by the guard: %v", err)
	}
	if n := Lookups() - before; n < 1 {
		t.Fatal("the lookup was not counted")
	}
}
