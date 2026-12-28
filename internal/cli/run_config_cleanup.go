package cli

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// `onecli run` writes the gateway's proxy, with its credential, into the
// config files of agents that read no proxy from the environment: Codex's
// config.toml and an Electron editor's settings.json. From a place that
// holds a session that credential is the session's token. disconnect takes
// those lines out again, and only those: a proxy a person set is not
// onecli's (see ownProxyURL) and stays.

// writePrivateInPlace writes a config file that holds the proxy's
// credential. The mode of an os.WriteFile applies only to a file it
// creates, and these files usually exist already, readable by others: so
// the file is made private first, and written after. It is written in
// place, never swapped for a new file: a person's settings file is often
// a link into a dotfiles folder, and the link must stay.
func writePrivateInPlace(path string, data []byte) error {
	if _, err := os.Stat(path); err == nil {
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o600)
}

// removeOwnProxyURL drops the proxy_url line onecli wrote from a TOML
// config, and the [network] header above it when nothing else is under
// it. Reports whether anything changed.
func removeOwnProxyURL(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		m := proxyURLLineRE.FindStringSubmatch(line)
		if m == nil || !ownProxyURL(m[2]) {
			continue
		}
		from, to := i, i+1
		// The table is empty when the next line that is not blank is
		// another table's header, or there is none.
		sectionEnds := true
		for _, next := range lines[to:] {
			if t := strings.TrimSpace(next); t != "" {
				sectionEnds = strings.HasPrefix(t, "[")
				break
			}
		}
		if i > 0 && strings.TrimSpace(lines[i-1]) == "[network]" && sectionEnds {
			from = i - 1
			// The blank line onecli put before the header goes with it.
			if from > 0 && strings.TrimSpace(lines[from-1]) == "" {
				from--
			}
		}
		return strings.Join(append(lines[:from:from], lines[to:]...), "\n"), true
	}
	return content, false
}

// ownProxyAuthorization reports whether an editor's http.proxyAuthorization
// value is one onecli wrote: Basic, with a session token as the password,
// or the user name of a run's local forwarder.
func ownProxyAuthorization(value string) bool {
	encoded, ok := strings.CutPrefix(value, "Basic ")
	if !ok {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	user, pass, _ := strings.Cut(string(raw), ":")
	return strings.HasPrefix(pass, sessionenv.TokenPrefix) || user == localproxy.Username
}

// editorTerminalEnvKey is the settings key of the editor's terminal
// environment on this system.
func editorTerminalEnvKey() string {
	switch runtime.GOOS {
	case "linux":
		return "terminal.integrated.env.linux"
	case "windows":
		return "terminal.integrated.env.windows"
	default:
		return "terminal.integrated.env.osx"
	}
}

// dropOwnEditorProxy drops from an editor's settings, as read, what
// mergeVSCodeProxySettings wrote. Reports whether anything was dropped.
func dropOwnEditorProxy(settings map[string]any) bool {
	changed := false
	if auth, _ := settings["http.proxyAuthorization"].(string); ownProxyAuthorization(auth) {
		delete(settings, "http.proxyAuthorization")
		delete(settings, "http.proxy")
		changed = true
	}
	termKey := editorTerminalEnvKey()
	if term, _ := settings[termKey].(map[string]any); term != nil {
		proxyGone := false
		for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
			if v, _ := term[k].(string); ownProxyURL(v) {
				delete(term, k)
				proxyGone = true
			}
		}
		if proxyGone {
			// The certificate paths went in with the proxy, for it alone.
			for _, k := range caTrustKeys {
				delete(term, k)
			}
			if len(term) == 0 {
				delete(settings, termKey)
			}
			changed = true
		}
	}
	return changed
}

// removeOwnEditorProxy drops from an editor's settings.json what
// mergeVSCodeProxySettings wrote. Reports whether the file changed. A
// file that is not plain JSON is left as it is.
func removeOwnEditorProxy(path string) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		return false, nil //nolint:nilerr // no file, nothing to undo
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	if !dropOwnEditorProxy(settings) {
		return false, nil
	}
	out, err := json.MarshalIndent(settings, "", "    ")
	if err != nil {
		return false, err
	}
	return true, writePrivateInPlace(path, append(out, '\n'))
}

// ownedRunConfig names the agent config files that hold a proxy line of
// onecli's now: the ones undoRunConfig would change. It changes nothing.
func ownedRunConfig(home string) []string {
	var held []string
	for _, a := range supportedAgents {
		if a.spec.nativeProxyConfig != "" {
			path := filepath.Join(home, a.spec.nativeProxyConfig, "config.toml")
			if data, err := os.ReadFile(path); err == nil { //nolint:gosec // a fixed file under the home folder
				if _, ok := removeOwnProxyURL(string(data)); ok {
					held = append(held, path)
				}
			}
		}
		if a.spec.configDir != "" {
			if path := vscodeSettingsPath(a.spec.configDir); path != "" {
				if _, err := os.Stat(path); err != nil {
					continue
				}
				if settings, err := readSettings(path); err == nil && dropOwnEditorProxy(settings) {
					held = append(held, path)
				}
			}
		}
	}
	return held
}

// undoRunConfig takes onecli's proxy lines out of every agent config file
// `onecli run` writes them into. Returns the files it changed.
func undoRunConfig(home string) []string {
	var changed []string
	for _, a := range supportedAgents {
		if a.spec.nativeProxyConfig != "" {
			path := filepath.Join(home, a.spec.nativeProxyConfig, "config.toml")
			if data, err := os.ReadFile(path); err == nil { //nolint:gosec // a fixed file under the home folder
				if updated, ok := removeOwnProxyURL(string(data)); ok && writePrivateInPlace(path, []byte(updated)) == nil {
					changed = append(changed, path)
				}
			}
		}
		if a.spec.configDir != "" {
			if path := vscodeSettingsPath(a.spec.configDir); path != "" {
				if ok, err := removeOwnEditorProxy(path); err == nil && ok {
					changed = append(changed, path)
				}
			}
		}
	}
	return changed
}
