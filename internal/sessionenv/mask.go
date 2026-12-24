package sessionenv

import (
	"encoding/json"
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

// secretLastPart names a secret only as a whole name or as the last part
// of one (card_pin): it is part of too many words that are none (spinner,
// mapping).
const secretLastPart = "pin"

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
	trimmed := strings.TrimRight(name, "_")
	if trimmed[strings.LastIndexAny(trimmed, "_.")+1:] == secretLastPart {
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
	// queryEnds end a value in a URL's query: the next pair, and the space
	// behind the URL. A "#" is the value's: the "?" in front of it may be
	// one of a form body, whose password may hold a "#".
	queryEnds = "& \t\n"
	// wordEnds end a word of a shell script where no quote is open.
	wordEnds = " \t\n;&"
	// codeEnds end a value in code where no quote and no bracket is open.
	codeEnds = ",;\n"
)

// userFlags are the flags whose value is name:secret.
var userFlags = []string{"-u", "--user", "--proxy-user", "-U"}

var (
	// flagRE is a flag alone in its word: its value is the next word.
	flagRE = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	// headerRE is a word that is a header, "Name: value", also behind the
	// flag that takes one.
	headerRE = regexp.MustCompile(`^(-H|--header=|--proxy-header=)?([A-Za-z0-9_-]+):\s*(\S.*)$`)
	// nameRE is what stands in front of a value: a name with its "=", one
	// of secretNames also with a space for its "_" (api key), or
	// a flag with the space behind it. The space behind a "=" is in front
	// of the value only when one stands before the "=" too: a shell takes
	// "NAME= command" as an empty value and a command.
	nameRE = regexp.MustCompile(`((?i:` + strings.ReplaceAll(strings.Join(secretNames, "|"), "_", " ") + `)[A-Za-z0-9_-]*|[A-Za-z0-9_.\[\]%-]+)[\\"'\]]*(?:=|[ \t]+=+[ \t]*)|\B(--?[A-Za-z0-9][A-Za-z0-9_.-]*)\s+`)
	// shellRE is a shell and codeRE a program that runs code, each by its
	// name or its path. shellFlagRE and codeFlagRE are what stands in front
	// of the script or the code they run, also joined to other flags (-lc).
	shellRE     = regexp.MustCompile(`^(?:.*[/\\])?(?:ba|da|z|k|a)?sh(?:\.exe)?$`)
	shellFlagRE = regexp.MustCompile(`^-[A-Za-z]*c$`)
	codeRE      = regexp.MustCompile(`^(?:.*[/\\])?(?:python|node|bun|deno|ruby|perl|php)[0-9.]*(?:\.exe)?$`)
	codeFlagRE  = regexp.MustCompile(`^(?:-[A-Za-z]*[cerp]|--eval|--print|eval)$`)
	// optionRE is the flag of a shell that takes the next word
	// (-o pipefail).
	optionRE = regexp.MustCompile(`^-[A-Za-z]*o$`)
	// hereRE is the start of a here-document, up to its first line.
	hereRE = regexp.MustCompile(`<<[^\n]*\n`)
	// stringRE is a string of a JSON text.
	stringRE = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	// queryRE is a URL, or an address with no scheme, up to the "?" of its
	// query or the "#" of its fragment, then all that follows up to the
	// next space (query).
	queryRE = regexp.MustCompile(`([^\s?#]+[?#])(\S*)`)
	// quotedRE is the end of the text in front of a query whose URL was
	// written inside quotes: the quote, with its backslash when it has
	// one, right in front of the URL's scheme.
	quotedRE = regexp.MustCompile(`(\\?["'])[A-Za-z][A-Za-z0-9+.-]*://[^"']*$`)
	// userinfoRE is the part of a URL before its host that names who asks.
	// The secret may hold an "@": the last one before the path ends it.
	userinfoRE = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)([^/?#\s:@]*)(:[^/?#\s]*)?@`)
	// quoteRE is a quote with the backslashes in front of it, and colonRE
	// what stands between the name of a JSON member and its value.
	quoteRE = regexp.MustCompile(`\\*"`)
	colonRE = regexp.MustCompile(`^\s*:\s*`)
	// schemeRE is a token behind the scheme of an Authorization header.
	schemeRE = regexp.MustCompile(`(?i)\b(Bearer|Basic)(\s+)[^\s"',;]+`)

	// The same inside one word, a script or one that holds spaces: up to the
	// value of the flag that takes name:secret, and up to the value of
	// "name: value", whose name may stand in quotes.
	innerUserRE   = regexp.MustCompile(`(?:^|\s)(?:-u|-U|--user|--proxy-user)(?:\s+|=)`)
	innerHeaderRE = regexp.MustCompile(`(?i)` + innerName + `([\\"']*):\s*`)
)

// innerName is a name that names a secret, as a pattern: secretNames with
// any of "_", "-" and " " where a name has "_", and secretLastPart.
var innerName = func() string {
	names := make([]string, len(secretNames))
	for i, name := range secretNames {
		names[i] = strings.ReplaceAll(name, "_", "[-_ ]")
	}
	return `(?:[A-Za-z0-9_-]*(?:` + strings.Join(names, "|") + `)[A-Za-z0-9_-]*|(?:\b|_)` + secretLastPart + `\b)`
}()

// MaskCredentials is argv with each value that looks like a credential
// turned into Masked, for a command line a person reads (CommandLine).
// The command itself runs with argv as it is. It masks more than it must:
// a harmless value masked costs a little reading, a credential shown is a
// leak. What it masks:
//
//   - the secret of a URL: scheme://name:secret@host, scheme://secret@host
//   - the value of KEY=VALUE, --flag=VALUE and "--flag VALUE" whose name
//     names a secret, up to its end (argumentEnd, scriptEnd)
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
		out[i] = maskWord(before, word, syntaxOf(argv[:i]))
	}
	return out
}

// syntax is how a word is read.
type syntax int

const (
	// argument is a word a program gets as it is.
	argument syntax = iota
	// shell is the script of a shell.
	shell
	// code is the code a program such as python runs.
	code
)

// syntaxOf is how the word behind before is read. It is a script or code
// only right behind the flag that takes one, with nothing but flags
// between that and the program: "python3 tool.py -e WORD" runs no code.
func syntaxOf(before []string) syntax {
	flag := len(before) - 1
	program := flag - 1
	for program > 0 && (strings.HasPrefix(before[program], "-") || optionRE.MatchString(before[program-1])) {
		program--
	}
	switch {
	case program < 0:
		return argument
	case shellRE.MatchString(before[program]) && shellFlagRE.MatchString(before[flag]):
		return shell
	case codeRE.MatchString(before[program]) && codeFlagRE.MatchString(before[flag]):
		return code
	}
	return argument
}

// maskWord is word masked, where before is the word in front of it and
// read says how word is read.
func maskWord(before, word string, read syntax) string {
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
	if read == code {
		// Only code itself says where its values end, so it is read before
		// any of it is masked.
		word = maskInner(word, read)
	}
	word = maskValues(word, read)
	word = userinfoRE.ReplaceAllStringFunc(word, func(found string) string {
		m := userinfoRE.FindStringSubmatch(found)
		if m[3] == "" {
			return m[1] + Masked + "@"
		}
		return m[1] + m[2] + ":" + Masked + "@"
	})
	word = maskJSON(word, read)
	word = schemeRE.ReplaceAllString(word, "${1}${2}"+Masked)
	if read == shell || read == argument && strings.ContainsAny(word, " \t\n") {
		word = maskInner(word, read)
	}
	return word
}

// maskValues is word with each value masked that stands behind a name that
// names a secret (namesSecret), or a credential behind the "?" of a URL
// (namesQuerySecret). The value ends as scriptEnd says in a script or code.
// In any other word it ends as query.valueEnd says in a URL written inside
// quotes, and else as argumentEnd says. A name that only a query has ends
// its value where the query does, too. The word is read once, as it was
// typed: no value is left alone for looking masked.
func maskValues(word string, read syntax) string {
	queries := urlQueries(word)
	var out strings.Builder
	shown := 0
	for _, at := range nameRE.FindAllStringSubmatchIndex(word, -1) {
		value, flag := at[1], at[2] < 0
		if value < shown || flag && strings.HasPrefix(word[value:], "-") {
			// It stands inside a value that is masked, or a flag follows
			// the flag.
			continue
		}
		name := word[max(at[2], at[4]):max(at[3], at[5])]
		i := slices.IndexFunc(queries, func(q query) bool { return q.start < value && value <= q.end })
		ends := ""
		if !namesSecret(name) {
			if i < 0 || !namesQuerySecret(name) {
				continue
			}
			ends = queryEnds
		}
		var end int
		closing := ""
		switch {
		case read != argument:
			end, closing = scriptEnd(word, value, read, ends)
		case i >= 0 && queries[i].closing != "":
			end = queries[i].valueEnd(word, value)
		default:
			end = argumentEnd(word, value, ends)
		}
		if end == value+len(closing) {
			continue
		}
		out.WriteString(word[shown:value])
		out.WriteString(Masked + closing)
		shown = end
	}
	out.WriteString(word[shown:])
	return out.String()
}

// argumentEnd is where the value ends that starts at value in text, an
// argument a program gets as it is. A form body ends it at its next "&",
// and a JSON text at the end of the string the value stands in. In any
// other text it ends at the first of ends, for a name only a query has.
// Every other character is the value's: nothing tells a space, a ";" or a
// quote from the secret's own.
func argumentEnd(text string, value int, ends string) int {
	if json.Valid([]byte(text)) {
		for _, at := range stringRE.FindAllStringIndex(text, -1) {
			if start, end := at[0]+1, at[1]-1; start <= value && value <= end {
				return start + argumentEnd(text[start:end], value-start, ends)
			}
		}
	}
	if isForm(text) {
		ends = "&"
	}
	return endOf(text, value, len(text), ends)
}

// part is a part of a script with an end of its own: what a quote or a
// bracket opens. The script itself is one with no closing character.
type part struct {
	start   int
	closing string
	// quoted says the part stands inside quotes.
	quoted bool
	// raw says a backslash in it is a character like any other.
	raw bool
}

// opened is the part that opens at at in script, inside in. Its closing is
// empty when none does.
func opened(script string, at int, in part, read syntax) part {
	rest := script[at:]
	switch {
	case in.quoted && (read == code || in.closing == "'"):
		return part{}
	case read == code && (strings.HasPrefix(rest, `"""`) || strings.HasPrefix(rest, "'''")):
		return part{start: at + 3, closing: rest[:3], quoted: true}
	case strings.HasPrefix(rest, "$("):
		return part{start: at + 2, closing: ")"}
	case strings.HasPrefix(rest, "${"):
		return part{start: at + 2, closing: "}"}
	case rest[0] == '"' || rest[0] == '`':
		return part{start: at + 1, closing: rest[:1], quoted: true}
	case in.quoted:
		return part{}
	case strings.HasPrefix(rest, "$'"):
		return part{start: at + 2, closing: "'", quoted: true}
	case rest[0] == '\'':
		return part{start: at + 1, closing: "'", quoted: true, raw: read == shell}
	case rest[0] == '(':
		return part{start: at + 1, closing: ")"}
	case rest[0] == '[' && read == code:
		return part{start: at + 1, closing: "]"}
	case rest[0] == '{' && read == code:
		return part{start: at + 1, closing: "}"}
	}
	return part{}
}

// scriptEnd is where the value ends that starts at value in script, a
// shell's or code. A shell's value ends with the word it stands in, whose
// quotes may hold spaces and ";", and a value in code ends with its
// expression. When the quotes were opened in front of the value, what they
// hold is an argument (argumentEnd, by ends), and closing is the quote to
// put back behind the masked value.
func scriptEnd(script string, value int, read syntax, ends string) (end int, closing string) {
	partEnds := wordEnds
	if read == code {
		partEnds = codeEnds
	}
	parts := []part{{}}
	// depth is how many parts are open where the value ends, and 0 in
	// front of the value.
	depth := 0
	end = len(script)
	for at := 0; at < len(script); at++ {
		c, in := script[at], parts[len(parts)-1]
		closes := in.closing != "" && strings.HasPrefix(script[at:], in.closing)
		if at == value {
			depth = len(parts)
			if in.quoted {
				depth--
			}
		}
		if len(parts) == depth && (closes || strings.IndexByte(partEnds, c) >= 0) {
			end = at
			break
		}
		if closes {
			parts = parts[:len(parts)-1]
			if len(parts) == depth && in.start <= value {
				if n := in.start + argumentEnd(script[in.start:at], value-in.start, ends); n < at {
					end = n
					break
				}
				closing = in.closing
			}
			at += len(in.closing) - 1
			continue
		}
		if c == '\\' {
			if !in.raw {
				at++
			}
			continue
		}
		if p := opened(script, at, in, read); p.closing != "" {
			parts = append(parts, p)
			at = p.start - 1
			continue
		}
		if !in.quoted && (c == '#' || read == code && strings.HasPrefix(script[at:], "//")) &&
			(at == 0 || strings.IndexByte(wordEnds, script[at-1]) >= 0) {
			// A comment: a quote in it opens nothing.
			line := endOf(script, at, len(script), "\n")
			if at < value && value <= line {
				return line, ""
			}
			at = line - 1
		}
	}
	// The lines of a here-document are text, with no words and no quotes.
	if line := endOf(script, value, len(script), "\n"); line > end && hereRE.MatchString(script[:value]) {
		return line, ""
	}
	return end, closing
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
// closes nothing: it is the value's. Nor does one beside another quote or
// in front of a backslash: a shell goes on with its word there, which is
// how a quote is written inside quotes. The value then has its other
// ends only.
func (q query) valueEnd(word string, value int) int {
	end := endOf(word, value, q.end, queryEnds)
	for at := value; q.closing != "" && at < end; at++ {
		if !strings.HasPrefix(word[at:end], q.closing) || word[at-1] == '\\' {
			continue
		}
		next := at + len(q.closing)
		if strings.ContainsAny(word[at-1:at]+word[next:min(next+1, len(word))], `"'\`) {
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

// maskJSON is word with the value of each JSON member masked whose name
// names a secret: a string, a number, a word, a list or an object. JSON
// inside a string of another JSON is read the same way. Where a script may
// have written the JSON in two ways, what is secret in either is masked.
func maskJSON(word string, read syntax) string {
	var out strings.Builder
	// shown is up to where word is written to out, and next where the next
	// name may start: in front of shown when one way reads a value shorter.
	shown, next := 0, 0
	for _, at := range quoteRE.FindAllStringIndex(word, -1) {
		if at[0] < next {
			continue
		}
		quote := word[at[0]:at[1]]
		for _, written := range jsonWritten(len(quote)-1, read) {
			end, whole := stringEnd(word, at[1], written)
			colon := colonRE.FindString(word[end:])
			if !whole || colon == "" || !memberNamesSecret(word[at[1]:end-len(quote)]) {
				continue
			}
			value := end + len(colon)
			if read == code && strings.HasPrefix(word[value:], Masked) {
				continue // maskInner has read it.
			}
			if value >= shown {
				out.WriteString(word[shown:value] + quote + Masked + quote)
			}
			end = jsonEnd(word, value, written)
			if next <= at[0] || end < next {
				next = end
			}
			shown = max(shown, end)
		}
	}
	out.WriteString(word[shown:])
	return out.String()
}

// memberNamesSecret reports whether the name of a JSON member, as written,
// names a secret: \u0074oken is token to its reader, and each JSON or script
// around it may have escaped it once more.
func memberNamesSecret(name string) bool {
	for {
		var read string
		if namesSecret(name) {
			return true
		}
		if json.Unmarshal([]byte(`"`+name+`"`), &read) != nil || read == name {
			return false
		}
		name = read
	}
}

// jsonEscapes is how a JSON text is written inside other text, in numbers of
// backslashes: in front of a quote that opens or closes a string, in front
// of a quote that a string holds, and for a backslash that a string holds.
type jsonEscapes struct{ closing, held, backslash int }

// jsonWritten are the ways a JSON text may be written whose strings open with
// that many backslashes in front of the quote: none, 1 inside a string of
// another JSON, 3 inside a string in that. A string of a script that stands
// in other quotes than these writes each of them twice.
func jsonWritten(backslashes int, read syntax) []jsonEscapes {
	var ways []jsonEscapes
	for times := 1; times <= 2; times++ {
		closing := backslashes / times
		if closing*times != backslashes || closing&(closing+1) != 0 || times == 2 && read == argument {
			continue
		}
		ways = append(ways, jsonEscapes{
			closing:   closing * times,
			held:      (2*closing + 1) * times,
			backslash: (2*closing + 2) * times,
		})
	}
	return ways
}

// jsonEnd is where the JSON value ends that starts at value in text, and
// the end of text for one that was cut.
func jsonEnd(text string, value int, written jsonEscapes) int {
	depth := 0
	for at := value; at < len(text); at++ {
		switch text[at] {
		case '"':
			end, _ := stringEnd(text, at+1, written)
			if depth == 0 {
				return end
			}
			at = end - 1
		case '[', '{':
			depth++
		case ']', '}':
			if depth == 0 {
				return at
			}
			if depth--; depth == 0 {
				return at + 1
			}
		case ',', ' ', '\t', '\n':
			if depth == 0 {
				return at
			}
		}
	}
	return len(text)
}

// stringEnd is where the JSON string ends, its closing quote included,
// whose inside starts at start in text. It is whole when it ends, and holds
// no quote of a JSON around it.
func stringEnd(text string, start int, written jsonEscapes) (end int, whole bool) {
	whole = true
	backslashes := 0
	for at := start; at < len(text); at++ {
		switch text[at] {
		case '\\':
			backslashes++
			continue
		case '"':
			switch backslashes % written.backslash {
			case written.closing:
				return at + 1, whole
			case written.held:
			default:
				whole = false
			}
		}
		backslashes = 0
	}
	return len(text), false
}

// maskInner masks inside a script, or a word that holds spaces: name:secret
// behind its flag, headers, and the members of an object in code.
func maskInner(word string, read syntax) string {
	word = replaceBehind(innerUserRE, word, func(at []int) (int, string) {
		end, closing := scriptEnd(word, at[1], shell, "")
		return end, maskUser(word[at[1]:end-len(closing)]) + closing
	})
	return replaceBehind(innerHeaderRE, word, func(at []int) (int, string) {
		value, quote := at[1], word[at[2]:at[3]]
		if quote != "" && read != code && strings.HasPrefix(word[value:], quote) {
			return quotedEnd(word, value, quote), quote + Masked + quote
		}
		end, closing := headerEnd(word, value, read)
		if end == value+len(closing) {
			return value, ""
		}
		return end, Masked + closing
	})
}

// quotedEnd is where the value ends that starts at value in word with
// quote, as it is written there (\" in escaped JSON), and ends with it.
func quotedEnd(word string, value int, quote string) int {
	for at := value + len(quote); at < len(word); at++ {
		if strings.HasPrefix(word[at:], quote) && word[at-1] != '\\' {
			return at + len(quote)
		}
	}
	return len(word)
}

// headerEnd is where the value of a header ends that starts at value in
// word. It may hold spaces: in an argument, and in no quotes in a script,
// it ends with its line. Else it ends as scriptEnd says.
func headerEnd(word string, value int, read syntax) (end int, closing string) {
	if read == argument {
		return endOf(word, value, argumentEnd(word, value, ""), "\n"), ""
	}
	end, closing = scriptEnd(word, value, read, "")
	if closing == "" && read == shell {
		end = endOf(word, end, len(word), "\n")
	}
	return end, closing
}

// replaceBehind is word with what follows each match of re replaced: value
// is given the match's indexes and says where the value ends that starts
// where the match does, and what to put in its place. A match inside a
// value that was replaced is skipped.
func replaceBehind(re *regexp.Regexp, word string, value func(at []int) (end int, with string)) string {
	var out strings.Builder
	shown := 0
	for _, at := range re.FindAllStringSubmatchIndex(word, -1) {
		if at[1] < shown {
			continue
		}
		end, with := value(at)
		out.WriteString(word[shown:at[1]] + with)
		shown = end
	}
	out.WriteString(word[shown:])
	return out.String()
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

// isForm reports whether word is a form body: pairs joined by "&", each a
// name with no space in it and its "=".
func isForm(word string) bool {
	pairs := strings.Split(word, "&")
	if len(pairs) < 2 {
		return false
	}
	for _, pair := range pairs {
		if key, _, ok := strings.Cut(pair, "="); !ok || key == "" || strings.ContainsAny(key, " \t\n") {
			return false
		}
	}
	return true
}
