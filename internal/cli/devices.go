package cli

import (
	"context"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// deviceArgHelp says how a <device> is named.
const deviceArgHelp = `A <device> is its id or its exact name. A name two of your devices share
is refused: name that device by its id.`

// deviceOut is one of the person's devices as the devices commands print
// it. Manages, signed_in_at and expires_at are of its live key, null when
// it is signed out. Current is true for this device.
type deviceOut struct {
	ID               string       `json:"id"`
	Name             string       `json:"name"`
	Current          bool         `json:"current"`
	Status           string       `json:"status"`
	Manages          *bool        `json:"manages"`
	Organization     deviceOrgOut `json:"organization"`
	AgentKind        *string      `json:"agent_kind"`
	SignedInAt       *string      `json:"signed_in_at"`
	ExpiresAt        *string      `json:"expires_at"`
	LastUsedAt       *string      `json:"last_used_at"`
	LiveSessionCount int          `json:"live_session_count"`
	CreatedAt        string       `json:"created_at"`
}

// signedOutOut is the answer of devices sign-out.
type signedOutOut struct {
	ID        string `json:"id"`
	SignedOut bool   `json:"signed_out"`
}

// deviceOrgOut is the organization a device signed in to.
type deviceOrgOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func toDeviceOut(d api.Device) deviceOut {
	return deviceOut{ID: d.ID, Name: d.Name, Current: d.Current, Status: d.Status, Manages: d.Manages,
		Organization: deviceOrgOut{ID: d.Organization.ID, Name: d.Organization.Name}, AgentKind: d.AgentKind,
		SignedInAt: d.SignedInAt, ExpiresAt: d.ExpiresAt, LastUsedAt: d.LastUsedAt,
		LiveSessionCount: d.LiveSessionCount, CreatedAt: d.CreatedAt}
}

var devicesTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "This device", Key: "current"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Manages", Key: "manages"},
	output.Column{Title: "Live sessions", Key: "live_session_count"},
	output.Column{Title: "Key ends", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No devices. Each 'onecli login' signs in one of your devices.")

var renamedDeviceView = output.Message(func(d deviceOut, st output.Style) string {
	return st.Success("Renamed device to "+quote(d.Name)+" ("+d.ID+")") + "\n"
})

func newDevicesCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("devices", "List, rename and sign out your devices")
	cmd.Long = `Manage your devices. A device is where you ran 'onecli login'. It
holds one device key, which manages as you and starts agent sessions as
that device (only starts them, after 'onecli login --use-only'). Signing
a device out revokes its key, ends its agent sessions and removes it.

` + deviceArgHelp
	cmd.Example = `  onecli devices list
  onecli devices rename <device> work-laptop
  onecli devices sign-out <device>`
	cmd.AddCommand(newDevicesListCmd(f), newDevicesRenameCmd(f), newDevicesSignOutCmd(f))
	return cmd
}

func newDevicesListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List your devices",
		Long: `List your devices in this organization, newest first. The one this command
runs on reads current true. A signed-out device (its key ran out, or was
revoked) reads status signed_out, and manages null.`,
		Example: `  onecli devices list
  onecli devices list --fields id,name,current,status`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			devices, err := client.Devices(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(devices, toDeviceOut), devicesTable)
		},
	}
}

func newDevicesRenameCmd(f *Factory) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "rename <device> <name>",
		Short: "Rename one of your devices",
		Long: `Rename one of your devices: 1 to 64 characters. Its key and its agent
sessions are not touched.

` + deviceArgHelp,
		Example: `  onecli devices rename ada-mbp work-laptop
  onecli devices rename <device> work-laptop --dry-run`,
		Args: exactArgs("<device>", "<name>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[1]
			if name == "" {
				return validationErr("invalid name: must not be empty")
			}
			if err := checkSessionName(name); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			d, err := resolveDevice(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would rename the device", map[string]any{
					"method": "PATCH", "path": "/v2/me/devices/" + d.ID, "body": map[string]string{"name": name}})
			}
			renamed, err := client.RenameDevice(cmd.Context(), d.ID, name)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toDeviceOut(renamed), renamedDeviceView)
		},
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newDevicesSignOutCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "sign-out <device>",
		Short: "Sign one of your devices out",
		Long: `Sign one of your devices out, for good: its device key is revoked, its
agent sessions end, and the device is removed. Its next 'onecli login'
makes a new device. Use it for a device that is lost, or that you no
longer use. On this device, 'onecli logout' does it and removes the
stored files too.

It asks first. Where no one can be asked, it needs --yes.

` + deviceArgHelp,
		Example: `  onecli devices sign-out old-laptop
  onecli devices sign-out <device> --yes
  onecli devices sign-out <device> --dry-run`,
		Args: exactArgs("<device>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			d, err := resolveDevice(ctx, client, args[0])
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would sign the device out: revoke its key, end its agent sessions and remove it",
					map[string]any{"method": "DELETE", "path": "/v2/me/devices/" + d.ID})
			}
			outcome := "Its key is revoked, its agent sessions end, and it is removed."
			if d.Current {
				outcome = "It is this device: " + outcome
			}
			if err := f.confirmNamed(yes, "Sign out", "device", d.ID, outcome, func() (string, error) { return d.Name, nil }); err != nil {
				return err
			}
			if err := client.SignOutDevice(ctx, d.ID); err != nil {
				return ownerFail(err)
			}
			if d.Current {
				f.Printer().Warn("this device is signed out: its stored key no longer works. To sign in again: onecli login")
			}
			return f.Printer().Print(signedOutOut{ID: d.ID, SignedOut: true}, output.Message(func(r signedOutOut, st output.Style) string {
				return st.Success("Signed out device "+r.ID) + "\n"
			}))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// resolveDevice is the one device of the caller's that ref names: by id,
// else by exact name. A name is never guessed: one that differs only in
// case is offered, not used, and one that two devices share is refused.
func resolveDevice(ctx context.Context, client *api.Client, ref string) (api.Device, error) {
	if ref == "" || validate.NoControlChars(ref) != nil || len(ref) > 255 {
		return api.Device{}, validationErr("invalid device: give its id or its exact name")
	}
	devices, err := client.Devices(ctx)
	if err != nil {
		return api.Device{}, ownerFail(err)
	}
	var named []api.Device
	for _, d := range devices {
		if d.ID == ref {
			return d, nil
		}
		if d.Name == ref {
			named = append(named, d)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		action := "see your devices: onecli devices list"
		for _, d := range devices {
			if strings.EqualFold(d.Name, ref) {
				action = "did you mean " + quote(d.Name) + "? Names match exactly: onecli devices list"
				break
			}
		}
		// What was typed is not repeated: it may be a secret pasted into
		// the wrong place.
		return api.Device{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "none of your devices has this id or name", action: action}
	}
	ids := make([]string, len(named))
	for i, d := range named {
		ids[i] = d.ID
	}
	return api.Device{}, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
		msg:    "more than one of your devices is named " + quote(ref) + ": " + strings.Join(ids, ", "),
		action: "name the device by its id"}
}
