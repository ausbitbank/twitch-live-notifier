package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	backupFormat           = "tld-backup"
	backupVersion          = 1
	backupKDFPBKDF2        = "pbkdf2-sha256"
	backupKDFLocalKey      = "local-key"
	backupIterations       = 600000
	backupSaltSize         = 16
	backupKeySize          = 32
	backupNonceSize        = 12
	maxBackupEnvelopeBytes = 32 << 20
	maxBackupPlaintextSize = 16 << 20
	minBackupPassphraseLen = 8
	maxBackupPassphraseLen = 1024
)

type backupEnvelope struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

func validateBackupPassphrase(passphrase string) error {
	if len(passphrase) < minBackupPassphraseLen {
		return errors.New("the backup passphrase must be at least 8 characters")
	}
	if len(passphrase) > maxBackupPassphraseLen {
		return errors.New("the backup passphrase is too long")
	}
	return nil
}

func deriveBackupKey(passphrase string, salt []byte, iterations int) ([]byte, error) {
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, iterations, backupKeySize)
	if err != nil {
		return nil, fmt.Errorf("could not derive the backup key: %w", err)
	}
	return key, nil
}

// EncryptBackup encrypts plaintext with a passphrase using PBKDF2-HMAC-SHA256
// and AES-256-GCM and returns a self-describing JSON envelope.
func EncryptBackup(plaintext []byte, passphrase string) ([]byte, error) {
	if err := validateBackupPassphrase(passphrase); err != nil {
		return nil, err
	}
	if len(plaintext) > maxBackupPlaintextSize {
		return nil, errors.New("the backup is too large to encrypt")
	}
	salt := make([]byte, backupSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("could not generate backup encryption salt: %w", err)
	}
	key, err := deriveBackupKey(passphrase, salt, backupIterations)
	if err != nil {
		return nil, err
	}
	envelope, err := sealBackupEnvelope(plaintext, key, backupKDFPBKDF2, backupIterations, salt)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}

// DecryptBackup decrypts a JSON backup envelope produced by EncryptBackup.
func DecryptBackup(envelope []byte, passphrase string) ([]byte, error) {
	if err := validateBackupPassphrase(passphrase); err != nil {
		return nil, err
	}
	parsed, err := parseBackupEnvelope(envelope)
	if err != nil {
		return nil, err
	}
	if parsed.KDF != backupKDFPBKDF2 {
		return nil, errors.New("unsupported backup encryption method")
	}
	if parsed.Iterations != backupIterations {
		return nil, errors.New("unsupported backup key derivation strength")
	}
	salt, err := decodeBackupField(parsed.Salt, "salt")
	if err != nil {
		return nil, err
	}
	if len(salt) != backupSaltSize {
		return nil, errors.New("the backup salt has an invalid length")
	}
	key, err := deriveBackupKey(passphrase, salt, parsed.Iterations)
	if err != nil {
		return nil, err
	}
	return openBackupEnvelope(parsed, key)
}

// encryptBackupWithKey encrypts a snapshot with the locally stored random key.
func encryptBackupWithKey(plaintext, key []byte) ([]byte, error) {
	if len(key) != backupKeySize {
		return nil, errors.New("the local backup key has an invalid length")
	}
	if len(plaintext) > maxBackupPlaintextSize {
		return nil, errors.New("the backup is too large to encrypt")
	}
	envelope, err := sealBackupEnvelope(plaintext, key, backupKDFLocalKey, 0, nil)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}

// decryptBackupWithKey decrypts a snapshot encrypted with the local key.
func decryptBackupWithKey(envelope, key []byte) ([]byte, error) {
	if len(key) != backupKeySize {
		return nil, errors.New("the local backup key has an invalid length")
	}
	parsed, err := parseBackupEnvelope(envelope)
	if err != nil {
		return nil, err
	}
	if parsed.KDF != backupKDFLocalKey {
		return nil, errors.New("the backup snapshot was not encrypted with the local key")
	}
	if parsed.Iterations != 0 || parsed.Salt != "" {
		return nil, errors.New("the local backup snapshot has an invalid key header")
	}
	return openBackupEnvelope(parsed, key)
}

func sealBackupEnvelope(plaintext, key []byte, kdf string, iterations int, salt []byte) (backupEnvelope, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return backupEnvelope{}, fmt.Errorf("could not initialize backup encryption: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return backupEnvelope{}, fmt.Errorf("could not initialize backup encryption: %w", err)
	}
	nonce := make([]byte, backupNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return backupEnvelope{}, fmt.Errorf("could not generate backup encryption nonce: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)
	envelope := backupEnvelope{
		Format:     backupFormat,
		Version:    backupVersion,
		KDF:        kdf,
		Iterations: iterations,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	if len(salt) > 0 {
		envelope.Salt = base64.StdEncoding.EncodeToString(salt)
	}
	return envelope, nil
}

func openBackupEnvelope(parsed backupEnvelope, key []byte) ([]byte, error) {
	nonce, err := decodeBackupField(parsed.Nonce, "nonce")
	if err != nil {
		return nil, err
	}
	if len(nonce) != backupNonceSize {
		return nil, errors.New("the backup nonce has an invalid length")
	}
	ciphertext, err := decodeBackupField(parsed.Ciphertext, "ciphertext")
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 {
		return nil, errors.New("the backup contains no ciphertext")
	}
	if len(ciphertext) > maxBackupPlaintextSize+16 {
		return nil, errors.New("the backup ciphertext is too large")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("could not initialize backup decryption: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("could not initialize backup decryption: %w", err)
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, errors.New("could not decrypt the backup: wrong passphrase or damaged file")
	}
	if len(plaintext) > maxBackupPlaintextSize {
		return nil, errors.New("the decrypted backup is too large")
	}
	return plaintext, nil
}

func parseBackupEnvelope(data []byte) (backupEnvelope, error) {
	if len(data) == 0 {
		return backupEnvelope{}, errors.New("the backup file is empty")
	}
	if len(data) > maxBackupEnvelopeBytes {
		return backupEnvelope{}, errors.New("the backup file is too large")
	}
	var envelope backupEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return backupEnvelope{}, errors.New("the backup file is not a valid encrypted backup")
	}
	if envelope.Format != backupFormat {
		return backupEnvelope{}, errors.New("the file is not a Twitch Live Notifier backup")
	}
	if envelope.Version != backupVersion {
		return backupEnvelope{}, errors.New("the backup version is not supported")
	}
	if envelope.KDF != backupKDFPBKDF2 && envelope.KDF != backupKDFLocalKey {
		return backupEnvelope{}, errors.New("unsupported backup encryption method")
	}
	if envelope.Nonce == "" || envelope.Ciphertext == "" {
		return backupEnvelope{}, errors.New("the backup is missing encrypted data")
	}
	return envelope, nil
}

func decodeBackupField(value, name string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("the backup %s is not valid base64", name)
	}
	return decoded, nil
}
