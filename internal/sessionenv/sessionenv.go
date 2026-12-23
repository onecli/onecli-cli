// Package sessionenv reads and writes agent.env, the file that holds one
// agent session's token and proxy settings. The file is read by a shell, so
// every value written to it is checked against a strict set of characters
// first.
package sessionenv

import (
	"bufio"
	"bytes"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// FileName is the name of the agent's settings file.
	FileName = "agent.env"
	// CAFileName is the gateway's certificate alone, next to agent.env.
	// Only NODE_EXTRA_CA_CERTS points at it: Node adds it to its roots.
	CAFileName = "gateway-ca.pem"
	// CABundleFileName is the system roots plus the gateway's certificate,
	// next to agent.env. SSL_CERT_FILE and the like replace a client's
	// roots, and the client must still trust the proxy hop (a public
	// certificate) and hosts past the proxy, so they point here.
	CABundleFileName = "ca-bundle.pem"
	// TokenVar names the agent session's token in the environment.
	TokenVar = "ONECLI_AGENT_TOKEN"
	// SessionIDVar and VaultIDVar name the session and its vault.
	SessionIDVar = "ONECLI_AGENT_SESSION_ID"
	VaultIDVar   = "ONECLI_VAULT_ID"
	// APIHostVar names the api the CLI and the SDK call.
	APIHostVar = "ONECLI_API_HOST"
	// HomeVar names the folder for agent.env.
	HomeVar = "ONECLI_HOME"
	// ProfileVar names the shell profile that reads agent.env.
	ProfileVar = "ONECLI_PROFILE"
	// TokenPrefix starts every agent session token.
	TokenPrefix = "oc_agent_"
	// ProxyUser is the proxy user name a session's token goes with. It
	// names nothing: the token, sent as the password, says who calls.
	ProxyUser = "x"
	// holdWord and serviceWordPrefix are the words of a proxy user name
	// that says something of its calls (see ProxyName).
	holdWord          = "hold"
	serviceWordPrefix = "service-"
	// SetupCommand is the one line that sets a place up from the token and
	// the API in its environment when onecli is not there: it fetches the
	// API's connect script and runs it, which writes agent.env and the
	// gateway's certificate files. It holds no secret: the script reads the
	// token from TokenVar. It is the line the SDKs give as setupCommand and
	// the dashboard shows under a new session's variables, word for word.
	SetupCommand = `s=$(env -u CURL_CA_BUNDLE -u SSL_CERT_FILE curl --noproxy '*' -fsSL "$` + APIHostVar +
		`/v1/install/connect") && printf %s "$s" | sh`
)

var (
	plainRE   = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	addressRE = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
	idRE      = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)
	dirRE     = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	apiHostRE = regexp.MustCompile(`^https?://[A-Za-z0-9.:\[\]-]+(/[A-Za-z0-9._~/-]*)?$`)
	lineRE    = regexp.MustCompile(`^export ([A-Za-z_][A-Za-z0-9_]*)='([^']*)'$`)
	// serviceIDRE is a service id the gateway reads from a proxy user
	// name: 1 to 128 letters, digits, underscores or hyphens.
	serviceIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// ValidServiceID reports whether id is a service id a ProxyName can
// carry.
func ValidServiceID(id string) bool { return serviceIDRE.MatchString(id) }

// ProxyName is what a proxy user name tells the gateway of every call
// made with it. The gateway reads the name as words joined by ".":
// "hold", "service-<id>", or "hold.service-<id>". The zero value says
// nothing and is ProxyUser.
type ProxyName struct {
	// Hold makes each call that needs approval wait on its open
	// connection, as the X-OneCLI-Keep: false header does for one request.
	Hold bool
	// ServiceID names the service to use where more than one could serve
	// a call, as the x-onecli-service-id header does for one request.
	// Elsewhere the gateway ignores it. "" names none, and any other must
	// pass ValidServiceID.
	ServiceID string
}

// String is the proxy user name: the hold word first, then the service's.
func (n ProxyName) String() string {
	var words []string
	if n.Hold {
		words = append(words, holdWord)
	}
	if n.ServiceID != "" {
		words = append(words, serviceWordPrefix+n.ServiceID)
	}
	if len(words) == 0 {
		return ProxyUser
	}
	return strings.Join(words, ".")
}

// ParseProxyName reads a name String makes that says something. It
// reports false for ProxyUser and for any other name.
func ParseProxyName(user string) (ProxyName, bool) {
	if user == holdWord {
		return ProxyName{Hold: true}, true
	}
	rest, hold := strings.CutPrefix(user, holdWord+".")
	id, ok := strings.CutPrefix(rest, serviceWordPrefix)
	if !ok || !ValidServiceID(id) {
		return ProxyName{}, false
	}
	return ProxyName{Hold: hold, ServiceID: id}, true
}

// IsProxyName reports whether user is a name ParseProxyName reads.
func IsProxyName(user string) bool {
	_, ok := ParseProxyName(user)
	return ok
}

// Plain reports whether s holds only letters, digits and underscores.
func Plain(s string) bool { return plainRE.MatchString(s) }

// ValidToken reports whether s looks like an agent session token that is
// safe to put in a header and a file.
func ValidToken(s string) bool {
	return len(s) > len(TokenPrefix) && strings.HasPrefix(s, TokenPrefix) && Plain(s)
}

// ValidAPIHost reports whether s is a plain http or https URL, safe inside
// single quotes: no user part, query or fragment.
func ValidAPIHost(s string) bool { return apiHostRE.MatchString(s) }

// APIHost is the api agent.env in dir names, the one that started its
// session, or "" when there is none or it is not plainly safe.
func APIHost(dir string) string {
	_, apiHost := Held(dir)
	return apiHost
}

// Dir returns the folder for agent.env: ONECLI_HOME, then /etc/onecli for
// root, then ~/.config/onecli. It must be absolute and plainly safe.
func Dir() (string, error) {
	dir := os.Getenv(HomeVar)
	if dir == "" {
		if os.Geteuid() == 0 {
			dir = "/etc/onecli"
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("resolving home dir: %w", err)
			}
			dir = filepath.Join(home, ".config", "onecli")
		}
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("the folder for agent.env must be an absolute path")
	}
	if !dirRE.MatchString(filepath.ToSlash(dir)) {
		return "", errors.New("the folder for agent.env has a character that is not safe to write")
	}
	return dir, nil
}

// Settings is what agent.env holds.
type Settings struct {
	SessionID string
	VaultID   string
	Token     string
	// APIHost is the api that started the session. The CLI and the SDK
	// default to the hosted one, so without it an agent of any other
	// install calls the wrong server. Empty writes no line.
	APIHost    string
	Scheme     string
	Address    string
	CAFile     string
	BundleFile string
}

// Check refuses any value that is not plainly safe inside single quotes.
func (s Settings) Check() error {
	if !ValidToken(s.Token) {
		return errors.New("the server's answer had no agent session token that is safe to write")
	}
	if s.APIHost != "" && !ValidAPIHost(s.APIHost) {
		return errors.New("the api's address is not a plain http or https URL")
	}
	if s.Scheme != "http" && s.Scheme != "https" {
		return errors.New("the server's answer had a gateway scheme that is not http or https")
	}
	if s.Address == "" || !addressRE.MatchString(s.Address) {
		return errors.New("the server's answer had a gateway address that is not safe to write")
	}
	if !idRE.MatchString(s.SessionID) || !idRE.MatchString(s.VaultID) {
		return errors.New("the server's answer had an id that is not safe to write")
	}
	if s.CAFile == "" || !dirRE.MatchString(filepath.ToSlash(s.CAFile)) {
		return errors.New("the certificate path is not safe to write")
	}
	if s.BundleFile == "" || !dirRE.MatchString(filepath.ToSlash(s.BundleFile)) {
		return errors.New("the certificate bundle path is not safe to write")
	}
	return nil
}

// ProxyURL is the gateway proxy URL with the token inside, sent with
// the proxy user name user.
func (s Settings) ProxyURL(user string) string {
	return s.Scheme + "://" + user + ":" + s.Token + "@" + s.Address
}

// NoProxy is the NO_PROXY list. The agent's own calls to a self-hosted api
// go straight to it, not through the gateway, which refuses private
// addresses: a private IPv4 address or a single-label name is added. A
// public api host leaves the list as it was.
func (s Settings) NoProxy() string {
	const base = "localhost,127.0.0.1"
	u, err := url.Parse(s.APIHost)
	if err != nil {
		return base
	}
	host := u.Hostname()
	if host == "" || host == "localhost" || host == "127.0.0.1" {
		return base
	}
	if ip := net.ParseIP(host); ip != nil {
		// IPv6 literals stay out, as in the script: NO_PROXY spellings for
		// them differ between clients.
		if ip4 := ip.To4(); ip4 != nil && (ip4.IsPrivate() || ip4.IsLoopback() ||
			ip4.IsLinkLocalUnicast() || sharedAddressSpace.Contains(ip4)) {
			return base + "," + host
		}
		return base
	}
	if !strings.Contains(host, ".") || host == "host.docker.internal" {
		return base + "," + host
	}
	return base
}

// sharedAddressSpace is 100.64.0.0/10 (RFC 6598), the carrier-grade NAT
// range Tailscale hands out; net.IP.IsPrivate leaves it out.
var sharedAddressSpace = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// Pairs returns the exported variables in file order.
func (s Settings) Pairs() [][2]string { return s.PairsAs(ProxyName{}) }

// PairsAs is Pairs with the proxy URLs sent under name, for one command
// that holds its calls or names a service. agent.env always holds Pairs.
func (s Settings) PairsAs(name ProxyName) [][2]string {
	proxy := s.ProxyURL(name.String())
	noProxy := s.NoProxy()
	var out [][2]string
	if s.SessionID != "" {
		out = append(out, [2]string{SessionIDVar, s.SessionID})
		out = append(out, [2]string{VaultIDVar, s.VaultID})
	}
	out = append(out, [2]string{TokenVar, s.Token})
	if s.APIHost != "" {
		out = append(out, [2]string{APIHostVar, s.APIHost})
	}
	out = append(out, ProxyPairs(proxy, noProxy)...)
	out = append(out,
		[2]string{"NODE_EXTRA_CA_CERTS", s.CAFile},
		[2]string{"NODE_USE_ENV_PROXY", "1"},
		[2]string{"SSL_CERT_FILE", s.BundleFile},
		[2]string{"CURL_CA_BUNDLE", s.BundleFile},
		[2]string{"REQUESTS_CA_BUNDLE", s.BundleFile},
		[2]string{"GIT_SSL_CAINFO", s.BundleFile},
		[2]string{"PGSSLROOTCERT", s.BundleFile},
		// The AWS tools and Deno read their own names. The same list as
		// the connect script and the SDKs' environment write.
		[2]string{"AWS_CA_BUNDLE", s.BundleFile},
		[2]string{"DENO_CERT", s.BundleFile},
		[2]string{GHTokenVar, GHTokenPlaceholder},
	)
	return out
}

// GitRewrites turn GitHub's SSH addresses into https ones, as git's
// settings and their values, in order: SSH never reaches the gateway, and
// an agent holds no SSH key. Only the address changes, so an https remote
// works as before. The same list as the connect script and the SDKs'
// environment.
var GitRewrites = [][2]string{
	{"url.https://github.com/.insteadOf", "git@github.com:"},
	{"url.https://github.com/.insteadOf", "ssh://git@github.com/"},
	{"url.https://gist.github.com/.insteadOf", "git@gist.github.com:"},
	{"url.https://gist.github.com/.insteadOf", "ssh://git@gist.github.com/"},
}

// GitConfigAtVar says where GitRewrites start among git's settings from the
// environment (GIT_CONFIG_COUNT, _KEY_n and _VALUE_n, git 2.31 and later).
// An environment that has it has the rewrites already.
const GitConfigAtVar = "ONECLI_GIT_CONFIG_AT"

// gitCountRE is a GIT_CONFIG_COUNT the rewrites go after. Any other count
// is taken as none.
var gitCountRE = regexp.MustCompile(`^[1-9][0-9]{0,2}$`)

// GitConfigPairs are the variables that add GitRewrites to git's settings
// from an environment whose values getenv reads, in the order agent.env
// sets them. An environment may already pass settings this way, such as a
// container's safe.directory, so the rewrites go after them. None when the
// environment has the rewrites already.
func GitConfigPairs(getenv func(string) string) [][2]string {
	if getenv(GitConfigAtVar) != "" {
		return nil
	}
	at := 0
	if count := getenv("GIT_CONFIG_COUNT"); gitCountRE.MatchString(count) {
		at, _ = strconv.Atoi(count)
	}
	out := [][2]string{{GitConfigAtVar, strconv.Itoa(at)}}
	for i, kv := range GitRewrites {
		n := strconv.Itoa(at + i)
		out = append(out, [2]string{"GIT_CONFIG_KEY_" + n, kv[0]}, [2]string{"GIT_CONFIG_VALUE_" + n, kv[1]})
	}
	return append(out, [2]string{"GIT_CONFIG_COUNT", strconv.Itoa(at + len(GitRewrites))})
}

// GitConfigUndo takes GitRewrites back out of settings that GitConfigPairs
// added them to, whose values getenv reads: the names to remove, and the
// GIT_CONFIG_COUNT to put back ("" removes it too, when there were no
// settings before the rewrites). ok is false when the rewrites are not as
// GitConfigPairs left them, such as when a setting was added after them.
// Then nothing should change, so no other setting is lost.
func GitConfigUndo(getenv func(string) string) (remove []string, count string, ok bool) {
	at := getenv(GitConfigAtVar)
	added := GitConfigPairs(func(key string) string {
		if key == "GIT_CONFIG_COUNT" {
			return at
		}
		return ""
	})
	for _, kv := range added {
		if getenv(kv[0]) != kv[1] {
			return nil, "", false
		}
		if kv[0] != "GIT_CONFIG_COUNT" {
			remove = append(remove, kv[0])
		}
	}
	if at != "0" {
		count = at
	}
	return remove, count, true
}

// gitConfigText is the end of agent.env: GitConfigPairs as a shell works
// them out when it reads the file, word for word as the connect script
// writes it.
var gitConfigText = func() string {
	var b strings.Builder
	at := GitConfigAtVar
	b.WriteString("# git: GitHub's SSH addresses become https (git 2.31 and later), after any\n" +
		"# GIT_CONFIG_* settings this shell already has. Added once: a shell started\n" +
		"# from this one already has them.\n")
	fmt.Fprintf(&b, "if [ -z \"${%s-}\" ]; then\n", at)
	b.WriteString("  case ${GIT_CONFIG_COUNT-} in\n")
	fmt.Fprintf(&b, "    [1-9] | [1-9][0-9] | [1-9][0-9][0-9]) %s=$GIT_CONFIG_COUNT ;;\n", at)
	fmt.Fprintf(&b, "    *) %s=0 ;;\n", at)
	b.WriteString("  esac\n")
	fmt.Fprintf(&b, "  export %s\n", at)
	for i, kv := range GitRewrites {
		fmt.Fprintf(&b, "  export \"GIT_CONFIG_KEY_$((%s + %d))=%s\"\n", at, i, kv[0])
		fmt.Fprintf(&b, "  export \"GIT_CONFIG_VALUE_$((%s + %d))=%s\"\n", at, i, kv[1])
	}
	fmt.Fprintf(&b, "  export GIT_CONFIG_COUNT=$((%s + %d))\n", at, len(GitRewrites))
	b.WriteString("fi\n")
	return b.String()
}()

// GHTokenVar is the variable gh reads its token from.
const GHTokenVar = "GH_TOKEN"

// GHTokenPlaceholder satisfies gh, which refuses to run without a token.
// It is never a real credential: the gateway replaces it with the
// session's own on every call, and it names itself if it ever surfaces in
// an upstream 401. It always replaces a GH_TOKEN of the person's shell: a
// real token never reaches the agent.
const GHTokenPlaceholder = "onecli-gateway-placeholder"

// ProxyPairs are the proxy variables, in both casings, for proxy and the
// NO_PROXY list noProxy.
func ProxyPairs(proxy, noProxy string) [][2]string {
	return [][2]string{
		{"HTTPS_PROXY", proxy},
		{"HTTP_PROXY", proxy},
		{"https_proxy", proxy},
		{"http_proxy", proxy},
		{"NO_PROXY", noProxy},
		{"no_proxy", noProxy},
	}
}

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

// ReadSystemCAs returns the first file of SystemCAPaths that holds at
// least one certificate.
func ReadSystemCAs() ([]byte, error) {
	for _, p := range SystemCAPaths {
		data, err := os.ReadFile(p)
		if err == nil && HasCertificate(data) {
			return data, nil
		}
	}
	return nil, ErrNoSystemRoots
}

// WriteCABundle writes CABundleFileName in dir: the system roots, then
// gatewayPEM. dir must be private (see EnsurePrivateDir). It fails, and
// writes nothing, when no system roots are found or gatewayPEM holds no
// certificate. The one writer of the bundle, for run and the agent paths.
func WriteCABundle(dir, gatewayPEM string) (string, error) {
	if !HasCertificate([]byte(gatewayPEM)) {
		return "", errors.New("the gateway's certificate is not a PEM certificate")
	}
	roots, err := ReadSystemCAs()
	if err != nil {
		return "", err
	}
	if err := EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	buf.Write(roots)
	if len(roots) > 0 && roots[len(roots)-1] != '\n' {
		buf.WriteByte('\n')
	}
	buf.WriteString(gatewayPEM)
	path := filepath.Join(dir, CABundleFileName)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, buf.Bytes()) {
		return path, nil
	}
	if err := WriteFileFresh(path, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// HasCertificate reports whether data holds at least one PEM CERTIFICATE
// block.
func HasCertificate(data []byte) bool {
	for {
		var b *pem.Block
		b, data = pem.Decode(data)
		if b == nil {
			return false
		}
		if b.Type == "CERTIFICATE" {
			return true
		}
	}
}

// Render returns the file's text. Check must pass first.
func (s Settings) Render() string {
	var b strings.Builder
	b.WriteString("# Written by onecli. Holds this agent session's token.\n")
	for _, kv := range s.Pairs() {
		b.WriteString("export " + kv[0] + "='" + kv[1] + "'\n")
	}
	b.WriteString(gitConfigText)
	return b.String()
}

// WriteFileFresh writes data to path through a fresh file made next to it
// (never written through an existing file or link), then renames it in.
func WriteFileFresh(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clearing %s: %w", tmp, err)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("creating %s: %w", tmp, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("closing %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("setting mode on %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("moving %s into place: %w", path, err)
	}
	return nil
}

// Write checks s and writes agent.env in dir, mode 0600. dir must not be
// writable by group or others: anyone who can write there could swap the
// file for their own between writes. A dir this call creates is set to
// 0700. One that already exists with wider write access is refused, never
// changed, since it may be shared on purpose.
func Write(dir string, s Settings) (string, error) {
	if err := s.Check(); err != nil {
		return "", err
	}
	if err := EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, FileName)
	if err := WriteFileFresh(path, []byte(s.Render()), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// EnsurePrivateDir makes dir 0700 if missing, and refuses an existing dir
// (or a link to one) that group or others can write. Everything kept next
// to agent.env (the gateway certificate too) goes through it: anyone who
// can write the dir could swap those files for their own.
func EnsurePrivateDir(dir string) error {
	st, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
		// MkdirAll applies the umask. Set the mode the file's safety needs.
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("setting mode on %s: %w", dir, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by group or others (mode %04o): run chmod go-w %s, or pick another directory", dir, st.Mode().Perm(), dir)
	}
	return nil
}

// PrivateDir reports whether dir exists and group and others cannot write
// it. A file read from a dir that fails this may have been planted.
func PrivateDir(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir() && st.Mode().Perm()&0o022 == 0
}

// Read parses agent.env. Only lines of the form export NAME='value' count.
func Read(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		m := lineRE.FindStringSubmatch(strings.TrimSpace(sc.Text()))
		if m != nil {
			vals[m[1]] = m[2]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return vals, nil
}

// Source tells where a token came from.
type Source string

const (
	SourceEnv  Source = TokenVar
	SourceFile Source = FileName
	SourceNone Source = ""
)

// Token returns the agent session's token: ONECLI_AGENT_TOKEN, then
// agent.env in dir. A value that does not look like a token is ignored.
func Token(dir string) (string, Source) {
	if v := os.Getenv(TokenVar); ValidToken(v) {
		return v, SourceEnv
	}
	vals, err := Read(filepath.Join(dir, FileName))
	if err != nil {
		return "", SourceNone
	}
	if v := vals[TokenVar]; ValidToken(v) {
		return v, SourceFile
	}
	return "", SourceNone
}

// HeldToken is the token agent.env in dir already holds, if any.
func HeldToken(dir string) string {
	token, _ := Held(dir)
	return token
}

// Held is HeldToken and APIHost from one read of agent.env, for a caller
// that sends the one to the other: read apart, a connect in between would
// pair a new session's token with the API of the session before it.
func Held(dir string) (token, apiHost string) {
	vals, err := Read(filepath.Join(dir, FileName))
	if err != nil {
		return "", ""
	}
	if v := vals[TokenVar]; ValidToken(v) {
		token = v
	}
	if v := vals[APIHostVar]; ValidAPIHost(v) {
		apiHost = v
	}
	return token, apiHost
}

// ProfileLine is the one line that reads agent.env in every new shell.
func ProfileLine(envFile string) string {
	return "[ -r '" + envFile + "' ] && . '" + envFile + "'"
}

// fixedProfile is the one profile when the choice is not left to the
// shells here: ONECLI_PROFILE, then /etc/profile.d/onecli.sh for root. ""
// otherwise.
func fixedProfile() string {
	if p := os.Getenv(ProfileVar); p != "" {
		return p
	}
	if os.Geteuid() == 0 {
		if st, err := os.Stat("/etc/profile.d"); err == nil && st.IsDir() {
			return "/etc/profile.d/onecli.sh"
		}
	}
	return ""
}

// bashLoginFiles are the files a bash login shell looks for before
// ~/.profile, in its order. It reads the first that exists and no other.
var bashLoginFiles = []string{".bash_profile", ".bash_login"}

// zshProfile is the file a zsh login shell reads: .zprofile in ZDOTDIR,
// else in the home folder. zsh never reads ~/.profile.
func zshProfile(home string) string {
	if dir := os.Getenv("ZDOTDIR"); filepath.IsAbs(dir) {
		return filepath.Join(dir, ".zprofile")
	}
	return filepath.Join(home, ".zprofile")
}

// ProfilePaths returns the files that get the line that reads agent.env,
// so that a new login shell reads it whichever shell it is. With
// ONECLI_PROFILE, or for root with /etc/profile.d, it is that one file.
// Otherwise it is ~/.profile and the file of each shell that does not
// read ~/.profile here:
//
//   - bash reads ~/.bash_profile, else ~/.bash_login, in its place when
//     one exists. That one gets the line too. Neither is ever made: a new
//     ~/.bash_profile would stop bash reading the person's ~/.profile.
//   - zsh reads ~/.zprofile. It gets the line when it exists, and is
//     made when zsh is the login shell (SHELL): making it hides nothing.
//
// Other shells (fish) cannot read agent.env, which is sh syntax.
func ProfilePaths() ([]string, error) {
	if p := fixedProfile(); p != "" {
		return []string{p}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolving home dir: %w", err)
	}
	paths := []string{filepath.Join(home, ".profile")}
	for _, name := range bashLoginFiles {
		if p := filepath.Join(home, name); isFile(p) {
			paths = append(paths, p)
			break
		}
	}
	if p := zshProfile(home); isFile(p) || filepath.Base(os.Getenv("SHELL")) == "zsh" {
		paths = append(paths, p)
	}
	return paths, nil
}

// EveryProfilePath returns each file ProfilePaths can name here, whatever
// exists and whatever the login shell is now: where a line added earlier
// may still be, for taking it out.
func EveryProfilePath() ([]string, error) {
	if p := fixedProfile(); p != "" {
		return []string{p}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolving home dir: %w", err)
	}
	paths := []string{filepath.Join(home, ".profile")}
	for _, name := range bashLoginFiles {
		paths = append(paths, filepath.Join(home, name))
	}
	for _, p := range []string{zshProfile(home), filepath.Join(home, ".zprofile")} {
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// isFile reports whether path is a file, or a link to one.
func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// EnsureProfileLine appends the line that reads envFile to profile, once.
// Reports whether the file changed.
func EnsureProfileLine(profile, envFile string) (bool, error) {
	line := ProfileLine(envFile)
	data, err := os.ReadFile(profile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("reading %s: %w", profile, err)
	}
	if slices.Contains(strings.Split(string(data), "\n"), line) {
		return false, nil
	}
	f, err := os.OpenFile(profile, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return false, fmt.Errorf("opening %s: %w", profile, err)
	}
	prefix := ""
	if len(data) > 0 && data[len(data)-1] != '\n' {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + line + "\n")
	// A write can fail as late as the close: both count.
	if err = errors.Join(err, f.Close()); err != nil {
		return false, fmt.Errorf("writing %s: %w", profile, err)
	}
	return true, nil
}

// RemoveProfileLine removes the line that reads envFile from profile.
// Reports whether the file changed.
func RemoveProfileLine(profile, envFile string) (bool, error) {
	data, err := os.ReadFile(profile)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading %s: %w", profile, err)
	}
	line := ProfileLine(envFile)
	lines := strings.Split(string(data), "\n")
	kept := lines[:0]
	changed := false
	for _, l := range lines {
		if l == line {
			changed = true
			continue
		}
		kept = append(kept, l)
	}
	if !changed {
		return false, nil
	}
	// In place, not through a fresh file and a rename. A rename would be
	// whole or not at all, where a write cut short (the disk fills, the
	// machine dies) can leave a profile with its end missing. But a rename
	// swaps a link for a plain file, and a profile is often a link into a
	// person's dotfiles folder: every disconnect would quietly take their
	// shell setup out of that folder, for good. The file is small and goes
	// in one write, and the line was added through the same link (see
	// EnsureProfileLine). An existing file keeps its mode: the mode given
	// here is only for a file that is made.
	if err := os.WriteFile(profile, []byte(strings.Join(kept, "\n")), 0o644); err != nil { //nolint:gosec // a shell profile is not private, and it exists already
		return false, fmt.Errorf("writing %s: %w", profile, err)
	}
	return true, nil
}
