package sessionenv

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// CurlHomeVar names the folder curl looks for its config file in first.
const CurlHomeVar = "CURL_HOME"

const (
	// curlDirName is the folder of curl's config files, next to the bundle.
	curlDirName = "curl"
	curlrcName  = ".curlrc"
	// underscoreCurlrcName is the other name curl on Windows looks for.
	underscoreCurlrcName = "_curlrc"
	// curlrcHeader starts a config file written here, and tells it from
	// the user's own.
	curlrcHeader = "# Written by onecli, for the commands it starts.\n"
)

// CurlConfigPairs are the variables that make Windows' own curl trust the
// bundle at bundlePath, for a command that starts the program at binary in
// the environment getenv reads. That curl ignores CURL_CA_BUNDLE and
// SSL_CERT_FILE and reads only its config file, so one is written next to
// the bundle and CURL_HOME names its folder. The bundle's folder must be
// private (see EnsurePrivateDir).
//
// None, and nothing is written, on any other system, where curl follows
// the variables, and when bundlePath is "": a command that does not trust
// the gateway's certificate keeps curl's own checks.
func CurlConfigPairs(bundlePath, binary string, getenv func(string) string) ([][2]string, error) {
	if runtime.GOOS != "windows" || bundlePath == "" {
		return nil, nil
	}
	dir, err := writeCurlConfig(bundlePath, curlProgram(binary), getenv)
	if err != nil {
		return nil, err
	}
	return [][2]string{{CurlHomeVar, dir}}, nil
}

// curlProgram is the curl a command runs that starts the program at binary:
// that program, or the first curl.exe on the PATH. "" when there is none.
func curlProgram(binary string) string {
	const name = "curl.exe"
	if strings.EqualFold(filepath.Base(binary), name) {
		return binary
	}
	// The error is also for one in the current folder, which is not used.
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

// writeCurlConfig writes the config file and returns its folder. The folder
// is named after the text, so commands that start with different configs of
// the user's own never change each other's file.
func writeCurlConfig(bundlePath, curl string, getenv func(string) string) (string, error) {
	text := curlrcText(userCurlConfig(curl, getenv), plainPath(bundlePath))
	sum := sha256.Sum256([]byte(text))
	dir := filepath.Join(filepath.Dir(bundlePath), curlDirName, hex.EncodeToString(sum[:8]))
	if err := EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, curlrcName)
	if existing, err := os.ReadFile(path); err != nil || string(existing) != text {
		if err := WriteFileFresh(path, []byte(text), 0o600); err != nil {
			return "", fmt.Errorf("writing curl's config: %w", err)
		}
	}
	return plainPath(dir), nil
}

// curlrcText is the config file: the user's own first, since curl reads
// only one by itself, then our lines, as the last cacert counts. The
// gateway's certificates name no list of revoked ones, which Windows' curl
// refuses by default. ssl-revoke-best-effort (curl 7.70 and later) lets a
// missing or unreachable list pass. A certificate known to be revoked is
// still refused, and every other check stays.
func curlrcText(userConfig, bundlePath string) string {
	var b strings.Builder
	b.WriteString(curlrcHeader)
	if userConfig != "" {
		b.WriteString("config = " + curlQuote(userConfig) + "\n")
	}
	b.WriteString("cacert = " + curlQuote(bundlePath) + "\n")
	b.WriteString("ssl-revoke-best-effort\n")
	return b.String()
}

// curlEscapes are the escapes curl reads inside double quotes, and
// curlUnescapes read them back.
var (
	curlEscapes   = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\t", `\t`, "\n", `\n`, "\r", `\r`, "\v", `\v`)
	curlUnescapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\t`, "\t", `\n`, "\n", `\r`, "\r", `\v`, "\v")
)

func curlQuote(s string) string { return `"` + curlEscapes.Replace(s) + `"` }

// userCurlConfig is the config file the program curl would read by itself,
// or "": the one in the home folders, else the one next to the program. One
// written here, which a command started inside another finds, stands for the
// user's file it names.
func userCurlConfig(curl string, getenv func(string) string) string {
	path, text := homeCurlConfig(getenv)
	if rest, ours := strings.CutPrefix(text, curlrcHeader); ours {
		// Gone since, it would make curl fail.
		if path = namedCurlConfig(rest); !isFile(path) {
			path = ""
		}
	}
	if path == "" && curl != "" {
		path, _ = readFirst(filepath.Dir(curl), curlrcName, underscoreCurlrcName)
	}
	return plainPath(path)
}

// homeCurlConfig is the config file curl on Windows finds in the home
// folders, and its text: the places it looks in, in its order (findfile in
// curl's tool_findfile.c).
func homeCurlConfig(getenv func(string) string) (path, text string) {
	dotted := []string{curlrcName, underscoreCurlrcName}
	noDotTried := false
	for _, place := range []struct {
		env, sub string
		noDot    bool // the file is named curlrc there
	}{
		{CurlHomeVar, "", false},
		{"XDG_CONFIG_HOME", "", true},
		{"HOME", "", false},
		{"USERPROFILE", "", false},
		{"APPDATA", "", false},
		{"USERPROFILE", "Application Data", false},
		{CurlHomeVar, ".config", true},
		{"HOME", ".config", true},
	} {
		root := getenv(place.env)
		if root == "" {
			continue
		}
		names := dotted
		if place.noDot {
			// curl tries only the first of these that is set, and after it
			// no _curlrc either.
			if noDotTried {
				continue
			}
			noDotTried = true
			names, dotted = []string{"curlrc"}, dotted[:1]
		}
		if path, text = readFirst(filepath.Join(root, place.sub), names...); path != "" {
			return path, text
		}
	}
	return "", ""
}

// readFirst reads the first of names in dir that is a file this user can
// read. path is its full path, or "".
func readFirst(dir string, names ...string) (path, text string) {
	for _, name := range names {
		path, err := filepath.Abs(filepath.Join(dir, name))
		if err != nil || !isFile(path) {
			continue
		}
		if data, err := os.ReadFile(path); err == nil {
			return path, string(data)
		}
	}
	return "", ""
}

// namedCurlConfig is the user's file that a config file written here
// names on the line after its header, or "".
func namedCurlConfig(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	quoted, ok := strings.CutPrefix(line, `config = "`)
	if !ok {
		return ""
	}
	return curlUnescapes.Replace(strings.TrimSuffix(quoted, `"`))
}
