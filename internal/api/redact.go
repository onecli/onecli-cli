package api

import "regexp"

// secretShapes are the secrets a password manager connection is made
// with: a 1Password service account token (ops_...) and a Bitwarden
// pairing code (64 hex, an underscore, 64 hex). A server or a proxy that
// echoes one back in an error must not have it printed.
var secretShapes = []*regexp.Regexp{
	regexp.MustCompile(`ops_[A-Za-z0-9+/=_.-]{8,}`),
	regexp.MustCompile(`[0-9A-Fa-f]{64}_[0-9A-Fa-f]{64}`),
}

// redactSecrets replaces every secret shape in a server's message with
// Hidden.
func redactSecrets(s string) string {
	for _, re := range secretShapes {
		s = re.ReplaceAllString(s, Hidden)
	}
	return s
}
