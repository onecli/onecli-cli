package api

import (
	"context"
	"net/http"
)

// LlmKeyOrderService is one LLM key of a vault, at its place in the order.
type LlmKeyOrderService struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Plan is "subscription" or "api_key".
	Plan    string `json:"plan"`
	Shared  bool   `json:"shared"`
	Enabled bool   `json:"enabled"`
}

// LlmKeyOrder is the order the gateway tries a vault's keys of one
// provider in. Custom is true when a person set it, false for the default.
type LlmKeyOrder struct {
	Provider string               `json:"provider"`
	Custom   bool                 `json:"custom"`
	Services []LlmKeyOrderService `json:"services"`
}

// LlmKeyOrderInput is the body that sets an order: the vault's keys of
// one provider, by ID, first to last.
type LlmKeyOrderInput struct {
	ServiceIDs []string `json:"serviceIds"`
}

// llmKeyOrderPath is the route of a vault's key order.
func llmKeyOrderPath(vaultID string) string {
	return "/v2/vaults/" + esc(vaultID) + "/llm-key-order"
}

// LlmKeyOrders reads the key order of each provider of a vault.
func (c *Client) LlmKeyOrders(ctx context.Context, vaultID string) ([]LlmKeyOrder, error) {
	var out struct {
		Data []LlmKeyOrder `json:"data"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: llmKeyOrderPath(vaultID)}, &out)
	return out.Data, err
}

// SetLlmKeyOrder sets the order of a provider's keys. serviceIDs must be
// exactly the vault's keys of that provider, each once.
func (c *Client) SetLlmKeyOrder(ctx context.Context, vaultID, provider string, serviceIDs []string) (LlmKeyOrder, error) {
	var out LlmKeyOrder
	err := c.do(ctx, request{method: http.MethodPut, path: llmKeyOrderPath(vaultID) + "/" + esc(provider),
		body: LlmKeyOrderInput{ServiceIDs: serviceIDs}}, &out)
	return out, err
}

// ResetLlmKeyOrder puts a provider's keys back in the default order.
func (c *Client) ResetLlmKeyOrder(ctx context.Context, vaultID, provider string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: llmKeyOrderPath(vaultID) + "/" + esc(provider)}, nil)
}

// LlmKeyRest is an LLM key of a vault that is resting: the gateway skips
// it until Until. Reason is a code (plan_limit_reached, rate_limited,
// key_refused, no_credit), or empty when the gateway did not say.
type LlmKeyRest struct {
	ServiceID string  `json:"serviceId"`
	Provider  string  `json:"provider"`
	Until     string  `json:"until"`
	Reason    *string `json:"reason"`
}

// llmKeyRestsPath is the route of a vault's resting LLM keys.
func llmKeyRestsPath(vaultID string) string {
	return "/v2/vaults/" + esc(vaultID) + "/llm-key-rests"
}

// LlmKeyRests reads the vault's LLM keys that are resting now.
func (c *Client) LlmKeyRests(ctx context.Context, vaultID string) ([]LlmKeyRest, error) {
	var out struct {
		Data []LlmKeyRest `json:"data"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: llmKeyRestsPath(vaultID)}, &out)
	return out.Data, err
}

// WakeLlmKey ends a key's rest, so the gateway tries it again on the next
// call. A key that is not resting is fine.
func (c *Client) WakeLlmKey(ctx context.Context, vaultID, serviceID string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: llmKeyRestsPath(vaultID) + "/" + esc(serviceID)}, nil)
}
