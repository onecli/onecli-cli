package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// hermesProviderKeys maps a model provider's host to the variable Hermes
// reads its key from. Hermes refuses to start a turn with no provider key
// ("not connected to any AI provider"), so a placeholder is set for each
// provider the vault holds a key for; the gateway puts the real key on the
// call. Only the vault's providers get one: with a placeholder for a
// provider the vault has no key for, Hermes may pick that provider and the
// gateway would refuse every model call.
var hermesProviderKeys = []struct {
	host, env, placeholder string
}{
	{"api.anthropic.com", "ANTHROPIC_API_KEY", anthropicKeyPlaceholder},
	{"api.openai.com", "OPENAI_API_KEY", "sk-onecli-gateway-placeholder"},
	{"openrouter.ai", "OPENROUTER_API_KEY", "sk-or-v1-onecli-gateway-placeholder"},
}

// hermesItemsTimeout bounds the one call that lists the vault's items, so a
// slow API never holds Hermes back for long.
const hermesItemsTimeout = 4 * time.Second

// hermesPlaceholderEnv adds a placeholder key to env for every model
// provider one of items serves. A key already in env is left as it is.
func hermesPlaceholderEnv(env []string, items []agentapi.Item) []string {
	for _, p := range hermesProviderKeys {
		for _, it := range items {
			if slices.Contains(it.Hosts, p.host) {
				env = ensureEnv(env, p.env, p.placeholder)
				break
			}
		}
	}
	return env
}

// hermesProviderPlaceholders lists the agent's items and sets the
// placeholders. Any failure leaves env as it is: Hermes then says what it
// is missing in its own words.
func hermesProviderPlaceholders(ctx context.Context, client *agentapi.Client, credential string, env []string) []string {
	ctx, cancel := context.WithTimeout(ctx, hermesItemsTimeout)
	defer cancel()
	items, err := client.Items(ctx, credential)
	if err != nil {
		return env
	}
	return hermesPlaceholderEnv(env, items)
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
