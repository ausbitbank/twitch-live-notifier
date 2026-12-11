//go:build !windows

package secret

import "testing"

func TestKeyringDisabledEnv(t *testing.T) {
	t.Setenv("TWITCH_LIVE_DISABLE_KEYRING", "true")
	if !keyringDisabled() {
		t.Fatal("keyring disable env was ignored")
	}
	t.Setenv("TWITCH_LIVE_DISABLE_KEYRING", "0")
	if keyringDisabled() {
		t.Fatal("keyring was disabled without a true value")
	}
}
