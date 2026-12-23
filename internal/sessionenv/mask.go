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

const (
	// queryEnds end a value in a URL's query as a server ends it: the next
	// pair and the fragment. A ";", a quote and a bracket are the value's.
	queryEnds = "&#"
	// valueEnds end the value of a key=value anywhere else: the next pair
	// of a form body, and the ";" or the space behind a variable.
	valueEnds = "&; \t\n\f\r"
)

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
	// pairRE is where one key=value starts, in a query string, a fragment
	// or a form body: what stands in front of the key, the key, the "=".
	pairRE = regexp.MustCompile(`(?:^|[?&;#\s])([A-Za-z0-9_.\[\]%-]+)=`)
	// queryRE is a URL, or an address with no scheme, up to its query's
	// "?", then all that follows up to the next space (query).
	queryRE = regexp.MustCompile(`([^\s?#]+\?)(\S*)`)
	// quotedRE is the end of the text in front of a query whose URL was
	// written inside quotes: the quote, with its backslash when it has
	// one, right in front of the URL's scheme.
	quotedRE = regexp.MustCompile(`(\\?["'])[A-Za-z][A-Za-z0-9+.-]*://[^"']*$`)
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
//   - each pair of a URL's query, and of the fragment behind it, whose
//     name names a credential there (namesQuerySecret): ?key=, ?sig=, ?code=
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
	word = maskPairs(word)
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

// maskPairs is word with the value of each key=value masked whose key
// names a secret. Behind the "?" of a URL the key goes by the names a
// query has (namesQuerySecret) and the value ends as query.valueEnd says.
// Anywhere else the key goes by namesSecret, and the value ends at one of
// valueEnds. The word is read once, as it was typed: no value is left
// alone for looking masked.
func maskPairs(word string) string {
	queries := urlQueries(word)
	var out strings.Builder
	shown := 0
	for _, at := range pairRE.FindAllStringSubmatchIndex(word, -1) {
		key, value := word[at[2]:at[3]], at[1]
		if value < shown {
			// It stands inside a value that is masked.
			continue
		}
		i := slices.IndexFunc(queries, func(q query) bool { return q.start < value && value <= q.end })
		var end int
		switch {
		case i >= 0 && namesQuerySecret(key):
			end = queries[i].valueEnd(word, value)
		case i < 0 && namesSecret(key):
			end = endOf(word, value, len(word), valueEnds)
		default:
			continue
		}
		if end == value {
			continue
		}
		out.WriteString(word[shown:value])
		out.WriteString(Masked)
		shown = end
	}
	out.WriteString(word[shown:])
	return out.String()
}

// query is what follows the "?" of a URL in a word, up to the next space:
// the URL's query and its fragment and, for a URL written inside quotes,
// what follows them. A key in all of it goes by a query's names, so a
// wrong guess of where the URL ends hides a word, and shows no credential.
type query struct {
	start, end int
	// closing is the quote that closes a URL written inside quotes, as
	// the one in front of the URL is written (\" in escaped JSON). It is
	// empty for a URL with no quote right in front of it: that one's
	// quotes are its own, as a whole word's are.
	closing string
}

// urlQueries are the queries of word.
func urlQueries(word string) []query {
	var found []query
	for _, at := range queryRE.FindAllStringSubmatchIndex(word, -1) {
		q := query{start: at[4], end: at[5]}
		if m := quotedRE.FindStringSubmatch(word[at[2]:at[3]]); m != nil {
			q.closing = m[1]
		}
		found = append(found, q)
	}
	return found
}

// valueEnd is where the value ends that starts at value: at one of
// queryEnds, at the closing quote, or with q. A quote behind a backslash
// closes nothing: it is the value's. Nor does one with a backslash or a
// quote right behind it: a shell goes on with its word there, which is
// how a quote is written inside quotes. The value then has its other
// ends only.
func (q query) valueEnd(word string, value int) int {
	end := endOf(word, value, q.end, queryEnds)
	for at := value; q.closing != "" && at < end; at++ {
		if !strings.HasPrefix(word[at:end], q.closing) || word[at-1] == '\\' {
			continue
		}
		if next := at + len(q.closing); next < len(word) && strings.IndexByte(`"'\`, word[next]) >= 0 {
			break
		}
		return at
	}
	return end
}

// endOf is where the value ends that starts at value in word: at the
// first of ends, and at last when there is none before it.
func endOf(word string, value, last int, ends string) int {
	if n := strings.IndexAny(word[value:last], ends); n >= 0 {
		return value + n
	}
	return last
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
