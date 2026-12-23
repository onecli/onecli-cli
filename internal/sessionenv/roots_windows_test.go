package sessionenv

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

// This computer's own store gives roots that are in date, and no Unix
// path is tried or named.
func TestReadSystemCAsReadsTheWindowsStore(t *testing.T) {
	if len(SystemCAPaths) != 0 {
		t.Fatalf("SystemCAPaths = %q, want none", SystemCAPaths)
	}
	data, err := ReadSystemCAs()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for rest := data; ; count++ {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		// Go is stricter than Windows about what it parses.
		if c, err := x509.ParseCertificate(b.Bytes); err == nil && time.Now().After(c.NotAfter) {
			t.Errorf("an expired root was kept: %s", c.Subject)
		}
	}
	t.Logf("%d roots", count)
	if count == 0 || count != bytes.Count(data, []byte("BEGIN CERTIFICATE")) {
		t.Fatalf("%d roots decoded from %d bytes", count, len(data))
	}
	if !x509.NewCertPool().AppendCertsFromPEM(data) {
		t.Fatal("no root parses")
	}
	if strings.Contains(ErrNoSystemRoots.Error(), "/etc/") {
		t.Errorf("the error names a Unix path: %v", ErrNoSystemRoots)
	}
}
