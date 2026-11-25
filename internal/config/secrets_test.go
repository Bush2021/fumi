package config

import (
	"errors"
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
