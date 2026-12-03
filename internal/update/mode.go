package update

import "errors"

// Mode is what the CLI does about newer releases on its own.
type Mode string

const (
	// Auto installs the newest release once it has been out a day.
	Auto Mode = "auto"
	// Notify tells a person at the terminal, once a day, to run onecli update.
	Notify Mode = "notify"
	// Off does neither. onecli update still works.
	Off Mode = "off"
)

// ModeVar is the environment variable that sets the mode, over the config
// file.
const ModeVar = "ONECLI_UPDATE"

// ErrBadMode is a mode that is not auto, notify or off.
var ErrBadMode = errors.New("must be auto, notify or off")

// ParseMode reads auto, notify or off.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case Auto, Notify, Off:
		return m, nil
	}
	return "", ErrBadMode
}
