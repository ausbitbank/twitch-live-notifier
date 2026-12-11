package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func randomSecretKey() ([]byte, error) {
	key := make([]byte, secretKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, errors.New("could not generate a secret key")
	}
	return key, nil
}

type aesGCMProtector struct {
	gcm cipher.AEAD
}

func newAESGCMProtector(key []byte) (secretProtector, error) {
	if len(key) != secretKeySize {
		return nil, errors.New("secret key has the wrong length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("could not initialise secret encryption")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("could not initialise secret encryption")
	}
	return &aesGCMProtector{gcm: gcm}, nil
}

func (p *aesGCMProtector) Protect(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, p.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("could not encrypt the secret")
	}
	return p.gcm.Seal(nonce, nonce, plaintext, nil), nil
}

func (p *aesGCMProtector) Unprotect(ciphertext []byte) ([]byte, error) {
	nonceSize := p.gcm.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, errors.New("stored secret is truncated")
	}
	return p.gcm.Open(nil, ciphertext[:nonceSize], ciphertext[nonceSize:], nil)
}

func newKeyFileProtector(dir string) (secretProtector, error) {
	path := filepath.Join(dir, secretKeyFile)
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err = randomSecretKey()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, errors.New("could not create the settings folder")
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, fmt.Errorf("could not write the fallback secret key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("could not read the fallback secret key: %w", err)
	}
	if len(key) != secretKeySize {
		return nil, errors.New("the fallback secret key has the wrong length")
	}
	return newAESGCMProtector(key)
}
