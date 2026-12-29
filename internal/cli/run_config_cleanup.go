package cli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// `onecli run` writes the gateway's proxy, with its credential, into an
// Electron editor's settings.json: it reads no credential from the
// environment's proxy. Older versions wrote it into Codex's config.toml
// too, as [network] proxy_url. Codex does not read that setting, and reads
// the environment's proxy. From a place that holds a session the credential
// is the session's token. disconnect takes those lines out again, and only
// those: a proxy a person set is not onecli's (see ownProxyURL) and stays.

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
// mergeVSCodeProxySettings wrote. Reports whether it held any. With dryRun
// it only looks. A file that is not plain JSON is left as it is.
func removeOwnEditorProxy(path string, dryRun bool) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		return false, nil //nolint:nilerr // no file, nothing to undo
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	if held := dropOwnEditorProxy(settings); !held || dryRun {
		return held, nil
	}
	out, err := json.MarshalIndent(settings, "", "    ")
	if err != nil {
		return false, err
	}
	return true, writePrivateInPlace(path, append(out, '\n'))
}

// removeCodexProxyLine takes the proxy line older versions wrote out of
// Codex's config.toml, and reports whether path held one. With dryRun it
// only looks.
func removeCodexProxyLine(path string, dryRun bool) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	updated, held := removeOwnProxyURL(string(data))
	if !held || dryRun {
		return held, nil
	}
	return true, writePrivateInPlace(path, []byte(updated))
}

// codexConfigPath is the config.toml older versions wrote the proxy into.
func codexConfigPath(home string) string { return filepath.Join(home, ".codex", "config.toml") }

// dropCodexProxyLine takes the proxy line of older versions out before
// Codex starts: a Codex that checks its config strictly does not start
// with it. A failure is a warning: the run goes on.
func dropCodexProxyLine(out *output.Printer) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	path := codexConfigPath(home)
	switch held, err := removeCodexProxyLine(path, false); {
	case err != nil:
		out.Warn("could not take the proxy line of an older onecli out of " + path + ": " + err.Error())
	case held:
		out.Stderr("onecli: took the proxy line of an older onecli out of " + path + ": Codex does not read it.")
	}
}

// undoRunConfig takes onecli's proxy lines out of every agent config file
// `onecli run` writes them into, or did. Returns the files that held one.
// With dryRun it changes nothing.
func undoRunConfig(home string, dryRun bool) []string {
	var changed []string
	codex := codexConfigPath(home)
	if held, err := removeCodexProxyLine(codex, dryRun); err == nil && held {
		changed = append(changed, codex)
	}
	for _, a := range supportedAgents {
		if a.spec.configDir == "" {
			continue
		}
		if path := vscodeSettingsPath(a.spec.configDir); path != "" {
			if held, err := removeOwnEditorProxy(path, dryRun); err == nil && held {
				changed = append(changed, path)
			}
		}
	}
	return changed
}
