package api

import (
	"strings"
	"testing"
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
