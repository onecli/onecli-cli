//go:build !windows

package sessionenv

import "errors"

// SystemCAPaths are where the system's root certificates are looked for,
// in order. SSL_CERT_FILE is never read for this: in a shell that read
// agent.env it names the bundle itself.
var SystemCAPaths = []string{
	"/etc/ssl/cert.pem",                                 // macOS, Alpine, OpenBSD
	"/etc/ssl/certs/ca-certificates.crt",                // Debian, Ubuntu, Alpine, Arch
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", // RHEL, Fedora, CentOS (current)
	"/etc/pki/tls/certs/ca-bundle.crt",                  // RHEL, Fedora, CentOS (older)
	"/etc/ssl/ca-bundle.pem",                            // openSUSE
}

// ErrNoSystemRoots means no system root certificates were found. A bundle
// is never written without them: one with the gateway's certificate alone
// would break every client that replaces its roots with it.
var ErrNoSystemRoots = errors.New("no system root certificates found (looked in " +
	"/etc/ssl/cert.pem, /etc/ssl/certs/ca-certificates.crt and the RHEL and SUSE paths): " +
	"install the ca-certificates package")

// readStoreRoots finds nothing: the roots are in a file here.
func readStoreRoots() ([]byte, error) { return nil, ErrNoSystemRoots }
