package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/onecli/onecli-cli/v3/internal/skill"
	"github.com/onecli/onecli-cli/v3/internal/update"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

const (
	envVar = "ONECLI_ENV"
	// APIKeyVar holds a person's API key: it manages.
	APIKeyVar = "ONECLI_API_KEY"
	// AuthKeyVar holds a machine's auth key: it starts agent sessions.
	AuthKeyVar = "ONECLI_AUTH_KEY"
	apiHostVar = "ONECLI_API_HOST"
	// CredentialsDirVar names another folder for the sign-in: the device
	// key and what is kept with it. For an app that signs in as itself,
	// apart from the person's own sign-in on the same computer.
	CredentialsDirVar = "ONECLI_CREDENTIALS_DIR"

	envProduction = "production"
	envDev        = "dev"

	defaultAPIHost = "https://api.onecli.sh"

	credentialsDirProd = ".onecli/credentials"
	credentialsDirDev  = ".onecli/credentials-dev"

	configFileProd = ".onecli/config.json"
	configFileDev  = ".onecli/config-dev.json"

	updateDir = ".onecli/update"
)

// Env returns the current environment name: "production" or "dev".
// Reads from ONECLI_ENV. Unset or empty defaults to "production".
func Env() string {
	v := os.Getenv(envVar)
	if v == envDev {
		return envDev
	}
	return envProduction
}

// IsDev returns true when running in the dev environment.
func IsDev() bool {
	return Env() == envDev
}

// APIHost returns the base URL for the onecli API.
// Precedence: ONECLI_API_HOST env var > config file > default.
func APIHost() string {
	if v := os.Getenv(apiHostVar); v != "" {
		return v
	}
	cfg, err := readConfig()
	if err != nil {
		return defaultAPIHost
	}
	if v, ok := cfg["api-host"]; ok && v != "" {
		return v
	}
	return defaultAPIHost
}

// APIHostNamed reports whether an API is named for this CLI: in
// ONECLI_API_HOST or as api-host in the config file. With neither,
// APIHost answers the hosted default, which nobody chose.
func APIHostNamed() bool {
	if os.Getenv(apiHostVar) != "" {
		return true
	}
	cfg, err := readConfig()
	return err == nil && cfg["api-host"] != ""
}

// KeyVars are the variables that hold a key. No process onecli starts
// gets one: they leave this process's environment as it starts
// (TakeKeysFromEnv), so nothing it starts inherits them, and the command
// of `onecli run` and `onecli exec` gets WithoutKeys of what is left. A
// new kind of key is added here and nowhere else.
var KeyVars = [...]string{APIKeyVar, AuthKeyVar}

// taken are the keys this run was given in its environment, by variable,
// once they were moved out of it. lost says why the keys an earlier
// onecli handed over could not be read back, "" when they were.
var taken struct {
	sync.RWMutex
	keys map[string]string
	lost string
}

// TakeKeysFromEnv moves the keys of KeyVars out of this process's
// environment into its memory, with the ones handed over by an earlier
// onecli (see the hand-off at start). KeyFromEnv goes on answering with
// them. From here on a process started with this one's environment (a
// browser, a helper, an updated binary) inherits no key, whoever starts
// it and however.
//
// lost is why the handed keys could not be read back, nil when they were
// or when none were handed. The run then has no key at all (EnvKeysLost):
// the keys it was given are its whole sign-in, and a stored one never
// stands in for them.
func TakeKeysFromEnv(handed map[string]string, lost error) {
	taken.Lock()
	defer taken.Unlock()
	taken.keys, taken.lost = map[string]string{}, ""
	if lost != nil {
		taken.lost = lost.Error()
	}
	for _, name := range KeyVars {
		value := os.Getenv(name)
		if value == "" {
			value = handed[name]
		}
		if value != "" {
			taken.keys[name] = value
		}
		_ = os.Unsetenv(name)
	}
}

// KeyFromEnv is the key this run was given in the variable name, "" for
// none. A variable set since the keys were taken wins over what was
// taken.
func KeyFromEnv(name string) string {
	if value, set := os.LookupEnv(name); set {
		return value
	}
	taken.RLock()
	defer taken.RUnlock()
	return taken.keys[name]
}

// EnvKeysLost says why the keys this run was started with could not be
// taken over (see TakeKeysFromEnv), "" when they were or there were none.
func EnvKeysLost() string {
	taken.RLock()
	defer taken.RUnlock()
	return taken.lost
}

// WithoutKeys is environ for another process: without the variables of
// KeyVars, and without any other variable whose value holds a key, under
// whatever name it was exported. The keys looked for are the values of
// KeyVars in environ and held, the keys the run holds from anywhere else
// (a stored sign-in, a key taken out of the environment at start).
func WithoutKeys(environ []string, held ...string) []string {
	keys := slices.DeleteFunc(slices.Clone(held), func(k string) bool { return k == "" })
	isKeyVar := func(name string) bool {
		if runtime.GOOS == "windows" { // it does not tell upper case from lower case here
			name = strings.ToUpper(name)
		}
		return slices.Contains(KeyVars[:], name)
	}
	for _, kv := range environ {
		if name, value, _ := strings.Cut(kv, "="); isKeyVar(name) && value != "" {
			keys = append(keys, value)
		}
	}
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if isKeyVar(name) || slices.ContainsFunc(keys, func(k string) bool { return strings.Contains(value, k) }) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// APIKeyFromEnv returns the API key from the environment variable, if set.
func APIKeyFromEnv() string {
	return KeyFromEnv(APIKeyVar)
}

// AuthKeyFromEnv returns the auth key from the environment variable, if set.
func AuthKeyFromEnv() string {
	return KeyFromEnv(AuthKeyVar)
}

// DefaultVault is the vault 'onecli vaults use' saved in the config file,
// or "". ONECLI_VAULT and a project's .onecli.json come before it; the
// caller weighs those. The file is the person's: a sign-in kept apart
// from theirs (CredentialsDirNamed) has no default in it.
func DefaultVault() string {
	if CredentialsDirNamed() {
		return ""
	}
	cfg, err := readConfig()
	if err != nil {
		return ""
	}
	return cfg["vault"]
}

// UpdateMode is what the CLI does about newer releases on its own.
// Precedence: ONECLI_UPDATE env var > config file > auto. A value that is
// not a mode turns updates off: whoever set it meant to change them, and
// off is the choice that changes nothing on its own.
func UpdateMode() update.Mode {
	v := os.Getenv(update.ModeVar)
	if v == "" {
		if cfg, err := readConfig(); err == nil {
			v = cfg["update"]
		}
	}
	if v == "" {
		return update.Auto
	}
	m, err := update.ParseMode(v)
	if err != nil {
		return update.Off
	}
	return m
}

// SkillMode is what the CLI does about the OneCLI skill on its own.
// Precedence: ONECLI_SKILL env var > config file > auto. A value that is
// not a mode turns it off, as for UpdateMode.
func SkillMode() skill.Mode {
	v := os.Getenv(skill.ModeVar)
	if v == "" {
		if cfg, err := readConfig(); err == nil {
			v = cfg["skill"]
		}
	}
	if v == "" {
		return skill.Auto
	}
	m, err := skill.ParseMode(v)
	if err != nil {
		return skill.Off
	}
	return m
}

// BrowserMode is whether the CLI opens a page in the browser on its own.
type BrowserMode string

const (
	// BrowserAuto opens the page where a person answers a held call, when
	// a person can be at this computer.
	BrowserAuto BrowserMode = "auto"
	// BrowserOff opens nothing on its own. The link is still printed.
	BrowserOff BrowserMode = "off"
)

// BrowserVar is the environment variable that sets the browser mode, over
// the config file.
const BrowserVar = "ONECLI_BROWSER"

// errBadBrowserMode is a browser mode that is not auto or off.
var errBadBrowserMode = errors.New("must be auto or off")

// parseBrowserMode reads auto or off.
func parseBrowserMode(s string) (BrowserMode, error) {
	switch m := BrowserMode(s); m {
	case BrowserAuto, BrowserOff:
		return m, nil
	}
	return "", errBadBrowserMode
}

// Browser is what the CLI does about the browser on its own: today, the
// page `onecli exec` opens for a held call. A page a person asks for
// (onecli login, onecli connect) is not its to decide.
// Precedence: ONECLI_BROWSER env var > config file > auto. A value that is
// not a mode turns it off, as for UpdateMode.
func Browser() BrowserMode {
	v := os.Getenv(BrowserVar)
	if v == "" {
		if cfg, err := readConfig(); err == nil {
			v = cfg["browser"]
		}
	}
	if v == "" {
		return BrowserAuto
	}
	m, err := parseBrowserMode(v)
	if err != nil {
		return BrowserOff
	}
	return m
}

// UpdateDir returns the absolute path to the folder the update check, the
// skill sync, the refresh of the gateway's certificates and the notice of a
// held call keep their state in. One binary serves every ONECLI_ENV, so
// there is one folder.
func UpdateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	return filepath.Join(home, updateDir), nil
}

// ErrCredentialsDir is returned when no sign-in can be kept in what
// ONECLI_CREDENTIALS_DIR names.
var ErrCredentialsDir = errors.New(CredentialsDirVar + " names no folder that can be used")

// CredentialsDirNamed reports whether ONECLI_CREDENTIALS_DIR names the
// folder of this run's sign-in: an app's own, apart from the person's.
func CredentialsDirNamed() bool { return os.Getenv(CredentialsDirVar) != "" }

// CredentialsDir returns the absolute path to the credentials directory:
// the folder ONECLI_CREDENTIALS_DIR names, else the one in the home folder.
// Creates the directory if it doesn't exist. A named folder that cannot be
// used is an ErrCredentialsDir.
func CredentialsDir() (string, error) {
	dir, err := credentialsPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		if CredentialsDirNamed() {
			return "", fmt.Errorf("%w: %w", ErrCredentialsDir, err)
		}
		return "", fmt.Errorf("creating credentials directory: %w", err)
	}
	return dir, nil
}

// credentialsPath is the path of CredentialsDir. It makes nothing.
func credentialsPath() (string, error) {
	if CredentialsDirNamed() {
		named := os.Getenv(CredentialsDirVar)
		// A relative path would move the sign-in with the folder a command
		// runs in: one command would store a key the next cannot find.
		if !filepath.IsAbs(named) {
			return "", fmt.Errorf("%w: it must be an absolute path", ErrCredentialsDir)
		}
		return filepath.Clean(named), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	if IsDev() {
		return filepath.Join(home, credentialsDirDev), nil
	}
	return filepath.Join(home, credentialsDirProd), nil
}

// ErrUnknownConfigKey is returned when a config key is not recognized.
var ErrUnknownConfigKey = errors.New("unknown config key")

// ErrInvalidConfigValue is returned when a config value is not valid for its key.
var ErrInvalidConfigValue = errors.New("invalid config value")

// validKeys maps each known config key to its validator.
// nil means any non-empty string is valid.
var validKeys = map[string]func(string) error{
	"api-host": ValidateAPIHost,
	"browser":  validateBrowserMode,
	"skill":    validateSkillMode,
	"update":   validateUpdateMode,
	"vault":    validateVaultRef,
}

// configDefaults maps each config key to its default value.
var configDefaults = map[string]string{
	"api-host": defaultAPIHost,
	"browser":  string(BrowserAuto),
	"skill":    string(skill.Auto),
	"update":   string(update.Auto),
	"vault":    "",
}

// ValidateAPIHost takes a plain http(s) URL: no user part, query or
// fragment, since the API key is sent to it.
func ValidateAPIHost(u string) error {
	if err := validate.URL(u); err != nil {
		return err
	}
	parsed, _ := url.Parse(u)
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return fmt.Errorf("must be a plain URL like https://onecli.example.com")
	}
	return nil
}

// validateVaultRef takes a vault id, name or slug: no control characters,
// at most 255 bytes.
func validateVaultRef(v string) error {
	if v == "" || len(v) > 255 {
		return fmt.Errorf("must be a vault id, name or slug of 1 to 255 characters")
	}
	return validate.NoControlChars(v)
}

// validateUpdateMode takes auto, notify or off.
func validateUpdateMode(v string) error {
	_, err := update.ParseMode(v)
	return err
}

// validateBrowserMode takes auto or off.
func validateBrowserMode(v string) error {
	_, err := parseBrowserMode(v)
	return err
}

// validateSkillMode takes auto or off.
func validateSkillMode(v string) error {
	_, err := skill.ParseMode(v)
	return err
}

// configData is the on-disk representation of ~/.onecli/config.json.
type configData map[string]string

// ConfigFilePath returns the absolute path to the config file.
func ConfigFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home directory: %w", err)
	}
	rel := configFileProd
	if IsDev() {
		rel = configFileDev
	}
	return filepath.Join(home, rel), nil
}

// readConfig loads the config file from disk. Returns an empty map if the file
// does not exist.
func readConfig() (configData, error) {
	path, err := ConfigFilePath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return configData{}, nil
		}
		return nil, fmt.Errorf("reading config file: %w", err)
	}
	var cfg configData
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config file: %w", err)
	}
	return cfg, nil
}

// writeConfig persists the config to disk, creating the parent directory if needed.
func writeConfig(cfg configData) error {
	path, err := ConfigFilePath()
	if err != nil {
		return err
	}
	// Only its owner has a reason to read the folder or the file.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing config file: %w", err)
	}
	return nil
}

// GetConfigValue returns the effective value for a config key.
// Returns ErrUnknownConfigKey for unrecognized keys.
func GetConfigValue(key string) (string, error) {
	if _, ok := validKeys[key]; !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownConfigKey, key)
	}

	// For keys with env var overrides, respect the full precedence chain.
	switch key {
	case "api-host":
		return APIHost(), nil
	case "browser":
		return string(Browser()), nil
	case "skill":
		return string(SkillMode()), nil
	case "update":
		return string(UpdateMode()), nil
	}

	cfg, err := readConfig()
	if err != nil {
		return configDefaults[key], nil
	}
	if v, ok := cfg[key]; ok {
		return v, nil
	}
	return configDefaults[key], nil
}

// SetConfigValue persists a config key/value pair.
// Returns ErrUnknownConfigKey for unrecognized keys and ErrInvalidConfigValue
// for invalid values.
func SetConfigValue(key, value string) error {
	validator, ok := validKeys[key]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownConfigKey, key)
	}
	if validator != nil {
		if err := validator(value); err != nil {
			return fmt.Errorf("%w: %s", ErrInvalidConfigValue, err)
		}
	}

	cfg, err := readConfig()
	if err != nil {
		cfg = configData{}
	}
	cfg[key] = value
	return writeConfig(cfg)
}

// UnsetConfigValue removes a config key, so its default applies again.
// Returns ErrUnknownConfigKey for unrecognized keys.
func UnsetConfigValue(key string) error {
	if _, ok := validKeys[key]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownConfigKey, key)
	}
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	if _, ok := cfg[key]; !ok {
		return nil
	}
	delete(cfg, key)
	return writeConfig(cfg)
}
