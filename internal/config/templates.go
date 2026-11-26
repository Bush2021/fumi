package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// Template is a message the user writes others from.
type Template struct {
	Name    string
	Subject string
	HTML    string // its text
}

// Templates are the templates of templates.json, which every account
// shares.
type Templates struct {
	path string
	List []Template
}

// LoadTemplates reads the templates in dir, none when there are none.
func LoadTemplates(dir string) (*Templates, error) {
	t := &Templates{path: filepath.Join(dir, "templates.json")}
	b, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(b, &t.List)
}

func (t *Templates) Save() error { return writeJSON(t.path, t.List) }

// Put adds a template, in place of the one of its name.
func (t *Templates) Put(tp Template) {
	if i := slices.IndexFunc(t.List, func(x Template) bool { return x.Name == tp.Name }); i >= 0 {
		t.List[i] = tp
		return
	}
	t.List = append(t.List, tp)
}

// Remove removes the template of a name.
func (t *Templates) Remove(name string) {
	t.List = slices.DeleteFunc(t.List, func(x Template) bool { return x.Name == name })
}

// writeJSON replaces a file whole with v as JSON.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "\t")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
