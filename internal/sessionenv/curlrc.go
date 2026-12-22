package sessionenv

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CurlHomeVar names the folder curl looks for its config file in first.
const CurlHomeVar = "CURL_HOME"

const (
	// curlDirName is the folder of curl's config file, next to the bundle.
	curlDirName = "curl"
	curlrcName  = ".curlrc"
	// curlrcHeader starts a config file written here, and tells it from
	// the user's own.
	curlrcHeader = "# Written by onecli, for the commands it starts.\n"
)

// CurlConfigPairs are the variables that make Windows' own curl trust the
// bundle at bundlePath, for a command whose environment getenv reads. That
// curl ignores CURL_CA_BUNDLE and SSL_CERT_FILE and reads only its config
// file, so one is written in a folder next to the bundle and CURL_HOME
// names it. The bundle's folder must be private (see EnsurePrivateDir).
//
// None, and nothing is written, on any other system, where curl follows
// the variables, and when bundlePath is "": a command that does not trust
// the gateway's certificate keeps curl's own checks.
func CurlConfigPairs(bundlePath string, getenv func(string) string) ([][2]string, error) {
	if runtime.GOOS != "windows" || bundlePath == "" {
		return nil, nil
	}
	dir, err := writeCurlConfig(bundlePath, getenv)
	if err != nil {
		return nil, err
	}
	return [][2]string{{CurlHomeVar, dir}}, nil
}

// writeCurlConfig writes the config file and returns its folder.
func writeCurlConfig(bundlePath string, getenv func(string) string) (string, error) {
	dir := filepath.Join(filepath.Dir(bundlePath), curlDirName)
	text := curlrcText(userCurlConfig(getenv), plainPath(bundlePath))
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

// userCurlConfig is the config file curl would read by itself, or "": the
// places curl on Windows looks in, in its order. One written here, which a
// command started inside another finds, stands for the user's file it
// names. curl also looks next to its own program, which is not known here.
func userCurlConfig(getenv func(string) string) string {
	both := []string{curlrcName, "_curlrc"}
	for _, place := range []struct {
		env, sub string
		names    []string
	}{
		{CurlHomeVar, "", both},
		{"XDG_CONFIG_HOME", "", []string{"curlrc"}},
		{"HOME", "", both},
		{"USERPROFILE", "", both},
		{"APPDATA", "", both},
		{"USERPROFILE", "Application Data", both},
		{CurlHomeVar, ".config", []string{"curlrc"}},
		{"HOME", ".config", []string{"curlrc"}},
	} {
		root := getenv(place.env)
		if root == "" {
			continue
		}
		for _, name := range place.names {
			path, err := filepath.Abs(filepath.Join(root, place.sub, name))
			if err != nil || !isFile(path) {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if rest, ours := strings.CutPrefix(string(data), curlrcHeader); ours {
				path = namedCurlConfig(rest)
				// Gone since, it would make curl fail.
				if path == "" || !isFile(path) {
					return ""
				}
			}
			return plainPath(path)
		}
	}
	return ""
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
