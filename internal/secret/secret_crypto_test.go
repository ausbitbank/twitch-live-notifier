package secret

import "testing"

func TestAESGCMProtectorRoundTrip(t *testing.T) {
	key, err := randomSecretKey()
	if err != nil {
		t.Fatal(err)
	}
	protector, err := newAESGCMProtector(key)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := protector.Protect([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := protector.Unprotect(ciphertext)
	if err != nil || string(plaintext) != "secret" {
		t.Fatalf("plaintext = %q, %v", plaintext, err)
	}
	if _, err := newAESGCMProtector([]byte("short")); err == nil {
		t.Fatal("short key was accepted")
	}
}
