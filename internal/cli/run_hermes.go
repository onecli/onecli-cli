package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// hermesProviderKeys maps a model provider's host to the variables Hermes
// reads its key from (the first is the one a placeholder goes in). Hermes
// refuses to start a turn with no provider key ("not connected to any AI
// provider"), so a placeholder is set for each provider the agent session
// has a service for; the gateway puts the real key on the call. Only the
// session's providers get one: with a placeholder for a provider the
// session has no service for, Hermes may pick that provider and the
// gateway would refuse every model call.
var hermesProviderKeys = []struct {
	host        string
	envs        []string
	placeholder string
}{
	{"api.anthropic.com", []string{"ANTHROPIC_API_KEY", "ANTHROPIC_TOKEN"}, anthropicKeyPlaceholder},
	{"api.openai.com", []string{"OPENAI_API_KEY"}, "sk-onecli-gateway-placeholder"},
	{"openrouter.ai", []string{"OPENROUTER_API_KEY"}, "sk-or-v1-onecli-gateway-placeholder"},
	{"generativelanguage.googleapis.com", []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}, "onecli-gateway-placeholder"},
	{"api.x.ai", []string{"XAI_API_KEY"}, "xai-onecli-gateway-placeholder"},
	{"api.deepseek.com", []string{"DEEPSEEK_API_KEY"}, "sk-onecli-gateway-placeholder"},
}

// hermesServicesTimeout bounds the one call that lists the session's
// services, so a slow API never holds Hermes back for long.
const hermesServicesTimeout = 4 * time.Second

// hermesPlaceholderEnv adds a placeholder key to env for every model
// provider one of the session's services serves. A key already in env for
// such a provider is left as it is.
//
// When the session has at least one provider, keys in env for the providers
// it does not have are taken out and their names returned. Hermes picks its
// provider from whichever key it finds first, so a key left over in the
// user's shell would send the model calls to a provider the session has no
// service for, and the first message would fail.
func hermesPlaceholderEnv(env []string, services []sessionapi.Service) (out []string, dropped []string) {
	held := make([]bool, len(hermesProviderKeys))
	any := false
	for i, p := range hermesProviderKeys {
		for _, it := range services {
			if slices.Contains(it.Hosts, p.host) {
				held[i], any = true, true
				break
			}
		}
	}
	if !any {
		return env, nil
	}
	for i, p := range hermesProviderKeys {
		if held[i] {
			hasKey := false
			for _, name := range p.envs {
				if v, ok := lookupEnv(env, name); ok && v != "" {
					hasKey = true
				}
			}
			if !hasKey {
				env = append(env, p.envs[0]+"="+p.placeholder)
			}
			continue
		}
		for _, name := range p.envs {
			if v, ok := lookupEnv(env, name); ok && v != "" {
				env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
				dropped = append(dropped, name)
			}
		}
	}
	return env, dropped
}

// hermesHasProviderKey reports whether env holds a key, real or placeholder,
// for any model provider in hermesProviderKeys.
func hermesHasProviderKey(env []string) bool {
	for _, p := range hermesProviderKeys {
		for _, name := range p.envs {
			if v, ok := lookupEnv(env, name); ok && v != "" {
				return true
			}
		}
	}
	return false
}

// hermesProviderPlaceholders lists the session's services and sets the
// placeholders. Any failure leaves env as it is: Hermes then says what it
// is missing in its own words.
func hermesProviderPlaceholders(ctx context.Context, out *output.Printer, client *sessionapi.Client, token string, env []string) []string {
	ctx, cancel := context.WithTimeout(ctx, hermesServicesTimeout)
	defer cancel()
	services, err := client.Services(ctx, token)
	if err != nil {
		return env
	}
	env, dropped := hermesPlaceholderEnv(env, services)
	if !hermesHasProviderKey(env) {
		out.Stderr("onecli: this agent session has no model provider service. If Hermes says it has no AI provider, " +
			"ask for one with 'onecli request <service>': do not add a key to Hermes.")
	}
	if len(dropped) > 0 {
		out.Stderr("onecli: not passing " + strings.Join(dropped, ", ") +
			" to Hermes: this agent session has no service for that provider, and Hermes would pick it over the session's.")
	}
	return env
}

// hermesLacksManagedLayer reports whether the Hermes installed under dir is
// too old to read a managed config. Such a version overwrites the Docker
// settings OneCLI passes by env and has no other place to take them from.
// An install whose source is not under dir is not judged.
func hermesLacksManagedLayer(dir string) bool {
	src := filepath.Join(dir, "hermes-agent", "hermes_cli")
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return false
	}
	_, err := os.Stat(filepath.Join(src, "managed_scope.py"))
	return os.IsNotExist(err)
}

// hermesOwnCommands are the Hermes subcommands that manage Hermes itself
// and send no model or tool call through its background process. They must
// keep working while that process runs, 'hermes gateway stop' most of all.
var hermesOwnCommands = []string{
	"gateway", "setup", "model", "auth", "logout", "config", "status",
	"doctor", "update", "version", "--version", "-V", "-h", "--help",
}

// hermesUsesBackground reports whether this Hermes command line has its
// calls made by Hermes' background process.
func hermesUsesBackground(args []string) bool {
	return len(args) == 0 || !slices.Contains(hermesOwnCommands, args[0])
}

// hermesHome is the folder Hermes keeps its state in: HERMES_HOME, else
// ~/.hermes.
func hermesHome(getenv func(string) string, home string) string {
	if h := strings.TrimSpace(getenv("HERMES_HOME")); h != "" {
		return h
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".hermes")
}

// hermesBackgroundPID reads the process id Hermes records in gateway.pid,
// or 0 when there is none to read.
func hermesBackgroundPID(dir string) int {
	if dir == "" {
		return 0
	}
	data, err := os.ReadFile(filepath.Join(dir, "gateway.pid")) //nolint:gosec // Hermes' own state file
	if err != nil {
		return 0
	}
	var rec struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &rec) != nil || rec.PID <= 0 {
		return 0
	}
	return rec.PID
}

// processAlive reports whether pid is a running process of this user.
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// processEnvValue returns the value of key in the environment a running
// process was started with. known is false when this system does not let
// the environment be read.
func processEnvValue(pid int, key string) (value string, known bool) {
	prefix := key + "="
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
		if err != nil {
			return "", false
		}
		for _, kv := range strings.Split(string(data), "\x00") {
			if strings.HasPrefix(kv, prefix) {
				return kv[len(prefix):], true
			}
		}
		return "", true
	}
	// macOS and the BSDs: ps prints the environment after the command line.
	// For some processes it prints none, so the environment only counts as
	// read when a variable every process has is in it.
	out, err := exec.Command("ps", "eww", "-o", "command=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // pid is a number
	if err != nil || len(out) == 0 {
		return "", false
	}
	return psEnvValue(string(out), key)
}

// psEnvValue finds key in the output of 'ps eww'.
func psEnvValue(out, key string) (value string, known bool) {
	prefix := key + "="
	for _, field := range strings.Fields(out) {
		switch {
		case strings.HasPrefix(field, prefix):
			return field[len(prefix):], true
		case strings.HasPrefix(field, "PATH="), strings.HasPrefix(field, "HOME="):
			known = true
		}
	}
	return "", known
}

// envLookup returns the value of key in a KEY=VALUE list.
func envLookup(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

// hermesBackgroundState is what a running Hermes background process means
// for a start through the gateway.
type hermesBackgroundState int

const (
	hermesBackgroundNone    hermesBackgroundState = iota // none runs, or it already uses this gateway
	hermesBackgroundSkips                                // it runs with another proxy, or with none
	hermesBackgroundUnknown                              // it runs, and its environment cannot be read
)

// hermesBackgroundCheck is the decision, apart from the system calls: Hermes
// keeps one background process that makes the model and tool calls of every
// chat, with the environment it was first started with. One started outside
// 'onecli run', or with an older agent credential, keeps skipping the
// gateway however this start is set up.
func hermesBackgroundCheck(pid int, alive func(int) bool, envOf func(int, string) (string, bool), wantProxy string) hermesBackgroundState {
	if pid == 0 || !alive(pid) {
		return hermesBackgroundNone
	}
	got, known := envOf(pid, "HTTPS_PROXY")
	if !known {
		return hermesBackgroundUnknown
	}
	if wantProxy != "" && got == wantProxy {
		return hermesBackgroundNone
	}
	return hermesBackgroundSkips
}

// checkHermesBackground stops the start when Hermes' background process
// would send this session's calls around the gateway. It never stops that
// process itself: it may be serving other chats or a messaging platform.
func checkHermesBackground(warn func(string), args []string, getenv func(string) string, home string, env []string) error {
	if !hermesUsesBackground(args) {
		return nil
	}
	pid := hermesBackgroundPID(hermesHome(getenv, home))
	switch hermesBackgroundCheck(pid, processAlive, processEnvValue, envLookup(env, "HTTPS_PROXY")) {
	case hermesBackgroundSkips:
		// A background process left by an earlier 'onecli run' that started
		// its own session: that run is over, its local proxy is gone, and so
		// nothing the process sends can arrive. It serves nobody, so it is
		// stopped here. Any other background process is left to its person.
		if got, _ := processEnvValue(pid, "HTTPS_PROXY"); endedRunProxy(got, proxyListening) {
			if stopHermesBackground() == nil && !processAlive(pid) {
				warn(fmt.Sprintf("onecli: stopped Hermes' background process (process %d): an earlier 'onecli run' started it, and that run's gateway connection has ended.", pid))
				return nil
			}
			return &cliError{
				code: exitcode.CodeConflict, exit: exitcode.Error,
				msg:    fmt.Sprintf("Hermes is still running in the background (process %d) from an earlier 'onecli run' whose gateway connection has ended, so its calls cannot arrive", pid),
				action: "stop it with 'hermes gateway stop', then run this again",
			}
		}
		return &cliError{
			code: exitcode.CodeConflict, exit: exitcode.Error,
			msg:    fmt.Sprintf("Hermes is already running in the background (process %d) and was not started through this gateway, so its calls would skip OneCLI", pid),
			action: "stop it with 'hermes gateway stop', then run this again",
		}
	case hermesBackgroundUnknown:
		warn(fmt.Sprintf("onecli: warning: Hermes is already running in the background (process %d). If it was not started with 'onecli run', its calls skip the gateway: stop it with 'hermes gateway stop', then run this again.", pid))
	}
	return nil
}

// endedRunProxy reports whether raw is the local proxy of an 'onecli run'
// that started its own session (http://onecli:<password>@127.0.0.1:<port>)
// and nothing listens there any more: the run it belonged to is over.
func endedRunProxy(raw string, listening func(hostport string) bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || u.User.Username() != localproxy.Username || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return false
	}
	return !listening(u.Host)
}

// proxyListening reports whether something accepts connections at hostport.
func proxyListening(hostport string) bool {
	conn, err := net.DialTimeout("tcp", hostport, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// stopHermesBackground asks Hermes to stop its background process. A
// variable so a test can stand in for the command.
var stopHermesBackground = func() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "hermes", "gateway", "stop").Run() //nolint:gosec // fixed arguments
}
