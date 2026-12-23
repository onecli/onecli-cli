package sessionenv

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Masked stands in a command line for a value that looks like a
// credential.
const Masked = "***"

// secretNames are the names that name a secret: a name does when, in
// lower case with "-" and " " turned into "_", it holds one of these. The
// approve page masks a request's body by the same names, so a person sees
// the same values hidden in a command and in the call it makes.
var secretNames = []string{
	"authorization", "password", "passwd", "secret", "token", "api_key", "apikey",
	"access_key", "accesskey", "private_key", "client_secret", "refresh_token",
	"twofactor", "two_factor", "cookie",
}

// secretWholeName names a secret only as a whole name: it is part of too
// many words that are none (spinner, mapping).
const secretWholeName = "pin"

// queryNames name a credential in the query of a URL, on top of
// secretNames, when the parameter's name holds one of them: a request's
// signature (sig, X-Amz-Signature), X-Amz-Credential, a token under
// another word (tempauth), OAuth's code, and a handle that authorizes by
// itself (session_id, upload_id). The approve page masks the query of the
// call itself by the same names.
var queryNames = []string{"sig", "auth", "code", "credential", "session", "upload_id"}

// namesSecret reports whether name names a secret (secretNames).
func namesSecret(name string) bool {
	name = strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(name))
	if strings.Trim(name, "_") == secretWholeName {
		return true
	}
	for _, secret := range secretNames {
		if strings.Contains(name, secret) {
			return true
		}
	}
	return false
}

// namesQuerySecret reports whether name names a credential as a parameter
// of a URL's query: a name that names a secret anywhere (namesSecret), one
// that ends in "key" (Google's key, subscription-key), and one that holds
// one of queryNames. It names more than it must, a cursor called
// next_token among them: a harmless value masked costs a little reading.
func namesQuerySecret(name string) bool {
	if unescaped, err := url.QueryUnescape(name); err == nil {
		name = unescaped
	}
	name = strings.ToLower(name)
	if strings.HasSuffix(name, "key") || namesSecret(name) {
		return true
	}
	for _, credential := range queryNames {
		if strings.Contains(name, credential) {
			return true
		}
	}
	return false
}

// userFlags are the flags whose value is name:secret.
var userFlags = []string{"-u", "--user", "--proxy-user", "-U"}

var (
	// flagRE is a flag alone in its word: its value is the next word.
	flagRE = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	// headerRE is a word that is a header, "Name: value", also behind the
	// flag that takes one.
	headerRE = regexp.MustCompile(`^(-H|--header=|--proxy-header=)?([A-Za-z0-9_-]+):\s*(\S.*)$`)
	// keyRE is the KEY of a word KEY=VALUE or --flag=VALUE.
	keyRE = regexp.MustCompile(`^-{0,2}[A-Za-z0-9_.-]+$`)
	// pairRE is one key=value of a query string or a form body.
	pairRE = regexp.MustCompile(`(^|[?&;\s])([A-Za-z0-9_.\[\]%-]+)=([^&;#\s]*)`)
	// queryRE is a URL, or an address with no scheme, up to its query's
	// "?", then the query. The query ends where the text around the URL
	// ends it: at a space, a "#", a quote, or a character no URL holds
	// unencoded (the backslash and the brackets of JSON and of a shell
	// line). What follows the URL is the person's to read.
	queryRE = regexp.MustCompile(`([^\s?#]+\?)([^\s#"'<>\\^{}|\x60]*)`)
	// userinfoRE is the part of a URL before its host that names who asks.
	// The secret may hold an "@": the last one before the path ends it.
	userinfoRE = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^/?#\s:@]*)(:[^/?#\s]*)?@`)
	// jsonRE is a JSON member whose value is a string, a number or a word.
	jsonRE = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"(\s*:\s*)(?:"(?:[^"\\]|\\.)*(?:"|$)|[^\s,}\]"\[{]+)`)
	// schemeRE is a token behind the scheme of an Authorization header.
	schemeRE = regexp.MustCompile(`(?i)\b(Bearer|Basic)(\s+)[^\s"',;]+`)

	// The same inside one word that holds a whole command line, as the
	// script of `sh -c` does: a flag that names a secret with its value,
	// "name: value" up to the quote or the line's end, and "name=value" up
	// to the next space. Quotes may be escaped there.
	innerUserRE   = regexp.MustCompile(`(^|\s)(-u|-U|--user|--proxy-user)(\s+|=)("[^"]*"|'[^']*'|\S+)`)
	innerFlagRE   = regexp.MustCompile(`(?i)(^|\s)(--?` + innerName + `)(\s+)(?:"[^"]*"|'[^']*'|[^\s'"-]\S*)`)
	innerHeaderRE = regexp.MustCompile(`(?i)(` + innerName + `[\\"']*:\s*[\\"']*)[^"'\\\n]+`)
	innerPairRE   = regexp.MustCompile(`(?i)(` + innerName + `[\\"']*=[\\"']*)[^\s"'&;\\]+`)
)

// innerName is a name that names a secret, as a pattern: secretNames with
// any of "_", "-" and " " where a name has "_", and secretWholeName.
var innerName = func() string {
	names := make([]string, len(secretNames))
	for i, name := range secretNames {
		names[i] = strings.ReplaceAll(name, "_", "[-_ ]")
	}
	return `(?:[A-Za-z0-9_-]*(?:` + strings.Join(names, "|") + `)[A-Za-z0-9_-]*|\b` + secretWholeName + `\b)`
}()

// MaskCredentials is argv with each value that looks like a credential
// turned into Masked, for a command line a person reads (CommandLine).
// The command itself runs with argv as it is. It masks more than it must:
// a harmless value masked costs a little reading, a credential shown is a
// leak. What it masks:
//
//   - the secret of a URL: scheme://name:secret@host, scheme://secret@host
//   - KEY=VALUE and --flag=VALUE whose key names a secret, and each such
//     pair of a form body
//   - each pair of a URL's query whose name names a credential there
//     (namesQuerySecret): ?key=, ?sig=, ?code=
//   - the word after a flag whose name names a secret
//   - a header "Name: value" whose name names a secret
//   - the secret of name:secret after -u, --user, --proxy-user and -U
//   - a JSON member whose key names a secret
//   - the token after "Bearer" and "Basic"
//
// "Names a secret" is namesSecret, for all of them but a URL's query.
func MaskCredentials(argv []string) []string {
	out := make([]string, len(argv))
	for i, word := range argv {
		before := ""
		if i > 0 {
			before = argv[i-1]
		}
		out[i] = maskWord(before, word)
	}
	return out
}

// maskWord is word masked, where before is the word in front of it.
func maskWord(before, word string) string {
	if !strings.HasPrefix(word, "-") && flagRE.MatchString(before) {
		switch {
		case namesSecret(before):
			return Masked
		case slices.Contains(userFlags, before):
			return maskUser(word)
		}
	}
	if m := headerRE.FindStringSubmatch(word); m != nil && namesSecret(m[2]) {
		return m[1] + m[2] + ": " + Masked
	}
	for _, flag := range userFlags {
		// The value in the flag's own word: --user=name:secret, -uname:secret.
		short := !strings.HasPrefix(flag, "--")
		if value, ok := strings.CutPrefix(word, flag+"="); ok && !short {
			return flag + "=" + maskUser(value)
		}
		if value, ok := strings.CutPrefix(word, flag); ok && short && value != "" {
			return flag + maskUser(value)
		}
	}
	// A word with a space is taken as a command line (maskInner), where
	// the value ends at the space: masking it all would hide the rest of
	// a script from the person who approves it.
	if key, value, ok := strings.Cut(word, "="); ok && value != "" && keyRE.MatchString(key) && namesSecret(key) &&
		!isForm(word) && !strings.ContainsAny(word, " \t\n") {
		return key + "=" + Masked
	}
	word = queryRE.ReplaceAllStringFunc(word, func(found string) string {
		m := queryRE.FindStringSubmatch(found)
		return m[1] + maskPairs(m[2], namesQuerySecret)
	})
	word = maskPairs(word, namesSecret)
	word = userinfoRE.ReplaceAllStringFunc(word, func(found string) string {
		m := userinfoRE.FindStringSubmatch(found)
		if m[3] == "" {
			return m[1] + Masked + "@"
		}
		return m[1] + m[2] + ":" + Masked + "@"
	})
	word = jsonRE.ReplaceAllStringFunc(word, func(member string) string {
		m := jsonRE.FindStringSubmatch(member)
		if !namesSecret(m[1]) {
			return member
		}
		return `"` + m[1] + `"` + m[2] + `"` + Masked + `"`
	})
	word = schemeRE.ReplaceAllString(word, "${1}${2}"+Masked)
	if strings.ContainsAny(word, " \t\n") {
		word = maskInner(word)
	}
	return word
}

// maskPairs is text with the value of each key=value masked whose key
// names a secret, as names says. A value that is masked already stays as
// it is: it was a URL's, and masking it again would take what follows the
// URL in the word.
func maskPairs(text string, names func(string) bool) string {
	return pairRE.ReplaceAllStringFunc(text, func(pair string) string {
		m := pairRE.FindStringSubmatch(pair)
		if m[3] == "" || strings.HasPrefix(m[3], Masked) || !names(m[2]) {
			return pair
		}
		return m[1] + m[2] + "=" + Masked
	})
}

// maskInner masks inside a word that holds spaces: the flags, headers and
// pairs of a command line written as one word.
func maskInner(word string) string {
	word = innerUserRE.ReplaceAllStringFunc(word, func(found string) string {
		m := innerUserRE.FindStringSubmatch(found)
		return m[1] + m[2] + m[3] + maskUser(m[4])
	})
	word = innerFlagRE.ReplaceAllString(word, "${1}${2}${3}"+Masked)
	word = innerHeaderRE.ReplaceAllString(word, "${1}"+Masked)
	return innerPairRE.ReplaceAllString(word, "${1}"+Masked)
}

// maskUser is a value name:secret with its secret masked. A value with no
// ":" is a name alone, and stays. Quotes around the value stay too.
func maskUser(value string) string {
	name, secret, ok := strings.Cut(value, ":")
	if !ok || secret == "" {
		return value
	}
	quote := ""
	if q := name[:min(len(name), 1)]; (q == `"` || q == "'") && strings.HasSuffix(secret, q) {
		quote = q
	}
	return name + ":" + Masked + quote
}

// isForm reports whether word is a form body: pairs joined by "&", each
// with its "=".
func isForm(word string) bool {
	pairs := strings.Split(word, "&")
	if len(pairs) < 2 {
		return false
	}
	for _, pair := range pairs {
		if key, _, ok := strings.Cut(pair, "="); !ok || key == "" {
			return false
		}
	}
	return true
}
