package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseAPIErrorHidesEchoedSecrets(t *testing.T) {
	token := "ops_eyJGAKEtokenCANARY0123456789abcdef"
	pairing := strings.Repeat("a1", 32) + "_" + strings.Repeat("b2", 32)
	for _, body := range []string{
		`{"error":{"code":"validation_failed","message":"bad ` + token + ` and ` + pairing + `"}}`,
		`{"error":"bad ` + token + ` and ` + pairing + `"}`,
	} {
		e := parseAPIError(422, []byte(body))
		if strings.Contains(e.Message, "ops_eyJ") || strings.Contains(e.Message, pairing[:64]) || !strings.Contains(e.Message, Hidden) {
			t.Fatalf("message = %q", e.Message)
		}
	}
	if got := redactSecrets("no secret here: ops_ alone"); got != "no secret here: ops_ alone" {
		t.Fatalf("redacted plain text: %q", got)
	}
}

// A request that holds a value and a source still hides the value.
func TestRedactedHidesAValueBesideASource(t *testing.T) {
	src := &ServiceSource{Provider: "onepassword", Ref: "op://a/b/c"}
	n := NewService{Kind: "api_key", Value: "sk_live_CANARY", Source: src}
	v := ServiceValue{Value: "sk_live_CANARY", Source: src}
	for _, s := range []string{n.String(), n.GoString(), v.String(), v.GoString()} {
		if strings.Contains(s, "CANARY") || !strings.Contains(s, Hidden) {
			t.Fatalf("shown: %s", s)
		}
	}
	if got := (NewService{Source: src}).Redacted().Value; got != "" {
		t.Fatalf("a source alone shows a value: %q", got)
	}
}

// A search waits for its person to approve, past the client's own timeout.
func TestSourceEntriesWaitsPastTheClientTimeout(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"data":[{"id":"password","kind":"field","name":"Password","ref":"bw://i/password"}]}`))
	})
	c := New(srv.URL, "")
	c.httpClient.Timeout = 50 * time.Millisecond
	entries, err := c.SourceEntries(t.Context(), "src_1", "github.com")
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, err = %v", entries, err)
	}
}

// A connection request hides its token and its pairing code from every %v.
func TestNewSourceHidesItsSecrets(t *testing.T) {
	n := NewSource{Provider: "onepassword", ServiceAccountToken: "ops_CANARY_token", PairingCode: "CANARY_pairing"}
	for _, s := range []string{fmt.Sprintf("%v", n), fmt.Sprintf("%+v", n), fmt.Sprintf("%#v", n), fmt.Sprint(n)} {
		if strings.Contains(s, "CANARY") || !strings.Contains(s, Hidden) {
			t.Fatalf("shown: %s", s)
		}
	}
}
