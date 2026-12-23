package sessionenv

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCurlrcText(t *testing.T) {
	got := curlrcText(`C:\Users\Jörg "J" Müller\_curlrc`, `C:\Users\new user\.onecli\ca-bundle.pem`)
	want := "# Written by onecli, for the commands it starts.\n" +
		`config = "C:\\Users\\Jörg \"J\" Müller\\_curlrc"` + "\n" +
		`cacert = "C:\\Users\\new user\\.onecli\\ca-bundle.pem"` + "\n" +
		"ssl-revoke-best-effort\n"
	if got != want {
		t.Errorf("config =\n%s\nwant\n%s", got, want)
	}
	if got := curlrcText("", "/b.pem"); strings.Contains(got, "config") {
		t.Errorf("a config line with no user's file:\n%s", got)
	}
	// A path can add no line of its own, and reads back as it was.
	path := "/a\ninsecure\r\t\v\\n\"b"
	text := curlrcText(path, "/b.pem")
	if strings.Contains(text, "\ninsecure") {
		t.Errorf("a path added a line:\n%s", text)
	}
	if got := namedCurlConfig(strings.TrimPrefix(text, curlrcHeader)); got != path {
		t.Errorf("read back %q, want %q", got, path)
	}
}

func writeTestFile(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func getenvOf(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

// The user's file is the one curl would read: each place added here comes
// before the ones added so far.
func TestUserCurlConfigFollowsCurlsOrder(t *testing.T) {
	root := t.TempDir()
	env := map[string]string{}
	if got := userCurlConfig("", getenvOf(env)); got != "" {
		t.Fatalf("found %q with nothing set", got)
	}
	for _, name := range []string{"CURL_HOME", "HOME", "USERPROFILE", "APPDATA"} {
		env[name] = filepath.Join(root, name)
	}
	put := func(name string) string {
		return plainPath(writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), "silent\n"))
	}
	for _, name := range []string{
		"CURL_HOME/.config/curlrc", "USERPROFILE/Application Data/.curlrc",
		"APPDATA/.curlrc", "USERPROFILE/_curlrc", "USERPROFILE/.curlrc", "HOME/.curlrc",
		"CURL_HOME/_curlrc", "CURL_HOME/.curlrc",
	} {
		want := put(name)
		if got := userCurlConfig("", getenvOf(env)); got != want {
			t.Errorf("found %q, want %q", got, want)
		}
	}
}

// curl looks for a file named curlrc, with no dot, in one folder only. Once
// it has, it looks for no _curlrc.
func TestUserCurlConfigSkipsWhatCurlSkips(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"config/.config/curlrc", "under/_curlrc", "xdg/curlrc"} {
		writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), "silent\n")
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"in .config", map[string]string{"HOME": "config"}, "config/.config/curlrc"},
		{"in .config, with CURL_HOME set", map[string]string{"HOME": "config", CurlHomeVar: "empty"}, ""},
		{"in .config, with XDG_CONFIG_HOME set", map[string]string{"HOME": "config", "XDG_CONFIG_HOME": "empty"}, ""},
		{"with an underscore", map[string]string{"HOME": "under"}, "under/_curlrc"},
		{"with an underscore, with XDG_CONFIG_HOME set", map[string]string{"HOME": "under", "XDG_CONFIG_HOME": "empty"}, ""},
		{"in XDG_CONFIG_HOME", map[string]string{"HOME": "under", "XDG_CONFIG_HOME": "xdg"}, "xdg/curlrc"},
	} {
		env, want := map[string]string{}, ""
		for key, folder := range tc.env {
			env[key] = filepath.Join(root, folder)
		}
		if tc.want != "" {
			want = plainPath(filepath.Join(root, filepath.FromSlash(tc.want)))
		}
		if got := userCurlConfig("", getenvOf(env)); got != want {
			t.Errorf("%s: found %q, want %q", tc.name, got, want)
		}
	}
}

// A command started inside another gets the user's own file again, never
// ours, which would read itself without end.
func TestWriteCurlConfigInsideAnother(t *testing.T) {
	root := t.TempDir()
	user := writeTestFile(t, filepath.Join(root, "own", curlrcName), "silent\n")
	env := map[string]string{CurlHomeVar: filepath.Dir(user)}
	write := func(folder string) string {
		t.Helper()
		bundle := writeTestFile(t, filepath.Join(root, folder, CABundleFileName), rootPEM)
		dir, err := writeCurlConfig(bundle, "", getenvOf(env))
		if err != nil {
			t.Fatal(err)
		}
		env[CurlHomeVar] = dir
		data, err := os.ReadFile(filepath.Join(dir, curlrcName))
		if err != nil {
			t.Fatal(err)
		}
		if want := curlrcText(plainPath(user), plainPath(bundle)); string(data) != want {
			t.Errorf("config =\n%s\nwant\n%s", data, want)
		}
		return dir
	}
	first := write("one")
	if again := write("one"); again != first {
		t.Errorf("the folder changed: %s", again)
	}
	write("two")
	if err := os.Remove(user); err != nil {
		t.Fatal(err)
	}
	if got := userCurlConfig("", getenvOf(env)); got != "" {
		t.Errorf("found %q, which is gone", got)
	}
}

// With none in the home folders, curl reads the file next to its own
// program: .curlrc, then _curlrc, whatever else is set.
func TestUserCurlConfigNextToTheProgram(t *testing.T) {
	root := t.TempDir()
	curl := filepath.Join(root, "tools", "curl.exe")
	env := map[string]string{"HOME": filepath.Join(root, "home"), "XDG_CONFIG_HOME": filepath.Join(root, "xdg")}
	bundle := writeTestFile(t, filepath.Join(root, "ours", CABundleFileName), rootPEM)
	inner := func() string {
		dir, err := writeCurlConfig(bundle, curl, getenvOf(env))
		if err != nil {
			t.Fatal(err)
		}
		return userCurlConfig(curl, getenvOf(map[string]string{CurlHomeVar: dir}))
	}
	if got := userCurlConfig(curl, getenvOf(env)); got != "" {
		t.Fatalf("found %q with no file there", got)
	}
	// Each one added here comes before the ones added so far.
	for _, name := range []string{"tools/_curlrc", "tools/.curlrc", "home/.curlrc"} {
		want := plainPath(writeTestFile(t, filepath.Join(root, filepath.FromSlash(name)), "silent\n"))
		if got := userCurlConfig(curl, getenvOf(env)); got != want {
			t.Errorf("found %q, want %q", got, want)
		}
		if got := inner(); got != want {
			t.Errorf("inside another exec: found %q, want %q", got, want)
		}
	}
}

// Commands started with different files of the user's own keep one each.
func TestWriteCurlConfigKeepsOneForEachUserFile(t *testing.T) {
	root := t.TempDir()
	bundle := writeTestFile(t, filepath.Join(root, "ours", CABundleFileName), rootPEM)
	written := map[string]string{}
	for _, name := range []string{"one", "two"} {
		user := writeTestFile(t, filepath.Join(root, name, curlrcName), "silent\n")
		dir, err := writeCurlConfig(bundle, "", getenvOf(map[string]string{CurlHomeVar: filepath.Dir(user)}))
		if err != nil {
			t.Fatal(err)
		}
		written[dir] = curlrcText(plainPath(user), plainPath(bundle))
	}
	if len(written) != 2 {
		t.Fatalf("written in %v, want two folders", written)
	}
	for dir, want := range written {
		if data, err := os.ReadFile(filepath.Join(dir, curlrcName)); err != nil || string(data) != want {
			t.Errorf("config =\n%s (%v)\nwant\n%s", data, err, want)
		}
	}
}

// Off Windows, and for a command that does not trust the gateway's
// certificate, curl is left alone.
func TestCurlConfigPairs(t *testing.T) {
	dir := t.TempDir()
	bundle := writeTestFile(t, filepath.Join(dir, CABundleFileName), rootPEM)
	none := getenvOf(nil)
	if pairs, err := CurlConfigPairs("", "", none); err != nil || pairs != nil {
		t.Errorf("no bundle: %v %v", pairs, err)
	}
	pairs, err := CurlConfigPairs(bundle, "", none)
	if err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(filepath.Join(dir, curlDirName))
	if runtime.GOOS != "windows" {
		if pairs != nil || !os.IsNotExist(statErr) {
			t.Errorf("pairs = %v, folder: %v, want nothing", pairs, statErr)
		}
		return
	}
	if len(pairs) != 1 || pairs[0][0] != "CURL_HOME" || statErr != nil {
		t.Errorf("pairs = %v, folder: %v", pairs, statErr)
	}
}

// The computer's own curl reads the file: it trusts a server whose
// authority is in the bundle alone, applies the user's own lines, and does
// not trust that server without the file. The server's certificate names no
// list of revoked ones, as the gateway's do not.
func TestCurlTrustsTheBundleThroughTheConfig(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("no curl here")
	}
	srv, caPEM := tlsServer(t)
	name := "a b é"
	if runtime.GOOS != "windows" {
		name += ` "q" \n` // not allowed in a file name on Windows
	}
	root := filepath.Join(t.TempDir(), name)
	bundle := writeTestFile(t, filepath.Join(root, "bundle", CABundleFileName), caPEM)
	// The user's cacert gives way to ours, which holds the system's roots.
	other := writeTestFile(t, filepath.Join(root, "other.pem"), rootPEM)
	user := writeTestFile(t, filepath.Join(root, "own", curlrcName),
		"header = \"X-Own: yes\"\ncacert = "+curlQuote(plainPath(other))+"\n")
	dir, err := writeCurlConfig(bundle, "", getenvOf(map[string]string{CurlHomeVar: filepath.Dir(user)}))
	if err != nil {
		t.Fatal(err)
	}
	get := func(curlHome string) (string, error) {
		cmd := exec.Command(curl, "-sS", "--max-time", "20", srv.URL)
		cmd.Env = []string{CurlHomeVar + "=" + curlHome, "HOME=" + curlHome, "USERPROFILE=" + curlHome,
			"SystemRoot=" + os.Getenv("SystemRoot"), "NO_PROXY=*"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := get(dir); err != nil || out != "own=yes" {
		t.Errorf("curl with the config: %v\n%s", err, out)
	}
	if out, err := get(t.TempDir()); err == nil {
		t.Errorf("curl trusts the server without the config: %s", out)
	}
}

// tlsServer is a server on loopback with a certificate from an authority
// made for this test, and that authority's certificate.
func tlsServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	sign := func(c, parent *x509.Certificate, key, parentKey *ecdsa.PrivateKey) []byte {
		c.NotBefore, c.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		c.BasicConstraintsValid = true
		der, err := x509.CreateCertificate(rand.Reader, c, parent, &key.PublicKey, parentKey)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	caKey, key := newKey(), newKey()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "onecli test authority"},
		IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER := sign(ca, ca, caKey, caKey)
	parent, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	leafDER := sign(leaf, parent, key, caKey)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "own="+r.Header.Get("X-Own"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: key}}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshake
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
}
