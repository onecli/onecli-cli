package api

import (
	"context"
	"fmt"
	"net/http"
)

// PermissionSummary is what agents may do with a service, in counts.
type PermissionSummary struct {
	Service *string `json:"service"`
	Allow   int     `json:"allow"`
	Ask     int     `json:"ask"`
	Never   int     `json:"never"`
}

// ServiceAuthor names who added a key.
type ServiceAuthor struct {
	Name string `json:"name"`
}

// Service is an app or a key in a vault. Never its value, nor anything
// made from it: SentAs shows the value as dots.
type Service struct {
	ID                string             `json:"id"`
	VaultID           string             `json:"vaultId"`
	Kind              string             `json:"kind"`
	Name              string             `json:"name"`
	App               *string            `json:"app"`
	Hosts             []string           `json:"hosts"`
	State             string             `json:"state"`
	PermissionSummary *PermissionSummary `json:"permissionSummary"`
	AllowPlainHTTP    bool               `json:"allowPlainHttp"`
	Enabled           bool               `json:"enabled"`
	Version           int                `json:"version"`
	CreatedAt         string             `json:"createdAt"`
	RotatedAt         string             `json:"rotatedAt"`
	LastUsedAt        *string            `json:"lastUsedAt"`
	// SentAs and AddedBy come with one service (GET /v2/services/{id}) only.
	SentAs  *string        `json:"sentAs,omitempty"`
	AddedBy *ServiceAuthor `json:"addedBy,omitempty"`
	// Source is where the key reads its value from: nil for a value that
	// was pasted, and for an app.
	Source *ServiceSource `json:"source,omitempty"`
}

// ServiceSource is the item of a connected password manager a key reads
// its value from. Ref names the item, never holds the value. Label is the
// item's path in names (vault, item, field), when the API knows it.
type ServiceSource struct {
	Provider string   `json:"provider"`
	Ref      string   `json:"ref"`
	Label    []string `json:"label,omitempty"`
}

// NewService is a key to add to a vault. Value is the secret: it is sent
// in the request body once and must never be printed, logged or echoed.
// String and GoString hide it from any %v.
type NewService struct {
	Kind  string `json:"kind"`
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
	// Source, in place of Value: the key reads its value from this item.
	Source      *ServiceSource `json:"source,omitempty"`
	HostPattern string         `json:"hostPattern,omitempty"`
	PathPattern string         `json:"pathPattern,omitempty"`
	Injection   *Injection     `json:"injectionConfig,omitempty"`
	Provider    string         `json:"provider,omitempty"`
}

// Injection is how the gateway puts an API key into a call: in a header
// (with ValueFormat around it), a URL parameter, or the URL path. One of
// HeaderName, ParamName and PathTemplate is set.
type Injection struct {
	HeaderName   string `json:"headerName,omitempty"`
	ValueFormat  string `json:"valueFormat,omitempty"`
	ParamName    string `json:"paramName,omitempty"`
	PathTemplate string `json:"pathTemplate,omitempty"`
}

// Hidden stands for a secret value wherever one would be shown.
const Hidden = "[hidden]"

// Redacted is the service as it may be shown: the value replaced by Hidden.
// With a source and no value there is nothing to hide, and nothing is
// shown in its place: any value at all is hidden.
func (n NewService) Redacted() NewService {
	if n.Source == nil || n.Value != "" {
		n.Value = Hidden
	}
	return n
}

// String hides the value from %v and %s.
func (n NewService) String() string { return fmt.Sprintf("%+v", newServiceShown(n.Redacted())) }

// GoString hides the value from %#v.
func (n NewService) GoString() string { return n.String() }

// newServiceShown is NewService without its methods, to print a redacted copy.
type newServiceShown NewService

// ServiceChange is one change to a service: a new name or a new vault.
type ServiceChange struct {
	Name    string `json:"name,omitempty"`
	VaultID string `json:"vaultId,omitempty"`
}

// Services lists a vault's services.
func (c *Client) Services(ctx context.Context, vaultID string) ([]Service, error) {
	return listAll[Service](ctx, c, "/v2/vaults/"+esc(vaultID)+"/services", nil)
}

// Service reads one service, never its value.
func (c *Client) Service(ctx context.Context, id string) (Service, error) {
	var sv Service
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/services/" + esc(id)}, &sv)
	return sv, err
}

// AddService adds a key to a vault. The answer never carries the value. A
// retry after a network error adds it once.
func (c *Client) AddService(ctx context.Context, vaultID string, in NewService) (Service, error) {
	var sv Service
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults/" + esc(vaultID) + "/services",
		body: in, idempotent: true}, &sv)
	return sv, err
}

// ChangeService renames a service or moves a key to another vault.
func (c *Client) ChangeService(ctx context.Context, id string, change ServiceChange) (Service, error) {
	var sv Service
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/services/" + esc(id), body: change}, &sv)
	return sv, err
}

// DeleteService deletes a service. It can be restored for 30 days.
func (c *Client) DeleteService(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/services/" + esc(id)}, nil)
}

// ServiceValue is a key's new value: Value, the secret, or Source, the
// item it reads it from. String and GoString hide the value from any %v.
type ServiceValue struct {
	Value  string         `json:"value,omitempty"`
	Source *ServiceSource `json:"source,omitempty"`
}

// Redacted is the new value as it may be shown: the value replaced by Hidden.
func (v ServiceValue) Redacted() ServiceValue {
	if v.Source == nil || v.Value != "" {
		v.Value = Hidden
	}
	return v
}

// String hides the value from %v and %s.
func (v ServiceValue) String() string { return fmt.Sprintf("%+v", serviceValueShown(v.Redacted())) }

// GoString hides the value from %#v.
func (v ServiceValue) GoString() string { return v.String() }

type serviceValueShown ServiceValue

// SetServiceValue gives a key a new value, or points it at an item of a
// source: a new version of the key.
func (c *Client) SetServiceValue(ctx context.Context, id string, in ServiceValue) (Service, error) {
	var sv Service
	err := c.do(ctx, request{method: http.MethodPut, path: "/v2/services/" + esc(id) + "/value", body: in}, &sv)
	return sv, err
}
