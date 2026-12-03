package update

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The files the update check keeps in Dir. Each has one writer, so runs
// never overwrite each other's: state.json is written by the background
// check, notified by the run that shows a notice, and check.lock is the
// claim on the background check.
const (
	stateFile  = "state.json"
	noticeFile = "notified"
	claimFile  = "check.lock"
)

// state is what the background check leaves for the next runs.
type state struct {
	// Checked is when the last check ran; NextCheck is when one is next due.
	Checked   time.Time `json:"checked_at"`
	NextCheck time.Time `json:"next_check_at"`
	// Releases are the published releases the last check read, newest
	// first.
	Releases []Release `json:"releases,omitempty"`
	// Failed says why the last automatic install failed, or is "".
	Failed string `json:"failed,omitempty"`
}

// ClaimCheck reports whether the background check is due and, when it is,
// claims it, so that of the runs that see it due, one starts it. The run
// that claims starts Check, which gives the claim back; ReleaseCheck gives
// it back when the check could not start. A claim never given back (the
// check died) lapses after claimTTL.
func (u *Updater) ClaimCheck() bool {
	if !u.due() || !u.claim() {
		return false
	}
	// Read again under the claim: a check that ended between the first read
	// and the claim has done this one's work.
	if !u.due() {
		u.ReleaseCheck()
		return false
	}
	return true
}

// due reports whether the background check is due.
func (u *Updater) due() bool {
	now := u.Now()
	next := u.readState().NextCheck
	// A next check further off than one interval means the clock went back.
	return !now.Before(next) || next.After(now.Add(checkInterval))
}

// claim creates the claim file, or takes it over once it has lapsed.
func (u *Updater) claim() bool {
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return false
	}
	path := filepath.Join(u.Dir, claimFile)
	for range 2 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f.Close() == nil
		}
		fi, statErr := os.Stat(path)
		if !errors.Is(err, fs.ErrExist) || statErr != nil || u.Now().Sub(fi.ModTime()) < claimTTL {
			return false
		}
		_ = os.Remove(path) // a check that died: take its claim over
	}
	return false
}

// ReleaseCheck gives back a claim ClaimCheck made.
func (u *Updater) ReleaseCheck() {
	_ = os.Remove(filepath.Join(u.Dir, claimFile))
}

// Check is the background check, run by whoever claimed it (ClaimCheck),
// and it gives the claim back. It reads the published releases and keeps
// them for the next runs. In Auto mode it then installs the newest settled
// release, when that is newer than this one, and keeps why if that failed.
// A failed read is tried again in an hour, or once GitHub's rate limit
// resets if that is later.
func (u *Updater) Check(ctx context.Context, mode Mode) error {
	defer u.ReleaseCheck()
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	now := u.Now()
	st := u.readState()
	st.Checked = now
	rs, err := u.releases(ctx)
	if err != nil {
		st.NextCheck = now.Add(retryInterval)
		if rl, ok := errors.AsType[*RateLimitError](err); ok && rl.Until.After(st.NextCheck) {
			st.NextCheck = rl.Until
		}
		return errors.Join(err, u.writeState(st))
	}
	st.Releases, st.NextCheck, st.Failed = rs, now.Add(checkInterval), ""
	if r, ok := newestSettled(rs, now); ok && mode == Auto && r.Version.Compare(u.Current) > 0 {
		if err := u.Install(ctx, r.Version); err != nil {
			st.Failed = err.Error()
		}
	}
	return u.writeState(st)
}

// Notice returns the release a person at the terminal should hear about:
// the newest settled release, when it is newer than this one and installing
// it is left to them (Notify mode) or failed on its own (Auto mode). Once a
// day at most: Noticed records that it was shown.
func (u *Updater) Notice(mode Mode) (Version, bool) {
	if mode == Off {
		return Version{}, false
	}
	st := u.readState()
	if mode == Auto && st.Failed == "" {
		return Version{}, false
	}
	now := u.Now()
	r, ok := newestSettled(st.Releases, now)
	if !ok || r.Version.Compare(u.Current) <= 0 {
		return Version{}, false
	}
	if fi, err := os.Stat(filepath.Join(u.Dir, noticeFile)); err == nil && now.Sub(fi.ModTime()) < noticeInterval {
		return Version{}, false
	}
	return r.Version, true
}

// Noticed records that a person was told about a release, now.
func (u *Updater) Noticed() {
	path := filepath.Join(u.Dir, noticeFile)
	now := u.Now()
	if os.WriteFile(path, nil, 0o600) == nil {
		_ = os.Chtimes(path, now, now)
	}
}

// readState reads what the last check kept. A missing or unreadable file
// reads as no state: a check is due.
func (u *Updater) readState() state {
	data, err := os.ReadFile(filepath.Join(u.Dir, stateFile))
	if err != nil {
		return state{}
	}
	var st state
	if json.Unmarshal(data, &st) != nil {
		return state{}
	}
	return st
}

// writeState replaces the state file in one rename, so a run reading it
// never sees half of it.
func (u *Updater) writeState(st state) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(u.Dir, stateFile+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(u.Dir, stateFile))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
