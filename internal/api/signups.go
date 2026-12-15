package api

import (
	"context"
	"net/http"
)

// The states of a sign-up as the API names them. Any other value is a
// newer server's, and is shown as it is.
const (
	SignupUnclaimed = "unclaimed"
	SignupClaimed   = "claimed"
	// SignupServiceConnected is the state of an asked service the vault
	// now has. Any other state still waits for the person.
	SignupServiceConnected = "connected"
)

// Instance is what a OneCLI server says about itself: GET /v1/instance.
type Instance struct {
	Capabilities InstanceCapabilities `json:"capabilities"`
}

// InstanceCapabilities are the features a server has switched on.
// AgentSignUps is false for a server from before agent sign-ups.
type InstanceCapabilities struct {
	AgentSignUps bool `json:"agentSignUps"`
}

// Instance reads what the server says about itself. It needs no key.
func (c *Client) Instance(ctx context.Context) (Instance, error) {
	var in Instance
	err := c.do(ctx, request{method: http.MethodGet, path: "/v1/instance"}, &in)
	return in, err
}

// SignupDevice is the device a sign-up's key belongs to: the unclaimed
// account's own before the claim, the person's after it.
type SignupDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SignupService is one service the agent asked for. Kind is app or host.
// State is asked or connected.
type SignupService struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

// UnknownService is an asked name the catalogue does not have, with the
// closest names it does have.
type UnknownService struct {
	Name    string   `json:"name"`
	Closest []string `json:"closest"`
}

// Signup is an agent's sign-up as its own device key sees it. ClaimedBy
// and Email are masked addresses. VaultID and Device are where the key
// works now: they change at the claim.
type Signup struct {
	ID             string          `json:"id"`
	Status         string          `json:"status"`
	ExpiresAt      *string         `json:"expiresAt"`
	OpenedAt       *string         `json:"openedAt"`
	ClaimedAt      *string         `json:"claimedAt"`
	ClaimedBy      *string         `json:"claimedBy"`
	Manages        bool            `json:"manages"`
	OrganizationID string          `json:"organizationId"`
	VaultID        string          `json:"vaultId"`
	Device         SignupDevice    `json:"device"`
	Email          *string         `json:"email"`
	Services       []SignupService `json:"services"`
}

// NewSignup is what an agent signs up with. Every field is optional.
// Services are catalogue ids or hosts. Email binds the claim to one
// address, which gets one mail.
type NewSignup struct {
	Name     string   `json:"name,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	Services []string `json:"services,omitempty"`
	Email    string   `json:"email,omitempty"`
	UseOnly  bool     `json:"useOnly,omitempty"`
}

// SignupChange is a change to an unclaimed sign-up: other services, or
// another address. A field left empty stays as it is.
type SignupChange struct {
	Services []string `json:"services,omitempty"`
	Email    string   `json:"email,omitempty"`
}

// ChangedSignup is a sign-up after a change, with what the change found:
// the names the catalogue lacks, and whether a mail went out (sent,
// not_sent or none).
type ChangedSignup struct {
	Signup
	UnknownServices []UnknownService `json:"unknownServices"`
	Mail            string           `json:"mail"`
}

// CreatedSignup is a new sign-up with its two secrets, returned once: the
// device key, and the claim link the agent hands to its person. String
// and GoString hide both from any %v.
type CreatedSignup struct {
	ChangedSignup
	DeviceKey string `json:"deviceKey"`
	ClaimURL  string `json:"claimUrl"`
	Code      string `json:"code"`
}

// String hides the key and the link from %v and %s.
func (s CreatedSignup) String() string { return "sign-up{" + s.ID + " key:" + Hidden + "}" }

// GoString hides the key and the link from %#v.
func (s CreatedSignup) GoString() string { return s.String() }

// SignUp makes an unclaimed account for this machine. It needs no key.
// Its answer shows a key once, so the call is never sent twice.
func (c *Client) SignUp(ctx context.Context, in NewSignup) (CreatedSignup, error) {
	var s CreatedSignup
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/signups", body: in}, &s)
	return s, err
}

// signupPath is the sign-up of the device key the call carries.
const signupPath = "/v2/signups/me"

// Signup reads the sign-up this client's device key made. It answers
// before and after the claim.
func (c *Client) Signup(ctx context.Context) (Signup, error) {
	var s Signup
	err := c.do(ctx, request{method: http.MethodGet, path: signupPath}, &s)
	return s, err
}

// ChangeSignup changes an unclaimed sign-up.
func (c *Client) ChangeSignup(ctx context.Context, change SignupChange) (ChangedSignup, error) {
	var s ChangedSignup
	err := c.do(ctx, request{method: http.MethodPatch, path: signupPath, body: change}, &s)
	return s, err
}

// DeleteSignup deletes an unclaimed sign-up with its account: the key
// stops working.
func (c *Client) DeleteSignup(ctx context.Context) error {
	return c.do(ctx, request{method: http.MethodDelete, path: signupPath}, nil)
}
