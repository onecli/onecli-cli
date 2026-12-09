package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The value is sent once, in the body of the create, and nowhere else.
func TestAddServiceSendsTheValueOnlyInTheBody(t *testing.T) {
	c, calls := recorder(t, map[string]string{
		"POST /v2/vaults/v1/services": `{"id":"s1","vaultId":"v1","kind":"api_key","name":"Stripe","hosts":["api.stripe.com"],"sentAs":"Bearer ••••"}`,
	})
	in := NewService{Kind: "api_key", Name: "Stripe", Value: canary, HostPattern: "api.stripe.com"}
	it, err := c.AddService(t.Context(), "v1", in)
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	var body map[string]string
	if err := json.Unmarshal([]byte(got.body), &body); err != nil || body["value"] != canary {
		t.Fatalf("body = %s", got.body)
	}
	if strings.Contains(got.path+got.query, canary) {
		t.Error("the value is in the URL")
	}
	if got.idempotency == "" {
		t.Error("a service create was sent without an Idempotency-Key")
	}
	if data, _ := json.Marshal(it); strings.Contains(string(data), canary) {
		t.Error("the answer holds the value")
	}
}

// No way of printing a NewService shows its value.
func TestNewServiceNeverPrintsItsValue(t *testing.T) {
	in := NewService{Kind: "api_key", Name: "Stripe", Value: canary, HostPattern: "api.stripe.com"}
	shown := []string{
		// Every verb is tried on purpose, %s included.
		//lint:ignore S1025 %s is one of the verbs tried
		fmt.Sprint(in), fmt.Sprintf("%v", in), fmt.Sprintf("%+v", in), fmt.Sprintf("%#v", in), fmt.Sprintf("%s", in), //nolint:staticcheck
		fmt.Sprint(&in), fmt.Sprintf("%+v", &in), fmt.Sprintf("%#v", &in),
	}
	if data, err := json.Marshal(in.Redacted()); err == nil {
		shown = append(shown, string(data))
	}
	for _, s := range shown {
		if strings.Contains(s, canary) {
			t.Errorf("the value shows in %q", s)
		}
	}
	if in.Redacted().Value != Hidden || in.Value != canary {
		t.Error("Redacted changed the original, or did not hide the value")
	}
}
