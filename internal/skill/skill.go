// Package skill keeps the OneCLI skill in the skills folder of each coding
// agent found on this computer, so an agent knows how to use onecli before
// it has connected. The skill is the page the API serves at GET /v2/skill,
// which names the addresses of the deployment that serves it: its text is
// never kept in this CLI. The CLI syncs it in a detached background run
// (see Sync), so no command waits on the network for it.
package skill

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onecli/onecli-cli/v3/internal/claim"
	"github.com/onecli/onecli-cli/v3/internal/filelock"
)

// Timing.
const (
	// syncInterval is how often the skill is read again. The page changes
	// when the API is deployed, not when this CLI is released, and an agent
	// follows the copy it finds here: an hour keeps that copy close to what
	// the gateway answers.
	syncInterval = time.Hour
	// retryInterval is how soon a failed sync runs again. It is also how
	// often a run may wait on an API that does not answer (see Ensure), so
	// it is a number of its own, though today it is syncInterval's.
	retryInterval = time.Hour
	// syncTimeout bounds a whole background sync.
	syncTimeout = time.Minute
	// claimTTL is how long a claimed sync may run before another run takes
	// it over: longer than syncTimeout.
	claimTTL = 5 * time.Minute
	// fileWorkTime is the part of a sync's time kept for its file work:
	// waiting for the lock on the skill files, and writing them and the
	// stamp.
	fileWorkTime = time.Second
	// skippedNoticeInterval is how often, at most, a person is told of the
	// skill files a sync leaves as they are (see SkippedNotice).
	skippedNoticeInterval = 24 * time.Hour
)

// maxPageBytes is the largest page that is written. The page is a few
// kilobytes.
const maxPageBytes = 256 << 10

// The files the sync keeps in Dir, beside the update check's. skill.json
// is written by a sync, the background one or a run's (see Ensure), while
// it holds skill-files.lock: so is every skill file, since the stamp is how
// the CLI knows its own. A run that could sync nothing writes it the same
// way when it finds a file changed (see noteLeft). skill-notified and
// skill-skipped-notified are written by the run that shows a notice, and
// skill.lock is the claim on the background sync.
const (
	stampFile         = "skill.json"
	noticeFile        = "skill-notified"
	skippedNoticeFile = "skill-skipped-notified"
	claimFile         = "skill.lock"
	filesLock         = "skill-files.lock"
)

// Document wraps the page in the front matter agents load skills by. Its
// name is the one any OneCLI skill has, so nothing in the text says who
// wrote a file: see stamp.Files. The description is all an agent sees
// before it loads the skill, and for an agent that takes no hook nothing
// else tells it to: it names each moment the skill is for, the first of
// them before a call, so an agent a run started reads it in time.
func Document(page string) string {
	return "---\nname: onecli\ndescription: >-\n  OneCLI: call APIs through the OneCLI gateway with no key of your own.\n" +
		"  Load before you call an outside API or service (mail, calendar, GitHub,\n" +
		"  any app), when a tool says a key, a token or a sign-in is missing (401,\n" +
		"  not authenticated), when a call is refused or held, or to see what you\n" +
		"  can use.\n---\n\n" + page
}

// skillFile is the skill file's path under the folder an agent's skills
// folder is in.
var skillFile = filepath.Join("skills", "onecli", "SKILL.md")

// Path is the skill file of the agent whose skills folder is in dir, under
// home.
func Path(home, dir string) string {
	return filepath.Join(home, dir, skillFile)
}

// Files are the files beside the skill's page, which the page names: what
// an agent reads when it needs more than the page. The API serves each at
// GET /v2/skill/{name}. The names are fixed here, so what is written where
// comes from this CLI alone, never from a page.
var Files = []string{"run.md", "placeholders.md", "writes.md", "errors.md", "connections.md"}

// ErrNoFile is FetchFile's answer when the API has no file of that name:
// an API older than the files has none of them.
var ErrNoFile = errors.New("the skill has no file of that name")

// Agent is a coding agent that loads skills from its config folder.
type Agent struct {
	// Name is how the agent is named to a person.
	Name string
	// Dir is the folder its skills folder is in, relative to the home
	// folder.
	Dir string
	// Found is the agent's own config folder, when its skills are not in
	// it: Codex keeps its config in ~/.codex and reads skills from
	// ~/.agents. "" means Dir. The agent is here when either exists.
	Found string
}

// Syncer keeps the skill files of this computer's agents.
type Syncer struct {
	// Version is this CLI's version.
	Version string
	// APIHost is the API the page is read from.
	APIHost string
	// Dir is the folder the sync keeps its files in.
	Dir string
	// Home is the home folder the agents' config folders are in.
	Home string
	// Agents are the agents the CLI knows. The paths written come from
	// them alone, never from the page.
	Agents []Agent
	// Fetch reads the page from APIHost, with no credential.
	Fetch func(ctx context.Context) (string, error)
	// FetchFile reads one of Files from APIHost, with no credential, and
	// answers ErrNoFile when the API has none of that name. Nil means the
	// skill is the page alone.
	FetchFile func(ctx context.Context, name string) (string, error)
	// Now is the clock.
	Now func() time.Time
}

// stamp is what the background sync leaves for the next runs. It holds
// nothing secret.
type stamp struct {
	// Version and APIHost are the CLI and the API of the last try. A
	// change of either makes a sync due at once.
	Version string `json:"version"`
	APIHost string `json:"api_host"`
	// Tried is when the last sync ran, and Synced when one last succeeded.
	Tried  time.Time `json:"tried_at"`
	Synced time.Time `json:"synced_at"`
	// Written is when each agent's skill file was last written, by the
	// agent's name: what the notice after a command tells a person.
	Written map[string]time.Time `json:"written,omitempty"`
	// Files is the SHA-256 of each file this CLI wrote, the skill file and
	// the files beside it, by its path under the home folder. It is how
	// the CLI knows its own file: one that still has exactly those bytes.
	// A file it never wrote, or one changed since, is someone else's.
	Files map[string]string `json:"files,omitempty"`
	// Skipped is each agent whose skill file the last sync left as it is,
	// because it is someone else's (see install), and each a run found so
	// since (see noteLeft): by the agent's name, in the order of Agents.
	// Page is the SHA-256 of the page and its files as that sync read them.
	// SkippedAt is when either last changed while a file was left: other
	// agents, or another page those files lack too. It is what a person is
	// told of (see SkippedNotice).
	Skipped   []string  `json:"skipped,omitempty"`
	SkippedAt time.Time `json:"skipped_at,omitzero"`
	Page      string    `json:"page,omitempty"`
}

// ClaimSync reports whether the background sync is due and, when it is,
// claims it, so that of the runs that see it due, one starts it. The run
// that claims starts Sync, which gives the claim back; ReleaseSync gives
// it back when the sync could not start. A claim never given back (the
// sync died) lapses after claimTTL.
func (s *Syncer) ClaimSync() bool {
	path := filepath.Join(s.Dir, claimFile)
	if !s.due() || !claim.Take(path, s.Now(), claimTTL) {
		return false
	}
	// Read again under the claim: a sync that ended between the first read
	// and the claim has done this one's work.
	if !s.due() {
		s.ReleaseSync()
		return false
	}
	return true
}

// ReleaseSync gives back a claim ClaimSync made.
func (s *Syncer) ReleaseSync() {
	claim.Release(filepath.Join(s.Dir, claimFile))
}

// due reports whether the background sync is due: it never ran, the CLI's
// version or the API changed since it did, or the last try is an hour old.
// A try that failed is made again after an hour too.
func (s *Syncer) due() bool {
	now := s.Now()
	host := s.host()
	if host == "" {
		return false // no API to read the page from
	}
	st := s.readStamp()
	if st.Version != s.Version || st.APIHost != host {
		return true
	}
	wait := syncInterval
	if !st.Synced.Equal(st.Tried) {
		wait = retryInterval
	}
	// A last try in the future means the clock went back.
	return !now.Before(st.Tried.Add(wait)) || st.Tried.After(now)
}

// host is APIHost as the stamp records it: without a user part, a query
// or a fragment, so nothing secret is kept. "" when it is not an address.
func (s *Syncer) host() string {
	u, err := url.Parse(s.APIHost)
	if err != nil || u.Host == "" {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return strings.TrimRight(u.String(), "/")
}

// Sync is the background sync, run by whoever claimed it (ClaimSync), and
// it gives the claim back. It reads the page and the files beside it, and
// writes them as the skill of every agent whose config folder exists (see
// install): the page wrapped by Document, each file as it is. A text that
// is not plain text is written nowhere, and neither is the rest. A failed
// sync is tried again in an hour.
func (s *Syncer) Sync(ctx context.Context) error {
	defer s.ReleaseSync()
	return s.sync(ctx)
}

// Ensure makes sure agent a has the skill now, before a run starts it: the
// background sync comes after a command, and a run's command is the agent.
// It returns the skill file's path, or "" when there is none to read, and
// the error of a sync that failed. A path with an error is the skill an
// earlier sync left: still a skill, though not brought up to date.
//
// With the file there and no sync due it reads nothing from the network.
// It still looks whose file that is, and so it does after a sync that
// failed, which may not have got to the files: one changed since the last
// sync is someone else's from then on, and the agent is about to start on
// it (see noteLeft). Otherwise it syncs in this run, for every agent found
// and for a, whose config folder it makes: a person is starting that
// agent, so it is here, though it may never have run. It takes no claim
// and gives none back: a background sync at the same moment waits for it,
// or it for that one, to write the files (see sync).
func (s *Syncer) Ensure(ctx context.Context, a Agent) (string, error) {
	path := Path(s.Home, a.Dir)
	if _, err := os.Stat(path); err == nil && !s.due() {
		s.noteLeft(ctx, a)
		return path, nil
	}
	if err := os.MkdirAll(filepath.Join(s.Home, a.Dir), 0o750); err != nil {
		return "", err
	}
	one := *s
	one.Agents = s.with(a)
	err := one.sync(ctx)
	if _, statErr := os.Stat(path); statErr != nil {
		if err == nil {
			err = statErr
		}
		return "", err
	}
	if err != nil {
		s.noteLeft(ctx, a)
	}
	return path, err
}

// with returns the agents a run that starts a syncs for: Agents, and a
// too when none of them keeps its skills in a's folder.
func (s *Syncer) with(a Agent) []Agent {
	if slices.ContainsFunc(s.Agents, func(known Agent) bool { return known.Dir == a.Dir }) {
		return s.Agents
	}
	return append(slices.Clone(s.Agents), a)
}

// noteLeft records that the skill file of agent a is someone else's (see
// install) when the last sync did not find it so: it was changed, or put
// there, since. A run that starts a and syncs nothing, because no sync is
// due or the one it tried failed (see Ensure), would start the agent on
// that file, and a person be told only after the next sync.
//
// It reads files alone, never the network, and waits for the lock no
// longer than a sync's file work takes. What it cannot do it leaves to the
// next sync, which finds the same file.
func (s *Syncer) noteLeft(ctx context.Context, a Agent) {
	agents := s.with(a)
	if i := slices.IndexFunc(agents, func(known Agent) bool { return known.Dir == a.Dir }); i >= 0 {
		a = agents[i] // by the name a sync records it under
	}
	page := filepath.Base(skillFile)
	// news reports whether st has yet to hold that a's file is left. A
	// stamp with no page is of no sync that looked at the files: the
	// first one that does records them all.
	news := func(st stamp) bool {
		if st.Page == "" || slices.Contains(st.Skipped, a.Name) {
			return false
		}
		ours, err := mine(filepath.Dir(Path(s.Home, a.Dir)), page, ownKey(a, page), st.Files)
		return err == nil && !ours
	}
	if !news(s.readStamp()) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, fileWorkTime)
	defer cancel()
	release, err := filelock.AcquireContext(ctx, filepath.Join(s.Dir, filesLock))
	if err != nil {
		return
	}
	defer release()
	// Read again under the lock: a sync writes a file before the stamp
	// that makes the file its own.
	st := s.readStamp()
	if !news(st) {
		return
	}
	// In the order of Agents, as a sync records them: the next sync finds
	// the same agents, and so nothing new to tell.
	var skipped []string
	for _, known := range agents {
		if known.Name == a.Name || slices.Contains(st.Skipped, known.Name) {
			skipped = append(skipped, known.Name)
		}
	}
	st.skip(skipped, st.Page, s.Now())
	_ = s.writeStamp(st)
}

// sync is Sync, without the claim. It reads from the network first, then
// writes while it holds the lock on the skill files: the stamp is read,
// the files written and the stamp written again in one step, so of two
// syncs at once (a run's and the background one) neither loses what the
// other wrote, or takes a file the other wrote for someone else's.
//
// It ends within ctx's time. The reads stop fileWorkTime before that time
// is up, so a sync whose reads ran out of time still keeps the try (a run
// on an API that does not answer then waits for it once an hour, not on
// every start); the wait for the lock ends with the time itself.
func (s *Syncer) sync(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	reads, stopReads := context.WithDeadline(ctx, deadline.Add(-fileWorkTime))
	page, files, fetchErr := s.fetch(reads)
	stopReads()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return errors.Join(fetchErr, err)
	}
	release, err := filelock.AcquireContext(ctx, filepath.Join(s.Dir, filesLock))
	if err != nil {
		return errors.Join(fetchErr, err)
	}
	defer release()
	now := s.Now()
	st := s.readStamp()
	st.Version, st.APIHost, st.Tried = s.Version, s.host(), now
	if fetchErr != nil {
		return errors.Join(fetchErr, s.writeStamp(st))
	}
	if st.Files == nil {
		st.Files = map[string]string{}
	}
	doc := []byte(Document(page))
	wrote, skipped, err := s.install(doc, files, st.Files)
	for _, name := range wrote {
		if st.Written == nil {
			st.Written = map[string]time.Time{}
		}
		st.Written[name] = now
	}
	if err == nil {
		st.Synced = now
	}
	st.skip(skipped, pageHash(doc, files), now)
	return errors.Join(err, s.writeStamp(st))
}

// skip records the agents whose skill file a sync left as it is, and the
// page that sync read. SkippedAt moves only when there is something new to
// tell a person: other agents than the last sync left, or the same ones
// and another page, which their files lack too.
func (st *stamp) skip(agents []string, page string, now time.Time) {
	if !slices.Equal(st.Skipped, agents) || (len(agents) > 0 && st.Page != page) {
		st.SkippedAt = now
	}
	st.Skipped, st.Page = agents, page
}

// pageHash is the SHA-256 of the skill as a sync read it: the page as it
// is written, and the files beside it under their names. A text holds no
// NUL (see checkText), so one keeps the parts apart.
func pageHash(doc []byte, files []file) string {
	all := slices.Clone(doc)
	for _, f := range files {
		all = append(all, 0)
		all = append(all, f.name...)
		all = append(all, 0)
		all = append(all, f.text...)
	}
	return hashOf(all)
}

// file is one of Files as the API serves it.
type file struct {
	name string
	text []byte
}

// fetch reads the page and the files beside it, all at once, and returns
// the files in the order of Files. A file the API does not have is left
// out. Any other failure, or a text that is not plain text, fails them all
// and stops the reads still going: a skill is never half new.
func (s *Syncer) fetch(ctx context.Context) (string, []file, error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var names []string
	if s.FetchFile != nil {
		names = Files
	}
	var page *string
	texts := make([]*string, len(names))
	var wg sync.WaitGroup
	// read runs get and keeps its text in *into. name is the file's, "" for
	// the page, which every API has. The first read that fails is the error
	// of them all: the context's cause.
	read := func(name string, into **string, get func(context.Context) (string, error)) {
		wg.Go(func() {
			text, err := get(ctx)
			if name != "" && errors.Is(err, ErrNoFile) {
				return
			}
			if name == "" {
				name = "the skill page"
			}
			if err != nil {
				err = fmt.Errorf("%s: %w", name, err)
			} else {
				err = checkText(name, text)
			}
			if err != nil {
				stop(err)
				return
			}
			*into = &text
		})
	}
	read("", &page, s.Fetch)
	for i, name := range names {
		read(name, &texts[i], func(ctx context.Context) (string, error) { return s.FetchFile(ctx, name) })
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return "", nil, err
	}
	var files []file
	for i, text := range texts {
		if text != nil {
			files = append(files, file{name: names[i], text: []byte(*text)})
		}
	}
	return *page, files, nil
}

// checkText refuses a text that must not become a skill file: the page or
// a file beside it. An agent follows what the file says, so the text is
// untrusted input: it must be text, of a size a skill has, with nothing
// hidden in it. Hidden is a control character, and a format character
// (Unicode Cf): one that shows as nothing, such as a zero-width space, a
// direction override or a tag character, which a model reads and a person
// reviewing the file does not see. name is how the text is named in the
// error.
func checkText(name, text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return fmt.Errorf("%s is empty", name)
	case len(text) > maxPageBytes:
		return fmt.Errorf("%s is larger than %d KB", name, maxPageBytes>>10)
	case !utf8.ValidString(text):
		return fmt.Errorf("%s is not UTF-8 text", name)
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return fmt.Errorf("%s holds a control character (U+%04X)", name, r)
		}
		if unicode.Is(unicode.Cf, r) {
			return fmt.Errorf("%s holds an invisible character (U+%04X)", name, r)
		}
	}
	return nil
}

// install writes doc as the skill of every agent found here (see here),
// with files beside it, and returns the names of the agents it wrote for,
// then of the agents whose skill file it left because it is someone
// else's. It never makes a folder for an agent that is not here.
//
// One rule holds for the skill file and for each file beside it (see
// put): it is written when it is missing, or when it is this CLI's own
// (own holds the hash of its bytes) and differs. Any other file stays as
// it is: one someone put there, also a OneCLI skill installed by hand, and
// one changed since this CLI wrote it. own is updated with what is
// written.
//
// The files beside the page go only beside a skill file that is this
// CLI's own: a skill someone else keeps is theirs, folder and all. One of
// Files the API no longer has is removed when it is this CLI's own, since
// no page names it.
//
// A file written whose hash is then not kept (the stamp could not be
// written) reads as someone else's from then on. That errs on the side of
// never overwriting.
//
// A file left is never brought up to date, and nothing in it says so: the
// agents left are kept for a person to be told (see SkippedNotice).
func (s *Syncer) install(doc []byte, files []file, own map[string]string) ([]string, []string, error) {
	var wrote, skipped []string
	var errs []error
	for _, a := range s.Agents {
		if !s.here(a) {
			continue
		}
		changed, left, err := s.installFor(a, doc, files, own)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name, err))
		}
		if changed {
			wrote = append(wrote, a.Name)
		}
		if left {
			skipped = append(skipped, a.Name)
		}
	}
	return wrote, skipped, errors.Join(errs...)
}

// installFor writes the skill of agent a by the rule of install. It
// reports whether it wrote anything, and whether it left a skill file that
// is someone else's. The files beside the page come first and the page
// last: a page is never there before the files it names, so a sync stopped
// half way leaves the old page with new files, never a new page that names
// a file not yet written.
func (s *Syncer) installFor(a Agent, doc []byte, files []file, own map[string]string) (changed, left bool, err error) {
	dir := filepath.Dir(Path(s.Home, a.Dir))
	page := filepath.Base(skillFile)
	ours, err := mine(dir, page, ownKey(a, page), own)
	if err != nil {
		return false, false, err
	}
	if !ours {
		return false, true, nil
	}
	for _, name := range Files {
		var did bool
		if i := slices.IndexFunc(files, func(f file) bool { return f.name == name }); i >= 0 {
			did, err = put(dir, name, ownKey(a, name), files[i].text, own)
		} else {
			err = drop(dir, name, ownKey(a, name), own)
		}
		if err != nil {
			return changed, false, err
		}
		changed = changed || did
	}
	did, err := put(dir, page, ownKey(a, page), doc, own)
	return changed || did, false, err
}

// ownKey is how the stamp names the file called name in the skill folder
// of agent a: its path under the home folder, with forward slashes.
func ownKey(a Agent, name string) string {
	return filepath.ToSlash(filepath.Join(a.Dir, filepath.Dir(skillFile), name))
}

// mine reports whether the file called name in dir is this CLI's to write
// by the rule of install: it is missing, or own holds the hash of its
// bytes under key.
func mine(dir, name, key string, own map[string]string) (bool, error) {
	old, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a fixed name in a fixed folder under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return err == nil && own[key] == hashOf(old), err
}

// put makes the file called name in dir hold text, when it is this CLI's
// to write (see mine), records its hash in own under key, and reports
// whether it wrote.
func put(dir, name, key string, text []byte, own map[string]string) (bool, error) {
	old, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a fixed name in a fixed folder under the home folder
	switch {
	case err == nil && (own[key] != hashOf(old) || bytes.Equal(old, text)):
		return false, nil // someone else's, or already the text
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return false, err
	}
	if err := filelock.WriteFile(dir, name, text); err != nil {
		return false, err
	}
	own[key] = hashOf(text)
	return true, nil
}

// drop removes the file called name in dir when it is this CLI's own, and
// forgets it. A file that is someone else's stays.
func drop(dir, name, key string, own map[string]string) error {
	path := filepath.Join(dir, name)
	old, err := os.ReadFile(path) //nolint:gosec // a fixed name in a fixed folder under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		delete(own, key)
		return nil
	}
	if err != nil {
		return err
	}
	if own[key] != hashOf(old) {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(own, key)
	return nil
}

// hashOf is the SHA-256 of data, in hex.
func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// here reports whether the agent is on this computer: the folder its
// skills are in exists, or its own config folder does.
func (s *Syncer) here(a Agent) bool {
	for _, dir := range []string{a.Dir, a.Found} {
		if dir == "" {
			continue
		}
		if fi, err := os.Stat(filepath.Join(s.Home, dir)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// Notice returns the agents whose skill file was written since a person
// was last told, in the order of Agents. Noticed records that it was
// shown.
func (s *Syncer) Notice() []string {
	written := s.readStamp().Written
	if len(written) == 0 {
		return nil
	}
	// Unreadable reads as never told.
	var told time.Time
	if data, err := os.ReadFile(filepath.Join(s.Dir, noticeFile)); err == nil {
		told, _ = time.Parse(time.RFC3339Nano, string(data))
	}
	var names []string
	for _, a := range s.Agents {
		if at, ok := written[a.Name]; ok && at.After(told) {
			names = append(names, a.Name)
		}
	}
	return names
}

// Noticed records that a person was told which agents got the skill, now.
// The time is kept in the file, not as the file's own: a file's time is
// too coarse on some systems to tell a notice from the sync before it.
func (s *Syncer) Noticed() {
	_ = filelock.WriteFile(s.Dir, noticeFile, []byte(s.Now().Format(time.RFC3339Nano)))
}

// SkippedNotice returns the agents whose skill file the sync leaves as it
// is because it is someone else's (see install), in the order of Agents,
// when a person is to be told: once, and again each time the page changed
// and those files lack that too, but never twice in
// skippedNoticeInterval. SkippedNoticed records that it was shown.
//
// The file is looked at again here, so a person who deleted it since the
// last sync, which is how they hand it back, is not told of it. Neither
// are they of a file that cannot be read now: the next sync says why.
func (s *Syncer) SkippedNotice() []Agent {
	st := s.readStamp()
	if len(st.Skipped) == 0 {
		return nil
	}
	now := s.Now()
	// Unreadable reads as never told, and so does a time yet to come: the
	// clock went back.
	var told time.Time
	if data, err := os.ReadFile(filepath.Join(s.Dir, skippedNoticeFile)); err == nil {
		if at, err := time.Parse(time.RFC3339Nano, string(data)); err == nil && !at.After(now) {
			told = at
		}
	}
	if !st.SkippedAt.After(told) || now.Before(told.Add(skippedNoticeInterval)) {
		return nil
	}
	page := filepath.Base(skillFile)
	var agents []Agent
	for _, a := range s.Agents {
		if !slices.Contains(st.Skipped, a.Name) {
			continue
		}
		ours, err := mine(filepath.Dir(Path(s.Home, a.Dir)), page, ownKey(a, page), st.Files)
		if err == nil && !ours {
			agents = append(agents, a)
		}
	}
	return agents
}

// SkippedNoticed records that a person was told of the skill files the
// sync leaves as they are, now.
func (s *Syncer) SkippedNoticed() {
	_ = filelock.WriteFile(s.Dir, skippedNoticeFile, []byte(s.Now().Format(time.RFC3339Nano)))
}

// readStamp reads what the last sync kept. A missing or unreadable file
// reads as no stamp: a sync is due.
func (s *Syncer) readStamp() stamp {
	data, err := os.ReadFile(filepath.Join(s.Dir, stampFile))
	if err != nil {
		return stamp{}
	}
	var st stamp
	if json.Unmarshal(data, &st) != nil {
		return stamp{}
	}
	return st
}

// writeStamp replaces the stamp file in one rename, so a run reading it
// never sees half of it.
func (s *Syncer) writeStamp(st stamp) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	return filelock.WriteFile(s.Dir, stampFile, data)
}
