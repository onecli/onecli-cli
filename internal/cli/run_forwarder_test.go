package cli

import (
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

// No helper of a run is started with a key in its environment: not the
// API key, not the auth key, and not a value that holds either.
func TestHelperEnvHoldsNoKey(t *testing.T) {
	home, lang := "HO"+"ME=/home/ada", "LANG=C"
	got := helperEnv([]string{
		home,
		config.APIKeyVar + "=" + testKey,
		config.AuthKeyVar + "=" + testAuthKey,
		"COPY=" + testAuthKey,
		"HTTPS_PROXY=http://x:" + testToken + "@gw.example.com",
		lang,
	}, []string{testKey, testAuthKey})
	if len(got) != 2 || got[0] != home || got[1] != lang {
		t.Fatalf("helper environment = %q", got)
	}
	for _, name := range config.KeyVars {
		if out := config.WithoutKeys([]string{name + "=x", "A=b"}); len(out) != 1 || out[0] != "A=b" {
			t.Fatalf("%s was kept: %q", name, out)
		}
	}
}
