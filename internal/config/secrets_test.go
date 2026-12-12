package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var errNotFound = errors.New("not found")

type memSecrets map[string][]byte

func (m memSecrets) Get(key string) ([]byte, error) {
	if b, ok := m[key]; ok {
		return b, nil
	}
	return nil, errNotFound
}

func (m memSecrets) Set(key string, b []byte) error { m[key] = b; return nil }
func (m memSecrets) Delete(key string) error        { delete(m, key); return nil }

func TestSecretFile(t *testing.T) {
	dir := t.TempDir()
	system := memSecrets{"account/old": []byte("from the system")}
	f, err := OpenSecretFile(dir, system)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Set("account/new", []byte("pw")); err != nil {
		t.Fatal(err)
	}
	if _, ok := system["account/new"]; ok {
		t.Error("Set wrote to the system's store")
	}
	if b, err := f.Get("account/old"); err != nil || string(b) != "from the system" {
		t.Fatalf("Get of a secret only the system has = %q, %v", b, err)
	}
	if _, err := f.Get("account/none"); !errors.Is(err, errNotFound) {
		t.Errorf("Get of a missing secret: %v, want the system's not found", err)
	}

	// Another system, as after a new install of Windows, has none of them.
	f, err = OpenSecretFile(dir, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"account/new": "pw", "account/old": "from the system"} {
		if b, err := f.Get(key); err != nil || string(b) != want {
			t.Errorf("Get(%q) after reopening = %q, %v; want %q", key, b, err, want)
		}
	}

	f.system = system
	if err := f.Delete("account/old"); err != nil {
		t.Fatal(err)
	}
	if _, ok := system["account/old"]; ok {
		t.Error("Delete left the system's copy")
	}
	f, err = OpenSecretFile(dir, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get("account/old"); err == nil {
		t.Error("a deleted secret is still in the file")
	}
}

// TestSecretFileSealed checks that on Windows the file holds no secret in
// plain text, that a file of plain secrets is sealed when opened, and that

// Where sealing fails, Set keeps nothing and says so, and the file keeps
// what it held.
func TestSecretFileSealFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	plain, _ := json.Marshal(map[string]string{"account/a": "hunter2"})
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("DPAPI failed")
	was := seal
	seal = func([]byte) ([]byte, error) { return nil, failed }
	t.Cleanup(func() { seal = was })
	f, err := OpenSecretFile(dir, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Set("account/b", []byte("token")); !errors.Is(err, failed) {
		t.Errorf("Set = %v, want the sealing's error", err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(plain) {
		t.Errorf("secrets.json changed: %s", b)
	}
	// Taken from the system's store, which keeps it.
	f.system = memSecrets{"account/c": []byte("from the system")}
	if got, err := f.Get("account/c"); err != nil || string(got) != "from the system" {
		t.Errorf("Get = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "from the system") {
		t.Errorf("secrets.json holds a secret in plain text: %s", b)
	}
}

// a secret sealed elsewhere is taken from the system's store or fails.
func TestSecretFileSealed(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows seals secrets")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.json")
	plain, _ := json.Marshal(map[string]string{"account/a": "hunter2"})
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := OpenSecretFile(dir, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Set("account/b", []byte("token")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "token") {
		t.Fatalf("secrets.json holds a secret in plain text: %s", b)
	}
	for key, want := range map[string]string{"account/a": "hunter2", "account/b": "token"} {
		if got, err := f.Get(key); err != nil || string(got) != want {
			t.Errorf("Get(%q) = %q, %v; want %q", key, got, err, want)
		}
	}

	// A secret this user cannot unseal, as one sealed on another machine.
	var m map[string]string
	json.Unmarshal(b, &m)
	m["account/a"] = sealedPrefix + "bm90IHNlYWxlZCBoZXJl"
	b, _ = json.Marshal(m)
	os.WriteFile(path, b, 0o600)
	f, err = OpenSecretFile(dir, memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get("account/a"); !errors.Is(err, errNotFound) {
		t.Errorf("Get of a secret sealed elsewhere: %v, want the system's not found", err)
	}
	f.system = memSecrets{"account/a": []byte("from the system")}
	if got, err := f.Get("account/a"); err != nil || string(got) != "from the system" {
		t.Errorf("Get with the system's copy = %q, %v", got, err)
	}
}

func TestForgetSecrets(t *testing.T) {
	dir := t.TempDir()
	accounts, _ := Load(dir)
	accounts.List = []Account{{ID: "a", Email: "a@example.com"}}
	if err := accounts.Save(); err != nil {
		t.Fatal(err)
	}
	settings, _ := LoadSettings(dir)
	settings.Subscriptions = []Subscription{{ID: "s"}}
	if err := settings.Save(); err != nil {
		t.Fatal(err)
	}
	system := memSecrets{"account/a": []byte("pw"), "subscription/s": []byte("url"), "other": []byte("kept")}
	if err := ForgetSecrets(dir, system); err != nil {
		t.Fatal(err)
	}
	if len(system) != 1 || system["other"] == nil {
		t.Errorf("left %q", system)
	}

	// Damaged settings stay as they are, for the uninstaller to keep.
	path := filepath.Join(dir, "settings.json")
	os.WriteFile(path, []byte("{"), 0o600)
	if err := ForgetSecrets(dir, system); err == nil {
		t.Error("damaged settings read")
	}
	if b, _ := os.ReadFile(path); string(b) != "{" {
		t.Errorf("settings now %q", b)
	}
}
