package secret

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	storeVersion  = 1
	FileName      = "secrets.json"
	secretKeyFile = "secret.key"
	secretKeySize = 32
)

// secretProtector is the platform-specific at-rest encryption mechanism. On
// Windows it is DPAPI; on macOS/Linux it is AES-GCM with a key held by the
// platform keyring (or a 0600 fallback key file when no keyring is available).
type secretProtector interface {
	Protect(plaintext []byte) ([]byte, error)
	Unprotect(ciphertext []byte) ([]byte, error)
	Description() string
}

type fileData struct {
	Version int               `json:"version"`
	Entries map[string]string `json:"entries"`
}

type Store struct {
	dir       string
	path      string
	entries   map[string]string
	protector secretProtector
}

func Open(dir string) (*Store, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("secrets directory is empty")
	}
	protector, err := newPlatformSecretProtector(dir)
	if err != nil {
		return nil, err
	}
	store := &Store{
		dir:       dir,
		path:      filepath.Join(dir, FileName),
		entries:   map[string]string{},
		protector: protector,
	}
	data, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the secrets file: %w", err)
	}
	var file fileData
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("the secrets file is not valid JSON: %w", err)
	}
	if file.Version > storeVersion {
		return nil, fmt.Errorf("the secrets file was made by a newer version (schema %d)", file.Version)
	}
	if file.Entries != nil {
		store.entries = file.Entries
	}
	return store, nil
}

func (s *Store) Set(id, plaintext string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("secret ID is empty")
	}
	ciphertext, err := s.protector.Protect([]byte(plaintext))
	if err != nil {
		return err
	}
	s.entries[id] = base64.StdEncoding.EncodeToString(ciphertext)
	return nil
}

func (s *Store) Get(id string) (string, error) {
	value, ok := s.entries[strings.TrimSpace(id)]
	if !ok {
		return "", errors.New("secret was not found")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", fmt.Errorf("stored secret is invalid: %w", err)
	}
	plaintext, err := s.protector.Unprotect(ciphertext)
	if err != nil {
		return "", fmt.Errorf("stored secret could not be unlocked: %w", err)
	}
	return string(plaintext), nil
}

func (s *Store) Delete(id string) {
	delete(s.entries, strings.TrimSpace(id))
}

// IDs returns the stored secret identifiers.
func (s *Store) IDs() []string {
	ids := make([]string, 0, len(s.entries))
	for id := range s.entries {
		ids = append(ids, id)
	}
	return ids
}

func (s *Store) Save() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("could not create the settings folder: %w", err)
	}
	data, err := json.MarshalIndent(fileData{Version: storeVersion, Entries: s.entries}, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode secrets: %w", err)
	}
	data = append(data, '\n')
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("could not write the secrets file: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("could not save the secrets file: %w", err)
	}
	return nil
}

func (s *Store) Description() string {
	return s.protector.Description()
}

func (p *aesGCMProtector) Description() string {
	return "aes-gcm"
}
