package sessionenv

import (
	"fmt"
	"os"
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

// RemoveGHConfig removes the folder WriteGHConfig made in dir. None there is
// no error.
func RemoveGHConfig(dir string) error {
	return os.RemoveAll(filepath.Join(dir, GHConfigDirName))
}

// ghConfigText is the end of agent.env that moves gh's placeholder out of
// GH_TOKEN and into gh's login folder. Other tools read GH_TOKEN too, and
// some take any value there for a GitHub Copilot login. GH_TOKEN is left
// empty, not unset, so a token of the shell still never reaches the agent.
// It keeps the placeholder when the shell has a GITHUB_TOKEN, which gh would
// use in its place, and when the folder is not there.
func ghConfigText(folder string) string {
	return `# gh: its placeholder is in a folder of its own. Other tools take a GH_TOKEN
# for a GitHub Copilot login. With a GITHUB_TOKEN here gh would use that one,
# so GH_TOKEN stays.
if [ -z "${GITHUB_TOKEN-}" ] && [ -r '` + folder + `/` + ghHostsFile + `' ]; then
  export GH_TOKEN= GH_CONFIG_DIR='` + folder + `'
fi
`
}
