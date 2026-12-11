//go:build windows

package secret

import "testing"

func TestWindowsSecretProtectorRoundTrip(t *testing.T) {
	protector, err := newPlatformSecretProtector(t.TempDir())
	if err != nil {
		t.Fatalf("protector: %v", err)
	}
	ciphertext, err := protector.Protect([]byte("secret"))
	if err != nil {
		t.Fatalf("protect: %v", err)
	}
	plaintext, err := protector.Unprotect(ciphertext)
	if err != nil || string(plaintext) != "secret" {
		t.Fatalf("unprotect = %q, %v", plaintext, err)
	}
}
