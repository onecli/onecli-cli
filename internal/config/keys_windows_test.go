//go:build windows

package config

import (
	"slices"
	"testing"
)

// Windows finds a variable under any case, so a key is removed under any.
func TestWithoutKeysIgnoresCase(t *testing.T) {
	got := WithoutKeys([]string{"onecli_api_key=k-one", "Other=has k-one inside", "PATH=x"})
	if !slices.Equal(got, []string{"PATH=x"}) {
		t.Errorf("env = %q", got)
	}
}
