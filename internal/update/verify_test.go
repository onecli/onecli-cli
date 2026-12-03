package update

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"slices"
	"testing"
	"testing/fstest"
)

// The release keys ship in the binary: they must parse, both of them, or
// no update could ever be installed.
func TestReleaseKeysParse(t *testing.T) {
	t.Parallel()
	keys, err := releaseKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("%d release keys, want the signing key and its offline backup", len(keys))
	}
}

func TestParseKeysRefusesWhatIsNotAnEd25519Key(t *testing.T) {
	t.Parallel()
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
	for name, data := range map[string]string{
		"not PEM":       "hello",
		"a certificate": "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
		"bad DER":       "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n",
		"an ECDSA key":  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: ecDER})),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseKeys(fstest.MapFS{"keys/a.pem": {Data: []byte(data)}}); err == nil {
				t.Fatal("parsed")
			}
		})
	}
	if _, err := parseKeys(fstest.MapFS{}); err == nil {
		t.Fatal("no key at all parsed")
	}
}

func TestVerifySignature(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	sums := []byte("abc  onecli_3.6.0_linux_amd64.tar.gz\n")
	sig := ed25519.Sign(priv, sums)

	if err := verifySignature(sums, sig, []ed25519.PublicKey{other, pub}); err != nil {
		t.Fatalf("signed by the second trusted key: %v", err)
	}
	for name, c := range map[string]struct {
		sums, sig []byte
	}{
		"untrusted key":   {sums, ed25519.Sign(otherPriv, sums)},
		"changed file":    {append([]byte("x"), sums...), sig},
		"short signature": {sums, sig[:10]},
		"no signature":    {sums, nil},
	} {
		t.Run(name, func(t *testing.T) {
			keys := []ed25519.PublicKey{pub}
			if err := verifySignature(c.sums, c.sig, keys); !errors.Is(err, ErrVerify) {
				t.Fatalf("err = %v, want ErrVerify", err)
			}
		})
	}
}

func TestChecksumOf(t *testing.T) {
	t.Parallel()
	const a = "3d71922a80db6df2ef3112192004a92067ec49d85e6bde514e5c9fee51da4726"
	const b = "77f92f35cf6e29e92ff33be3e4858d2c5b84c55df89c4278b9fc67563d9f226a"
	sums := []byte(a + "  onecli_3.6.0_darwin_amd64.tar.gz\n" + b + " *onecli_3.6.0_darwin_arm64.tar.gz\n")
	for name, want := range map[string]string{
		"onecli_3.6.0_darwin_amd64.tar.gz": a,
		"onecli_3.6.0_darwin_arm64.tar.gz": b,
	} {
		got, err := checksumOf(sums, name)
		if err != nil || hex.EncodeToString(got) != want {
			t.Fatalf("%s: %x, %v; want %s", name, got, err, want)
		}
	}
	for name, file := range map[string]string{
		"not listed":     "onecli_3.6.0_linux_amd64.tar.gz",
		"a name's tail":  "darwin_amd64.tar.gz",
		"short checksum": "short",
	} {
		t.Run(name, func(t *testing.T) {
			bad := slices.Concat(sums, []byte("abcd  short\n"))
			if _, err := checksumOf(bad, file); !errors.Is(err, ErrVerify) {
				t.Fatalf("err = %v, want ErrVerify", err)
			}
		})
	}
}
