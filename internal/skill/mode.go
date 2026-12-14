package skill

import "errors"

// Mode is what the CLI does about the OneCLI skill on its own.
type Mode string

const (
	// Auto keeps the skill in the skills folder of each agent found.
	Auto Mode = "auto"
	// Off writes no skill file. The ones already written stay.
	Off Mode = "off"
)

// ModeVar is the environment variable that sets the mode, over the config
// file.
const ModeVar = "ONECLI_SKILL"

// ErrBadMode is a mode that is not auto or off.
var ErrBadMode = errors.New("must be auto or off")

// ParseMode reads auto or off.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case Auto, Off:
		return m, nil
	}
	return "", ErrBadMode
}
