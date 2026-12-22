package sessionenv

import (
	"bytes"
	"encoding/pem"
	"slices"
	"time"
)

// storeRoot is one certificate of a system's root store.
type storeRoot struct {
	der      []byte
	notAfter time.Time
	// limited is set when the root is for some usages only, usages.
	limited bool
	usages  []string
}

const (
	usageServerAuth = "1.3.6.1.5.5.7.3.1"
	usageAny        = "2.5.29.37.0"
)

// forServers reports whether the root may vouch for a TLS server.
func (r storeRoot) forServers() bool {
	return !r.limited || slices.Contains(r.usages, usageServerAuth) || slices.Contains(r.usages, usageAny)
}

// storeRootsPEM is roots as PEM, each once. Left out are the ones a client
// that reads the store would not trust for a server: expired, not for
// servers, or among distrusted. A PEM file cannot say any of that, so a
// client given one of those would trust it.
func storeRootsPEM(roots, distrusted []storeRoot, now time.Time) []byte {
	seen := map[string]bool{}
	for _, r := range distrusted {
		seen[string(r.der)] = true
	}
	var out bytes.Buffer
	for _, r := range roots {
		if seen[string(r.der)] || now.After(r.notAfter) || !r.forServers() {
			continue
		}
		seen[string(r.der)] = true
		out.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.der}))
	}
	return out.Bytes()
}
