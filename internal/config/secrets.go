package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Secrets keeps the passwords and OAuth tokens of the accounts, by
// Account.SecretKey, and the addresses of subscribed calendars, by
// Subscription.SecretKey. mygo.Secrets, the system's credential store, is
// one.
type Secrets interface {
	Get(key string) ([]byte, error)
	Set(key string, secret []byte) error
	Delete(key string) error
}

// SecretFile keeps secrets in secrets.json of a profile folder, so that they
// move with it: the system's credential store stays with the system, and a
// new install of Windows starts without it. A secret the file lacks is read
// from the system's store and copied in, for a profile copied from an
// installed Fumi.
type SecretFile struct {
	path   string
	system Secrets
	mu     sync.Mutex
	m      map[string]string
}

// OpenSecretFile reads the secrets in dir, none when the file is not there.
func OpenSecretFile(dir string, system Secrets) (*SecretFile, error) {
	f := &SecretFile{path: filepath.Join(dir, "secrets.json"), system: system, m: map[string]string{}}
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &f.m); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *SecretFile) Get(key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.m[key]; ok {
		return []byte(s), nil
	}
	b, err := f.system.Get(key)
	if err != nil {
		return nil, err
	}
	f.m[key] = string(b)
	if err := f.save(); err != nil {
		return nil, err
	}
	return b, nil
}

func (f *SecretFile) Set(key string, secret []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[key] = string(secret)
	return f.save()
}

// Delete forgets the secret here and in the system's store, which may still
// hold the copy it came from.
func (f *SecretFile) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.system.Delete(key)
	delete(f.m, key)
	return f.save()
}

func (f *SecretFile) save() error {
	b, err := json.MarshalIndent(f.m, "", "\t")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}
