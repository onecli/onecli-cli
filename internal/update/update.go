// Package update replaces the onecli binary with another release: it reads
// the published releases, checks that a release is signed by a OneCLI
// release key and matches its checksum, and swaps the binary in one rename.
// The CLI runs it on request (onecli update) and, once a day, as a detached
// background check (see Check).
package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/clientid"
	"github.com/onecli/onecli-cli/v3/internal/skill"
)

// Where releases are listed and downloaded from.
const (
	githubAPI       = "https://api.github.com/repos/onecli/onecli-cli"
	githubDownloads = "https://github.com/onecli/onecli-cli/releases/download"
)

// Timing.
const (
	// checkInterval is how often the background check runs.
	checkInterval = 24 * time.Hour
	// retryInterval is how soon a failed background check runs again.
	retryInterval = time.Hour
	// settleTime is how long a release is out before updates install it on
	// their own (see newestSettled).
	settleTime = 24 * time.Hour
	// noticeInterval is how often a person is told about a release.
	noticeInterval = 24 * time.Hour
	// checkTimeout bounds a whole background check, download included.
	checkTimeout = 10 * time.Minute
	// claimTTL is how long a claimed check may run before another run takes
	// it over: longer than checkTimeout.
	claimTTL = 15 * time.Minute
	// listTimeout and downloadTimeout bound one call each.
	listTimeout     = 30 * time.Second
	downloadTimeout = 5 * time.Minute
	// probeTimeout bounds the new binary's first run.
	probeTimeout = 30 * time.Second
)

// Sizes.
const (
	// listedReleases is how many releases one check reads: enough to find
	// one that has settled.
	listedReleases = 10
	// The most a call may read. A release's files are far smaller.
	maxListBytes      = 4 << 20
	maxChecksumsBytes = 64 << 10
	maxSignatureBytes = 1 << 10
	maxArchiveBytes   = 64 << 20
	maxBinaryBytes    = 128 << 20
)

// tempPrefix starts the name of a binary being written next to the one it
// replaces.
const tempPrefix = ".onecli-update-"

// Every release carries checksums.txt, the SHA-256 of each archive, and
// checksums.txt.sig, its signature by a release key.
const (
	checksumsFile = "checksums.txt"
	signatureFile = checksumsFile + ".sig"
)

var (
	// ErrNotRelease is a binary built from source: it has no release version
	// to update from.
	ErrNotRelease = errors.New("this onecli was built from source, not installed from a release")
	// ErrNotFound is a release that is not published.
	ErrNotFound = errors.New("no such release")
	// ErrUnsigned is a release published without a signature: every release
	// before signing began.
	ErrUnsigned = errors.New("the release is not signed")
	// ErrVerify is a release whose signature, checksum or binary is not what
	// it should be. Nothing is installed.
	ErrVerify = errors.New("the release failed verification")
	// ErrUnreachable is a release list or file that could not be read: no
	// network, a timeout, or a server error.
	ErrUnreachable = errors.New("cannot read the releases from GitHub")
)

// errMissing is a release file that is not there (404).
var errMissing = errors.New("not found")

// Updater updates one installed onecli binary. New returns the one for the
// running binary; tests fill in their own.
type Updater struct {
	// Current is the running version.
	Current Version
	// Target is the binary to replace, symlinks resolved.
	Target string
	// Dir holds what the background check keeps between runs.
	Dir string
	// HTTP makes the calls; API lists the releases and Downloads serves
	// their files.
	HTTP      *http.Client
	API       string
	Downloads string
	// Keys are the public keys a release may be signed with.
	Keys []ed25519.PublicKey
	// OS and Arch pick the archive to install.
	OS, Arch string
	// UserAgent names this client to the release server.
	UserAgent string
	// Now is the clock.
	Now func() time.Time
}

// New returns the updater of the running binary, built as version current,
// keeping its state in dir and calling out through client. It fails with
// ErrNotRelease for a build from source.
func New(current, dir string, client *http.Client) (*Updater, error) {
	v, err := ParseVersion(current)
	if err != nil {
		return nil, ErrNotRelease
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return nil, fmt.Errorf("finding the running onecli: %w", err)
	}
	keys, err := releaseKeys()
	if err != nil {
		return nil, err
	}
	return &Updater{
		Current: v, Target: exe, Dir: dir,
		HTTP: client, API: githubAPI, Downloads: githubDownloads, Keys: keys,
		OS: runtime.GOOS, Arch: runtime.GOARCH,
		UserAgent: clientid.Name + "/" + v.String(), Now: time.Now,
	}, nil
}

// Newest returns the newest release this binary can install.
func (u *Updater) Newest(ctx context.Context) (Release, error) {
	rs, err := u.releases(ctx)
	if err != nil {
		return Release{}, err
	}
	if len(rs) == 0 {
		return Release{}, fmt.Errorf("%w: none is signed for %s/%s", ErrNotFound, u.OS, u.Arch)
	}
	return rs[0], nil
}

// Install replaces the binary with release v, once it is shown to be
// genuine: checksums.txt carries a signature by a OneCLI release key, the
// archive matches its checksum there, and the binary in it runs and says it
// is v. The cheap checks come first: a binary that cannot be replaced, or a
// release that is not signed, costs no archive download. The swap is one
// rename, so the binary is never half-written, and a onecli already running
// keeps running the old one.
func (u *Updater) Install(ctx context.Context, v Version) error {
	dir := filepath.Dir(u.Target)
	removeStaleTemps(dir, u.Now())
	suffix := ""
	if u.OS == "windows" {
		suffix = ".exe" // Windows runs only a file named .exe
	}
	tmp, err := os.CreateTemp(dir, tempPrefix+"*"+suffix)
	if err != nil {
		return fmt.Errorf("cannot replace %s: %w", u.Target, err)
	}
	installed := false
	defer func() {
		_ = tmp.Close()
		if !installed {
			_ = os.Remove(tmp.Name())
		}
	}()

	asset, want, err := u.signedChecksum(ctx, v)
	if err != nil {
		return err
	}
	archive, err := u.download(ctx, v, asset, maxArchiveBytes)
	if err != nil {
		return err
	}
	if got := sha256.Sum256(archive); !bytes.Equal(got[:], want) {
		return fmt.Errorf("%w: %s does not match its checksum", ErrVerify, asset)
	}
	if err := extractBinary(tmp, archive, u.OS); err != nil {
		return err
	}
	if err := finish(tmp, u.Target); err != nil {
		return err
	}
	if err := probe(ctx, tmp.Name(), v); err != nil {
		return err
	}
	if err := replace(tmp.Name(), u.Target); err != nil {
		return fmt.Errorf("cannot replace %s: %w", u.Target, err)
	}
	installed = true
	return nil
}

// Verify checks that release v is published, signed by a OneCLI release
// key, and has an archive for this platform, without downloading the
// archive: what a dry run can tell before an install.
func (u *Updater) Verify(ctx context.Context, v Version) error {
	_, _, err := u.signedChecksum(ctx, v)
	return err
}

// signedChecksum reads release v's checksums.txt, checks that a release key
// signed it, and returns this platform's archive and its SHA-256 there.
func (u *Updater) signedChecksum(ctx context.Context, v Version) (asset string, sum []byte, err error) {
	sums, err := u.download(ctx, v, checksumsFile, maxChecksumsBytes)
	if errors.Is(err, errMissing) {
		return "", nil, fmt.Errorf("%w: %s", ErrNotFound, v)
	}
	if err != nil {
		return "", nil, err
	}
	sig, err := u.download(ctx, v, signatureFile, maxSignatureBytes)
	if errors.Is(err, errMissing) {
		return "", nil, fmt.Errorf("%w: %s", ErrUnsigned, v)
	}
	if err != nil {
		return "", nil, err
	}
	if err := verifySignature(sums, sig, u.Keys); err != nil {
		return "", nil, err
	}
	asset = assetName(v, u.OS, u.Arch)
	if sum, err = checksumOf(sums, asset); err != nil {
		return "", nil, err
	}
	return asset, sum, nil
}

// download reads one file of release v, at most limit bytes.
func (u *Updater) download(ctx context.Context, v Version, name string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.Downloads+"/"+v.tag()+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", u.UserAgent)
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errMissing
	default:
		return nil, fmt.Errorf("%w: %s: %s", ErrUnreachable, name, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUnreachable, name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s is larger than a release file can be", ErrVerify, name)
	}
	return data, nil
}

// finish gives the new binary the old one's permissions and puts it on
// disk before it runs.
func finish(tmp *os.File, target string) error {
	mode := os.FileMode(0o755)
	if fi, err := os.Stat(target); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		return fmt.Errorf("writing the new binary: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("writing the new binary: %w", err)
	}
	return tmp.Close()
}

// probe runs the new binary once, as `onecli version --json`, and checks
// that it starts and says it is v. Its own update check is off.
func probe(ctx context.Context, path string, v Version) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := firstRun(ctx, path, "version", "--json")
	if err != nil {
		return fmt.Errorf("%w: the new binary does not run: %w", ErrVerify, err)
	}
	var got struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &got); err != nil || got.Version != v.String() {
		return fmt.Errorf("%w: the new binary does not say it is %s", ErrVerify, v)
	}
	return nil
}

// firstRun runs a binary just written, with its background jobs off, and
// returns what it printed. Linux refuses to start a file while any process
// holds it open for writing ("text file busy"), and a process forked while
// it was being written holds it until that process starts its own program.
// So a busy file is tried again for a moment, as Go's own toolchain does.
func firstRun(ctx context.Context, path string, args ...string) ([]byte, error) {
	for wait := 10 * time.Millisecond; ; wait *= 2 {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = append(os.Environ(), ModeVar+"="+string(Off), skill.ModeVar+"="+string(skill.Off))
		out, err := cmd.Output()
		if !errors.Is(err, syscall.ETXTBSY) || wait > time.Second {
			return out, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(wait):
		}
	}
}

// removeStaleTemps deletes binaries an interrupted install left next to the
// one it was replacing. A recent one may be another install at work, so
// only those older than claimTTL go.
func removeStaleTemps(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > claimTTL {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
