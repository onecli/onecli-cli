package cli

import (
	"context"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// resolveVault finds the vault ref names: its id, else its slug, else its
// exact name. Never a guess: a name two vaults share is an error that lists
// them.
//
// The vaults are listed first, so a name costs no failing request (each
// one would be an audited 404). Only a ref the list does not hold, in the
// shape of an id, is then asked for by id: a vault the list leaves out.
func resolveVault(ctx context.Context, client *api.Client, ref string) (api.Vault, error) {
	if ref == "" || validate.NoControlChars(ref) != nil || len(ref) > 255 {
		return api.Vault{}, validationErr("invalid vault: give its id or its exact name")
	}
	vaults, err := client.Vaults(ctx)
	if err != nil {
		return api.Vault{}, ownerFail(err)
	}
	found := matchVault(vaults, ref)
	if len(found) == 0 && checkID(ref) == nil {
		v, err := client.Vault(ctx, ref)
		if err == nil {
			return v, nil
		}
		if !api.IsStatus(err, 404) && !api.IsStatus(err, 422) && !api.IsStatus(err, 400) {
			return api.Vault{}, ownerFail(err)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		action := "see your vaults: onecli vaults list"
		// A name is matched exactly, never guessed: one that differs only
		// in case is offered, not used.
		for _, v := range vaults {
			if strings.EqualFold(v.Name, ref) {
				action = "did you mean " + quote(v.Name) + "? Names match exactly: onecli vaults list"
				break
			}
		}
		// What was typed is not repeated: it may be a secret pasted into
		// the wrong place.
		return api.Vault{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "no vault has this id, name or slug", action: action}
	}
	ids := make([]string, len(found))
	for i, v := range found {
		ids[i] = v.ID
	}
	return api.Vault{}, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
		msg:    "more than one vault is named " + quote(ref) + ": " + strings.Join(ids, ", "),
		action: "name the vault by its id"}
}

// matchVault is the vaults ref names, in order of precedence: the one with
// that id, else the one with that slug, else every one with that exact
// name (two or more is for the caller to refuse).
func matchVault(vaults []api.Vault, ref string) []api.Vault {
	for _, v := range vaults {
		if v.ID == ref {
			return []api.Vault{v}
		}
	}
	for _, v := range vaults {
		if v.Slug != nil && *v.Slug == ref {
			return []api.Vault{v}
		}
	}
	var named []api.Vault
	for _, v := range vaults {
		if v.Name == ref {
			named = append(named, v)
		}
	}
	return named
}

// resolveVaultID is resolveVault for a command that needs only the id.
func resolveVaultID(ctx context.Context, client *api.Client, ref string) (string, error) {
	v, err := resolveVault(ctx, client, ref)
	return v.ID, err
}
