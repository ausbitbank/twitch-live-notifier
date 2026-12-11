package main

import (
	"os"
	"strings"
	"testing"
)

func TestVerifyFileSHA256(t *testing.T) {
	path := t.TempDir() + "/payload"
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	const sum = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if err := verifyFileSHA256(path, sum); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := verifyFileSHA256(path, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong checksum was accepted")
	}
}
