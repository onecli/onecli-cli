package update

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// keyFiles are the public keys a release's checksums.txt may be signed with,
// one PEM file each. release-1 signs the releases; release-2 is kept
// offline, so a lost or leaked release-1 can be replaced by a release that
// release-2 signs.
//
//go:embed keys/*.pem
var keyFiles embed.FS

// releaseKeys reads the embedded public keys.
func releaseKeys() ([]ed25519.PublicKey, error) {
	return parseKeys(keyFiles)
}

// parseKeys reads every PEM file in fsys as an Ed25519 public key.
func parseKeys(fsys fs.FS) ([]ed25519.PublicKey, error) {
	names, err := fs.Glob(fsys, "keys/*.pem")
	if err != nil {
		return nil, err
	}
	keys := make([]ed25519.PublicKey, 0, len(names))
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		block, _ := pem.Decode(data)
		if block == nil || block.Type != "PUBLIC KEY" {
			return nil, fmt.Errorf("%s: not a PEM public key", name)
		}
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		key, ok := pub.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("%s: not an Ed25519 key", name)
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("no release key")
	}
	return keys, nil
}

// verifySignature checks that sig is one of keys' signature of checksums.
func verifySignature(checksums, sig []byte, keys []ed25519.PublicKey) error {
	if len(sig) == ed25519.SignatureSize {
		for _, key := range keys {
			if ed25519.Verify(key, checksums, sig) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: checksums.txt is not signed by a OneCLI release key", ErrVerify)
}

// checksumOf finds name's SHA-256 in a checksums.txt: one "<hex>  <name>"
// line per file, as sha256sum writes it (a * before the name marks binary
// mode).
func checksumOf(checksums []byte, name string) ([]byte, error) {
	sc := bufio.NewScanner(bytes.NewReader(checksums))
	for sc.Scan() {
		sum, file, ok := strings.Cut(sc.Text(), " ")
		if !ok || strings.TrimPrefix(strings.TrimLeft(file, " "), "*") != name {
			continue
		}
		digest, err := hex.DecodeString(sum)
		if err != nil || len(digest) != 32 {
			return nil, fmt.Errorf("%w: checksums.txt has a bad line for %s", ErrVerify, name)
		}
		return digest, nil
	}
	return nil, fmt.Errorf("%w: checksums.txt does not list %s", ErrVerify, name)
}
