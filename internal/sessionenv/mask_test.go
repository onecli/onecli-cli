package sessionenv

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Each value that looks like a credential is masked, word by word, and
// every other word stays as it is.
func TestMaskCredentials(t *testing.T) {
	for _, tc := range []struct {
		name string
		argv []string
		want []string
	}{
		// The secret of a URL.
		{"a URL's password", []string{"curl", "https://name:s3cr3t@example.com/x"}, []string{"curl", "https://name:***@example.com/x"}},
		{"a URL's password with an @", []string{"git", "clone", "https://name:s3@cr3t@example.com/x.git"},
			[]string{"git", "clone", "https://name:***@example.com/x.git"}},
		{"a database URL", []string{"psql", "postgres://app:s3cr3t@db.example.com:5432/app?sslmode=require"},
			[]string{"psql", "postgres://app:***@db.example.com:5432/app?sslmode=require"}},
		{"a URL with a secret alone before its host", []string{"git", "clone", "https://s3cr3t@example.com/x.git"},
			[]string{"git", "clone", "https://***@example.com/x.git"}},
		{"a URL inside a word", []string{"--url=https://name:s3cr3t@example.com"}, []string{"--url=https://name:***@example.com"}},

		// KEY=VALUE, --flag=VALUE, a form body, a query string.
		{"a variable", []string{"env", "GH_TOKEN=s3cr3t", "gh", "pr", "list"}, []string{"env", "GH_TOKEN=***", "gh", "pr", "list"}},
		{"a variable with & in its value", []string{"env", "DB_PASSWORD=s3&cr3t"}, []string{"env", "DB_PASSWORD=***"}},
		{"a flag with its value", []string{"tool", "--api-key=s3cr3t", "--client-secret=s3cr3t"},
			[]string{"tool", "--api-key=***", "--client-secret=***"}},
		{"a form body", []string{"curl", "-d", "a=1&client_secret=s3cr3t&b=2"}, []string{"curl", "-d", "a=1&client_secret=***&b=2"}},
		{"a form body that starts with a secret", []string{"curl", "-d", "password=s3cr3t&grant_type=password&refresh_token=s3cr3t"},
			[]string{"curl", "-d", "password=***&grant_type=password&refresh_token=***"}},
		{"a query string", []string{"curl", "https://example.com/x?page=2&access_key=s3cr3t#top"},
			[]string{"curl", "https://example.com/x?page=2&access_key=***#top"}},
		{"the whole name pin", []string{"tool", "PIN=1234", "--pin=1234", "--pin", "1234"}, []string{"tool", "PIN=***", "--pin=***", "--pin", "***"}},

		// The query of a URL, by the names that carry a credential there.
		{"a key in a URL's query", []string{"curl", "https://maps.example.com/geo?address=1+Main+St&key=s3cr3t"},
			[]string{"curl", "https://maps.example.com/geo?address=1+Main+St&key=***"}},
		{"a signed URL", []string{"curl", "-o", "f", "https://bucket.s3.amazonaws.com/f?X-Amz-Credential=s3cr3t&X-Amz-Expires=60&X-Amz-Signature=s3cr3t"},
			[]string{"curl", "-o", "f", "https://bucket.s3.amazonaws.com/f?X-Amz-Credential=***&X-Amz-Expires=60&X-Amz-Signature=***"}},
		{"a code and a session", []string{"curl", "https://example.com/cb?code=s3cr3t&state=a&session_id=s3cr3t&sig=s3cr3t#top"},
			[]string{"curl", "https://example.com/cb?code=***&state=a&session_id=***&sig=***#top"}},
		{"a name written with percent signs", []string{"curl", "https://example.com/f?X%2DAmz%2DSignature=s3cr3t&n=1"},
			[]string{"curl", "https://example.com/f?X%2DAmz%2DSignature=***&n=1"}},
		{"an address with no scheme", []string{"http", "GET", "example.com/x?subscription-key=s3cr3t&page=2"},
			[]string{"http", "GET", "example.com/x?subscription-key=***&page=2"}},
		{"a URL's query in a script", []string{"sh", "-c", "curl -s 'https://example.com/x?key=s3cr3t&page=2' | jq ."},
			[]string{"sh", "-c", "curl -s 'https://example.com/x?key=***&page=2' | jq ."}},
		// A URL written inside other text: what follows it stays readable.
		{"a URL in a JSON body, its secret last", []string{"curl", "-d", `{"url":"https://example.com/?key=s3cr3t","amount":500}`},
			[]string{"curl", "-d", `{"url":"https://example.com/?key=***","amount":500}`}},
		{"a URL in a JSON body, by a name that is a secret anywhere", []string{"curl", "-d", `{"hook":"https://example.com/in?n=1&token=s3cr3t","amount":500}`},
			[]string{"curl", "-d", `{"hook":"https://example.com/in?n=1&token=***","amount":500}`}},
		{"a URL in escaped JSON", []string{"tool", `--json={\"url\":\"https://example.com/?sig=s3cr3t\",\"n\":1}`},
			[]string{"tool", `--json={\"url\":\"https://example.com/?sig=***\",\"n\":1}`}},
		{"a quoted URL in code, its secret last", []string{"python3", "-c", "print(get('https://example.com/x?page=2&key=s3cr3t').text)"},
			[]string{"python3", "-c", "print(get('https://example.com/x?page=2&key=***').text)"}},
		{"a quoted URL in a script, its secret last", []string{"sh", "-c", "curl -s 'https://example.com/x?page=2&key=s3cr3t' | jq .amount"},
			[]string{"sh", "-c", "curl -s 'https://example.com/x?page=2&key=***' | jq .amount"}},
		{"two URLs in a JSON body", []string{"curl", "-d", `{"a":"https://example.com/?key=s3cr3t","b":"https://example.com/?sig=s3cr3t","n":1}`},
			[]string{"curl", "-d", `{"a":"https://example.com/?key=***","b":"https://example.com/?sig=***","n":1}`}},
		{"a quoted URL whose secret holds the other quote", []string{"sh", "-c", `curl "https://example.com/?key=s3'cr3t" | jq .`},
			[]string{"sh", "-c", `curl "https://example.com/?key=***" | jq .`}},
		{"a quoted URL with a variable of the shell before its secret", []string{"sh", "-c", `curl "https://example.com/?q=${Q}&key=s3cr3t"`},
			[]string{"sh", "-c", `curl "https://example.com/?q=${Q}&key=***"`}},
		{"a URL in a JSON body, an escaped quote in its secret", []string{"curl", "-d", `{"url":"https://example.com/?key=s3\"cr3t","amount":500}`},
			[]string{"curl", "-d", `{"url":"https://example.com/?key=***","amount":500}`}},
		{"a URL in a JSON body, its secret behind an escaped quote", []string{"curl", "-d", `{"url":"https://example.com/?q=\"a\"&key=s3cr3t","amount":500}`},
			[]string{"curl", "-d", `{"url":"https://example.com/?q=\"a\"&key=***","amount":500}`}},
		{"a quote that closes inside a quoted URL, a secret behind it", []string{"sh", "-c", `curl "https://example.com/?q="a"&key=s3cr3t"`},
			[]string{"sh", "-c", `curl "https://example.com/?q="a"&key=***"`}},
		{"a quote in a quoted URL's secret, as a shell writes it", []string{"sh", "-c", `curl 'https://example.com/?key=s3'\''cr3t&page=2' | jq .`, `curl 'https://example.com/?key=s3'"'"'cr3t&page=2' | jq .`},
			[]string{"sh", "-c", `curl 'https://example.com/?key=***&page=2' | jq .`, `curl 'https://example.com/?key=***&page=2' | jq .`}},
		// A URL that began before any quote holds whatever its query holds.
		{"a quote in a query's secret", []string{"curl", "https://example.com/?key=s3'cr3t", `https://example.com/?key=s3"cr3t&page=2`},
			[]string{"curl", "https://example.com/?key=***", "https://example.com/?key=***&page=2"}},
		{"a bracket, a backslash, a bar and a semicolon in a query's secret",
			[]string{"curl", "https://example.com/?key=s3{cr3t", `https://example.com/?key=s3\cr3t`, "https://example.com/?key=s3|cr3t", "https://example.com/?key=s3;cr3t"},
			[]string{"curl", "https://example.com/?key=***", "https://example.com/?key=***", "https://example.com/?key=***", "https://example.com/?key=***"}},
		{"a secret behind a value with a quote or a bracket", []string{"curl", `https://example.com/?filter={"a":1}&key=s3cr3t`, "https://example.com/?q=it's&key=s3cr3t"},
			[]string{"curl", `https://example.com/?filter={"a":1}&key=***`, "https://example.com/?q=it's&key=***"}},
		{"a quote in a URL's path and in its secret", []string{"curl", "https://example.com/o'brien?key=s3'cr3t", "--url=https://example.com/o'brien?key=s3'cr3t"},
			[]string{"curl", "https://example.com/o'brien?key=***", "--url=https://example.com/o'brien?key=***"}},
		{"a quote before a URL that is not around it", []string{"curl", "-d", "note=don't&url=https://example.com/?key=s3'cr3t"},
			[]string{"curl", "-d", "note=don't&url=https://example.com/?key=***"}},
		{"a secret behind a semicolon", []string{"curl", "https://example.com/?a=1;key=s3cr3t"}, []string{"curl", "https://example.com/?a=1;key=***"}},
		{"a credential in a URL's fragment", []string{"open", "https://example.com/cb?state=a#access_token=s3cr3t&code=s3cr3t", "https://example.com/cb#access_token=s3cr3t"},
			[]string{"open", "https://example.com/cb?state=a#access_token=***&code=***", "https://example.com/cb#access_token=***"}},
		// What was typed is never taken for masked.
		{"a secret that starts like a masked value", []string{"curl", "-d", "a=1&password=***s3cr3t&b=2", "https://example.com/?key=***s3cr3t&page=2"},
			[]string{"curl", "-d", "a=1&password=***&b=2", "https://example.com/?key=***&page=2"}},
		{"a secret in a form body with a # in it", []string{"curl", "-d", "name=a&password=s3#cr3t"}, []string{"curl", "-d", "name=a&password=***"}},
		{"a URL with a query under a name that is a secret", []string{"curl", "-d", "a=1&secret_url=https://example.com/p?t=s3cr3t"},
			[]string{"curl", "-d", "a=1&secret_url=***"}},

		// A flag, then its value.
		{"a flag and its value", []string{"tool", "--password", "s3cr3t", "--token", "s3cr3t", "--api-key", "s3cr3t", "--client-secret", "s3cr3t", "next"},
			[]string{"tool", "--password", "***", "--token", "***", "--api-key", "***", "--client-secret", "***", "next"}},
		{"a short spelling", []string{"tool", "-password", "s3cr3t", "--apikey", "s3cr3t", "--private_key", "s3cr3t", "--two-factor", "123456"},
			[]string{"tool", "-password", "***", "--apikey", "***", "--private_key", "***", "--two-factor", "***"}},
		{"a flag followed by a flag", []string{"tool", "--password", "--verbose", "x"}, []string{"tool", "--password", "--verbose", "x"}},

		// A header.
		{"a header", []string{"curl", "-H", "Authorization: s3cr3t", "-H", "X-Api-Key: s3cr3t", "-H", "Cookie: a=1; b=2"},
			[]string{"curl", "-H", "Authorization: ***", "-H", "X-Api-Key: ***", "-H", "Cookie: ***"}},
		{"more headers", []string{"curl", "-H", "proxy-authorization: Basic czNjcjN0", "-H", "X-Auth-Token:s3cr3t", "-H", "X-Amz-Security-Token: s3cr3t"},
			[]string{"curl", "-H", "proxy-authorization: ***", "-H", "X-Auth-Token: ***", "-H", "X-Amz-Security-Token: ***"}},
		{"a header in its flag's word", []string{"curl", "--header=X-Api-Key: s3cr3t", "-HAuthorization: s3cr3t"},
			[]string{"curl", "--header=X-Api-Key: ***", "-HAuthorization: ***"}},

		// name:secret.
		{"-u", []string{"curl", "-u", "name:s3cr3t", "https://example.com"}, []string{"curl", "-u", "name:***", "https://example.com"}},
		{"--user and --proxy-user", []string{"curl", "--user", "name:s3cr3t", "--proxy-user", "name:s3:cr3t"},
			[]string{"curl", "--user", "name:***", "--proxy-user", "name:***"}},
		{"-U", []string{"curl", "-U", "name:s3cr3t"}, []string{"curl", "-U", "name:***"}},
		{"the value in the flag's word", []string{"curl", "--user=name:s3cr3t", "-uname:s3cr3t"}, []string{"curl", "--user=name:***", "-uname:***"}},
		{"a name alone", []string{"curl", "-u", "name", "--user", "name"}, []string{"curl", "-u", "name", "--user", "name"}},

		// JSON.
		{"JSON", []string{"curl", "-d", `{"name": "a", "password": "s3 \"cr3t", "apiKey":"s3cr3t","n":1}`},
			[]string{"curl", "-d", `{"name": "a", "password": "***", "apiKey":"***","n":1}`}},
		{"JSON with a number", []string{"curl", "-d", `{"pin": 1234, "twoFactorCode":123456}`},
			[]string{"curl", "-d", `{"pin": "***", "twoFactorCode":"***"}`}},
		{"JSON inside JSON", []string{`{"auth":{"client_secret":"s3cr3t"},"spinner":"dots"}`}, []string{`{"auth":{"client_secret":"***"},"spinner":"dots"}`}},

		// Bearer and Basic.
		{"Bearer", []string{"curl", "-H", "X-Forwarded: Bearer s3cr3t"}, []string{"curl", "-H", "X-Forwarded: Bearer ***"}},
		{"Basic", []string{"tool", "--auth=Basic czNjcjN0", "bearer s3cr3t"}, []string{"tool", "--auth=Basic ***", "bearer ***"}},

		// A whole command line in one word.
		{"a script with -u", []string{"sh", "-c", "curl -u name:s3cr3t https://example.com | jq ."},
			[]string{"sh", "-c", "curl -u name:*** https://example.com | jq ."}},
		{"a script with a header", []string{"sh", "-c", `curl -H 'X-Api-Key: s3cr3t' -H "Authorization: Bearer s3cr3t" https://example.com`},
			[]string{"sh", "-c", `curl -H 'X-Api-Key: ***' -H "Authorization: ***" https://example.com`}},
		{"a script with a flag and a variable", []string{"sh", "-c", "GH_TOKEN=s3cr3t tool --password s3cr3t --token 's3 cr3t' --name x"},
			[]string{"sh", "-c", "GH_TOKEN=*** tool --password *** --token *** --name x"}},
		{"a script with JSON in escaped quotes", []string{"sh", "-c", `curl -d "{\"name\":\"a\",\"password\":\"s3cr3t\"}" https://example.com`},
			[]string{"sh", "-c", `curl -d "{\"name\":\"a\",\"password\":\"***\"}" https://example.com`}},

		// Words that must not change.
		{"git push -u", []string{"git", "push", "-u", "origin", "main"}, nil},
		{"sort -u", []string{"sort", "-u", "file"}, nil},
		{"an s3 URL", []string{"aws", "s3", "cp", "s3://bucket/key", "."}, nil},
		{"a plain header", []string{"curl", "-H", "Content-Type: application/json", "-H", "Accept: */*"}, nil},
		{"a plain flag with its value", []string{"tool", "--output=file.json", "--output", "file.json", "-o", "x"}, nil},
		{"a URL with a port and a query", []string{"curl", "https://example.com:8443/v1/items?page=2&sort=name", "http://127.0.0.1:8080/"}, nil},
		{"a name that holds pin", []string{"tool", "--spinner=dots", "--mapping", "a:b", "PINNED=1"}, nil},
		{"a key, a code and an author that are in no query", []string{"aws", "s3api", "get-object", "--key", "reports/q4.csv", "--author=ada", "code=7"}, nil},
		{"a form body with a code", []string{"curl", "-d", "code=7&state=a"}, nil},
		{"plain JSON", []string{"curl", "-d", `{"name": "a", "amount": 5, "keys": ["a"]}`}, nil},
		{"a plain form body", []string{"curl", "-d", "a=1&b=2"}, nil},
		{"a script with nothing secret", []string{"sh", "-c", "git push -u origin main && sort -u file > out; echo done: ok"}, nil},
		{"an email address and a time", []string{"mail", "name@example.com", "--at", "12:30"}, nil},
		{"nothing", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if want == nil {
				want = tc.argv
			}
			before := slices.Clone(tc.argv)
			got := MaskCredentials(tc.argv)
			if !slices.Equal(got, want) && (len(got) != 0 || len(want) != 0) {
				t.Errorf("MaskCredentials(%q)\n got %q\nwant %q", tc.argv, got, want)
			}
			if strings.Contains(strings.Join(got, " "), "cr3t") {
				t.Errorf("MaskCredentials(%q) shows a secret: %q", tc.argv, got)
			}
			if !slices.Equal(tc.argv, before) {
				t.Errorf("MaskCredentials changed its argument to %q", tc.argv)
			}
			// What is masked stays as it is when masked again.
			if again := MaskCredentials(got); !slices.Equal(again, got) {
				t.Errorf("masked again: %q, was %q", again, got)
			}
		})
	}
}

// A secret may hold any character but the ones that end its value where
// it stands. None of them shows a part of the secret, and none hides what
// follows it: the word reads as it was typed, with *** for the secret.
func TestMaskCredentialsWithAnyCharacterInASecret(t *testing.T) {
	for _, tc := range []struct {
		name string
		// word holds %s where the secret stands, and ends are the
		// characters that end a value there.
		word, ends string
	}{
		{"a URL", "https://example.com/?key=%s", "&# "},
		{"a URL, between two pairs", "https://example.com/?a=1&key=%s&b=2", "&# "},
		{"a URL in a flag's word", "--url=https://example.com/?sig=%s", "&# "},
		{"an address with no scheme", "example.com/x?key=%s", "&# "},
		{"a URL's fragment", "https://example.com/cb?state=a#access_token=%s", "&# "},
		{"a form body", "a=1&password=%s&b=2", "&; "},
		{"a URL in a JSON body", `{"url":"https://example.com/?key=%s","amount":500}`, `"&# `},
		{"a URL in escaped JSON", `--json={\"url\":\"https://example.com/?key=%s\",\"n\":1}`, `"&# `},
		{"a URL in code", "print(get('https://example.com/x?page=2&key=%s').text)", "'&# "},
		{"a URL in a script, in single quotes", "curl 'https://example.com/?key=%s' | jq .amount", "'&# "},
		{"a URL in a script, in double quotes", `curl "https://example.com/?key=%s" | jq .amount`, `"&# `},
		{"a URL in a script, in no quotes", "curl https://example.com/?key=%s | jq .amount", "&# "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := fmt.Sprintf(tc.word, Masked)
			for c := '!'; c <= '~'; c++ {
				if strings.ContainsRune(tc.ends, c) {
					continue
				}
				word := fmt.Sprintf(tc.word, "s3"+string(c)+"cr3t")
				if got := MaskCredentials([]string{"tool", word})[1]; got != want {
					t.Errorf("MaskCredentials(%q)\n got %q\nwant %q", word, got, want)
				}
			}
		})
	}
}

// Every name of the list names a secret in any case and with "-", "_" or
// a space between its words, and inside a longer name. "pin" does only as
// a whole name.
func TestNamesSecret(t *testing.T) {
	for _, name := range []string{
		"authorization", "Proxy-Authorization", "password", "DB_PASSWORD", "passwd", "secret", "client-secret", "token",
		"X-Auth-Token", "api_key", "API-KEY", "api key", "apikey", "x-apikey", "access_key", "AWS_SECRET_ACCESS_KEY",
		"accesskey", "private_key", "private-key", "client_secret", "refresh_token", "refresh-token", "twofactor",
		"two_factor", "two-factor-code", "cookie", "Set-Cookie", "pin", "PIN", "--pin",
	} {
		if !namesSecret(name) {
			t.Errorf("%q does not name a secret", name)
		}
	}
	for _, name := range []string{"", "name", "user", "key", "output", "spinner", "pinned", "mapping", "content-type", "accept", "page", "author"} {
		if namesSecret(name) {
			t.Errorf("%q names a secret", name)
		}
	}
}

// In the query of a URL more names carry a credential: every name that
// names a secret anywhere, a name that ends in "key", and the names of
// signatures, codes and sessions. The approve page masks the query of the
// call by the same names.
func TestNamesQuerySecret(t *testing.T) {
	for _, name := range []string{
		"key", "KEY", "api_key", "subscription-key", "x-api-key", "token", "access_token", "password", "sig", "signature",
		"X-Amz-Signature", "X%2DAmz%2DSignature", "X-Amz-Credential", "tempauth", "authtoken", "code", "session_id", "upload_id",
	} {
		if !namesQuerySecret(name) {
			t.Errorf("%q does not name a credential in a query", name)
		}
	}
	for _, name := range []string{"", "page", "sort", "state", "address", "X-Amz-Expires", "limit", "q"} {
		if namesQuerySecret(name) {
			t.Errorf("%q names a credential in a query", name)
		}
	}
}

// The command line is masked before it is quoted, so its length is that
// of what is sent.
func TestCommandLineMasksBeforeItQuotes(t *testing.T) {
	long := strings.Repeat("a", MaxCommandBytes)
	for argv, want := range map[*[]string]string{
		{"curl", "-u", "name:s3cr3t", "https://example.com"}:       `curl -u 'name:***' https://example.com`,
		{"curl", "-H", "Authorization: Bearer " + long, "it's"}:    `curl -H 'Authorization: ***' 'it'\''s'`,
		{"env", "API_TOKEN=" + long, "tool", "--password", "a b"}:  `env 'API_TOKEN=***' tool --password '***'`,
		{"git", "push", "-u", "origin", "main"}:                    `git push -u origin main`,
		{"curl", "-d", `{"client_secret":"s3cr3t"}`, "https://x/"}: `curl -d '{"client_secret":"***"}' https://x/`,
	} {
		got := CommandLine(*argv)
		if got != want || !ValidCommand(got) {
			t.Errorf("CommandLine(%q) = %s, want %s", *argv, got, want)
		}
	}
}
