package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Settings are the user's choices that are not of an account, in
// settings.json.
type Settings struct {
	path string
	// Theme is "system", "light" or "dark".
	Theme string
	// ListWidth is the width of the list of threads beside the reader.
	ListWidth float32
	// RemoteFrom are the senders whose remote images load without asking.
	RemoteFrom []string
	// The OAuth clients the user registered for signing in to Gmail and to
	// Microsoft accounts. Google's "Desktop app" secret is not secret: an
	// installed app cannot keep it.
	GoogleClientID, GoogleClientSecret string
	MicrosoftClientID                  string
	// Quiet turns off the notifications of new mail in 重要.
	Quiet bool
	// Answers are the user's answers to invitations, by account ID and the
	// event's UID.
	Answers map[string]Answer
	// Categories are the inbox tabs the user chose for senders, by address:
	// "important", "notifications", "newsletters" or "other".
	Categories map[string]string
	// Unsubscribed are the senders whose lists the user left, by address.
	Unsubscribed []string `json:",omitempty"`
	// Blocked are the senders whose mail goes to the junk, by address.
	Blocked []string `json:",omitempty"`
}

// Answer is the user's answer to an invitation: its PARTSTAT, and the
// SEQUENCE of the event answered, as a changed event asks again.
type Answer struct {
	Status   string
	Sequence int
}

// LoadSettings reads the settings in dir, the defaults when there are none.
func LoadSettings(dir string) (*Settings, error) {
	s := &Settings{path: filepath.Join(dir, "settings.json"), Theme: "system", ListWidth: 380}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, s)
}

func (s *Settings) Save() error {
	b, err := json.MarshalIndent(s, "", "\t")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
