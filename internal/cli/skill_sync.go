package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/skill"
	"github.com/spf13/cobra"
)

// skillSyncArg runs this binary as the background skill sync. Main handles
// it before the command tree, so it never shows in help. The API to read
// the page from follows it (see syncSkill).
const skillSyncArg = "__skill-sync"

// errPlainHTTPSkill refuses the skill sync for an API reached over plain
// http on another host. The page becomes what every agent here follows,
// kept until the next sync, so one swapped on the way would be too.
var errPlainHTTPSkill = errors.New("the skill is read only over https, or http to this computer")

// newSkillSyncer is what keeps the OneCLI skill in the skills folder of
// each agent of supportedAgents found in the home folder, and of other
// agents when a run put it there for one (see otherAgents). The skill is
// the page the API at apiHost serves, read with no credential the way a
// person's API calls go (api.Transport), never through an agent's gateway,
// and never over plain http to another host (errPlainHTTPSkill).
func newSkillSyncer(version, apiHost string) (*skill.Syncer, error) {
	// Environment values can bypass config set. In particular a user part
	// in the URL would make net/http send Basic auth, but this fetch must
	// carry no credential at all. Use the config setting's own check.
	if err := config.ValidateAPIHost(apiHost); err != nil {
		return nil, err
	}
	if sessionapi.PlainRemoteHTTP(apiHost) {
		return nil, errPlainHTTPSkill
	}
	dir, err := config.UpdateDir()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	agents := make([]skill.Agent, 0, len(supportedAgents)+1)
	for _, a := range supportedAgents {
		agents = append(agents, skill.Agent{Name: a.spec.agentName, Dir: a.spec.syncedSkillsDir(), Found: a.spec.ownDir})
	}
	// ~/.onecli is there for every person who runs onecli, so the skill of
	// other agents is kept only once a run made its folder. The folder
	// decides, not the skill file: a person who deletes the file to hand it
	// back (see noticeSkippedSkill) gets it again, as for any agent.
	if _, err := os.Stat(filepath.Dir(skill.Path(home, otherAgents.Dir))); err == nil {
		agents = append(agents, otherAgents)
	}
	api := sessionapi.New(apiHost)
	return &skill.Syncer{
		Version: version, APIHost: apiHost, Dir: dir, Home: home, Agents: agents,
		Fetch: api.Skill, Now: time.Now,
		FetchFile: func(ctx context.Context, name string) (string, error) {
			text, err := api.SkillFile(ctx, name)
			if errors.Is(err, sessionapi.ErrNoSkillFile) {
				return "", skill.ErrNoFile
			}
			return text, err
		},
	}, nil
}

// syncedSkillsDir is the folder, relative to the home folder, the skill
// sync writes this agent's skill under.
func (a agentSpec) syncedSkillsDir() string {
	if a.skillsDir != "" {
		return a.skillsDir
	}
	return a.baseDir
}

// syncSkill runs after every command, whatever its answer. It starts the
// background skill sync when one is due, as a detached `onecli
// __skill-sync`, so no command waits on the network. After a command that
// succeeded (tell), it first tells a person what the last sync wrote.
//
// It comes after the command, not before as the update check does, so the
// command's own changes count: 'onecli config set skill off' writes
// nothing more, and a sign-in at another API gets that API's page. A run,
// which becomes the agent and so has no after, syncs in its own process
// before that (see ensureSkill).
//
// The page is the one of the API whose sessions the agents here use (see
// sessionAPIHost): the API a session this place holds was started at, else
// the person's. A run reads the same one, so the two never take turns
// writing two deployments' pages. The sync is told that API: it cannot
// work it out again, since a key in this command's environment makes the
// stored sign-in, and the API it was made at, not count here, and that key
// is not in the environment the sync starts with (config.TakeKeysFromEnv).
func (f *Factory) syncSkill(cmd *cobra.Command, tell bool) {
	if config.SkillMode() == skill.Off || f.Getenv("CI") != "" || cmd == nil || completes(cmd) {
		return
	}
	s, err := f.Skills(f.SessionAPI().BaseURL())
	if err != nil {
		return
	}
	if tell {
		f.noticeSkill(cmd.Context(), s)
	}
	if s.ClaimSync() && f.StartDetached(skillSyncArg, s.APIHost) != nil {
		s.ReleaseSync()
	}
}

// noticeSkill tells a person at the terminal, after a command's answer,
// which agents the background sync wrote the skill for, once (see
// skill.Syncer.Notice), and which it left with a skill of their own (see
// noticeSkippedSkill).
func (f *Factory) noticeSkill(ctx context.Context, s *skill.Syncer) {
	if !f.personWatches() {
		return
	}
	if agents := s.Notice(); len(agents) > 0 {
		f.Printer().Warn("onecli wrote its skill for " + strings.Join(agents, ", ") +
			", so the agent knows how to use onecli: to stop that, run 'onecli config set skill off'")
		s.Noticed()
	}
	noticeSkippedSkill(ctx, f.Printer(), s)
}

// noticeSkippedSkill tells a person, who the caller knows is watching,
// which agents have a OneCLI skill the sync leaves as it is, and how to
// hand it back (see skill.Syncer.SkippedNotice). Such a file is never
// brought up to date, and nothing in it says so: an agent follows it as
// it stands, however old.
func noticeSkippedSkill(ctx context.Context, out *output.Printer, s *skill.Syncer) {
	agents := s.SkippedNotice(ctx)
	if len(agents) == 0 {
		return
	}
	names, paths := make([]string, len(agents)), make([]string, len(agents))
	for i, a := range agents {
		names[i], paths[i] = a.Name, skill.Path(s.Home, a.Dir)
	}
	out.Warn("onecli does not update the OneCLI skill of " + strings.Join(names, ", ") +
		": onecli did not write what is there now, so an agent may follow an old skill. Delete it, and onecli writes the current one within the hour: " +
		strings.Join(paths, ", "))
	s.SkippedNoticed(agents)
}

// runSkillSync is the background sync this binary runs as
// `onecli __skill-sync <api>`, started by syncSkill. apiHost is the API
// of the command that started it. It prints nothing: what it wrote is
// kept for the notice of a later run.
func runSkillSync(version, apiHost string) {
	s, err := newSkillSyncer(version, apiHost)
	if err != nil {
		return
	}
	if config.SkillMode() == skill.Off || os.Getenv("CI") != "" {
		s.ReleaseSync()
		return
	}
	_ = s.Sync(context.Background())
}
