package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/update/updatetest"
)

// installed is the updater of a stand-in onecli at version current, in a
// folder of its own, against srv.
func installed(t *testing.T, srv *updatetest.Server, current string) *Updater {
	t.Helper()
	v, err := ParseVersion(current)
	if err != nil {
		t.Fatal(err)
	}
	return &Updater{
		Current: v, Target: updatetest.Installed(t, current), Dir: filepath.Join(t.TempDir(), "state"),
		HTTP: srv.Client(), API: srv.API(), Downloads: srv.Downloads(), Keys: srv.Keys,
		OS: runtime.GOOS, Arch: runtime.GOARCH, UserAgent: "onecli-cli/" + current, Now: time.Now,
	}
}

// onlyTarget fails unless the install folder holds just the binary: no
// half-written file left behind.
func onlyTarget(t *testing.T, u *Updater) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(u.Target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(u.Target) {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("install folder holds %v", names)
	}
}

func TestInstallReplacesTheBinary(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0"})
	u := installed(t, srv, "3.5.0")
	if err := u.Install(t.Context(), Version{3, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if got := updatetest.Says(t, u.Target); got != "3.6.0" {
		t.Fatalf("binary says %s after the update", got)
	}
	if fi, _ := os.Stat(u.Target); fi.Mode().Perm() != 0o750 {
		t.Errorf("mode %v, want the old binary's 0750", fi.Mode().Perm())
	}
	onlyTarget(t, u)
}

func TestInstallFromAZip(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0", OS: "windows", Arch: "amd64"})
	u := installed(t, srv, "3.5.0")
	u.OS, u.Arch = "windows", "amd64"
	if err := u.Install(t.Context(), Version{3, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if got := updatetest.Says(t, u.Target); got != "3.6.0" {
		t.Fatalf("binary says %s after the update", got)
	}
}

// Every way a release can be wrong leaves the binary as it was.
func TestInstallRefuses(t *testing.T) {
	t.Parallel()
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	for _, tc := range []struct {
		name    string
		release updatetest.Release
		want    error
		// archive is whether the archive may be downloaded at all.
		archive bool
	}{
		{"unsigned", updatetest.Release{Unsigned: true}, ErrUnsigned, false},
		{"signed by another key", updatetest.Release{SignWith: otherKey}, ErrVerify, false},
		{"archive changed", updatetest.Release{Tamper: true}, ErrVerify, true},
		{"binary of another version", updatetest.Release{Says: "3.7.0"}, ErrVerify, true},
		{"binary that does not run", updatetest.Release{Broken: true}, ErrVerify, true},
		{"no archive for this platform", updatetest.Release{OS: "plan9"}, ErrVerify, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := updatetest.New(t)
			tc.release.Version = "3.6.0"
			srv.Publish(t, tc.release)
			u := installed(t, srv, "3.5.0")
			err := u.Install(t.Context(), Version{3, 6, 0})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if got := updatetest.Says(t, u.Target); got != "3.5.0" {
				t.Fatalf("binary says %s after a refused update", got)
			}
			onlyTarget(t, u)
			fetched := slices.ContainsFunc(srv.Requests(), isArchive)
			if fetched && !tc.archive {
				t.Error("downloaded the archive of a release already refused")
			}
			if !tc.archive {
				if err := u.Verify(t.Context(), Version{3, 6, 0}); !errors.Is(err, tc.want) {
					t.Errorf("Verify: err = %v, want %v", err, tc.want)
				}
			}
		})
	}
}

// isArchive reports whether a request path is a release archive.
func isArchive(path string) bool {
	return strings.HasSuffix(path, ".tar.gz") || strings.HasSuffix(path, ".zip")
}

func TestVerifyDownloadsNoArchive(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0"})
	u := installed(t, srv, "3.5.0")
	if err := u.Verify(t.Context(), Version{3, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if err := u.Verify(t.Context(), Version{9, 9, 9}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if slices.ContainsFunc(srv.Requests(), isArchive) {
		t.Fatalf("downloaded %v", srv.Requests())
	}
	if got := updatetest.Says(t, u.Target); got != "3.5.0" {
		t.Fatalf("binary says %s after Verify", got)
	}
}

func TestInstallOfAReleaseThatIsNotPublished(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	u := installed(t, srv, "3.5.0")
	if err := u.Install(t.Context(), Version{9, 9, 9}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestInstallRefusesAnOversizedFile(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0"})
	srv.File("v3.6.0/checksums.txt.sig", make([]byte, maxSignatureBytes+1))
	u := installed(t, srv, "3.5.0")
	if err := u.Install(t.Context(), Version{3, 6, 0}); !errors.Is(err, ErrVerify) {
		t.Fatalf("err = %v, want ErrVerify", err)
	}
}

// A binary in a folder this user cannot write to fails before any
// download.
func TestInstallIntoAFolderItCannotWrite(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes to any folder")
	}
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0"})
	u := installed(t, srv, "3.5.0")
	bin := filepath.Dir(u.Target)
	if err := os.Chmod(bin, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bin, 0o755) })
	err := u.Install(t.Context(), Version{3, 6, 0})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want a permission error", err)
	}
	if len(srv.Requests()) != 0 {
		t.Fatalf("downloaded %v first", srv.Requests())
	}
}

func TestInstallRemovesWhatAnInterruptedInstallLeft(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	srv.Publish(t, updatetest.Release{Version: "3.6.0"})
	u := installed(t, srv, "3.5.0")
	bin := filepath.Dir(u.Target)
	stale, recent := filepath.Join(bin, tempPrefix+"stale"), filepath.Join(bin, tempPrefix+"recent")
	for _, p := range []string{stale, recent} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * claimTTL)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := u.Install(t.Context(), Version{3, 6, 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Error("an old leftover is still there")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error("removed a file another install may be writing")
	}
}

// Linux will not start a file a process holds open for writing. The first
// run of a new binary waits for it to be let go instead of refusing it.
func TestFirstRunWaitsForABusyFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux refuses to start a file open for writing")
	}
	t.Parallel()
	path := filepath.Join(t.TempDir(), "onecli")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("#!/bin/sh\necho ok\n"); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = f.Close() })
	out, err := firstRun(t.Context(), path)
	if err != nil || string(out) != "ok\n" {
		t.Fatalf("first run = %q, %v", out, err)
	}
}

func TestNewestIsTheHighestVersion(t *testing.T) {
	t.Parallel()
	srv := updatetest.New(t)
	now := time.Now()
	srv.Publish(t, updatetest.Release{Version: "3.10.0", Published: now.Add(-time.Hour)})
	srv.Publish(t, updatetest.Release{Version: "3.9.0", Published: now})
	srv.Publish(t, updatetest.Release{Version: "4.0.0", Published: now, Prerelease: true})
	u := installed(t, srv, "3.5.0")
	r, err := u.Newest(t.Context())
	if err != nil || r.Version != (Version{3, 10, 0}) {
		t.Fatalf("newest = %v, %v; want 3.10.0", r.Version, err)
	}
	if _, err := installed(t, updatetest.New(t), "3.5.0").Newest(t.Context()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no releases: err = %v, want ErrNotFound", err)
	}
}

func TestNewRefusesABuildFromSource(t *testing.T) {
	t.Parallel()
	if _, err := New("dev", t.TempDir(), nil); !errors.Is(err, ErrNotRelease) {
		t.Fatalf("err = %v, want ErrNotRelease", err)
	}
	u, err := New("3.5.0", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Current != (Version{3, 5, 0}) || u.UserAgent != "onecli-cli/3.5.0" || len(u.Keys) != 2 {
		t.Fatalf("updater %+v", u)
	}
}
