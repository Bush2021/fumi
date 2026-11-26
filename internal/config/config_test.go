package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestColors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(`[{"ID":"a"},{"ID":"b","Color":"#3B82F6"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.List[0].Color != Colors[1] || a.List[1].Color != "#3B82F6" {
		t.Errorf("loaded %+v", a.List)
	}
	if c := a.Add(Account{}).Color; c != Colors[2] {
		t.Errorf("added %q", c)
	}
}
