package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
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
// installed Fumi. On Windows each secret is sealed with DPAPI for the user
// of this machine: a copy taken elsewhere signs in again there.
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
	// Secrets kept in plain text before sealing are sealed now. One that
	// does not seal stays as it was, to be sealed at the next start.
	sealed := false
	for key, v := range f.m {
		if strings.HasPrefix(v, sealedPrefix) {
			continue
		}
		s, err := sealText([]byte(v))
		if err != nil {
			log.Print(err)
			continue
		}
		sealed = sealed || s != v
		f.m[key] = s
	}
	if sealed {
		if err := f.save(); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// sealedPrefix starts a secret sealed by seal, in base64.
const sealedPrefix = "dpapi:"

// sealText is how the file keeps a secret: sealed where the system seals
// secrets, as it is where none does. Where sealing fails, the secret is not
// kept.
func sealText(b []byte) (string, error) {
	if seal == nil {
		return string(b), nil
	}
	s, err := seal(b)
	if err != nil {
		return "", fmt.Errorf("secrets: seal: %w", err)
	}
	return sealedPrefix + base64.StdEncoding.EncodeToString(s), nil
}

// openText reads a secret as the file keeps it.
func openText(v string) ([]byte, error) {
	rest, ok := strings.CutPrefix(v, sealedPrefix)
	if !ok {
		return []byte(v), nil
	}
	s, err := base64.StdEncoding.DecodeString(rest)
	if err != nil {
		return nil, err
	}
	return unseal(s)
}

func (f *SecretFile) Get(key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.m[key]; ok {
		b, err := openText(v)
		if err == nil {
			return b, nil
		}
		// Sealed on another machine or for another user: the system's
		// store may have it, or else the account signs in again.
		log.Printf("secrets: %s: %v", key, err)
	}
	b, err := f.system.Get(key)
	if err != nil {
		return nil, err
	}
	// The system's store keeps it while it does not seal.
	s, err := sealText(b)
	if err != nil {
		log.Print(err)
		return b, nil
	}
	f.m[key] = s
	if err := f.save(); err != nil {
		return nil, err
	}
	return b, nil
}

func (f *SecretFile) Set(key string, secret []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := sealText(secret)
	if err != nil {
		return err
	}
	f.m[key] = s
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

// ForgetSecrets deletes from s the secrets of the accounts and subscribed
// calendars in dir, for the uninstaller: the folder goes with Fumi, but the
// system's store keeps what is in it until it is deleted.
func ForgetSecrets(dir string, s Secrets) error {
	accounts, err := Load(dir)
	if err != nil {
		return err
	}
	// LoadSettings sets a damaged file aside, and the cache folders it
	// names would stay behind.
	settings, err := ReadSettings(dir)
	if err != nil {
		return err
	}
	for _, acc := range accounts.List {
		s.Delete(acc.SecretKey())
	}
	for _, sub := range settings.Subscriptions {
		s.Delete(sub.SecretKey())
	}
	return nil
}
