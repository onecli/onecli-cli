// Package updatetest serves fake OneCLI releases for tests: a release list
// shaped like GitHub's, and each release's checksums.txt, signature and
// archive. The binary in an archive is a shell script that answers
// `version --json` the way onecli does, so an install can run it.
package updatetest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Server is a fake release server: API serves the release list, Downloads
// the release files.
type Server struct {
	srv *httptest.Server
	// Key signs the releases; Keys is what an updater should trust.
	Key  ed25519.PrivateKey
	Keys []ed25519.PublicKey

	mu       sync.Mutex
	listed   []listed
	files    map[string][]byte
	requests []string
	// limitedUntil, when set, answers the list as GitHub does past its rate
	// limit, until then.
	limitedUntil time.Time
}

type listed struct {
	Tag        string    `json:"tag_name"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Published  time.Time `json:"published_at"`
	Assets     []asset   `json:"assets"`
}

type asset struct {
	Name string `json:"name"`
}

// New starts a server, closed when the test ends.
func New(t *testing.T) *Server {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Key: priv, Keys: []ed25519.PublicKey{pub}, files: map[string][]byte{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// Client is the client that reaches the server.
func (s *Server) Client() *http.Client { return s.srv.Client() }

// API is the base URL of the release list.
func (s *Server) API() string { return s.srv.URL + "/repos/onecli/onecli-cli" }

// Downloads is the base URL of the release files.
func (s *Server) Downloads() string { return s.srv.URL + "/releases/download" }

// Requests are the paths requested so far.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// RateLimit makes the release list answer as GitHub does past its rate
// limit, saying it resets at until. The zero time lifts the limit.
func (s *Server) RateLimit(until time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limitedUntil = until
}

// Release is how Publish makes one release.
type Release struct {
	// Version is the release's number, without the v.
	Version string
	// Published is when it came out.
	Published time.Time
	// Prerelease and Draft mark the release as such in the list.
	Prerelease, Draft bool
	// Unsigned publishes no signature; SignWith signs with another key.
	Unsigned bool
	SignWith ed25519.PrivateKey
	// Says is the version the binary reports, Version when "". A Broken
	// binary fails instead.
	Says   string
	Broken bool
	// Tamper changes the archive after its checksum was taken.
	Tamper bool
	// OS and Arch are the archive's platform, the running one when "".
	OS, Arch string
}

// Publish lists release r and serves its files.
func (s *Server) Publish(t *testing.T, r Release) {
	t.Helper()
	goos, goarch := or(r.OS, runtime.GOOS), or(r.Arch, runtime.GOARCH)
	asset := fmt.Sprintf("onecli_%s_%s_%s", r.Version, goos, goarch)
	script := binary(or(r.Says, r.Version))
	if r.Broken {
		script = "#!/bin/sh\nexit 1\n"
	}
	var archive []byte
	if goos == "windows" {
		asset += ".zip"
		archive = zipped("onecli.exe", script)
	} else {
		asset += ".tar.gz"
		archive = tarred("onecli", script)
	}
	sum := sha256.Sum256(archive)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + asset + "\n")
	if r.Tamper {
		archive = append(archive, 0)
	}
	tag := "v" + r.Version
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listed = append(s.listed, listed{Tag: tag, Draft: r.Draft, Prerelease: r.Prerelease, Published: r.Published})
	s.files[tag+"/checksums.txt"] = sums
	s.files[tag+"/"+asset] = archive
	if !r.Unsigned {
		key := s.Key
		if r.SignWith != nil {
			key = r.SignWith
		}
		s.files[tag+"/checksums.txt.sig"] = ed25519.Sign(key, sums)
	}
}

// File replaces one file of a release, as tag/name.
func (s *Server) File(path string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[path] = data
}

// binary is a stand-in onecli that answers `version --json` as version.
func binary(version string) string {
	return "#!/bin/sh\necho '{\"version\":\"" + version + "\"}'\n"
}

// Installed writes a stand-in onecli at version in a bin folder of its
// own, and returns its path.
func Installed(t *testing.T, version string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in binary is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bin, "onecli")
	if err := os.WriteFile(target, []byte(binary(version)), 0o750); err != nil {
		t.Fatal(err)
	}
	return target
}

// Says runs the binary at path and returns the version it reports. Its own
// update check is off, so a real onecli touches neither the home folder nor
// the network (update.ModeVar: this package cannot import update).
func Says(t *testing.T, path string) string {
	t.Helper()
	cmd := exec.Command(path, "version", "--json")
	cmd.Env = append(os.Environ(), "ONECLI_UPDATE=off", "ONECLI_SKILL=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("running %s: %v", path, err)
	}
	var got struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%s answered %q: %v", path, out, err)
	}
	return got.Version
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.URL.Path)
	if r.URL.Path == "/repos/onecli/onecli-cli/releases" {
		if !s.limitedUntil.IsZero() {
			w.Header().Set("X-Ratelimit-Remaining", "0")
			w.Header().Set("X-Ratelimit-Reset", fmt.Sprint(s.limitedUntil.Unix()))
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.withAssets())
		return
	}
	data, ok := s.files[strings.TrimPrefix(r.URL.Path, "/releases/download/")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(data)
}

// withAssets is the release list with the files each release serves now,
// as GitHub lists them.
func (s *Server) withAssets() []listed {
	out := slices.Clone(s.listed)
	for i := range out {
		for path := range s.files {
			if name, ok := strings.CutPrefix(path, out[i].Tag+"/"); ok {
				out[i].Assets = append(out[i].Assets, asset{Name: name})
			}
		}
	}
	return out
}

func or[T comparable](v, fallback T) T {
	var zero T
	if v == zero {
		return fallback
	}
	return v
}

// tarred is a tar.gz holding one executable file, plus a README as
// goreleaser adds.
func tarred(name, content string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name, content string
		mode          int64
	}{{"README.md", "# onecli\n", 0o644}, {name, content, 0o755}} {
		_ = tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.content)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(f.content))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// zipped is a zip holding one file.
func zipped(name, content string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(name)
	_, _ = w.Write([]byte(content))
	_ = zw.Close()
	return buf.Bytes()
}
