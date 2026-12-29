package cli

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// The editor settings `onecli run` writes a proxy credential into usually
// exist already, readable by others. After the write they are private.
func TestRunConfigWithACredentialIsMadePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not kept on Windows")
	}
	home, _ := sessionHome(t)
	proxy := "http://x:" + testToken + "@gw.example.com:10255"

	settings := filepath.Join(home, "User", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil { //nolint:gosec // as the editor makes it
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"editor.fontSize":13}`), 0o644); err != nil { //nolint:gosec // as the editor makes it
		t.Fatal(err)
	}
	if err := mergeVSCodeProxySettings(settings, "http://gw.example.com:10255", "Basic eDp5", map[string]string{"HTTPS_PROXY": proxy}); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, settings); got != 0o600 {
		t.Errorf("settings.json holds the token with mode %o, want 600", got)
	}
}

// A settings file that is a link into a dotfiles folder stays a link: the
// file it points at is made private and written, and nothing is swapped.
func TestRunConfigKeepsALinkedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and file modes differ on Windows")
	}
	home, _ := sessionHome(t)
	proxy := "http://x:" + testToken + "@gw.example.com:10255"
	dotfiles := filepath.Join(home, "dotfiles")
	if err := os.MkdirAll(dotfiles, 0o755); err != nil { //nolint:gosec // as a person makes it
		t.Fatal(err)
	}
	real, link := filepath.Join(dotfiles, "settings.json"), filepath.Join(home, "User", "settings.json")
	if err := os.WriteFile(real, nil, 0o644); err != nil { //nolint:gosec // as a person makes it
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil { //nolint:gosec // as the editor makes it
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := mergeVSCodeProxySettings(link, "http://gw.example.com:10255", "Basic eDp5", map[string]string{"HTTPS_PROXY": proxy}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("settings.json is no longer a link: %v", err)
	}
	if data, _ := os.ReadFile(real); !strings.Contains(string(data), testToken) { //nolint:gosec // the test's own file
		t.Errorf("the linked file was not written: %q", data)
	}
	if got := modeOf(t, real); got != 0o600 {
		t.Errorf("the linked file holds the token with mode %o, want 600", got)
	}
}

// Older versions wrote the proxy into Codex's config.toml, which Codex does
// not read. A run takes that line out, writes none, and leaves a proxy_url
// a person set.
func TestRunCodexTakesTheOldProxyLineOut(t *testing.T) {
	const mine = "model = \"x\"\n"
	const corp = "[network]\nproxy_url = \"http://corp:3128\"\n"
	for name, c := range map[string]struct{ held, want string }{
		"an older version's line": {mine + "\n[network]\nproxy_url = \"http://x:" + testToken + "@gw.example.com:10255\"\n", mine},
		"a person's proxy":        {corp, corp},
		"no proxy":                {mine, mine},
	} {
		t.Run(name, func(t *testing.T) {
			config := filepath.Join(filepath.Dir(codexSession(t)), "config.toml")
			put(t, config, c.held)
			runAs(t, newHarness(t), "codex")
			if got := readFile(t, config); got != c.want {
				t.Errorf("config.toml = %q, want %q", got, c.want)
			}
		})
	}
}

func TestRemoveOwnProxyURL(t *testing.T) {
	own := `proxy_url = "http://x:` + testToken + `@gw.example.com:10255"`
	for name, c := range map[string]struct {
		in, want string
		changed  bool
	}{
		"the section onecli added goes whole": {"model = \"x\"\n\n[network]\n" + own + "\n", "model = \"x\"\n", true},
		"a section with more keeps its rest":  {"[network]\n" + own + "\nother = 1\n", "[network]\nother = 1\n", true},
		"a run's forwarder is onecli's too":   {"[network]\nproxy_url = \"http://onecli:pw@127.0.0.1:5123\"\n", "", true},
		"a person's proxy stays":              {"[network]\nproxy_url = \"http://corp:3128\"\n", "[network]\nproxy_url = \"http://corp:3128\"\n", false},
		"a header with a blank line under it": {"[network]\n\n" + own + "\nallowed = true\n", "[network]\n\nallowed = true\n", true},
		"no proxy at all":                     {"model = \"x\"\n", "model = \"x\"\n", false},
	} {
		got, changed := removeOwnProxyURL(c.in)
		if got != c.want || changed != c.changed {
			t.Errorf("%s: got %q changed %v, want %q changed %v", name, got, changed, c.want, c.changed)
		}
	}
}

// disconnect takes the session's token back out of Codex's config and the
// editor's settings, and leaves a proxy a person set.
func TestDisconnectRemovesTheProxyLinesRunWrote(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	proxy := "http://x:" + testToken + "@gw.example.com:10255"

	toml := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(toml), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(toml, []byte("model = \"x\"\n\n[network]\nproxy_url = \""+proxy+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := vscodeSettingsPath("Cursor")
	if settings == "" || !strings.HasPrefix(settings, home) {
		t.Fatalf("the editor's settings are not under the test's home: %q", settings)
	}
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x:"+testToken))
	if err := mergeVSCodeProxySettings(settings, "http://gw.example.com:10255", auth,
		map[string]string{"HTTPS_PROXY": proxy, "HTTP_PROXY": proxy, "SSL_CERT_FILE": "/x/ca.pem"}); err != nil {
		t.Fatal(err)
	}
	// Something of the person's own in the same file.
	s := readSettingsMap(t, settings)
	s["editor.fontSize"] = float64(13)
	s[editorTerminalEnvKey()].(map[string]any)["MINE"] = "1"
	if err := writeSettings(settings, s); err != nil {
		t.Fatal(err)
	}

	h.ok("disconnect", "--local-only")
	for _, path := range []string{toml, settings} {
		data, err := os.ReadFile(path) //nolint:gosec // the test's own file
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), testToken) || strings.Contains(string(data), base64.StdEncoding.EncodeToString([]byte("x:"+testToken))) {
			t.Errorf("the token stays in %s after disconnect:\n%s", path, data)
		}
	}
	if data, _ := os.ReadFile(toml); string(data) != "model = \"x\"\n" { //nolint:gosec // the test's own file
		t.Errorf("config.toml = %q", data)
	}
	s = readSettingsMap(t, settings)
	term, _ := s[editorTerminalEnvKey()].(map[string]any)
	if s["editor.fontSize"] != float64(13) || term["MINE"] != "1" || len(term) != 1 || s["http.proxy"] != nil {
		t.Errorf("settings after disconnect = %v", s)
	}
	detached, _ := h.object()["detached"].([]any)
	if len(detached) != 2 {
		t.Errorf("disconnect listed %v", detached)
	}

	// A proxy a person set is not onecli's.
	if err := writeSettings(settings, map[string]any{"http.proxy": "http://corp:3128", "http.proxyAuthorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("me:secret"))}); err != nil {
		t.Fatal(err)
	}
	if changed, err := removeOwnEditorProxy(settings, false); err != nil || changed {
		t.Errorf("a person's proxy was touched: %v %v", changed, err)
	}
}

// connect and disconnect write an agent's settings file the same way: in
// place, private first. A person's ~/.claude/settings.json that is a link
// into a dotfiles folder stays a link, and the file it names is changed.
func TestConnectKeepsALinkedSettingsFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and file modes differ on Windows")
	}
	home, _ := sessionHome(t)
	dotfiles := filepath.Join(home, "dotfiles")
	if err := os.MkdirAll(dotfiles, 0o755); err != nil { //nolint:gosec // as a person makes it
		t.Fatal(err)
	}
	real := filepath.Join(dotfiles, "settings.json")
	if err := os.WriteFile(real, []byte(`{"theme":"dark"}`), 0o644); err != nil { //nolint:gosec // as a person makes it
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil { //nolint:gosec // as the agent makes it
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	pairs := [][2]string{{"HTTPS_PROXY", "http://x:" + testToken + "@gw.example.com:10255"}}
	check := func(step string, wantToken bool) {
		t.Helper()
		if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s: the settings file is no longer a link (%v)", step, err)
		}
		data, err := os.ReadFile(real)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), testToken) != wantToken || !strings.Contains(string(data), `"theme": "dark"`) {
			t.Fatalf("%s: the linked file holds %s", step, strings.ReplaceAll(string(data), testToken, "<token>"))
		}
		if st, _ := os.Stat(real); st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: the file that holds the token has mode %o", step, st.Mode().Perm())
		}
	}
	if err := setSettingsEnv(link, pairs); err != nil {
		t.Fatal(err)
	}
	check("connect", true)
	if changed, err := unsetSettingsEnv(link, pairs); err != nil || !changed {
		t.Fatalf("unset: changed %v, %v", changed, err)
	}
	check("disconnect", false)
}
