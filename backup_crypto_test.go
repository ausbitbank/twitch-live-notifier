package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestBackupEncryptDecryptRoundTrip(t *testing.T) {
	plaintext := []byte(`{"version":5,"channels":[],"secret":"keep me private"}`)
	const passphrase = "correct horse battery staple"

	first, err := EncryptBackup(plaintext, passphrase)
	if err != nil {
		t.Fatalf("EncryptBackup: %v", err)
	}
	if strings.Contains(string(first), "keep me private") {
		t.Fatal("encrypted backup leaked plaintext")
	}
	var envelope backupEnvelope
	if err := json.Unmarshal(first, &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if envelope.Format != backupFormat || envelope.Version != backupVersion || envelope.KDF != backupKDFPBKDF2 {
		t.Fatalf("envelope header = %+v", envelope)
	}
	if envelope.Iterations != backupIterations {
		t.Fatalf("iterations = %d, want %d", envelope.Iterations, backupIterations)
	}
	salt, err := base64.StdEncoding.DecodeString(envelope.Salt)
	if err != nil || len(salt) != backupSaltSize {
		t.Fatalf("salt = %q err=%v", envelope.Salt, err)
	}
	nonce, err := base64.StdEncoding.DecodeString(envelope.Nonce)
	if err != nil || len(nonce) != backupNonceSize {
		t.Fatalf("nonce = %q err=%v", envelope.Nonce, err)
	}
	if envelope.Ciphertext == "" {
		t.Fatal("ciphertext is empty")
	}

	decrypted, err := DecryptBackup(first, passphrase)
	if err != nil {
		t.Fatalf("DecryptBackup: %v", err)
	}
	if string(decrypted) != string(plaintext) {
		t.Fatalf("decrypted = %q, want %q", decrypted, plaintext)
	}

	second, err := EncryptBackup(plaintext, passphrase)
	if err != nil {
		t.Fatalf("second EncryptBackup: %v", err)
	}
	if string(second) == string(first) {
		t.Fatal("two encryptions produced identical envelopes")
	}
}

func TestBackupCryptoRejectsInvalidInput(t *testing.T) {
	validEnvelope, err := EncryptBackup([]byte("hello backup"), "long-enough-pass")
	if err != nil {
		t.Fatalf("EncryptBackup: %v", err)
	}

	if _, err := EncryptBackup([]byte("data"), "short"); err == nil {
		t.Fatal("EncryptBackup accepted a short passphrase")
	}
	if _, err := DecryptBackup(validEnvelope, "short"); err == nil {
		t.Fatal("DecryptBackup accepted a short passphrase")
	}
	if _, err := DecryptBackup(validEnvelope, "wrong-passphrase"); err == nil {
		t.Fatal("DecryptBackup accepted the wrong passphrase")
	}
	if _, err := DecryptBackup(nil, "long-enough-pass"); err == nil {
		t.Fatal("DecryptBackup accepted an empty file")
	}
	if _, err := DecryptBackup([]byte("not json"), "long-enough-pass"); err == nil {
		t.Fatal("DecryptBackup accepted invalid JSON")
	}

	var envelope map[string]any
	if err := json.Unmarshal(validEnvelope, &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	mutate := func(key string, value any) []byte {
		copyMap := make(map[string]any, len(envelope))
		for k, v := range envelope {
			copyMap[k] = v
		}
		copyMap[key] = value
		data, err := json.Marshal(copyMap)
		if err != nil {
			t.Fatalf("marshal envelope: %v", err)
		}
		return data
	}

	cases := []struct {
		name string
		data []byte
	}{
		{name: "format", data: mutate("format", "other")},
		{name: "version", data: mutate("version", 2)},
		{name: "kdf", data: mutate("kdf", "scrypt")},
		{name: "iterations", data: mutate("iterations", 1000)},
		{name: "salt", data: mutate("salt", "not-base64!")},
		{name: "nonce", data: mutate("nonce", "not-base64!")},
		{name: "ciphertext", data: mutate("ciphertext", "not-base64!")},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := DecryptBackup(testCase.data, "long-enough-pass"); err == nil {
				t.Fatalf("DecryptBackup accepted %s mutation", testCase.name)
			}
		})
	}
}
