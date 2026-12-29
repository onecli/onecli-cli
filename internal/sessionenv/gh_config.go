package sessionenv

import (
	"fmt"
	"path/filepath"
)

const (
	// GHConfigDirVar is the variable that names the folder gh reads its
	// login and settings from, in place of the person's own.
	GHConfigDirVar = "GH_CONFIG_DIR"
	// GitHubTokenVar is the variable gh reads a token from when GH_TOKEN is
	// empty, before it looks in its folder.
	GitHubTokenVar = "GITHUB_TOKEN"
	// GHConfigDirName is the folder of gh's login next to agent.env. It is
	// not called gh: with ONECLI_HOME=~/.config that would be the person's
	// own gh folder.
	GHConfigDirName = "gh-config"

	ghHostsFile  = "hosts.yml"
	ghConfigFile = "config.yml"
)

// ghHosts is gh's login file with the placeholder as its token. The account
// is named as gh names the one of a GH_TOKEN. With ghConfig it is in the
// form gh keeps today: gh rewrites any older form, after a call to learn the
// account, and stops with an error where it cannot write.
const ghHosts = `github.com:
    git_protocol: https
    users:
        x-access-token:
            oauth_token: ` + GHTokenPlaceholder + `
    user: x-access-token
    oauth_token: ` + GHTokenPlaceholder + `
`

const ghConfig = "version: \"1\"\n"

// WriteGHConfig writes gh's login folder in dir and returns its path. It
// holds no secret: its token is GHTokenPlaceholder. What an earlier session
// left in the two files is replaced.
//
// Nothing removes the folder again, as with the certificate files: a shell
// still open after a disconnect names it, and with no login there gh would
// go on to the person's own in the system's keyring.
func WriteGHConfig(dir string) (string, error) {
	folder := filepath.Join(dir, GHConfigDirName)
	if err := EnsurePrivateDir(folder); err != nil {
		return "", fmt.Errorf("making gh's login folder: %w", err)
	}
	for _, f := range []struct{ name, text string }{{ghConfigFile, ghConfig}, {ghHostsFile, ghHosts}} {
		if err := WriteFileFresh(filepath.Join(folder, f.name), []byte(f.text), 0o600); err != nil {
			return "", fmt.Errorf("writing gh's login: %w", err)
		}
	}
	return folder, nil
}

// ghConfigText is the end of agent.env that moves gh's placeholder out of
// GH_TOKEN and into gh's login folder, where jcode is set up: jcode takes any
// GH_TOKEN for a GitHub Copilot login. GH_TOKEN is left empty, not unset, so
// a token of the shell still never reaches the agent.
//
// Everywhere else GH_TOKEN keeps the placeholder, which guards more: over it
// gh reads no GITHUB_TOKEN set later and no keyring, and refuses to log in or
// out. It also stays when the shell has a GITHUB_TOKEN, which gh would use in
// its place, and when the folder is not there.
//
// Both names are set on one line, which Read does not take for a value: it
// still finds the placeholder that disconnect takes out of an agent's
// settings.
func ghConfigText(folder string) string {
	return `# gh: jcode takes any GH_TOKEN for a GitHub Copilot login. Where jcode is set
# up, gh's placeholder is in a folder of its own. With a GITHUB_TOKEN here gh
# would use that one, so GH_TOKEN stays.
if [ -z "${GITHUB_TOKEN-}" ] && [ -d "${JCODE_HOME:-${HOME-}/.jcode}" ] &&
  [ -r '` + folder + `/` + ghHostsFile + `' ]; then
  export GH_TOKEN= GH_CONFIG_DIR='` + folder + `'
fi
`
}
