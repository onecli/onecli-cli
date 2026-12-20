package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Each sign-up call sends the method, path and body the API has. The one
// that makes the account carries no key and no Idempotency-Key: its
// answer shows a key once.
func TestSignupCallsUseTheRoutes(t *testing.T) {
	ctx := t.Context()
	signup := `{"id":"sgn_1","status":"unclaimed","services":[]}`
	c, calls := recorder(t, map[string]string{
		"POST /v2/signups":        signup,
		"GET /v2/signups/me":      signup,
		"PATCH /v2/signups/me":    signup,
		"DELETE /v2/signups/me":   "",
		"POST /v2/signups/me/key": `{"key":"oc_auth_x_NEW"}`,
	})
	if _, err := c.SignUp(ctx, NewSignup{Computer: ComputerPerson, Name: "agent-box", Kind: "claude", Services: []string{"github"}, Email: "ada@example.com", UseOnly: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SignUp(ctx, NewSignup{Computer: ComputerAgent}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Signup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ChangeSignup(ctx, SignupChange{Services: []string{"linear"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ChangeSignup(ctx, SignupChange{Email: "ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSignup(ctx); err != nil {
		t.Fatal(err)
	}
	if key, err := c.ReplaceSignupKey(ctx); err != nil || key != "oc_auth_x_NEW" {
		t.Fatalf("replaced key %q, %v", key, err)
	}
	want := []call{
		{"POST", "/v2/signups", "", `{"computer":"person","name":"agent-box","kind":"claude","services":["github"],"email":"ada@example.com","useOnly":true}`, ""},
		{"POST", "/v2/signups", "", `{"computer":"agent"}`, ""},
		{"GET", "/v2/signups/me", "", "", ""},
		{"PATCH", "/v2/signups/me", "", `{"services":["linear"]}`, ""},
		{"PATCH", "/v2/signups/me", "", `{"email":"ada@example.com"}`, ""},
		{"DELETE", "/v2/signups/me", "", "", ""},
		{"POST", "/v2/signups/me/key", "", "", ""},
	}
	if fmt.Sprint(*calls) != fmt.Sprint(want) {
		t.Fatalf("calls:\n%v\nwant:\n%v", *calls, want)
	}
}

// A refused sign-up is not sent again: a second one would make a second
// account whose key nobody holds.
func TestSignUpIsNeverSentTwice(t *testing.T) {
	n := 0
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		n++
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := New(srv.URL, "").SignUp(t.Context(), NewSignup{})
	if !IsStatus(err, http.StatusTooManyRequests) || n != 1 {
		t.Fatalf("%d calls, %v", n, err)
	}
}

// Neither secret of a new sign-up reaches a log line by way of %v.
func TestCreatedSignupHidesItsSecrets(t *testing.T) {
	s := CreatedSignup{Key: "oc_device_x_SECRET", ClaimURL: "https://app.example.com/claim#oc_claim_SECRET"}
	for _, text := range []string{fmt.Sprint(s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s)} {
		if strings.Contains(text, "SECRET") {
			t.Fatalf("shown: %s", text)
		}
	}
}
