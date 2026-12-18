package cli

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// What the commands that start or change an agent session share: how long
// it lasts, and which service a word names.

// The server's limits on a session's life.
const (
	minSessionLife = 5 * time.Minute
	maxSessionLife = 90 * 24 * time.Hour
)

// serviceArgHelp is how every service argument reads in help.
const serviceArgHelp = "A <service> is its id or its exact name, or an app (github) or a host\n" +
	"(api.stripe.com) when the vault has exactly one service for it."

// resolveService finds the one service of a vault ref names: its id, its
// exact name, or an app or a host only one service has. Never a guess.
func resolveService(ctx context.Context, client *api.Client, vaultID, ref string) (api.Service, error) {
	if ref == "" || validate.NoControlChars(ref) != nil || len(ref) > 255 {
		return api.Service{}, validationErr("invalid service: give its id, its exact name, or an app or a host")
	}
	services, err := client.Services(ctx, vaultID)
	if err != nil {
		return api.Service{}, ownerFail(err)
	}
	return pickService(services, ref)
}

// lifeFlags are --for and --no-expiry: when a session ends.
type lifeFlags struct {
	For      string
	NoExpiry bool
}

// addLifeFlags adds --for and --no-expiry. prefix starts each usage line,
// for a command where they go with another flag.
func addLifeFlags(cmd *cobra.Command, l *lifeFlags, prefix string) {
	cmd.Flags().StringVar(&l.For, "for", "", prefix+"the session ends this `long` from now: 30m, 12h, 7d (5 minutes to 90 days; unset: 1 hour)")
	cmd.Flags().BoolVar(&l.NoExpiry, "no-expiry", false, prefix+"the session lasts until someone ends it")
	cmd.MarkFlagsMutuallyExclusive("for", "no-expiry")
}

// set reports whether either flag was given.
func (l lifeFlags) set() bool { return l.For != "" || l.NoExpiry }

// sessionLife is a session's end as the API takes it: seconds from now,
// or never. Both zero leaves the choice to the server (one hour).
type sessionLife struct {
	seconds  int
	noExpiry bool
}

// read checks the flags and turns them into a sessionLife.
func (l lifeFlags) read() (sessionLife, error) {
	if l.NoExpiry {
		return sessionLife{noExpiry: true}, nil
	}
	if l.For == "" {
		return sessionLife{}, nil
	}
	d, err := parseLife(l.For)
	if err != nil {
		return sessionLife{}, err
	}
	return sessionLife{seconds: int(d / time.Second)}, nil
}

// apply writes the life into a request's fields.
func (l sessionLife) apply(expiresIn *int, noExpiry *bool) {
	*expiresIn, *noExpiry = l.seconds, l.noExpiry
}

// parseLife reads a length of time: Go's units (90s, 30m, 12h) and whole
// days (7d). It must be within the server's limits.
func parseLife(s string) (time.Duration, error) {
	d, err := parseLength(s, maxLengthDays)
	if err != nil || d < minSessionLife || d > maxSessionLife {
		return 0, validationErr("invalid --for: give a length of time like 30m, 12h or 7d, from 5 minutes to 90 days")
	}
	return d, nil
}

// maxLengthDays is the most days a session's length is written in.
const maxLengthDays = 90

// parseLength reads a length of time as every --for takes it: Go's units
// (30m, 12h), and whole days (7d) up to maxDays. It has no other limit.
func parseLength(s string, maxDays int) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 || n > maxDays {
			return 0, errors.New("not a number of days from 1 to " + strconv.Itoa(maxDays))
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

// plainLength says a number of seconds in the largest unit that fits it
// whole: "7 days", "2 hours", "90 minutes", "45 seconds".
func plainLength(seconds int) string {
	n, unit := seconds, "second"
	for _, u := range []struct {
		size int
		name string
	}{{86400, "day"}, {3600, "hour"}, {60, "minute"}} {
		if seconds >= u.size && seconds%u.size == 0 {
			n, unit = seconds/u.size, u.name
			break
		}
	}
	if n != 1 {
		unit += "s"
	}
	return strconv.Itoa(n) + " " + unit
}

// resolveServiceIDs finds the services of a vault refs name, each by its
// id, else its exact name, else its app or one of its hosts when exactly
// one service has it, with one read of the vault's services. Never a
// guess: a word several services share is an error that lists them. The
// ids come back in the order given, each once.
func resolveServiceIDs(ctx context.Context, client *api.Client, vaultID string, refs []string) ([]string, error) {
	services, err := client.Services(ctx, vaultID)
	if err != nil {
		return nil, ownerFail(err)
	}
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" || validate.NoControlChars(ref) != nil || len(ref) > 255 {
			return nil, validationErr("invalid service: give its id, its exact name, or an app or a host")
		}
		sv, err := pickService(services, ref)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, sv.ID) {
			ids = append(ids, sv.ID)
		}
	}
	return ids, nil
}

// pickService is the one service among services that ref names.
func pickService(services []api.Service, ref string) (api.Service, error) {
	found := matchService(services, ref)
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		// What was typed is not repeated: it may be a secret pasted into
		// the wrong place.
		return api.Service{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg:    "no service of this vault has this id, name, app or host",
			action: "see its services: onecli vaults services list --vault <vault>"}
	}
	ids := make([]string, len(found))
	for i, sv := range found {
		ids[i] = output.Clean(sv.Name) + " (" + output.Clean(sv.ID) + ")"
	}
	return api.Service{}, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
		msg:    "more than one service matches " + shownWord(ref) + ": " + strings.Join(ids, ", "),
		action: "name the service by its id"}
}

// matchService is the services ref names, in order of precedence: the one
// with that id, else every one with that exact name, else every one of
// that app, else every one for that host (two or more is for the caller
// to refuse).
func matchService(services []api.Service, ref string) []api.Service {
	by := func(match func(api.Service) bool) []api.Service {
		var out []api.Service
		for _, sv := range services {
			if match(sv) {
				out = append(out, sv)
			}
		}
		return out
	}
	for _, match := range []func(api.Service) bool{
		func(sv api.Service) bool { return sv.ID == ref },
		func(sv api.Service) bool { return sv.Name == ref },
		func(sv api.Service) bool { return sv.App != nil && *sv.App == ref },
		func(sv api.Service) bool { return slices.Contains(sv.Hosts, ref) },
	} {
		if found := by(match); len(found) > 0 {
			return found
		}
	}
	return nil
}
