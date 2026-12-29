package sessionenv

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/ownerfs/ownerfstest"
)

// onSystem is the path p as this system has one: under C: on Windows.
func onSystem(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}
	return p
}

func good() Settings {
	return Settings{
		SessionID:  "ses_1",
		VaultID:    "vlt_1",
		Token:      "oc_agent_abc_DEF123",
		Scheme:     "http",
		Address:    "gateway.example.com:10255",
		CAFile:     onSystem("/tmp/onecli/gateway-ca.pem"),
		BundleFile: onSystem("/tmp/onecli/ca-bundle.pem"),
	}
}

func TestCheckRefusesUnsafeValues(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Settings)
	}{
		{"token with a quote", func(s *Settings) { s.Token = "oc_agent_a'b" }},
		{"token with a space", func(s *Settings) { s.Token = "oc_agent_a b" }},
		{"token with a dollar", func(s *Settings) { s.Token = "oc_agent_$(id)" }},
		{"token with no prefix", func(s *Settings) { s.Token = "oc_key_abc" }},
		{"empty token", func(s *Settings) { s.Token = "" }},
		{"scheme ftp", func(s *Settings) { s.Scheme = "ftp" }},
		{"scheme with quote", func(s *Settings) { s.Scheme = "http'" }},
		{"address with slash", func(s *Settings) { s.Address = "evil.com/x" }},
		{"address with at", func(s *Settings) { s.Address = "a@b:1" }},
		{"address with quote", func(s *Settings) { s.Address = "a':1" }},
		{"empty address", func(s *Settings) { s.Address = "" }},
		{"session id with quote", func(s *Settings) { s.SessionID = "a'b" }},
		{"vault id with newline", func(s *Settings) { s.VaultID = "a\nb" }},
		{"ca path with quote", func(s *Settings) { s.CAFile = onSystem("/tmp/a'b") }},
	}
	// A home on Windows is often a person's full name, space included.
	if runtime.GOOS != "windows" {
		cases = append(cases, struct {
			name string
			edit func(*Settings)
		}{"ca path with space", func(s *Settings) { s.CAFile = "/tmp/a b" }})
	}
	if err := good().Check(); err != nil {
		t.Fatalf("good settings refused: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := good()
			tc.edit(&s)
			if err := s.Check(); err == nil {
				t.Fatalf("Check accepted %+v", s)
			}
		})
	}
}

func TestWriteIsMode0600AndRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path, err := Write(dir, good())
	if err != nil {
		t.Fatal(err)
	}
	ownerfstest.CheckMode(t, path, 0o600)
	vals, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"ONECLI_AGENT_SESSION_ID": "ses_1",
		"ONECLI_VAULT_ID":         "vlt_1",
		"ONECLI_AGENT_TOKEN":      "oc_agent_abc_DEF123",
		"HTTPS_PROXY":             "http://x:oc_agent_abc_DEF123@gateway.example.com:10255",
		"http_proxy":              "http://x:oc_agent_abc_DEF123@gateway.example.com:10255",
		"NO_PROXY":                "localhost,127.0.0.1",
		"SSL_CERT_FILE":           good().BundleFile,
		"NODE_EXTRA_CA_CERTS":     good().CAFile,
		"NODE_USE_ENV_PROXY":      "1",
	}
	for k, v := range want {
		if vals[k] != v {
			t.Errorf("%s = %q, want %q", k, vals[k], v)
		}
	}
}

func TestWriteRefusesAndLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	s := good()
	s.Token = "oc_agent_x';rm -rf ~;'"
	if _, err := Write(dir, s); err == nil {
		t.Fatal("Write accepted an unsafe credential")
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Fatalf("agent.env exists after a refusal: %v", err)
	}
}

// Commands that start at the same moment write the same files.
func TestWriteFileFreshAtOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := WriteFileFresh(path, []byte("whole"), 0o600); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if data, err := os.ReadFile(path); err != nil || string(data) != "whole" {
		t.Errorf("content = %q, %v", data, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v (%v), want the file alone", entries, err)
	}
}

func TestWriteReplacesALinkAtAgentEnv(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "stolen")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
		t.Skip("symlinks not available")
	}
	if _, err := Write(dir, good()); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "x" {
		t.Fatalf("the token was written through a link: %q", data)
	}
	if st, err := os.Lstat(filepath.Join(dir, FileName)); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("agent.env is still a link")
	}
}

func TestTokenPrefersEnvThenFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, good()); err != nil {
		t.Fatal(err)
	}
	t.Setenv(TokenVar, "")
	if c, src := Token(dir); c != "oc_agent_abc_DEF123" || src != SourceFile {
		t.Fatalf("file: got %q %q", c, src)
	}
	t.Setenv(TokenVar, "oc_agent_fromenv")
	if c, src := Token(dir); c != "oc_agent_fromenv" || src != SourceEnv {
		t.Fatalf("env: got %q %q", c, src)
	}
	t.Setenv(TokenVar, "not-a-credential")
	if c, src := Token(dir); c != "oc_agent_abc_DEF123" || src != SourceFile {
		t.Fatalf("bad env should fall back to file: got %q %q", c, src)
	}
	if c, src := Token(t.TempDir()); c != "" || src != SourceNone {
		t.Fatalf("empty dir: got %q %q", c, src)
	}
}

func TestDir(t *testing.T) {
	type dirCase struct {
		name, home string
		ok         bool
	}
	cases := []dirCase{
		{"absolute", "/opt/onecli", true},
		{"relative", "rel/dir", false},
		{"quote", onSystem("/opt/one'cli"), false},
		// A home on Windows is often a person's full name.
		{"space", onSystem("/opt/one cli"), runtime.GOOS == "windows"},
	}
	if runtime.GOOS == "windows" {
		cases = []dirCase{
			{"absolute", `C:\onecli`, true},
			{"relative", `rel\dir`, false},
			{"no folder after the drive", `C:onecli`, false},
			{"quote", `C:\one'cli`, false},
			{"space", `C:\Users\Dana Levi דנה\.config\onecli`, true},
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(HomeVar, tc.home)
			d, err := Dir()
			if (err == nil) != tc.ok {
				t.Fatalf("Dir() = %q, %v; ok want %v", d, err, tc.ok)
			}
		})
	}
}

func TestProfileLineOnceAndRemoved(t *testing.T) {
	profile := filepath.Join(t.TempDir(), ".profile")
	if err := os.WriteFile(profile, []byte("export A=1"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := "/x/agent.env"
	for i := range 2 {
		changed, err := EnsureProfileLine(profile, env)
		if err != nil {
			t.Fatal(err)
		}
		if changed != (i == 0) {
			t.Fatalf("round %d changed=%v", i, changed)
		}
	}
	data, _ := os.ReadFile(profile)
	if strings.Count(string(data), ProfileLine(env)) != 1 || !strings.HasPrefix(string(data), "export A=1\n") {
		t.Fatalf("profile = %q", data)
	}
	changed, err := RemoveProfileLine(profile, env)
	if err != nil || !changed {
		t.Fatalf("remove: %v %v", changed, err)
	}
	data, _ = os.ReadFile(profile)
	if strings.Contains(string(data), env) || !strings.Contains(string(data), "export A=1") {
		t.Fatalf("profile after remove = %q", data)
	}
}

func TestValidTokens(t *testing.T) {
	cases := map[string]bool{
		"oc_agent_abc_123": true,
		"oc_agent_":        false,
		"oc_agent_a-b":     false,
		"oc_connect_abc":   false,
		"oc_key_abc":       false,
		"":                 false,
	}
	for in, want := range cases {
		if got := ValidToken(in); got != want {
			t.Errorf("ValidToken(%q) = %v, want %v", in, got, want)
		}
	}
}

// A service id is carried only when the gateway would read it back: the
// gateway's own rule, 1 to 128 letters, digits, underscores or hyphens.
func TestValidServiceID(t *testing.T) {
	cases := map[string]bool{
		"svc_123":                              true,
		"0d2c9a4e-8b1f-4c3a-9e7d-5a6b7c8d9e0f": true,
		strings.Repeat("a", 128):               true,
		strings.Repeat("a", 129):               false,
		"":                                     false,
		"svc.1":                                false,
		"svc:1":                                false,
		"svc@1":                                false,
		"../svc":                               false,
		"svc 1":                                false,
	}
	for in, want := range cases {
		if got := ValidServiceID(in); got != want {
			t.Errorf("ValidServiceID(%q) = %v, want %v", in, got, want)
		}
	}
}

// PairsAs names the service in every proxy URL and changes nothing else; the
// file's own pairs keep the plain user name.
func TestPairsAsAServiceChangesOnlyTheProxyUser(t *testing.T) {
	s := good()
	plainURL := "http://x:" + s.Token + "@" + s.Address
	serviceURL := "http://service-svc_1:" + s.Token + "@" + s.Address
	plain, named := s.Pairs(), s.PairsAs(ProxyName{ServiceID: "svc_1"})
	if len(plain) != len(named) {
		t.Fatalf("%d pairs, want %d", len(named), len(plain))
	}
	swapped := 0
	for i, want := range plain {
		if want[1] == plainURL {
			want[1] = serviceURL
			swapped++
		}
		if named[i] != want {
			t.Errorf("%s = %q, want %q", named[i][0], named[i][1], want[1])
		}
	}
	if swapped == 0 {
		t.Fatal("no proxy URL in the pairs")
	}
	if strings.Contains(s.Render(), "service-") {
		t.Fatal("agent.env holds a service")
	}
}

// A proxy user name is the words the gateway reads, in their order, and
// only a name made that way is read back.
func TestProxyNameIsWordsJoinedByDots(t *testing.T) {
	const run = "AAAAAAAAAAAAAAAAAAAAAA"
	for want, name := range map[string]ProxyName{
		"x":                                  {},
		"service-svc_1":                      {ServiceID: "svc_1"},
		"service-run-1":                      {ServiceID: "run-1"},
		"run-" + run + ".cmd-Z2ggcHIgbGlzdA": {Run: run, Command: "gh pr list"},
		"service-a-b_c9.run-" + run + ".cmd-Z2ggcHIgbGlzdA": {ServiceID: "a-b_c9", Run: run, Command: "gh pr list"},
		// base64url, with no padding: "-" and "_" where base64 has "+" and "/".
		"run-" + run + ".cmd-ZWNobyA-Pz8_": {Run: run, Command: "echo >???"},
		"run-" + strings.Repeat("r", 64) + ".cmd-" + EncodeCommand(strings.Repeat("é", 256)): {
			Run: strings.Repeat("r", 64), Command: strings.Repeat("é", 256)},
	} {
		if got := name.String(); got != want {
			t.Errorf("%+v is %q, want %q", name, got, want)
		}
		got, ok := ParseProxyName(want)
		if says := name != (ProxyName{}); ok != says || got != name || IsProxyName(want) != says {
			t.Errorf("%q reads as %+v, %v, want %+v, %v", want, got, ok, name, says)
		}
	}
	command := "cmd-Z2ggcHIgbGlzdA"
	for _, user := range []string{"", "onecli", "open", "service-", "service-svc 1", "service-svc.1", "service-svc_1.x",
		"Service-svc_1", "service-" + strings.Repeat("a", 129),
		// One of the two without the other, out of order, or said twice.
		"run-" + run, command, "service-svc_1.run-" + run, "service-svc_1." + command,
		command + ".run-" + run, "run-" + run + "." + command + ".service-svc_1",
		"run-" + run + ".run-" + run + "." + command, "run-" + run + "." + command + "." + command,
		"service-svc_1.service-svc_1.run-" + run + "." + command,
		// A run or a command the gateway does not read.
		"run-short." + command, "run-" + strings.Repeat("r", 65) + "." + command, "run-" + run[:21] + "+." + command,
		"run-" + run + ".cmd-", "run-" + run + ".cmd-Z2ggcHIgbGlzdA==", "run-" + run + ".cmd-ZWNobyA+Pz8/",
		"run-" + run + ".cmd-" + EncodeCommand("\xff"),
		"run-" + run + ".cmd-" + EncodeCommand(strings.Repeat("a", MaxCommandBytes+1)),
	} {
		if got, ok := ParseProxyName(user); ok || got != (ProxyName{}) || IsProxyName(user) {
			t.Errorf("%q reads as %+v", user, got)
		}
	}
}

// A run id is 16 random bytes as 22 characters, new each time.
func TestNewRunIDIsRandomAndReadable(t *testing.T) {
	a, b := NewRunID(), NewRunID()
	if len(a) != 22 || !ValidRunID(a) || a == b {
		t.Fatalf("run ids %q and %q", a, b)
	}
}

// A command line is at most 512 bytes of UTF-8, and never empty.
func TestValidCommandIsUpTo512BytesOfUTF8(t *testing.T) {
	for command, want := range map[string]bool{
		"":                             false,
		"gh":                           true,
		strings.Repeat("a", 512):       true,
		strings.Repeat("a", 513):       false,
		strings.Repeat("é", 256):       true,
		strings.Repeat("é", 256) + "a": false,
		"curl \xff":                    false,
	} {
		if got := ValidCommand(command); got != want {
			t.Errorf("ValidCommand(%d bytes) = %v, want %v", len(command), got, want)
		}
		if decoded, ok := DecodeCommand(EncodeCommand(command)); ok != want || (ok && decoded != command) {
			t.Errorf("%d bytes decode as %v", len(command), ok)
		}
	}
}

// A command line is quoted the POSIX way on every system, and only where
// an argument needs it.
func TestCommandLineQuotesOnlyWhatNeedsIt(t *testing.T) {
	for want, argv := range map[string][]string{
		"gh pr list": {"gh", "pr", "list"},
		"curl -H 'Accept: application/json' https://api.example.com/": {"curl", "-H", "Accept: application/json", "https://api.example.com/"},
		`echo 'it'\''s' ''`: {"echo", "it's", ""},
		"aws s3 cp s3://bucket/key=1,2+3%20 ./out@host:1": {"aws", "s3", "cp", "s3://bucket/key=1,2+3%20", "./out@host:1"},
		"sh -c 'echo $HOME; id' 'a\nb' 'Ünïcode'":         {"sh", "-c", "echo $HOME; id", "a\nb", "Ünïcode"},
		// The same on Windows: a path of its own is quoted as any other word.
		`'C:\Tools\gh.exe' pr list`: {`C:\Tools\gh.exe`, "pr", "list"},
	} {
		if got := CommandLine(argv); got != want {
			t.Errorf("CommandLine(%q) = %s, want %s", argv, got, want)
		}
	}
	for in, want := range map[string]string{
		"team":            "team",
		"vlt_1":           "vlt_1",
		"My Vault":        "'My Vault'",
		"it's":            `'it'\''s'`,
		"$(id)":           "'$(id)'",
		"":                "''",
		"a;rm -rf /":      "'a;rm -rf /'",
		"Ünïcode name":    "'Ünïcode name'",
		`C:\Tools\gh.exe`: `'C:\Tools\gh.exe'`,
		"a?b":             "'a?b'",
	} {
		if got := ShellWord(in); got != want {
			t.Errorf("ShellWord(%q) = %s, want %s", in, got, want)
		}
	}
}

// What a command says inside another: the outer run and command, and the
// outer service unless it names one.
func TestProxyNameInsideKeepsTheOuterRunAndCommand(t *testing.T) {
	outer := ProxyName{ServiceID: "svc_1", Run: "AAAAAAAAAAAAAAAAAAAAAA", Command: "make deploy"}
	inner := ProxyName{ServiceID: "svc_2", Run: "BBBBBBBBBBBBBBBBBBBBBB", Command: "gh pr list"}
	for _, tc := range []struct{ n, outer, want ProxyName }{
		{inner, ProxyName{}, inner},
		{inner, outer, ProxyName{ServiceID: "svc_2", Run: outer.Run, Command: outer.Command}},
		{ProxyName{Run: inner.Run, Command: inner.Command}, outer, outer},
		{inner, ProxyName{ServiceID: "svc_1"}, inner},
		{ProxyName{Run: inner.Run, Command: inner.Command}, ProxyName{ServiceID: "svc_1"},
			ProxyName{ServiceID: "svc_1", Run: inner.Run, Command: inner.Command}},
		{ProxyName{}, outer, outer},
	} {
		if got := tc.n.Inside(tc.outer); got != tc.want {
			t.Errorf("%+v inside %+v says %+v, want %+v", tc.n, tc.outer, got, tc.want)
		}
	}
}

func TestWriteMakesANewDirPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not Unix modes on Windows")
	}
	dir := filepath.Join(t.TempDir(), "a", "b")
	if _, err := Write(dir, good()); err != nil {
		t.Fatal(err)
	}
	ownerfstest.CheckMode(t, dir, 0o700)
}

func TestWriteRefusesAGroupOrWorldWritableDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no modes: TestWriteRefusesADirOtherUsersCanWrite covers the access list")
	}
	for _, mode := range []os.FileMode{0o770, 0o707, 0o777, os.ModeSticky | 0o777} {
		dir := filepath.Join(t.TempDir(), "shared")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Write(dir, good()); err == nil || !strings.Contains(err.Error(), "writable by group or others") {
			t.Fatalf("mode %04o: err = %v, want a refusal", mode, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
			t.Fatalf("mode %04o: agent.env was written", mode)
		}
		st, _ := os.Stat(dir)
		if st.Mode()&(os.ModePerm|os.ModeSticky) != mode {
			t.Fatalf("mode %04o: the dir's mode was changed to %v", mode, st.Mode())
		}
	}
}

func TestWriteAcceptsAnExistingPrivateDir(t *testing.T) {
	for _, mode := range []os.FileMode{0o700, 0o755, 0o750} {
		dir := filepath.Join(t.TempDir(), "mine")
		if err := os.Mkdir(dir, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Write(dir, good()); err != nil {
			t.Fatalf("mode %04o: %v", mode, err)
		}
	}
}

// A shell profile is often a link into a person's dotfiles folder. The
// line was added through that link, and it is taken out through it: the
// link stays, the file it names loses the line, and the mode is kept.
func TestRemoveProfileLineKeepsALinkAndTheMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes and links differ on Windows, and it has no shell profile")
	}
	home := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	env := "/x/agent.env"
	original := "export A=1\n" + ProfileLine(env) + "\n"
	if err := os.WriteFile(target, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(home, ".profile")
	if err := os.Symlink(target, profile); err != nil {
		t.Skip("symlinks not available")
	}
	changed, err := RemoveProfileLine(profile, env)
	if err != nil || !changed {
		t.Fatalf("remove: %v %v", changed, err)
	}
	if st, err := os.Lstat(profile); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the profile is no longer a link")
	}
	if data, _ := os.ReadFile(target); string(data) != "export A=1\n" {
		t.Fatalf("the file the link names holds %q", data)
	}
	if st, err := os.Stat(target); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o640) {
		t.Fatalf("the file's mode changed, want the original 0640 (%v)", err)
	}
	if left, err := filepath.Glob(profile + ".*"); err != nil || len(left) != 0 {
		t.Fatalf("%v (%v) was left next to the profile", left, err)
	}
}

func TestPrivateDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no modes: TestWriteRefusesADirOtherUsersCanWrite covers the access list")
	}
	dir := filepath.Join(t.TempDir(), "d")
	if PrivateDir(dir) {
		t.Fatal("a missing dir counted as private")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !PrivateDir(dir) {
		t.Fatal("a 0700 dir did not count as private")
	}
	if runtime.GOOS == "windows" {
		return // a mode does not share a folder there: its access list does
	}
	for _, mode := range []os.FileMode{0o720, 0o702, 0o777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if PrivateDir(dir) {
			t.Fatalf("mode %04o counted as private", mode)
		}
	}
}

const (
	rootPEM    = "-----BEGIN CERTIFICATE-----\nUk9PVA==\n-----END CERTIFICATE-----\n"
	gatewayPEM = "-----BEGIN CERTIFICATE-----\nTUlUTQ==\n-----END CERTIFICATE-----\n"
)

func withRoots(t *testing.T, paths ...string) {
	t.Helper()
	orig := SystemCAPaths
	SystemCAPaths = paths
	t.Cleanup(func() { SystemCAPaths = orig })
}

func TestPairsPointReplacingClientsAtTheBundle(t *testing.T) {
	s := good()
	got := map[string]string{}
	for _, kv := range s.Pairs() {
		got[kv[0]] = kv[1]
	}
	for _, k := range []string{"SSL_CERT_FILE", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "GIT_SSL_CAINFO", "PGSSLROOTCERT", "AWS_CA_BUNDLE", "DENO_CERT"} {
		if got[k] != s.BundleFile {
			t.Errorf("%s = %q, want the bundle %q", k, got[k], s.BundleFile)
		}
	}
	if got["NODE_EXTRA_CA_CERTS"] != s.CAFile {
		t.Errorf("NODE_EXTRA_CA_CERTS = %q, want the gateway certificate alone", got["NODE_EXTRA_CA_CERTS"])
	}
}

func TestCheckRefusesAnUnsafeBundlePath(t *testing.T) {
	bad := []string{"", "/tmp/a'b"}
	if runtime.GOOS != "windows" {
		bad = append(bad, "/tmp/a b")
	}
	for _, p := range bad {
		s := good()
		s.BundleFile = p
		if s.Check() == nil {
			t.Fatalf("Check accepted bundle path %q", p)
		}
	}
}

func TestWriteCABundleHoldsTheRootsAndTheGatewayCertificate(t *testing.T) {
	roots := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(roots, []byte(rootPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	// A missing path and a file with no certificate are skipped.
	empty := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(empty, []byte("not a cert\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withRoots(t, "/no/such/file", empty, roots)
	dir := filepath.Join(t.TempDir(), "onecli")
	path, err := WriteCABundle(dir, gatewayPEM)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, CABundleFileName) {
		t.Fatalf("path = %s", path)
	}
	data, _ := os.ReadFile(path)
	if string(data) != rootPEM+gatewayPEM {
		t.Fatalf("bundle = %q, want roots then the gateway certificate", data)
	}
	ownerfstest.CheckMode(t, dir, 0o700)
}

func TestWriteCABundleFailsLoudWithNoSystemRoots(t *testing.T) {
	withRoots(t, "/no/such/file")
	dir := filepath.Join(t.TempDir(), "onecli")
	if _, err := WriteCABundle(dir, gatewayPEM); !errors.Is(err, ErrNoSystemRoots) {
		t.Fatalf("err = %v, want ErrNoSystemRoots", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, CABundleFileName)); !os.IsNotExist(err) {
		t.Fatal("a bundle with the gateway certificate alone was written")
	}
}

func TestWriteCABundleRefusesANonCertificate(t *testing.T) {
	if _, err := WriteCABundle(t.TempDir(), "hello"); err == nil {
		t.Fatal("wrote a bundle from a non-certificate")
	}
}

func TestAPIHostIsWrittenAfterTheToken(t *testing.T) {
	s := good()
	s.APIHost = "https://onecli.example.com"
	var keys []string
	for _, kv := range s.Pairs() {
		keys = append(keys, kv[0])
		if kv[0] == APIHostVar && kv[1] != s.APIHost {
			t.Fatalf("%s = %q", APIHostVar, kv[1])
		}
	}
	if keys[2] != TokenVar || keys[3] != APIHostVar {
		t.Fatalf("order = %v, want the api host right after the token", keys)
	}

	s.APIHost = ""
	for _, kv := range s.Pairs() {
		if kv[0] == APIHostVar {
			t.Fatal("an empty api host must write no line")
		}
	}
}

func TestCheckRefusesAnUnsafeAPIHost(t *testing.T) {
	for _, h := range []string{
		"ftp://a.example.com",
		"https://a.example.com/x'y",
		"https://a.example.com/$(id)",
		"https://user@a.example.com",
		"https://a.example.com?x=1",
		"https://a example.com",
		"a.example.com",
	} {
		s := good()
		s.APIHost = h
		if s.Check() == nil {
			t.Errorf("Check accepted api host %q", h)
		}
	}
	for _, h := range []string{
		"https://api.onecli.sh",
		"http://10.0.0.5:10254",
		"http://onecli:10254/",
		"http://[fd00::1]:10254",
		"https://example.com/onecli",
	} {
		s := good()
		s.APIHost = h
		if err := s.Check(); err != nil {
			t.Errorf("Check refused api host %q: %v", h, err)
		}
	}
}

// The same cases as the connect script's NO_PROXY test, so both write the
// same file for the same api.
func TestNoProxyAddsOnlyAPrivateAPIHost(t *testing.T) {
	cases := map[string]string{
		"":                                  "localhost,127.0.0.1",
		"https://api.onecli.sh":             "localhost,127.0.0.1",
		"https://onecli.example.com":        "localhost,127.0.0.1",
		"http://8.8.8.8:10254":              "localhost,127.0.0.1",
		"http://localhost:10254":            "localhost,127.0.0.1",
		"http://127.0.0.1:10254":            "localhost,127.0.0.1",
		"http://[fd00::1]:10254":            "localhost,127.0.0.1",
		"http://10.0.0.5:10254":             "localhost,127.0.0.1,10.0.0.5",
		"http://192.168.1.20":               "localhost,127.0.0.1,192.168.1.20",
		"http://172.16.0.1:10254":           "localhost,127.0.0.1,172.16.0.1",
		"http://172.32.0.1:10254":           "localhost,127.0.0.1",
		"http://169.254.1.1":                "localhost,127.0.0.1,169.254.1.1",
		"http://100.64.0.1:10254":           "localhost,127.0.0.1,100.64.0.1",
		"http://100.128.0.1:10254":          "localhost,127.0.0.1",
		"http://127.0.0.2:10254":            "localhost,127.0.0.1,127.0.0.2",
		"http://onecli:10254":               "localhost,127.0.0.1,onecli",
		"http://host.docker.internal:10254": "localhost,127.0.0.1,host.docker.internal",
	}
	for host, want := range cases {
		s := good()
		s.APIHost = host
		if got := s.NoProxy(); got != want {
			t.Errorf("NoProxy(%q) = %q, want %q", host, got, want)
		}
	}
}

// agent.env ends as the connect script's does: the gh placeholder after
// DENO_CERT, then the git rewrites, word for word.
func TestAgentEnvEndsWithGHAndGit(t *testing.T) {
	pairs := good().Pairs()
	want := [][2]string{
		{"DENO_CERT", good().BundleFile},
		{"GH_TOKEN", "onecli-gateway-placeholder"},
	}
	if got := pairs[len(pairs)-len(want):]; !slices.Equal(got, want) {
		t.Errorf("last pairs = %v, want %v", got, want)
	}
	wantText := `export GH_TOKEN='onecli-gateway-placeholder'
# git: GitHub's SSH addresses become https (git 2.31 and later), after any
# GIT_CONFIG_* settings this shell already has. Added once: a shell started
# from this one already has them.
if [ -z "${ONECLI_GIT_CONFIG_AT-}" ]; then
  case ${GIT_CONFIG_COUNT-} in
    [1-9] | [1-9][0-9] | [1-9][0-9][0-9]) ONECLI_GIT_CONFIG_AT=$GIT_CONFIG_COUNT ;;
    *) ONECLI_GIT_CONFIG_AT=0 ;;
  esac
  export ONECLI_GIT_CONFIG_AT
  export "GIT_CONFIG_KEY_$((ONECLI_GIT_CONFIG_AT + 0))=url.https://github.com/.insteadOf"
  export "GIT_CONFIG_VALUE_$((ONECLI_GIT_CONFIG_AT + 0))=git@github.com:"
  export "GIT_CONFIG_KEY_$((ONECLI_GIT_CONFIG_AT + 1))=url.https://github.com/.insteadOf"
  export "GIT_CONFIG_VALUE_$((ONECLI_GIT_CONFIG_AT + 1))=ssh://git@github.com/"
  export "GIT_CONFIG_KEY_$((ONECLI_GIT_CONFIG_AT + 2))=url.https://gist.github.com/.insteadOf"
  export "GIT_CONFIG_VALUE_$((ONECLI_GIT_CONFIG_AT + 2))=git@gist.github.com:"
  export "GIT_CONFIG_KEY_$((ONECLI_GIT_CONFIG_AT + 3))=url.https://gist.github.com/.insteadOf"
  export "GIT_CONFIG_VALUE_$((ONECLI_GIT_CONFIG_AT + 3))=ssh://git@gist.github.com/"
  export GIT_CONFIG_COUNT=$((ONECLI_GIT_CONFIG_AT + 4))
fi
`
	if text := good().Render(); !strings.HasSuffix(text, wantText) {
		t.Errorf("agent.env ends\n%s\nwant\n%s", text[strings.LastIndex(text, "export DENO_CERT"):], wantText)
	}
	// Read keeps the plain lines only.
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(good().Render()), 0o600); err != nil {
		t.Fatal(err)
	}
	vals, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(vals) != len(pairs) {
		t.Errorf("Read gave %d values, want the %d plain lines", len(vals), len(pairs))
	}
}

// The rewrites go after the settings an environment already passes git. An
// environment whose rewrites were changed since is left as it is.
func TestGitConfigPairs(t *testing.T) {
	rewrites := func(at int) [][2]string {
		n := func(i int) string { return strconv.Itoa(at + i) }
		return [][2]string{
			{"ONECLI_GIT_CONFIG_AT", strconv.Itoa(at)},
			{"GIT_CONFIG_KEY_" + n(0), "url.https://github.com/.insteadOf"},
			{"GIT_CONFIG_VALUE_" + n(0), "git@github.com:"},
			{"GIT_CONFIG_KEY_" + n(1), "url.https://github.com/.insteadOf"},
			{"GIT_CONFIG_VALUE_" + n(1), "ssh://git@github.com/"},
			{"GIT_CONFIG_KEY_" + n(2), "url.https://gist.github.com/.insteadOf"},
			{"GIT_CONFIG_VALUE_" + n(2), "git@gist.github.com:"},
			{"GIT_CONFIG_KEY_" + n(3), "url.https://gist.github.com/.insteadOf"},
			{"GIT_CONFIG_VALUE_" + n(3), "ssh://git@gist.github.com/"},
			{"GIT_CONFIG_COUNT", strconv.Itoa(at + 4)},
		}
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want [][2]string
	}{
		{"none set", nil, rewrites(0)},
		{"one of the shell's", map[string]string{"GIT_CONFIG_COUNT": "1"}, rewrites(1)},
		{"the largest count", map[string]string{"GIT_CONFIG_COUNT": "999"}, rewrites(999)},
		{"zero", map[string]string{"GIT_CONFIG_COUNT": "0"}, rewrites(0)},
		{"a leading zero", map[string]string{"GIT_CONFIG_COUNT": "08"}, rewrites(0)},
		{"too many", map[string]string{"GIT_CONFIG_COUNT": "1000"}, rewrites(0)},
		{"not a number", map[string]string{"GIT_CONFIG_COUNT": "x"}, rewrites(0)},
		{"changed since", map[string]string{"ONECLI_GIT_CONFIG_AT": "0", "GIT_CONFIG_COUNT": "4"}, nil},
	} {
		got := GitConfigPairs(func(key string) string { return tc.env[key] })
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: GitConfigPairs = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// GitConfigUndo takes back exactly what GitConfigPairs added, and nothing
// when the rewrites are not as it left them.
func TestGitConfigUndo(t *testing.T) {
	with := func(env map[string]string) map[string]string {
		out := maps.Clone(env)
		if out == nil {
			out = map[string]string{}
		}
		for _, kv := range GitConfigPairs(func(key string) string { return env[key] }) {
			out[kv[0]] = kv[1]
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		before map[string]string
		count  string
	}{
		{"none before", nil, ""},
		{"one of its own before", map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "/work"}, "1"},
	} {
		env := with(tc.before)
		remove, count, ok := GitConfigUndo(func(key string) string { return env[key] })
		if !ok || count != tc.count {
			t.Fatalf("%s: GitConfigUndo = %v %q %v", tc.name, remove, count, ok)
		}
		for _, key := range remove {
			delete(env, key)
		}
		delete(env, "GIT_CONFIG_COUNT")
		if count != "" {
			env["GIT_CONFIG_COUNT"] = count
		}
		if !maps.Equal(env, tc.before) {
			t.Errorf("%s: undone = %v, want %v", tc.name, env, tc.before)
		}
	}

	changed := func(key, value string) map[string]string {
		env := with(nil)
		env[key] = value
		return env
	}
	for name, env := range map[string]map[string]string{
		"not there":             {},
		"a setting after them":  changed("GIT_CONFIG_COUNT", "5"),
		"a rewrite changed":     changed("GIT_CONFIG_VALUE_2", "git@example.com:"),
		"a start not written":   changed(GitConfigAtVar, "00"),
		"a start with no count": changed("GIT_CONFIG_COUNT", ""),
	} {
		if remove, count, ok := GitConfigUndo(func(key string) string { return env[key] }); ok {
			t.Errorf("%s: GitConfigUndo = %v %q, want nothing", name, remove, count)
		}
	}
}

// A shell that reads agent.env ends up with GitConfigPairs, and keeps the
// settings it passed git before. Reading the file again, as a shell started
// from it does, changes nothing.
func TestAgentEnvGitTextMatchesGitConfigPairs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agent.env is for a POSIX shell")
	}
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(good().Render()), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, base := range []map[string]string{
		nil,
		{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "/work"},
		{"GIT_CONFIG_COUNT": "08"},
	} {
		env := []string{"PATH=" + os.Getenv("PATH")}
		for k, v := range base {
			env = append(env, k+"="+v)
		}
		cmd := exec.Command("sh", "-c", `. "$1" && . "$1" && env`, "sh", path)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v", base, err)
		}
		seen := map[string]string{}
		for _, line := range strings.Split(string(out), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				seen[k] = v
			}
		}
		for _, kv := range GitConfigPairs(func(key string) string { return base[key] }) {
			if seen[kv[0]] != kv[1] {
				t.Errorf("%v: the shell has %s=%q, want %q", base, kv[0], seen[kv[0]], kv[1])
			}
		}
		if base["GIT_CONFIG_KEY_0"] != "" && seen["GIT_CONFIG_KEY_0"] != base["GIT_CONFIG_KEY_0"] {
			t.Errorf("the shell's own setting is gone: %q", seen["GIT_CONFIG_KEY_0"])
		}
	}
}
