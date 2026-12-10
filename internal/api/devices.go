package api

import (
	"context"
	"net/http"
)

// The states of a device (Device.Status).
const (
	DeviceSignedIn  = "signed_in"
	DeviceSignedOut = "signed_out"
	DevicePaused    = "paused"
)

// DeviceOrganization is the organization a device signed in to.
type DeviceOrganization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Device is one of the caller's devices: what onecli login made. Manages,
// SignedInAt and ExpiresAt are of its live key, nil when it is signed
// out. Current is true when the call was made with this device's key.
type Device struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Organization     DeviceOrganization `json:"organization"`
	AgentKind        *string            `json:"agentKind"`
	Status           string             `json:"status"`
	Manages          *bool              `json:"manages"`
	SignedInAt       *string            `json:"signedInAt"`
	ExpiresAt        *string            `json:"expiresAt"`
	LastUsedAt       *string            `json:"lastUsedAt"`
	LiveSessionCount int                `json:"liveSessionCount"`
	Current          bool               `json:"current"`
	CreatedAt        string             `json:"createdAt"`
}

// deviceRename is the body of a rename.
type deviceRename struct {
	Name string `json:"name"`
}

// Devices lists the caller's devices, newest first.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	return listAll[Device](ctx, c, "/v2/me/devices", nil)
}

// RenameDevice renames one of the caller's devices.
func (c *Client) RenameDevice(ctx context.Context, id, name string) (Device, error) {
	var d Device
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/me/devices/" + esc(id), body: deviceRename{Name: name}}, &d)
	return d, err
}

// SignOutDevice signs one of the caller's devices out: its key is revoked,
// its agent sessions end, and the device is removed.
func (c *Client) SignOutDevice(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/me/devices/" + esc(id)}, nil)
}

// SignOutThisDevice signs out the device whose key the client calls with.
func (c *Client) SignOutThisDevice(ctx context.Context) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/me/device"}, nil)
}
